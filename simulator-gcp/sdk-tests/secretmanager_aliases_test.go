package gcp_sdk_test

import (
	"io"
	"net/http"
	"strings"
	"testing"

	smpb "cloud.google.com/go/secretmanager/apiv1/secretmanagerpb"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	secretmanager "google.golang.org/api/secretmanager/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
)

// TestSecretManager_GRPC_VersionAliases expects UpdateSecret to assign
// aliases the versionAliases rules admit, and GetSecretVersion and
// AccessSecretVersion to read a version by its alias, answering its number.
func TestSecretManager_GRPC_VersionAliases(t *testing.T) {
	t.Parallel()
	c := newSecretManagerGRPCClient(t)
	secretName := smGRPCCreateSecret(t, c, smGRPCProjectParent(t), "aliased")
	v1, err := c.AddSecretVersion(ctx, &smpb.AddSecretVersionRequest{Parent: secretName, Payload: &smpb.SecretPayload{Data: []byte("first")}})
	require.NoError(t, err)
	_, err = c.AddSecretVersion(ctx, &smpb.AddSecretVersionRequest{Parent: secretName, Payload: &smpb.SecretPayload{Data: []byte("second")}})
	require.NoError(t, err)

	alias := func(aliases map[string]int64) error {
		_, err := c.UpdateSecret(ctx, &smpb.UpdateSecretRequest{
			Secret:     &smpb.Secret{Name: secretName, VersionAliases: aliases},
			UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"version_aliases"}},
		})
		return err
	}
	for _, refused := range []string{"Latest", "new", "1st", "has.dot"} {
		assert.Equal(t, codes.InvalidArgument, status.Code(alias(map[string]int64{refused: 1})), refused)
	}
	tooMany := map[string]int64{}
	for i := range 51 {
		tooMany[string(rune('a'+i%26))+string(rune('a'+i/26))] = 1
	}
	assert.Equal(t, codes.InvalidArgument, status.Code(alias(tooMany)), "at most 50 aliases")
	require.NoError(t, alias(map[string]int64{"prod": 1, "canary_2": 2}))

	secret, err := c.GetSecret(ctx, &smpb.GetSecretRequest{Name: secretName})
	require.NoError(t, err)
	assert.Equal(t, map[string]int64{"prod": 1, "canary_2": 2}, secret.GetVersionAliases())

	prod, err := c.AccessSecretVersion(ctx, &smpb.AccessSecretVersionRequest{Name: secretName + "/versions/prod"})
	require.NoError(t, err)
	assert.Equal(t, []byte("first"), prod.GetPayload().GetData())
	assert.Equal(t, v1.GetName(), prod.GetName(), "the access answers the version the alias names")
	version, err := c.GetSecretVersion(ctx, &smpb.GetSecretVersionRequest{Name: secretName + "/versions/canary_2"})
	require.NoError(t, err)
	assert.Equal(t, secretName+"/versions/2", version.GetName())

	_, err = c.AccessSecretVersion(ctx, &smpb.AccessSecretVersionRequest{Name: secretName + "/versions/staging"})
	assert.Equal(t, codes.NotFound, status.Code(err))
}

// TestSecretManager_VersionAliasesREST expects the REST surface to assign
// aliases with updateMask=versionAliases and access a version by alias.
func TestSecretManager_VersionAliasesREST(t *testing.T) {
	t.Parallel()
	project := "sdk-secret-aliases"
	ensureProject(t, project)
	svc := secretManagerService(t)
	secretName := "projects/" + project + "/secrets/aliased-rest"
	_, err := svc.Projects.Secrets.Create("projects/"+project, &secretmanager.Secret{
		Replication: &secretmanager.Replication{Automatic: &secretmanager.Automatic{}},
	}).SecretId("aliased-rest").Do()
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = svc.Projects.Secrets.Delete(secretName).Do() })
	_, err = svc.Projects.Secrets.AddVersion(secretName, &secretmanager.AddSecretVersionRequest{
		Payload: &secretmanager.SecretPayload{Data: "Zmlyc3Q="},
	}).Do()
	require.NoError(t, err)

	_, err = svc.Projects.Secrets.Patch(secretName, &secretmanager.Secret{VersionAliases: map[string]string{"latest": "1"}}).
		UpdateMask("versionAliases").Do()
	require.Error(t, err, "latest is reserved")
	updated, err := svc.Projects.Secrets.Patch(secretName, &secretmanager.Secret{VersionAliases: map[string]string{"stable": "1"}}).
		UpdateMask("versionAliases").Do()
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"stable": "1"}, updated.VersionAliases)

	accessed, err := svc.Projects.Secrets.Versions.Access(secretName + "/versions/stable").Do()
	require.NoError(t, err)
	assert.Equal(t, "Zmlyc3Q=", accessed.Payload.Data)
	assert.Equal(t, secretName+"/versions/1", accessed.Name)
}

// TestSecretManager_ProtoFieldNamesREST expects secrets.patch to take a body
// field under its proto name, as Google's proto3 JSON parser does, and to keep
// a label key that holds an underscore as sent.
func TestSecretManager_ProtoFieldNamesREST(t *testing.T) {
	t.Parallel()
	project := "sdk-secret-proto-names"
	ensureProject(t, project)
	svc := secretManagerService(t)
	secretName := "projects/" + project + "/secrets/proto-named"
	_, err := svc.Projects.Secrets.Create("projects/"+project, &secretmanager.Secret{
		Replication: &secretmanager.Replication{Automatic: &secretmanager.Automatic{}},
	}).SecretId("proto-named").Do()
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = svc.Projects.Secrets.Delete(secretName).Do() })
	_, err = svc.Projects.Secrets.AddVersion(secretName, &secretmanager.AddSecretVersionRequest{
		Payload: &secretmanager.SecretPayload{Data: "Zmlyc3Q="},
	}).Do()
	require.NoError(t, err)

	body := `{"version_aliases": {"stable": "1"}, "labels": {"team_name": "core"}}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch,
		baseURL+"/v1/"+secretName+"?updateMask=version_aliases,labels", strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	resp, err := simAuthHTTPClient().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	answer, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(answer))

	got, err := svc.Projects.Secrets.Get(secretName).Do()
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"stable": "1"}, got.VersionAliases)
	assert.Equal(t, map[string]string{"team_name": "core"}, got.Labels, "a map key is not a field name")
}
