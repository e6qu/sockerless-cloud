package main

import (
	"compress/gzip"
	"encoding/json"
	"os"
	"testing"
)

// TestEC2TagStoresReportModelResourceTypes holds every resource-type
// DescribeTags reports to the EC2 model's ResourceType enum.
func TestEC2TagStoresReportModelResourceTypes(t *testing.T) {
	t.Parallel()
	f, err := os.Open("../specs/cloud-api/aws/ec2.smithy.json.gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	var model struct {
		Shapes map[string]struct {
			Members map[string]struct {
				Traits map[string]json.RawMessage `json:"traits"`
			} `json:"members"`
		} `json:"shapes"`
	}
	if err := json.NewDecoder(gz).Decode(&model); err != nil {
		t.Fatal(err)
	}
	enum := map[string]bool{}
	for _, member := range model.Shapes["com.amazonaws.ec2#ResourceType"].Members {
		var value string
		if err := json.Unmarshal(member.Traits["smithy.api#enumValue"], &value); err != nil {
			t.Fatal(err)
		}
		enum[value] = true
	}
	if len(enum) == 0 {
		t.Fatal("the EC2 model names no ResourceType values")
	}
	for _, store := range ec2TagStores {
		if !enum[store.resourceType] {
			t.Errorf("DescribeTags reports resource-type %q, which the EC2 model's ResourceType does not name", store.resourceType)
		}
	}
}
