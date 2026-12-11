package main

import (
	"testing"

	"github.com/e6qu/sockerless-cloud/sim"
)

// A newer model's operation fails here until it is implemented.
func TestCloudWatchServesEveryModelOperationOverCBOR(t *testing.T) {
	t.Setenv("SIM_RUNTIME", "process")
	t.Setenv("SIM_DNS_PORT", "0")
	cwCBORUnimplemented = nil
	srv, _, _, err := buildSimulator(sim.Config{Provider: "aws", ListenAddr: ":0", LogLevel: "error"})
	if err != nil {
		t.Fatalf("buildSimulator: %v", err)
	}
	t.Cleanup(srv.StopBackground)
	if len(cwCBORUnimplemented) > 0 {
		t.Fatalf("model operations with no implementation: %v", cwCBORUnimplemented)
	}
	for op := range cwCBOROperations {
		if !cwCBORRouted(srv, op) {
			t.Errorf("%s has no rpc-v2-cbor route", op)
		}
	}
}

func TestAWSQueryCompatibleErrorResolvesCodesToShapes(t *testing.T) {
	for _, c := range []struct{ code, shape, header string }{
		{"InvalidParameterCombination", "InvalidParameterCombinationException", "InvalidParameterCombination;Sender"},
		{"InvalidParameterValueException", "InvalidParameterValueException", "InvalidParameterValue;Sender"},
		{"ResourceNotFound", "ResourceNotFound", "ResourceNotFound;Sender"},
		{"DashboardNotFoundError", "DashboardNotFoundError", "ResourceNotFound;Sender"},
		{"InternalServiceError", "InternalServiceFault", "InternalServiceError;Receiver"},
		{"SerializationException", "SerializationException", ""},
	} {
		shape, header := awsQueryCompatibleError("cloudwatch", c.code)
		if shape != c.shape || header != c.header {
			t.Errorf("%s resolved to %s, %q; want %s, %q", c.code, shape, header, c.shape, c.header)
		}
	}
	if shape, header := awsQueryCompatibleError("pi", "NotAuthorizedException"); shape != "NotAuthorizedException" || header != "" {
		t.Errorf("a model that is not query compatible resolved NotAuthorizedException to %s, %q", shape, header)
	}
}
