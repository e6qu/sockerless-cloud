package main

import (
	"net/http"
	"testing"
)

// A function and a version an earlier simulator stored by their Amazon S3
// coordinates take their copy of the package at startup, so they keep their
// code once the object is gone.
func TestLambdaMigrateS3CodeCopiesStoredCoordinates(t *testing.T) {
	do := s3TestServer(t)
	if rr := do("PUT", "/legacy-code", nil, ""); rr.Code != http.StatusOK {
		t.Fatalf("CreateBucket: %d %s", rr.Code, rr.Body.String())
	}
	if rr := do("PUT", "/legacy-code/function.zip", nil, "zip bytes"); rr.Code != http.StatusOK {
		t.Fatalf("PutObject: %d %s", rr.Code, rr.Body.String())
	}
	legacy := func() *LambdaFunctionCode { return &LambdaFunctionCode{S3Bucket: "legacy-code", S3Key: "function.zip"} }
	lambdaFunctions.Put("legacy", LambdaFunction{FunctionName: "legacy", FunctionArn: lambdaArn("legacy"), Code: legacy()})
	lambdaVersions.Put("legacy", []LambdaVersion{{FunctionArn: lambdaArn("legacy") + ":1", Code: legacy()}})
	lambdaFunctions.Put("gone", LambdaFunction{FunctionName: "gone", FunctionArn: lambdaArn("gone"),
		Code: &LambdaFunctionCode{S3Bucket: "legacy-code", S3Key: "missing.zip"}})

	lambdaMigrateS3Code()
	if rr := do("DELETE", "/legacy-code/function.zip", nil, ""); rr.Code != http.StatusNoContent {
		t.Fatalf("DeleteObject: %d %s", rr.Code, rr.Body.String())
	}

	fn, _ := lambdaFunctions.Get("legacy")
	versions, _ := lambdaVersions.Get("legacy")
	for owner, code := range map[string]*LambdaFunctionCode{"function": fn.Code, "version": versions[0].Code} {
		archive, err := lambdaStoredDeploymentPackage(code)
		if err != nil || string(archive) != "zip bytes" {
			t.Fatalf("the %s keeps %q, %v; want the package", owner, archive, err)
		}
		if code.S3Bucket != "" || code.S3Key != "" {
			t.Fatalf("the %s still names s3://%s/%s", owner, code.S3Bucket, code.S3Key)
		}
	}
	gone, _ := lambdaFunctions.Get("gone")
	if gone.Code.ZipFile != "" || gone.Code.S3Key != "missing.zip" {
		t.Fatalf("a function whose object is gone keeps %+v", gone.Code)
	}
}
