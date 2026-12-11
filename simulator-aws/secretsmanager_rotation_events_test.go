package main

import (
	"errors"
	"slices"
	"testing"
)

// A full rotation that fails records RotationFailed naming the secret, once:
// a second finish finds no rotation in flight and records nothing.
func TestSMRotationFailureRecordsRotationFailed(t *testing.T) {
	buildResourcePolicySim(t)
	const key = "rotation-events"
	smSecrets.Put(key, SMSecret{Name: key, ARN: "arn:aws:secretsmanager:us-east-1:123456789012:secret:rotation-events-AbC"})
	if _, refusal := smBeginRotation(key, "66666666-6666-4666-8666-666666666666", "arn:aws:lambda:us-east-1:123456789012:function:rotate", smRotationSteps); refusal != "" {
		t.Fatal(refusal)
	}
	smFinishRotation(key, errors.New("setSecret failed"))
	smFinishRotation(key, errors.New("setSecret failed"))

	var names []string
	for _, event := range cloudTrailEvents.Filter(func(e CloudTrailEvent) bool { return e.EventSource == smServicePrincipal }) {
		if event.EventType != "AwsServiceEvent" || event.InvokedBy != smServicePrincipal ||
			!slices.Equal(event.Resources, []CloudTrailResource{{ResourceType: "AWS::SecretsManager::Secret", ResourceName: key}}) {
			t.Errorf("event %+v", event)
		}
		names = append(names, event.EventName)
	}
	if !slices.Equal(names, []string{"RotationFailed"}) {
		t.Fatalf("service events %v, want [RotationFailed]", names)
	}
}
