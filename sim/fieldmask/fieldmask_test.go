package fieldmask

import (
	"reflect"
	"testing"
)

func TestParseAcceptsProtoAndJSONSpellings(t *testing.T) {
	got := Parse(" display_name,labels ,, build_config.source.storage_source,serviceConfig")
	want := Mask{"displayName", "labels", "buildConfig.source.storageSource", "serviceConfig"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Parse = %q, want %q", got, want)
	}
	if !Parse("").Empty() || !Parse(" , ").Empty() {
		t.Fatal("a mask of no paths is empty")
	}
}

func TestHasMatchesAFieldAndItsSubPaths(t *testing.T) {
	m := Parse("labels,build_config.source")
	for field, want := range map[string]bool{
		"labels":             true,
		"label":              false,
		"buildConfig":        true,
		"buildConfig.source": true,
		"build":              false,
		"buildConfig.env":    false,
	} {
		if got := m.Has(field); got != want {
			t.Errorf("Has(%q) = %v, want %v", field, got, want)
		}
	}
}

func TestFieldsListsTopLevelFieldsOnce(t *testing.T) {
	got := Parse("a.b,c,a.d,e_f.g").Fields()
	want := []string{"a", "c", "eF"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Fields = %q, want %q", got, want)
	}
}

func TestApplyCopiesAndClearsNestedPaths(t *testing.T) {
	dst := map[string]any{
		"displayName": "old",
		"description": "kept",
		"oidc":        map[string]any{"issuerUri": "https://old", "allowedAudiences": []any{"a"}},
		"labels":      map[string]any{"k": "v"},
	}
	src := map[string]any{
		"displayName": "new",
		"description": "ignored",
		"oidc":        map[string]any{"issuerUri": "https://new"},
		"attribute":   map[string]any{"x": "y"},
	}
	Parse("display_name,oidc.issuer_uri,oidc.allowed_audiences,labels,attribute.x").Apply(dst, src)
	want := map[string]any{
		"displayName": "new",
		"description": "kept",
		"oidc":        map[string]any{"issuerUri": "https://new"},
		"attribute":   map[string]any{"x": "y"},
	}
	if !reflect.DeepEqual(dst, want) {
		t.Fatalf("Apply = %v, want %v", dst, want)
	}
}
