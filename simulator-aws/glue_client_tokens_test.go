package main

import (
	"slices"
	"strings"
	"testing"
)

func TestGlueClientTokenOperationsFollowTheModel(t *testing.T) {
	var model *smithyService
	for _, m := range loadSmithyModels(t) {
		if m.ShapeName == "AWSGlue" {
			model = m
		}
	}
	if model == nil {
		t.Fatal("no vendored model has service shape AWSGlue")
	}
	_, jsonRouter, _ := buildConformanceSimulator(t)
	var want []string
	for _, target := range jsonRouter.Targets() {
		operation, ok := strings.CutPrefix(target, "AWSGlue.")
		if ok && slices.Contains(model.Ops[operation].IdempotencyTokens, "ClientToken") {
			want = append(want, operation)
		}
	}
	slices.Sort(want)
	got := slices.Sorted(slices.Values(glueClientTokenOperations))
	if !slices.Equal(got, want) {
		t.Fatalf("glueClientTokenOperations = %v, want the served operations whose ClientToken is an idempotency token: %v", got, want)
	}
}
