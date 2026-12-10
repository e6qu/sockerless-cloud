package main

import (
	"bytes"
	"io"
	"net/http"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/audit"
)

func registerAWSJSONCBORRoutes(srv *sim.Server, router *AWSRouter) {
	for _, model := range []awsCBORModel{
		{model: "acm-pca", target: "ACMPrivateCA", operations: pcaCBOROperations, shapes: pcaCBORShapes},
		{model: "codebuild", target: "CodeBuild_20161006", operations: codeBuildCBOROperations, shapes: codeBuildCBORShapes},
		{model: "servicediscovery", target: "Route53AutoNaming_v20170314", operations: cloudMapCBOROperations, shapes: cloudMapCBORShapes},
	} {
		model.contentType = "application/x-amz-json-1.1"
		for operation := range model.operations {
			handler, exists := router.Handler(model.target + "." + operation)
			if exists {
				pattern := "POST /service/" + model.target + "/operation/" + operation
				srv.HandleFunc(pattern, signedAWSJSONCBOR(srv, model, operation, handler))
			}
		}
	}
}

func signedAWSJSONCBOR(srv *sim.Server, model awsCBORModel, operation string, handler http.HandlerFunc) http.HandlerFunc {
	bridge := awsCBORBridge(model, operation, func(w http.ResponseWriter, r *http.Request) {
		// The converted JSON provides the same action, resources and IAM
		// condition keys as the JSON endpoint. Keep its CloudTrail evidence too.
		body, err := io.ReadAll(r.Body)
		if err != nil {
			AWSError(w, "SerializationException", "Invalid request body", http.StatusBadRequest)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		record := &audit.Recorder{ResponseWriter: w, KeepBody: true}
		if !iamEnforce(record, r) {
			cloudTrailRecordAPICall(srv, r, false, body, record.Status(), record.Header(), record.Body())
			return
		}
		r, afterRecord := cloudTrailRecording(r)
		defer afterRecord()
		handler(record, r)
		cloudTrailRecordAPICall(srv, r, true, body, record.Status(), record.Header(), record.Body())
	})
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Smithy-Protocol") != "rpc-v2-cbor" ||
			len(r.Header.Values("X-Amz-Target")) != 0 || len(r.Header.Values("X-Amzn-Target")) != 0 {
			awsCBORWriteError(w, model.model, "SerializationException", "Invalid Smithy RPC v2 protocol headers", http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(r.Body)
		_ = r.Body.Close()
		if err != nil {
			awsCBORWriteError(w, model.model, "SerializationException", "Invalid request body", http.StatusBadRequest)
			return
		}
		// SigV4 covers the CBOR bytes and path the client actually sent.
		result, signatureError := sigv4Verify(r, body)
		if signatureError != nil {
			code, _ := sigv4ErrorCodes(signatureError.kind)
			awsCBORWriteError(w, model.model, code, signatureError.message, http.StatusForbidden)
			return
		}
		if result == sigv4NoCredential {
			awsCBORWriteError(w, model.model, "MissingAuthenticationTokenException", "Request is missing Authentication Token", http.StatusForbidden)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		bridge(w, r)
	}
}
