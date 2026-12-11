package sim

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A manifest ServeManifest refuses answers as one the registry does not hold.
func TestOCIServeManifestRefusalAnswersManifestUnknown(t *testing.T) {
	var seen []string
	reg := &OCIRegistry{
		Manifests: MakeStore[OCIManifest](nil, "oci_manifests"),
		ServeManifest: func(r *http.Request, _, _, ref string, m OCIManifest) bool {
			seen = append(seen, r.Method+" "+ref+" "+m.Digest)
			return ref != "cold"
		},
	}
	reg.PutManifest("", "app", "cold", "application/vnd.oci.image.manifest.v1+json", []byte(`{"schemaVersion":2}`))
	reg.PutManifest("", "app", "live", "application/vnd.oci.image.manifest.v1+json", []byte(`{"schemaVersion":2,"x":1}`))

	for _, c := range []struct {
		method, ref string
		status      int
	}{
		{http.MethodGet, "cold", http.StatusNotFound},
		{http.MethodHead, "cold", http.StatusNotFound},
		{http.MethodGet, "live", http.StatusOK},
		{http.MethodGet, "absent", http.StatusNotFound},
	} {
		rec := httptest.NewRecorder()
		reg.handleManifest(rec, httptest.NewRequest(c.method, "/v2/app/manifests/"+c.ref, nil), "", "app", c.ref)
		if rec.Code != c.status {
			t.Fatalf("%s %s answered %d, want %d", c.method, c.ref, rec.Code, c.status)
		}
		if c.method == http.MethodGet && c.status == http.StatusNotFound && c.ref == "cold" {
			if body := rec.Body.String(); !strings.Contains(body, "MANIFEST_UNKNOWN") {
				t.Fatalf("refusal body %s", body)
			}
		}
	}
	if len(seen) != 3 {
		t.Fatalf("ServeManifest saw %v; it runs only for a manifest the registry holds", seen)
	}
}
