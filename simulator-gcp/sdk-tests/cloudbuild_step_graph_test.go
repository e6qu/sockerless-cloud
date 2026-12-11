package gcp_sdk_test

import (
	"testing"
	"time"

	"cloud.google.com/go/cloudbuild/apiv1/v2/cloudbuildpb"
	"github.com/googleapis/gax-go/v2/apierror"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/types/known/durationpb"
)

const cbGraphProject = "cb-step-graph-project"

func cbShellStep(id string, waitFor []string, script string) *cloudbuildpb.BuildStep {
	return &cloudbuildpb.BuildStep{Name: cbBaseImage, Id: id, WaitFor: waitFor, Entrypoint: "sh", Args: []string{"-c", script}}
}

// cbRunBuild creates a sourceless build through the Go client and waits on
// its operation; it returns the build as GetBuild reads it afterwards and the
// operation's error.
func cbRunBuild(t *testing.T, build *cloudbuildpb.Build) (*cloudbuildpb.Build, error) {
	t.Helper()
	ensureProject(t, cbGraphProject)
	client := newCloudBuildClient(t)
	if build.Timeout == nil {
		build.Timeout = durationpb.New(2 * time.Minute)
	}
	op, err := client.CreateBuild(ctx, &cloudbuildpb.CreateBuildRequest{ProjectId: cbGraphProject, Build: build})
	require.NoError(t, err)
	metadata, err := op.Metadata()
	require.NoError(t, err)
	_, waitErr := op.Wait(ctx)
	got, err := client.GetBuild(ctx, &cloudbuildpb.GetBuildRequest{ProjectId: cbGraphProject, Id: metadata.GetBuild().GetId()})
	require.NoError(t, err)
	return got, waitErr
}

// Steps that wait for the same step run together: a reader and a writer meet
// at a named pipe, which completes only when both run at once. A step with
// no waitFor waits for every earlier step, and a named volume carries a file
// from the first step to the last.
func TestCloudBuild_WaitForRunsStepsTogether(t *testing.T) {
	t.Parallel()
	cache := []*cloudbuildpb.Volume{{Name: "cache", Path: "/cache"}}
	prep := cbShellStep("prep", nil, "mkfifo /workspace/pipe && echo kept > /cache/v")
	prep.Volumes = cache
	check := cbShellStep("", nil, "grep -qx together /workspace/got && grep -qx kept /cache/v")
	check.Volumes = cache
	built, err := cbRunBuild(t, &cloudbuildpb.Build{Steps: []*cloudbuildpb.BuildStep{
		prep,
		cbShellStep("reader", []string{"prep"}, "cat /workspace/pipe > /workspace/got"),
		cbShellStep("writer", []string{"prep"}, "echo together > /workspace/pipe"),
		check,
	}})
	require.NoError(t, err)
	assert.Equal(t, cloudbuildpb.Build_SUCCESS, built.GetStatus())
	for i, step := range built.GetSteps() {
		assert.Equal(t, cloudbuildpb.Build_SUCCESS, step.GetStatus(), "step %d", i)
		assert.NotNil(t, step.GetTiming().GetEndTime(), "step %d", i)
	}
	require.Len(t, built.GetResults().GetBuildStepImages(), 4, "the results list a digest slot per step")
}

// A step whose failure allowExitCodes or allowFailure tolerates reports
// FAILURE and its exit code, and the build goes on and succeeds;
// allowExitCodes takes precedence over allowFailure.
func TestCloudBuild_AllowedFailuresLetTheBuildSucceed(t *testing.T) {
	t.Parallel()
	exitThree := cbShellStep("", nil, "exit 3")
	exitThree.AllowExitCodes = []int32{3}
	exitOne := cbShellStep("", nil, "exit 1")
	exitOne.AllowFailure = true
	built, err := cbRunBuild(t, &cloudbuildpb.Build{Steps: []*cloudbuildpb.BuildStep{
		exitThree, exitOne, cbShellStep("", nil, "true"),
	}})
	require.NoError(t, err)
	assert.Equal(t, cloudbuildpb.Build_SUCCESS, built.GetStatus())
	steps := built.GetSteps()
	assert.Equal(t, cloudbuildpb.Build_FAILURE, steps[0].GetStatus())
	assert.EqualValues(t, 3, steps[0].GetExitCode())
	assert.Equal(t, cloudbuildpb.Build_FAILURE, steps[1].GetStatus())
	assert.EqualValues(t, 1, steps[1].GetExitCode())
	assert.Equal(t, cloudbuildpb.Build_SUCCESS, steps[2].GetStatus())

	exitFour := cbShellStep("", nil, "exit 4")
	exitFour.AllowExitCodes = []int32{3}
	exitFour.AllowFailure = true
	failed, err := cbRunBuild(t, &cloudbuildpb.Build{Steps: []*cloudbuildpb.BuildStep{exitFour, cbShellStep("", nil, "true")}})
	require.Error(t, err)
	assert.Equal(t, cloudbuildpb.Build_FAILURE, failed.GetStatus())
	assert.Equal(t, cloudbuildpb.Build_FailureInfo_USER_BUILD_STEP, failed.GetFailureInfo().GetType())
	assert.Contains(t, failed.GetStatusDetail(), "step exited with non-zero status: 4")
	assert.EqualValues(t, 4, failed.GetSteps()[0].GetExitCode())
	assert.Equal(t, cloudbuildpb.Build_QUEUED, failed.GetSteps()[1].GetStatus(), "the step after the failure never ran")
}

