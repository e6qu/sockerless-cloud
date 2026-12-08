package aws_sdk_test

import (
	"bytes"
	"compress/gzip"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"io"
	"regexp"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestCloudTrail_LogFileValidationDigestsSDK turns on log file integrity
// validation, stops logging so CloudTrail delivers the chain's final digest,
// and validates that digest as cloudtrail-log-file-custom-validation
// describes: its signature under the Region's public key from ListPublicKeys
// and the hash of each log file it lists, which take in the StopLogging call.
func TestCloudTrail_LogFileValidationDigestsSDK(t *testing.T) {
	t.Parallel()
	ct := cloudTrailClient()
	s3c := s3Client()
	const bucket = "ct-digest-bucket"
	const trail = "ct-digest-trail"
	started := time.Now().UTC().Add(-time.Minute)

	_, err := s3c.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	allowCloudTrail(t, bucket, "digests", trail)
	_, err = ct.CreateTrail(ctx, &cloudtrail.CreateTrailInput{
		Name: aws.String(trail), S3BucketName: aws.String(bucket), S3KeyPrefix: aws.String("digests"),
		EnableLogFileValidation: aws.Bool(true),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = ct.DeleteTrail(ctx, &cloudtrail.DeleteTrailInput{Name: aws.String(trail)}) })
	_, err = ct.StartLogging(ctx, &cloudtrail.StartLoggingInput{Name: aws.String(trail)})
	require.NoError(t, err)
	_, err = ct.GetTrail(ctx, &cloudtrail.GetTrailInput{Name: aws.String(trail)})
	require.NoError(t, err)
	_, err = ct.StopLogging(ctx, &cloudtrail.StopLoggingInput{Name: aws.String(trail)})
	require.NoError(t, err)

	status, err := ct.GetTrailStatus(ctx, &cloudtrail.GetTrailStatusInput{Name: aws.String(trail)})
	require.NoError(t, err)
	require.NotNil(t, status.LatestDigestDeliveryTime)
	assert.Empty(t, aws.ToString(status.LatestDigestDeliveryError))

	listed, err := s3c.ListObjectsV2(ctx, &s3.ListObjectsV2Input{
		Bucket: aws.String(bucket), Prefix: aws.String("digests/AWSLogs/123456789012/CloudTrail-Digest/us-east-1/"),
	})
	require.NoError(t, err)
	require.Len(t, listed.Contents, 1)
	object := aws.ToString(listed.Contents[0].Key)
	assert.Regexp(t, regexp.MustCompile(`^digests/AWSLogs/123456789012/CloudTrail-Digest/us-east-1/\d{4}/\d{2}/\d{2}/`+
		`123456789012_CloudTrail-Digest_us-east-1_ct-digest-trail_us-east-1_\d{8}T\d{6}Z\.json\.gz$`), object)

	got, err := s3c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(object)})
	require.NoError(t, err)
	raw := gunzipAll(t, got.Body)
	assert.Equal(t, "SHA256withRSA", got.Metadata["signature-algorithm"])
	var digest struct {
		DigestStartTime            string  `json:"digestStartTime"`
		DigestEndTime              string  `json:"digestEndTime"`
		DigestS3Bucket             string  `json:"digestS3Bucket"`
		DigestS3Object             string  `json:"digestS3Object"`
		DigestPublicKeyFingerprint string  `json:"digestPublicKeyFingerprint"`
		PreviousDigestS3Object     *string `json:"previousDigestS3Object"`
		PreviousDigestSignature    *string `json:"previousDigestSignature"`
		LogFiles                   []struct {
			S3Bucket      string `json:"s3Bucket"`
			S3Object      string `json:"s3Object"`
			HashValue     string `json:"hashValue"`
			HashAlgorithm string `json:"hashAlgorithm"`
		} `json:"logFiles"`
	}
	require.NoError(t, json.Unmarshal(raw, &digest))
	assert.Equal(t, bucket, digest.DigestS3Bucket)
	assert.Equal(t, object, digest.DigestS3Object)
	assert.Nil(t, digest.PreviousDigestS3Object, "the first digest of a chain is a starting digest")
	assert.Nil(t, digest.PreviousDigestSignature)
	require.NotEmpty(t, digest.LogFiles)
	stopLogged := false
	for _, file := range digest.LogFiles {
		assert.Equal(t, "SHA-256", file.HashAlgorithm)
		log, err := s3c.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(file.S3Bucket), Key: aws.String(file.S3Object)})
		require.NoError(t, err)
		content := gunzipAll(t, log.Body)
		sum := sha256.Sum256(content)
		assert.Equal(t, hex.EncodeToString(sum[:]), file.HashValue, file.S3Object)
		stopLogged = stopLogged || ctLogsStopLogging(t, content)
	}
	assert.True(t, stopLogged, "the final digest covers the trail's own StopLogging event")

	keys, err := ct.ListPublicKeys(ctx, &cloudtrail.ListPublicKeysInput{
		StartTime: aws.Time(started), EndTime: aws.Time(time.Now().Add(2 * time.Hour)),
	})
	require.NoError(t, err)
	var publicKey *rsa.PublicKey
	for _, key := range keys.PublicKeyList {
		if aws.ToString(key.Fingerprint) != digest.DigestPublicKeyFingerprint {
			continue
		}
		parsed, err := x509.ParsePKCS1PublicKey(key.Value)
		require.NoError(t, err)
		publicKey = parsed
		assert.False(t, aws.ToTime(key.ValidityEndTime).Before(aws.ToTime(key.ValidityStartTime)))
	}
	require.NotNil(t, publicKey, "ListPublicKeys returns the key whose fingerprint the digest names")
	signature, err := hex.DecodeString(got.Metadata["signature"])
	require.NoError(t, err)
	contentHash := sha256.Sum256(raw)
	toSign := sha256.Sum256([]byte(digest.DigestEndTime + "\n" + bucket + "/" + object + "\n" +
		hex.EncodeToString(contentHash[:]) + "\nnull"))
	require.NoError(t, rsa.VerifyPKCS1v15(publicKey, crypto.SHA256, toSign[:], signature))

	_, err = ct.ListPublicKeys(ctx, &cloudtrail.ListPublicKeysInput{
		StartTime: aws.Time(time.Now()), EndTime: aws.Time(time.Now().Add(-time.Hour)),
	})
	requireCloudTrailError(t, err, "InvalidTimeRangeException")
}

func gunzipAll(t *testing.T, body io.ReadCloser) []byte {
	t.Helper()
	defer func() { _ = body.Close() }()
	compressed, err := io.ReadAll(body)
	require.NoError(t, err)
	gz, err := gzip.NewReader(bytes.NewReader(compressed))
	require.NoError(t, err)
	raw, err := io.ReadAll(gz)
	require.NoError(t, err)
	return raw
}

// ctLogsStopLogging reports whether a log file records a StopLogging call.
func ctLogsStopLogging(t *testing.T, content []byte) bool {
	t.Helper()
	var logs struct {
		Records []struct {
			EventName string `json:"eventName"`
		} `json:"Records"`
	}
	require.NoError(t, json.Unmarshal(content, &logs))
	for _, record := range logs.Records {
		if record.EventName == "StopLogging" {
			return true
		}
	}
	return false
}
