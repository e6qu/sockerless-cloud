package gcp_sdk_test

import (
	"bufio"
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"cloud.google.com/go/run/apiv2/runpb"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// instanceTemplate is a template whose container answers every request with
// the host of the instance that served it.
func instanceTemplate(scaling *runpb.RevisionScaling, concurrency int32) *runpb.RevisionTemplate {
	return &runpb.RevisionTemplate{
		Scaling:                       scaling,
		MaxInstanceRequestConcurrency: concurrency,
		Containers: []*runpb.Container{{
			Image: commandImageName,
			Args:  []string{"instance-http", "8080"},
		}},
	}
}

type instanceAnswer struct {
	status int
	body   string
	err    error
}

func invokeInstance(uri string) instanceAnswer {
	resp, cancel, err := sendHeld(uri, "")
	if err != nil {
		return instanceAnswer{err: err}
	}
	defer cancel()
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return instanceAnswer{status: resp.StatusCode, body: string(body), err: err}
}

func sendHeld(uri, hold string) (*http.Response, context.CancelFunc, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return nil, nil, err
	}
	reqCtx, cancel := context.WithCancel(ctx)
	target := baseURL + "/"
	if hold != "" {
		target += "?hold=" + hold
	}
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, target, nil)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	req.Host = u.Host
	resp, err := rawClient.Do(req)
	if err != nil {
		cancel()
		return nil, nil, err
	}
	return resp, cancel, nil
}

// heldRequest is a request an instance holds open: host is the instance's,
// which it sends before it holds the request, and release hangs up.
type heldRequest struct {
	instanceAnswer
	host    string
	release func()
}

// holdOpen sends a request the instance answers with its host at once and
// then holds until release; a request no instance takes returns its answer.
func holdOpen(uri string) heldRequest {
	resp, cancel, err := sendHeld(uri, "open")
	if err != nil {
		return heldRequest{instanceAnswer: instanceAnswer{err: err}, release: func() {}}
	}
	release := func() {
		cancel()
		_ = resp.Body.Close()
	}
	if resp.StatusCode != http.StatusOK {
		defer release()
		body, err := io.ReadAll(resp.Body)
		return heldRequest{instanceAnswer: instanceAnswer{status: resp.StatusCode, body: string(body), err: err}, release: func() {}}
	}
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	return heldRequest{instanceAnswer: instanceAnswer{status: resp.StatusCode, err: err}, host: strings.TrimSuffix(line, "\n"), release: release}
}

func requireHeld(t *testing.T, uri string) heldRequest {
	t.Helper()
	held := holdOpen(uri)
	t.Cleanup(held.release)
	require.NoError(t, held.err)
	require.Equal(t, http.StatusOK, held.status, "body=%q", held.body)
	require.NotEmpty(t, held.host)
	return held
}

// A revision starts an instance for a request no running instance has room
// for, each instance taking at most maxInstanceRequestConcurrency requests at
// once, until it runs maxInstanceCount; a request beyond that waits for a
// place on one of them.
func TestSDK_CloudRunV2Services_InstancesScaleOnConcurrency(t *testing.T) {
	t.Parallel()
	client := newServicesClient(t)
	svc := createInvokableService(t, client, "v2-svc-scale", &runpb.Service{
		InvokerIamDisabled: true,
		Template:           instanceTemplate(&runpb.RevisionScaling{MaxInstanceCount: 2}, 1),
	})

	first := requireHeld(t, svc.Uri)
	second := requireHeld(t, svc.Uri)
	assert.NotEqual(t, first.host, second.host, "a request the held instance has no room for runs on another instance")

	third := make(chan heldRequest, 1)
	go func() { third <- holdOpen(svc.Uri) }()
	first.release()
	waited := <-third
	t.Cleanup(waited.release)
	require.NoError(t, waited.err)
	require.Equal(t, http.StatusOK, waited.status, "a request beyond the instances' room waits for a place: body=%q", waited.body)
	assert.Equal(t, first.host, waited.host, "the revision runs no third instance beyond maxInstanceCount")
}

// A request that finds every instance the revision may run busy for longer
// than the pending queue holds it is answered 429.
func TestSDK_CloudRunV2Services_NoAvailableInstance(t *testing.T) {
	t.Parallel()
	client := newServicesClient(t)
	svc := createInvokableService(t, client, "v2-svc-full", &runpb.Service{
		InvokerIamDisabled: true,
		Template:           instanceTemplate(&runpb.RevisionScaling{MaxInstanceCount: 1}, 1),
	})
	requireHeld(t, svc.Uri)

	refused := invokeInstance(svc.Uri)
	require.NoError(t, refused.err)
	assert.Equal(t, http.StatusTooManyRequests, refused.status, "body=%q", refused.body)
	assert.Contains(t, refused.body, "The request was aborted because there was no available instance.")
}

// A revision with minInstanceCount starts that many instances when it
// deploys, before any request reaches it, and each instance's output carries
// its instance ID.
func TestSDK_CloudRunV2Services_MinInstancesStartOnDeploy(t *testing.T) {
	t.Parallel()
	serviceID := uniquename.New("v2-svc-min")
	tailCtx, cancel := context.WithTimeout(ctx, jobLogWaitTimeout)
	defer cancel()
	stream, early := openReadyTail(t, tailCtx, newLoggingV2Client(t), "test-project",
		`resource.type="cloud_run_revision" AND resource.labels.service_name="`+serviceID+`"`)

	client := newServicesClient(t)
	op, err := client.CreateService(ctx, &runpb.CreateServiceRequest{
		Parent:    "projects/test-project/locations/us-central1",
		ServiceId: serviceID,
		Service:   &runpb.Service{Template: instanceTemplate(&runpb.RevisionScaling{MinInstanceCount: 2}, 0)},
	})
	require.NoError(t, err)
	svc, err := op.Wait(ctx)
	require.NoError(t, err)
	cleanupService(t, client, svc.Name)
	revision := revisionID(svc.LatestReadyRevision)

	started := map[string]bool{}
	note := func(entry interface {
		GetTextPayload() string
		GetLabels() map[string]string
	}, revisionName string) {
		if strings.HasPrefix(entry.GetTextPayload(), "serving as ") && revisionName == revision {
			started[entry.GetLabels()["instanceId"]] = true
		}
	}
	for _, entry := range early {
		note(entry, entry.GetResource().GetLabels()["revision_name"])
	}
	for len(started) < 2 {
		resp, err := stream.Recv()
		require.NoError(t, err, "the revision's instances never both started: %v", started)
		for _, entry := range resp.GetEntries() {
			note(entry, entry.GetResource().GetLabels()["revision_name"])
		}
	}
	assert.NotContains(t, started, "", "every instance's output carries its instance ID")
	assert.Len(t, started, 2)
}
