package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func ctDigestS3(t *testing.T, method, path string, body []byte) (http.Header, []byte) {
	t.Helper()
	status, header, out, err := awsCall(context.Background(), awsActor{AccessKeyID: "test"}, "s3", method, path, nil, body)
	if err != nil || status >= http.StatusBadRequest {
		t.Fatalf("%s %s: %d %v %s", method, path, status, err, out)
	}
	return header, out
}

// ctHeader reads a header S3 answers under its lower-case name.
func ctHeader(header http.Header, name string) string {
	for key, values := range header {
		if strings.EqualFold(key, name) && len(values) > 0 {
			return values[0]
		}
	}
	return ""
}

// Each hourly digest names the one before it, its hash and its signature, and
// is signed over its end time, path, hash and the previous signature; the
// final digest StopLogging delivers closes the chain.
func TestCloudTrailDigestsChainHourByHour(t *testing.T) {
	_, router, _ := buildConformanceSimulator(t)
	const bucket, trailName = "ct-digest-chain", "digest-chain"
	trailARN := cloudTrailARN(awsAccountID(), trailName)
	ctDigestS3(t, http.MethodPut, "/"+bucket, nil)
	policy, _ := json.Marshal(map[string]any{
		"Version": "2012-10-17",
		"Statement": []map[string]any{{
			"Effect": "Allow", "Principal": map[string]string{"Service": "cloudtrail.amazonaws.com"},
			"Action": "s3:GetBucketAcl", "Resource": "arn:aws:s3:::" + bucket,
		}, {
			"Effect": "Allow", "Principal": map[string]string{"Service": "cloudtrail.amazonaws.com"},
			"Action": "s3:PutObject", "Resource": "arn:aws:s3:::" + bucket + "/AWSLogs/" + awsAccountID() + "/*",
			"Condition": map[string]any{"StringEquals": map[string]string{"s3:x-amz-acl": "bucket-owner-full-control", "aws:SourceArn": trailARN}},
		}},
	})
	ctDigestS3(t, http.MethodPut, "/"+bucket+"?policy", policy)
	for _, call := range []struct {
		op   string
		body map[string]any
	}{
		{"CreateTrail", map[string]any{"Name": trailName, "S3BucketName": bucket, "EnableLogFileValidation": true}},
		{"StartLogging", map[string]any{"Name": trailName}},
	} {
		if status, out := awsJSONCall(t, router, "CloudTrail_20131101."+call.op, call.body); status != http.StatusOK {
			t.Fatalf("%s: %d %v", call.op, status, out)
		}
	}

	trail, _ := cloudTrailTrails.Get(trailName)
	cloudTrailRecord(CloudTrailEvent{EventName: "First", EventSource: "cloudtrail.amazonaws.com"})
	first, _ := cloudTrailDigestDue.Due(trailName)
	cloudTrailSettleDigest(trailName, first)
	cloudTrailRecord(CloudTrailEvent{EventName: "Second", EventSource: "cloudtrail.amazonaws.com"})
	second, ok := cloudTrailDigestDue.Due(trailName)
	if !ok || !second.Equal(first.Add(time.Hour)) {
		t.Fatalf("next digest due %v (%v), want an hour after %v", second, ok, first)
	}
	cloudTrailSettleDigest(trailName, second)
	if status, out := awsJSONCall(t, router, "CloudTrail_20131101.StopLogging", map[string]any{"Name": trailName}); status != http.StatusOK {
		t.Fatalf("StopLogging: %d %v", status, out)
	}
	if _, ok := cloudTrailDigestDue.Due(trailName); ok {
		t.Fatal("a stopped trail still has a digest due")
	}

	var previous map[string]any
	var previousSignature string
	for i, end := range []time.Time{first, second} {
		object := cloudTrailDigestObjectKey(trail, awsAccountID(), end)
		header, compressed := ctDigestS3(t, http.MethodGet, "/"+bucket+"/"+object, nil)
		gz, err := gzip.NewReader(bytes.NewReader(compressed))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(gz)
		var digest map[string]any
		if err := json.Unmarshal(raw, &digest); err != nil {
			t.Fatal(err)
		}
		if digest["digestS3Object"] != object || digest["digestEndTime"] != end.Format(time.RFC3339) {
			t.Fatalf("digest %d names %v ending %v, want %s ending %s", i, digest["digestS3Object"], digest["digestEndTime"], object, end)
		}
		files, _ := digest["logFiles"].([]any)
		if len(files) == 0 {
			t.Fatalf("digest %d lists no log file", i)
		}
		signedWith := "null"
		if previous == nil {
			if digest["previousDigestS3Object"] != nil || digest["previousDigestSignature"] != nil {
				t.Fatalf("starting digest %v links a previous digest", digest)
			}
		} else {
			if digest["previousDigestS3Object"] != previous["digestS3Object"] || digest["previousDigestSignature"] != previousSignature {
				t.Fatalf("digest %d links %v/%v, want %v/%s", i, digest["previousDigestS3Object"], digest["previousDigestSignature"], previous["digestS3Object"], previousSignature)
			}
			signedWith = previousSignature
		}
		signature, err := hex.DecodeString(ctHeader(header, "x-amz-meta-signature"))
		if err != nil {
			t.Fatal(err)
		}
		contentHash := sha256.Sum256(raw)
		toSign := sha256.Sum256([]byte(end.Format(time.RFC3339) + "\n" + bucket + "/" + object + "\n" +
			hex.EncodeToString(contentHash[:]) + "\n" + signedWith))
		key, ok := cloudTrailSigningKeys.Get(fmt.Sprint(digest["digestPublicKeyFingerprint"]))
		if !ok {
			t.Fatalf("digest %d names fingerprint %v, which no signing key has", i, digest["digestPublicKeyFingerprint"])
		}
		signer, err := x509.ParsePKCS1PrivateKey(key.PrivateKey)
		if err != nil {
			t.Fatal(err)
		}
		if err := rsa.VerifyPKCS1v15(&signer.PublicKey, crypto.SHA256, toSign[:], signature); err != nil {
			t.Fatalf("digest %d signature: %v", i, err)
		}
		previous, previousSignature = digest, ctHeader(header, "x-amz-meta-signature")
	}
	delivery, _ := cloudTrailDeliveries.Get(trailName)
	if delivery.Digest != nil || delivery.LatestDigestDeliveryError != "" {
		t.Fatalf("after StopLogging the trail keeps chain %+v, error %q", delivery.Digest, delivery.LatestDigestDeliveryError)
	}
}
