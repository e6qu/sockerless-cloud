package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// These tables are compiled from the vendored Smithy models, so they must be
// the models' own: a specification refresh regenerates them through
// scripts/gen-spec-derived.sh.
func TestSpecDerivedTablesMatchTheVendoredModels(t *testing.T) {
	for _, table := range []struct {
		generator, file string
		args            []string
	}{
		{"scripts/gen-cloudwatch-cbor-shapes.go", "cloudwatch_cbor_shapes_gen.go", nil},
		{"scripts/gen-cloudwatch-cbor-shapes.go", "pi_cbor_shapes_gen.go", []string{"pi", "com.amazonaws.pi", "pi"}},
		{"scripts/gen-cloudwatch-cbor-shapes.go", "acm_pca_cbor_shapes_gen.go", []string{"acm-pca", "com.amazonaws.acmpca", "pca"}},
		{"scripts/gen-cloudwatch-cbor-shapes.go", "codebuild_cbor_shapes_gen.go", []string{"codebuild", "com.amazonaws.codebuild", "codeBuild"}},
		{"scripts/gen-cloudwatch-cbor-shapes.go", "cloudmap_cbor_shapes_gen.go", []string{"servicediscovery", "com.amazonaws.servicediscovery", "cloudMap"}},
		{"scripts/gen-aws-error-message-members.go", "aws_error_members_gen.go", nil},
		{"scripts/gen-aws-cloudtrail-elements.go", "cloudtrail_elements_gen.go", nil},
		{"scripts/generate-sfn-rest-integrations.go", "stepfunctions_rest_integrations_gen.go", nil},
		{"scripts/gen-aws-service-quotas.go", "servicequotas_catalog_gen.go", nil},
	} {
		t.Run(table.file, func(t *testing.T) {
			t.Parallel()
			regenerated := filepath.Join(t.TempDir(), table.file+".generated")
			command := exec.Command("go", append(append([]string{"run", table.generator}, table.args...), regenerated)...)
			command.Dir = ".."
			if out, err := command.CombinedOutput(); err != nil {
				t.Fatalf("generator: %v\n%s", err, out)
			}
			want, err := os.ReadFile(regenerated)
			if err != nil {
				t.Fatal(err)
			}
			have, err := os.ReadFile(table.file)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(have, want) {
				t.Fatalf("%s is stale; run: bash scripts/gen-spec-derived.sh", table.file)
			}
		})
	}
}
