package main

import (
	"crypto/rand"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/gateway"
)

// Concurrent patches of one stage each land, as two Terraform method
// settings resources of one stage apply them.
func TestAPIGatewayUpdateStageAppliesConcurrentPatches(t *testing.T) {
	apigwStages = sim.MakeStore[APIGWStage](nil, "apigw_stages")
	key := apigwStageKey("api", "prod")
	apigwStages.Put(key, APIGWStage{StageName: "prod", RestApiId: "api", CacheClusterStatus: "NOT_AVAILABLE"})
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			body := fmt.Sprintf(`{"patchOperations":[{"op":"replace","path":"/r%d/GET/caching/enabled","value":"true"}]}`, i)
			r := httptest.NewRequest(http.MethodPatch, "/restapis/api/stages/prod", strings.NewReader(body))
			r.SetPathValue("restApiId", "api")
			r.SetPathValue("stageName", "prod")
			rec := httptest.NewRecorder()
			handleAPIGWUpdateStage(rec, r)
			if rec.Code != http.StatusOK {
				t.Errorf("patch %d: %d %s", i, rec.Code, rec.Body)
			}
		}()
	}
	wg.Wait()
	s, _ := apigwStages.Get(key)
	if len(s.MethodSettings) != 16 {
		t.Fatalf("method settings %v", s.MethodSettings)
	}
}

// A refused patch leaves the stage as it was, the operations before it too.
func TestAPIGatewayUpdateStageRefusalChangesNothing(t *testing.T) {
	apigwStages = sim.MakeStore[APIGWStage](nil, "apigw_stages")
	key := apigwStageKey("api", "prod")
	apigwStages.Put(key, APIGWStage{StageName: "prod", RestApiId: "api", Variables: map[string]string{"a": "1"}})
	body := `{"patchOperations":[{"op":"replace","path":"/variables/a","value":"2"},{"op":"replace","path":"/cacheClusterSize","value":"7"}]}`
	r := httptest.NewRequest(http.MethodPatch, "/restapis/api/stages/prod", strings.NewReader(body))
	r.SetPathValue("restApiId", "api")
	r.SetPathValue("stageName", "prod")
	rec := httptest.NewRecorder()
	handleAPIGWUpdateStage(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if s, _ := apigwStages.Get(key); s.Variables["a"] != "1" {
		t.Fatalf("variables %v", s.Variables)
	}
}

func TestAPIGatewayCacheSettingFollowsTheGuide(t *testing.T) {
	on := APIGWMethodSetting{CachingEnabled: true, CacheTtlInSeconds: 300}
	cases := []struct {
		name     string
		ready    bool
		method   string
		settings map[string]APIGWMethodSetting
		want     bool
	}{
		{"no cluster", false, "GET", map[string]APIGWMethodSetting{"*/*": on}, false},
		{"default GET", true, "GET", map[string]APIGWMethodSetting{"*/*": on}, true},
		{"default POST", true, "POST", map[string]APIGWMethodSetting{"*/*": on}, false},
		{"own POST", true, "POST", map[string]APIGWMethodSetting{"~1pets/POST": on}, true},
		{"own POST unescaped", true, "POST", map[string]APIGWMethodSetting{"pets/POST": on}, true},
		{"own setting off", true, "GET", map[string]APIGWMethodSetting{"*/*": on, "~1pets/GET": {CacheTtlInSeconds: 300}}, false},
		{"ttl 0", true, "GET", map[string]APIGWMethodSetting{"*/*": {CachingEnabled: true}}, false},
	}
	for _, c := range cases {
		x := &apigwExecution{cacheReady: c.ready, httpMethod: c.method, resourcePath: "/pets", settings: c.settings}
		if _, got := apigwCacheSetting(x); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

func TestAPIGatewayCacheKeyNamesOnlyItsParameters(t *testing.T) {
	key := func(query string) string {
		x := &apigwExecution{httpMethod: "GET", resourcePath: "/users", query: map[string][]string{}}
		x.method.MethodIntegration = &APIGWIntegration{CacheKeyParameters: []string{"method.request.querystring.type"}}
		for _, pair := range strings.Split(query, "&") {
			if k, v, ok := strings.Cut(pair, "="); ok {
				x.query[k] = append(x.query[k], v)
			}
		}
		return apigwCacheKey(x)
	}
	if key("type=admin&department=A") != key("type=admin&department=B") {
		t.Fatal("a parameter outside the key changed it")
	}
	if key("type=admin") == key("type=regular") || key("type=") == key("") {
		t.Fatal("distinct key values share an entry")
	}
}

func TestAPIGatewayCacheableMeasuresTheCompressedSize(t *testing.T) {
	if !apigwCacheable(gateway.Response{Body: []byte(strings.Repeat("a", 2*apigwCacheMaxCompressed))}) {
		t.Fatal("a response compressing under 1 MB is cacheable")
	}
	random := make([]byte, apigwCacheMaxCompressed+1)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	if apigwCacheable(gateway.Response{Body: random}) {
		t.Fatal("an incompressible response over 1 MB is not cacheable")
	}
}
