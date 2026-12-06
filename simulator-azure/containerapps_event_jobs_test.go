package main

import (
	"context"
	"net/http"
	"testing"
)

// Under queueLengthStrategy visibleonly an azure-queue rule counts only the
// visible messages, and every message once Peek Messages returns its limit of
// 32; under the default strategy it counts every message.
func TestEventJobQueueRuleCountsByItsLengthStrategy(t *testing.T) {
	srv := buildStorageTestSim(t)
	const account, queue = "eventjobacct", "work"
	assertStatus(t, storagePlaneReq(t, srv, http.MethodPut, account, "queue", "/"+queue, nil, nil), http.StatusCreated, "CreateQueue")
	put := func(query string) {
		t.Helper()
		rec := storagePlaneReq(t, srv, http.MethodPost, account, "queue", "/"+queue+"/messages"+query,
			[]byte(`<QueueMessage><MessageText>m</MessageText></QueueMessage>`), nil)
		assertStatus(t, rec, http.StatusCreated, "PutMessage "+query)
	}
	put("")
	put("")
	put("?visibilitytimeout=600")

	keys, _ := storageAccountKeys(account)
	reader := acaQueueReader{appID: "job", secrets: map[string]string{
		"conn": "DefaultEndpointsProtocol=https;AccountName=" + account + ";AccountKey=" + keys[0] + ";EndpointSuffix=core.windows.net",
	}}
	rule := func(strategy string) JobScaleRule {
		metadata := map[string]any{"queueName": queue, "queueLength": 2}
		if strategy != "" {
			metadata["queueLengthStrategy"] = strategy
		}
		return JobScaleRule{Type: "azure-queue", Metadata: metadata,
			Auth: []ContainerAppScaleRuleAuth{{SecretRef: "conn", TriggerParameter: "connection"}}}
	}
	measure := func(strategy string) int {
		t.Helper()
		length, target, activation, err := acaJobRuleMetric(context.Background(), reader, rule(strategy))
		if err != nil {
			t.Fatalf("strategy %q: %v", strategy, err)
		}
		if target != 2 || activation != 0 {
			t.Fatalf("strategy %q: target %d, activation %d, want 2 and 0", strategy, target, activation)
		}
		return length
	}
	if got := measure(""); got != 3 {
		t.Fatalf("the default strategy counted %d messages, want all 3", got)
	}
	if got := measure("visibleonly"); got != 2 {
		t.Fatalf("visibleonly counted %d messages, want the 2 visible ones", got)
	}
	for range 32 {
		put("")
	}
	if got := measure("visibleonly"); got != 35 {
		t.Fatalf("visibleonly counted %d messages once 32 were visible, want all 35", got)
	}
	if _, _, _, err := acaJobRuleMetric(context.Background(), reader, rule("newest")); err == nil {
		t.Fatal("an unknown queueLengthStrategy was accepted")
	}
}
