package aws_sdk_test

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/service/apigateway"
	apigwtypes "github.com/aws/aws-sdk-go-v2/service/apigateway/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// apigwAwaitCacheCluster polls the stage's cacheClusterStatus, the only
// signal API Gateway gives that a cache cluster finished provisioning.
func apigwAwaitCacheCluster(t *testing.T, c *apigateway.Client, apiID, stage string) {
	t.Helper()
	for {
		st, err := c.GetStage(ctx, &apigateway.GetStageInput{RestApiId: aws.String(apiID), StageName: aws.String(stage)})
		require.NoError(t, err)
		if st.CacheClusterStatus == apigwtypes.CacheClusterStatusAvailable {
			return
		}
		require.Equal(t, apigwtypes.CacheClusterStatusCreateInProgress, st.CacheClusterStatus)
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// TestAPIGateway_ExecuteStageCache covers a stage's cache cluster: the */*
// default caches GET methods only, keyed by the integration's cache key
// parameters, a method's own setting caches another method, a
// Cache-Control: max-age=0 reloads an entry under each
// unauthorizedCacheControlHeaderStrategy, and FlushStageCache empties the
// cache.
func TestAPIGateway_ExecuteStageCache(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	var calls atomic.Int64
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"call":%d,"type":%q}`, calls.Add(1), r.URL.Query().Get("type"))
	})}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() { _ = server.Close() })

	c := apigwClient()
	apiID, ids := apigwRestAPI(t, c, "execute-cache", "/users")
	for _, method := range []string{"GET", "POST"} {
		_, err = c.PutMethod(ctx, &apigateway.PutMethodInput{
			RestApiId: aws.String(apiID), ResourceId: aws.String(ids["/users"]), HttpMethod: aws.String(method),
			AuthorizationType: aws.String("NONE"), RequestParameters: map[string]bool{"method.request.querystring.type": false},
		})
		require.NoError(t, err)
		_, err = c.PutIntegration(ctx, &apigateway.PutIntegrationInput{
			RestApiId: aws.String(apiID), ResourceId: aws.String(ids["/users"]), HttpMethod: aws.String(method),
			Type: apigwtypes.IntegrationTypeHttpProxy, IntegrationHttpMethod: aws.String(method), Uri: aws.String("http://" + ln.Addr().String() + "/users"),
			CacheKeyParameters: []string{"method.request.querystring.type"},
		})
		require.NoError(t, err)
	}
	apigwDeploy(t, c, apiID, "prod", nil)
	_, err = c.UpdateStage(ctx, &apigateway.UpdateStageInput{
		RestApiId: aws.String(apiID), StageName: aws.String("prod"),
		PatchOperations: []apigwtypes.PatchOperation{
			apigwPatch("/cacheClusterEnabled", "true"),
			apigwPatch("/cacheClusterSize", "0.5"),
			apigwPatch("/*/*/caching/enabled", "true"),
		},
	})
	require.NoError(t, err)
	apigwAwaitCacheCluster(t, c, apiID, "prod")

	get := func(query string, header map[string]string) apigwInvocation {
		t.Helper()
		out := apigwInvoke(t, apiID, http.MethodGet, "/prod/users"+query, "", header)
		require.Equal(t, http.StatusOK, out.status, out.body)
		return out
	}
	admin := get("?type=admin", nil).body
	assert.Equal(t, admin, get("?type=admin", nil).body, "a repeated request is answered from the cache")
	assert.Equal(t, admin, get("?type=admin&department=B", nil).body, "a parameter outside the cache key shares the entry")
	regular := get("?type=regular", nil).body
	assert.NotEqual(t, admin, regular, "each cache key value has its own entry")
	absent := get("", nil).body
	assert.NotEqual(t, regular, absent, "an absent cache key has its own entry")
	assert.Equal(t, absent, get("", nil).body)

	post := func() string {
		out := apigwInvoke(t, apiID, http.MethodPost, "/prod/users?type=admin", "", nil)
		require.Equal(t, http.StatusOK, out.status, out.body)
		return out.body
	}
	uncached := post()
	assert.NotEqual(t, uncached, post(), "the stage default caches GET methods only")
	_, err = c.UpdateStage(ctx, &apigateway.UpdateStageInput{
		RestApiId: aws.String(apiID), StageName: aws.String("prod"),
		PatchOperations: []apigwtypes.PatchOperation{apigwPatch("/~1users/POST/caching/enabled", "true")},
	})
	require.NoError(t, err)
	posted := post()
	assert.Equal(t, posted, post(), "a method's own setting caches it")

	reloaded := get("?type=admin", map[string]string{"Cache-Control": "max-age=0"}).body
	assert.NotEqual(t, admin, reloaded, "any client may invalidate an entry while no authorization is required")
	assert.Equal(t, reloaded, get("?type=admin", nil).body, "the reloaded response replaces the entry")

	_, err = c.UpdateStage(ctx, &apigateway.UpdateStageInput{
		RestApiId: aws.String(apiID), StageName: aws.String("prod"),
		PatchOperations: []apigwtypes.PatchOperation{
			apigwPatch("/*/*/caching/requireAuthorizationForCacheControl", "true"),
			apigwPatch("/*/*/caching/unauthorizedCacheControlHeaderStrategy", "FAIL_WITH_403"),
		},
	})
	require.NoError(t, err)
	refused := apigwInvoke(t, apiID, http.MethodGet, "/prod/users?type=admin", "", map[string]string{"Cache-Control": "max-age=0"})
	assert.Equal(t, http.StatusForbidden, refused.status, refused.body)

	_, err = c.UpdateStage(ctx, &apigateway.UpdateStageInput{
		RestApiId: aws.String(apiID), StageName: aws.String("prod"),
		PatchOperations: []apigwtypes.PatchOperation{apigwPatch("/*/*/caching/unauthorizedCacheControlHeaderStrategy", "SUCCEED_WITH_RESPONSE_HEADER")},
	})
	require.NoError(t, err)
	ignored := get("?type=admin", map[string]string{"Cache-Control": "max-age=0"})
	assert.Equal(t, reloaded, ignored.body, "an unauthorized Cache-Control header is ignored")
	assert.NotEmpty(t, ignored.header.Get("Warning"))

	_, err = c.UpdateStage(ctx, &apigateway.UpdateStageInput{
		RestApiId: aws.String(apiID), StageName: aws.String("prod"),
		PatchOperations: []apigwtypes.PatchOperation{apigwPatch("/*/*/caching/unauthorizedCacheControlHeaderStrategy", "SUCCEED_WITHOUT_RESPONSE_HEADER")},
	})
	require.NoError(t, err)
	quiet := get("?type=admin", map[string]string{"Cache-Control": "max-age=0"})
	assert.Equal(t, reloaded, quiet.body)
	assert.Empty(t, quiet.header.Get("Warning"))

	akid, secret := restrictedCredential(t, "execute-cache-invalidator",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"execute-api:InvalidateCache","Resource":"arn:aws:execute-api:us-east-1:123456789012:`+apiID+`/prod/GET/users"}]}`)
	request := apigwInvokeRequest(t, apiID, http.MethodGet, "/prod/users?type=admin", "", map[string]string{"Cache-Control": "max-age=0"})
	sum := sha256.Sum256(nil)
	require.NoError(t, v4.NewSigner().SignHTTP(ctx, aws.Credentials{AccessKeyID: akid, SecretAccessKey: secret},
		request, hex.EncodeToString(sum[:]), "execute-api", "us-east-1", time.Now()))
	authorized := apigwDo(t, request)
	require.Equal(t, http.StatusOK, authorized.status, authorized.body)
	assert.NotEqual(t, reloaded, authorized.body, "a caller holding execute-api:InvalidateCache reloads the entry")

	_, err = c.FlushStageCache(ctx, &apigateway.FlushStageCacheInput{RestApiId: aws.String(apiID), StageName: aws.String("prod")})
	require.NoError(t, err)
	assert.NotEqual(t, authorized.body, get("?type=admin", nil).body, "FlushStageCache empties the cache")
	assert.NotEqual(t, posted, post())
}
