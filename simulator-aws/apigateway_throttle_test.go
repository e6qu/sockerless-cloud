package main

import (
	"testing"
	"time"
)

// TestAPIGatewayAccountThrottle drains the account's throttle in us-east-1
// and checks it refills at the Throttle rate quota, 10,000 requests a
// second, up to its 5,000 request burst.
func TestAPIGatewayAccountThrottle(t *testing.T) {
	t.Setenv("SOCKERLESS_AWS_REGION", "us-east-1")
	now := time.Now()
	for apigwAccountAdmitAt(now) {
	}
	if apigwAccountAdmitAt(now) {
		t.Fatal("a drained bucket admitted a request")
	}
	admitted := func(at time.Time) int {
		n := 0
		for apigwAccountAdmitAt(at) {
			n++
		}
		return n
	}
	if n := admitted(now.Add(time.Millisecond)); n != 10 {
		t.Fatalf("one millisecond refilled %d tokens, want 10", n)
	}
	if n := admitted(now.Add(time.Second)); n != 5000 {
		t.Fatalf("a second refilled %d tokens, want the 5,000 burst", n)
	}
}
