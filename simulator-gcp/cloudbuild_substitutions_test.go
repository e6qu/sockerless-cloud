package main

import (
	"strings"
	"testing"
)

// The worked example of cloudbuild-bash-substitutions.md.gz: each variable
// applies one bash parameter expansion to the one before it.
func TestCloudBuildDynamicSubstitutionsApplyBashExpansions(t *testing.T) {
	got, err := cbResolveDynamic(map[string]string{
		"_BRANCH_LOWERCASE":      "${$BRANCH_NAME,,}",
		"_BRANCH_NO_SUFFIX":      `${_BRANCH_LOWERCASE%_\#v2}`,
		"_BRANCH_NO_PREFIX":      "${_BRANCH_NO_SUFFIX#*_}",
		"_BRANCH_FOR_IMAGE_NAME": "${_BRANCH_NO_PREFIX//_/-}",
		"_IMAGE_NAME":            "my-app-${_BRANCH_FOR_IMAGE_NAME}-prod",
	}, map[string]string{"BRANCH_NAME": "Feature_Secret_Project_#v2"})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"_BRANCH_LOWERCASE":      "feature_secret_project_#v2",
		"_BRANCH_NO_SUFFIX":      "feature_secret_project",
		"_BRANCH_NO_PREFIX":      "secret_project",
		"_BRANCH_FOR_IMAGE_NAME": "secret-project",
		"_IMAGE_NAME":            "my-app-secret-project-prod",
	} {
		if got[name] != want {
			t.Errorf("%s = %q, want %q", name, got[name], want)
		}
	}
}

// A pattern's * matches alphanumeric characters only, so it never spans an
// underscore as bash's does.
func TestCloudBuildBashExpansions(t *testing.T) {
	values := map[string]string{"V": "hello_world_v1"}
	lookup := func(name string) (string, bool, error) {
		v, ok := values[name]
		return v, ok, nil
	}
	for expr, want := range map[string]string{
		"V^":            "Hello_world_v1",
		"V^^":           "HELLO_WORLD_V1",
		"V,":            "hello_world_v1",
		"V:6":           "world_v1",
		"V:6:5":         "world",
		"V/o/0":         "hell0_world_v1",
		"V//o/0":        "hell0_w0rld_v1",
		"V/#hello/bye":  "bye_world_v1",
		"V/%v1/v2":      "hello_world_v2",
		"V##*_":         "world_v1",
		"V%%_*":         "hello_world",
		"V%_*":          "hello_world",
		"MISSING:-dflt": "dflt",
		"V:-dflt":       "hello_world_v1",
	} {
		got, err := cbBashExpansion(expr, lookup)
		if err != nil || got != want {
			t.Errorf("${%s} = %q, %v; want %q", expr, got, err, want)
		}
	}
	if got, _ := cbBashExpansion("#V", lookup); got != "14" {
		t.Errorf("${#V} = %q", got)
	}
}

// Under MUST_MATCH a template may name only defined substitutions and every
// user-defined substitution must be read; $$ stays a literal dollar.
func TestCloudBuildSubstitutionsMustMatch(t *testing.T) {
	s := &cbSubstituter{values: map[string]string{"PROJECT_ID": "p", "_TAG": "v1"}, used: map[string]bool{}}
	for template, want := range map[string]string{
		"img:${_TAG}-x":     "img:v1-x",
		"$PROJECT_ID/$_TAG": "p/v1",
		"$$_TAG":            "$_TAG",
		"$$$_TAG":           "$v1",
		"cost $5":           "cost $5",
	} {
		got, err := s.expand(template)
		if err != nil || got != want {
			t.Errorf("expand(%q) = %q, %v; want %q", template, got, err, want)
		}
	}
	for _, template := range []string{"$FOO", "${_MISSING}"} {
		if _, err := s.expand(template); err == nil {
			t.Errorf("expand(%q) accepted a substitution nothing defines", template)
		}
	}
	unused := Build{Substitutions: map[string]string{"_TAG": "v1", "_UNUSED": "x"}}
	if err := s.checkUnused(unused); err == nil || !strings.Contains(err.Error(), "_UNUSED") {
		t.Errorf("an unread user substitution passed MUST_MATCH: %v", err)
	}
	loose := &cbSubstituter{values: map[string]string{}, loose: true, used: map[string]bool{}}
	if got, err := loose.expand("x${_MISSING}y"); err != nil || got != "xy" {
		t.Errorf("ALLOW_LOOSE expanded %q, %v", got, err)
	}
}

// waitFor orders the graph: an empty waitFor waits for every earlier step,
// "-" for none, and ids for the steps they name.
func TestCloudBuildStepDeps(t *testing.T) {
	got := cbStepDeps([]*BuildStep{
		{Name: "a", ID: "A"},
		{Name: "b", ID: "B", WaitFor: []string{"-"}},
		{Name: "c"},
		{Name: "d", WaitFor: []string{"B"}},
	})
	want := [][]int{nil, nil, {0, 1}, {1}}
	for i := range want {
		if len(got[i]) != len(want[i]) {
			t.Fatalf("deps = %v, want %v", got, want)
		}
		for j := range want[i] {
			if got[i][j] != want[i][j] {
				t.Fatalf("deps = %v, want %v", got, want)
			}
		}
	}
}