// A step that outlives its own timeout ends TIMEOUT and fails the build.
func TestCloudBuild_StepTimeoutEndsTheStep(t *testing.T) {
	t.Parallel()
	slow := cbShellStep("", nil, "sleep 120")
	slow.Timeout = durationpb.New(2 * time.Second)
	built, err := cbRunBuild(t, &cloudbuildpb.Build{Steps: []*cloudbuildpb.BuildStep{slow}})
	require.Error(t, err)
	assert.Equal(t, cloudbuildpb.Build_FAILURE, built.GetStatus())
	assert.Equal(t, cloudbuildpb.Build_TIMEOUT, built.GetSteps()[0].GetStatus())
	assert.Contains(t, built.GetStatusDetail(), "step timed out")
}

// Steps read the default and user-defined substitutions, $$ keeps a literal
// dollar for the step's own shell, dynamic substitutions apply bash
// expansions, and a script step reads the substitutions automapped into its
// environment; a substitution only an automapped step reads counts as read.
func TestCloudBuild_SubstitutionsReachTheSteps(t *testing.T) {
	t.Parallel()
	automap := true
	built, err := cbRunBuild(t, &cloudbuildpb.Build{
		Substitutions: map[string]string{"_GREETING": "hello", "_VERSION": "v1.2", "_TAG": "${_VERSION//./-}", "_SCRIPTED": "mapped"},
		Options:       &cloudbuildpb.BuildOptions{DynamicSubstitutions: true},
		Steps: []*cloudbuildpb.BuildStep{
			cbShellStep("", nil, "echo ${_GREETING}-$PROJECT_ID-$_TAG-$_VERSION > /workspace/out && echo $$HOME > /workspace/home"),
			{Name: cbBaseImage, AutomapSubstitutions: &automap, Script: "#!/bin/sh\necho \"$_SCRIPTED $LOCATION $BUILD_ID\" > /workspace/automapped\n"},
			cbShellStep("", nil, `grep -qx "hello-`+cbGraphProject+`-v1-2-v1.2" /workspace/out && `+
				`grep -qx "mapped global $BUILD_ID" /workspace/automapped && grep -qx /root /workspace/home`),
		},
	})
	require.NoError(t, err)
	assert.Equal(t, cloudbuildpb.Build_SUCCESS, built.GetStatus())
}

// CreateBuild refuses what Cloud Build refuses before queueing a build: a
// substitution no template reads or a template naming one nothing defines
// (unless the build allows them loosely), a waitFor naming no earlier step,
// a script beside args, and a named volume only one step mounts.
func TestCloudBuild_CreateBuildRefusesAnInvalidBuild(t *testing.T) {
	t.Parallel()
	ensureProject(t, cbGraphProject)
	client := newCloudBuildClient(t)
	single := cbShellStep("", nil, "true")
	single.Volumes = []*cloudbuildpb.Volume{{Name: "lonely", Path: "/lonely"}}
	scripted := cbShellStep("", nil, "true")
	scripted.Script = "echo both"
	for name, build := range map[string]*cloudbuildpb.Build{
		"unread substitution": {Substitutions: map[string]string{"_UNREAD": "x"}, Steps: []*cloudbuildpb.BuildStep{cbShellStep("", nil, "true")}},
		"undefined built-in":  {Steps: []*cloudbuildpb.BuildStep{cbShellStep("", nil, "echo $HOME")}},
		"undefined user":      {Steps: []*cloudbuildpb.BuildStep{cbShellStep("", nil, "echo ${_MISSING}")}},
		"unknown waitFor":     {Steps: []*cloudbuildpb.BuildStep{cbShellStep("", []string{"nowhere"}, "true")}},
		"script with args":    {Steps: []*cloudbuildpb.BuildStep{scripted}},
		"single-step volume":  {Steps: []*cloudbuildpb.BuildStep{single}},
	} {
		_, err := client.CreateBuild(ctx, &cloudbuildpb.CreateBuildRequest{ProjectId: cbGraphProject, Build: build})
		var apiErr *apierror.APIError
		require.ErrorAs(t, err, &apiErr, name)
		assert.Equal(t, codes.InvalidArgument, apiErr.GRPCStatus().Code(), "%s: %v", name, err)
	}

	loose, err := cbRunBuild(t, &cloudbuildpb.Build{
		Substitutions: map[string]string{"_UNREAD": "x"},
		Options:       &cloudbuildpb.BuildOptions{SubstitutionOption: cloudbuildpb.BuildOptions_ALLOW_LOOSE},
		Steps:         []*cloudbuildpb.BuildStep{cbShellStep("", nil, `test -z "${_MISSING}"`)},
	})
	require.NoError(t, err, "ALLOW_LOOSE takes an unread substitution and expands a missing one to nothing")
	assert.Equal(t, cloudbuildpb.Build_SUCCESS, loose.GetStatus())
	assert.Equal(t, cloudbuildpb.BuildOptions_ALLOW_LOOSE, loose.GetOptions().GetSubstitutionOption())
}
