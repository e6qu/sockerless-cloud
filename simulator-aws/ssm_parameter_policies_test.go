package main

import (
	"testing"
	"time"
)

func TestSSMPolicyDue(t *testing.T) {
	modified := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	policies, code, message := ssmParsePolicies(`[
		{"Type":"Expiration","Version":"1.0","Attributes":{"Timestamp":"2026-03-31T12:00:00.000Z"}},
		{"Type":"ExpirationNotification","Version":"1.0","Attributes":{"Before":"5","Unit":"Days"}},
		{"Type":"NoChangeNotification","Version":"1.0","Attributes":{"After":"36","Unit":"Hours"}}]`)
	if code != "" {
		t.Fatalf("ssmParsePolicies: %s: %s", code, message)
	}
	p := SSMParameter{Name: "/due", LastModifiedDate: float64(modified.Unix()), Policies: policies}
	for i, want := range []time.Time{
		time.Date(2026, 3, 31, 12, 0, 0, 0, time.UTC),
		time.Date(2026, 3, 26, 12, 0, 0, 0, time.UTC),
		modified.Add(36 * time.Hour),
	} {
		got, ok := ssmPolicyDue(p, p.Policies[i])
		if !ok || !got.Equal(want) {
			t.Errorf("%s due = %v, %v; want %v", p.Policies[i].PolicyType, got, ok, want)
		}
	}

	p.Policies[2].PolicyStatus = ssmPolicyFinished
	if _, ok := ssmPolicyDue(p, p.Policies[2]); ok {
		t.Error("a Finished NoChangeNotification is not due again")
	}
	rearmed := ssmRearmPolicies(p.Policies)
	if rearmed[2].PolicyStatus != ssmPolicyPending || p.Policies[2].PolicyStatus != ssmPolicyFinished {
		t.Errorf("an update rearms the NoChangeNotification on the new version only: %v, %v", rearmed[2], p.Policies[2])
	}

	offset, _, _ := ssmParsePolicies(`[{"Type":"Expiration","Version":"1.0","Attributes":{"Timestamp":"2019-11-01T22:13:48.87+10:30:00"}}]`)
	if len(offset) != 1 {
		t.Fatal("ISO_OFFSET_DATE_TIME with an offset in seconds parses")
	}
	got, _ := ssmPolicyDue(SSMParameter{}, offset[0])
	if want := time.Date(2019, 11, 1, 11, 43, 48, 870000000, time.UTC); !got.Equal(want) {
		t.Errorf("offset expiration = %v, want %v", got, want)
	}
}
