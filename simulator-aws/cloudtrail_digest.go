package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
)

// cloudtrail-log-file-validation: CloudTrail delivers a digest file every hour.
const cloudTrailDigestInterval = time.Hour

// cloudtrail-log-file-custom-validation's sample keys stay valid for 30 days.
const cloudTrailSigningKeyValidity = 30 * 24 * time.Hour

// cloudTrailSigningKey is one of a Region's digest signing key pairs.
type cloudTrailSigningKey struct {
	Region        string
	PrivateKey    []byte // PKCS #1 DER
	Fingerprint   string
	ValidityStart time.Time
	ValidityEnd   time.Time
}

// cloudTrailDigestLogFile is a log file a digest lists, as
// cloudtrail-digest-file-structure names its members.
type cloudTrailDigestLogFile struct {
	S3Bucket        string `json:"s3Bucket"`
	S3Object        string `json:"s3Object"`
	HashValue       string `json:"hashValue"`
	HashAlgorithm   string `json:"hashAlgorithm"`
	NewestEventTime string `json:"newestEventTime"`
	OldestEventTime string `json:"oldestEventTime"`
}

// cloudTrailDigestChain is a trail's open digest period and the digest before
// it. CloudTrail starts a chain when log file integrity validation starts and
// breaks it when validation or logging stops.
type cloudTrailDigestChain struct {
	Start    time.Time
	LogFiles []cloudTrailDigestLogFile `json:",omitempty"`
	// Previous is empty for the starting digest file.
	PreviousBucket    string `json:",omitempty"`
	PreviousObject    string `json:",omitempty"`
	PreviousHash      string `json:",omitempty"`
	PreviousSignature string `json:",omitempty"`
}

// cloudTrailDigestFile lays the digest out in the order and with the nulls of
// cloudtrail-digest-file-structure's samples.
type cloudTrailDigestFile struct {
	AWSAccountID                string                    `json:"awsAccountId"`
	DigestStartTime             string                    `json:"digestStartTime"`
	DigestEndTime               string                    `json:"digestEndTime"`
	DigestS3Bucket              string                    `json:"digestS3Bucket"`
	DigestS3Object              string                    `json:"digestS3Object"`
	DigestPublicKeyFingerprint  string                    `json:"digestPublicKeyFingerprint"`
	DigestSignatureAlgorithm    string                    `json:"digestSignatureAlgorithm"`
	NewestEventTime             *string                   `json:"newestEventTime"`
	OldestEventTime             *string                   `json:"oldestEventTime"`
	PreviousDigestS3Bucket      *string                   `json:"previousDigestS3Bucket"`
	PreviousDigestS3Object      *string                   `json:"previousDigestS3Object"`
	PreviousDigestHashValue     *string                   `json:"previousDigestHashValue"`
	PreviousDigestHashAlgorithm *string                   `json:"previousDigestHashAlgorithm"`
	PreviousDigestSignature     *string                   `json:"previousDigestSignature"`
	LogFiles                    []cloudTrailDigestLogFile `json:"logFiles"`
}

const cloudTrailDigestSignatureAlgorithm = "SHA256withRSA"

var (
	cloudTrailSigningKeys sim.Store[cloudTrailSigningKey]
	cloudTrailDigestDue   *deadline.Queue
	// cloudTrailDigestLocks serializes the chain of one trail: a log file
	// delivered while its digest goes out belongs in exactly one digest.
	cloudTrailDigestLocks = sim.NewKeyedLocks()
	cloudTrailKeyMu       sync.Mutex
)

func registerCloudTrailDigests(srv *sim.Server) {
	cloudTrailSigningKeys = sim.MakeStore[cloudTrailSigningKey](srv.DB(), "cloudtrail_signing_keys")
	cloudTrailDigestDue = deadline.New(sim.MakeStore[deadline.Entry](srv.DB(), "cloudtrail_digest_due"), cloudTrailSettleDigest)
	cloudTrailDigestDue.Start()
}

// cloudTrailCurrentSigningKey returns the Region's key valid now, making a new
// one once the last has expired. Of keys whose validity overlaps, the newest
// signs, so one instant always resolves to one key.
func cloudTrailCurrentSigningKey(now time.Time) (cloudTrailSigningKey, *rsa.PrivateKey, error) {
	cloudTrailKeyMu.Lock()
	defer cloudTrailKeyMu.Unlock()
	var current *cloudTrailSigningKey
	for _, key := range cloudTrailSigningKeys.List() {
		if key.Region != awsRegion() || now.Before(key.ValidityStart) || !now.Before(key.ValidityEnd) {
			continue
		}
		if current == nil || key.ValidityStart.After(current.ValidityStart) ||
			key.ValidityStart.Equal(current.ValidityStart) && key.Fingerprint > current.Fingerprint {
			current = &key
		}
	}
	if current != nil {
		private, err := x509.ParsePKCS1PrivateKey(current.PrivateKey)
		return *current, private, err
	}
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return cloudTrailSigningKey{}, nil, err
	}
	sum := md5.Sum(x509.MarshalPKCS1PublicKey(&private.PublicKey))
	key := cloudTrailSigningKey{
		Region:        awsRegion(),
		PrivateKey:    x509.MarshalPKCS1PrivateKey(private),
		Fingerprint:   hex.EncodeToString(sum[:]),
		ValidityStart: now.UTC().Truncate(time.Second),
		ValidityEnd:   now.UTC().Truncate(time.Second).Add(cloudTrailSigningKeyValidity),
	}
	cloudTrailSigningKeys.Put(key.Fingerprint, key)
	return key, private, nil
}

func handleCloudTrailListPublicKeys(w http.ResponseWriter, r *http.Request) {
	var req struct {
		StartTime *float64
		EndTime   *float64
	}
	if !readAWSJSON(w, r, &req) {
		return
	}
	now := time.Now()
	start, end := now, now
	if req.StartTime != nil {
		start = cloudTrailTimeOf(*req.StartTime)
	}
	if req.EndTime != nil {
		end = cloudTrailTimeOf(*req.EndTime)
	}
	if start.After(end) {
		cloudTrailError(w, "InvalidTimeRangeException", "Start time must be earlier than end time.", http.StatusBadRequest)
		return
	}
	if !now.Before(start) && !now.After(end) {
		if _, _, err := cloudTrailCurrentSigningKey(now); err != nil {
			cloudTrailError(w, "CloudTrailException", err.Error(), http.StatusInternalServerError)
			return
		}
	}
	stored := cloudTrailSigningKeys.List()
	sort.Slice(stored, func(i, j int) bool { return stored[i].ValidityStart.After(stored[j].ValidityStart) })
	keys := make([]map[string]any, 0)
	for _, key := range stored {
		if key.Region != awsRegion() || key.ValidityEnd.Before(start) || key.ValidityStart.After(end) {
			continue
		}
		private, err := x509.ParsePKCS1PrivateKey(key.PrivateKey)
		if err != nil {
			cloudTrailError(w, "CloudTrailException", err.Error(), http.StatusInternalServerError)
			return
		}
		keys = append(keys, map[string]any{
			"Value":             x509.MarshalPKCS1PublicKey(&private.PublicKey),
			"ValidityStartTime": float64(key.ValidityStart.Unix()),
			"ValidityEndTime":   float64(key.ValidityEnd.Unix()),
			"Fingerprint":       key.Fingerprint,
		})
	}
	writeAWSJSON(w, http.StatusOK, map[string]any{"PublicKeyList": keys})
}

func cloudTrailTimeOf(seconds float64) time.Time {
	return time.Unix(0, int64(seconds*float64(time.Second))).UTC()
}

// cloudTrailOpenDigestChain starts a trail's digest chain when the trail logs
// with validation on and has none open: its first digest, an hour later, is the
// starting digest file.
func cloudTrailOpenDigestChain(trail CloudTrailTrail) {
	if !trail.Logging || !trail.LogFileValidationEnabled {
		return
	}
	unlock := cloudTrailDigestLocks.Lock(trail.key())
	defer unlock()
	if delivery, ok := cloudTrailDeliveries.Get(trail.key()); ok && delivery.Digest != nil {
		return
	}
	now := time.Now().UTC().Truncate(time.Second)
	cloudTrailDeliveries.Upsert(trail.key(), func(delivery *CloudTrailDelivery) {
		delivery.Digest = &cloudTrailDigestChain{Start: now}
	})
	cloudTrailDigestDue.Schedule(trail.key(), now.Add(cloudTrailDigestInterval))
}

// cloudTrailRecordDigestLogFile adds a delivered log file to the trail's open
// digest period, hashing its uncompressed content.
func cloudTrailRecordDigestLogFile(trail CloudTrailTrail, key string, raw []byte, eventTime string) {
	if !trail.LogFileValidationEnabled {
		return
	}
	unlock := cloudTrailDigestLocks.Lock(trail.key())
	defer unlock()
	sum := sha256.Sum256(raw)
	cloudTrailDeliveries.Upsert(trail.key(), func(delivery *CloudTrailDelivery) {
		if delivery.Digest == nil {
			return
		}
		delivery.Digest.LogFiles = append(delivery.Digest.LogFiles, cloudTrailDigestLogFile{
			S3Bucket: trail.S3BucketName, S3Object: key,
			HashValue: hex.EncodeToString(sum[:]), HashAlgorithm: "SHA-256",
			NewestEventTime: eventTime, OldestEventTime: eventTime,
		})
	})
}

// cloudTrailSettleDigest delivers a trail's hourly digest and, while the trail
// still logs with validation on, opens the next hour's period; otherwise the
// chain ends with this digest.
func cloudTrailSettleDigest(key string, due time.Time) {
	trail, ok := cloudTrailTrails.Get(key)
	if !ok {
		cloudTrailCloseDigestChain(key)
		return
	}
	cloudTrailDeliverDigest(trail, due, trail.Logging && trail.LogFileValidationEnabled)
}

// cloudTrailFinishDigestChain delivers the final digest StopLogging ends a
// chain with, covering the log files delivered since the last digest.
func cloudTrailFinishDigestChain(trail CloudTrailTrail) {
	cloudTrailDigestDue.Cancel(trail.key())
	cloudTrailDeliverDigest(trail, time.Now().UTC().Truncate(time.Second), false)
}

// cloudTrailCloseDigestChain drops a deleted trail's chain: CloudTrail
// delivers no digest for it.
func cloudTrailCloseDigestChain(key string) {
	cloudTrailDigestDue.Cancel(key)
	unlock := cloudTrailDigestLocks.Lock(key)
	defer unlock()
	cloudTrailDeliveries.Upsert(key, func(delivery *CloudTrailDelivery) { delivery.Digest = nil })
}

// cloudTrailDeliverDigest ends the trail's open period at end and writes its
// digest. The trail's lock covers only the swap of periods, not the write: the
// write records events of its own, which may reach this trail.
func cloudTrailDeliverDigest(trail CloudTrailTrail, end time.Time, next bool) {
	end = end.UTC()
	unlock := cloudTrailDigestLocks.Lock(trail.key())
	delivery, ok := cloudTrailDeliveries.Get(trail.key())
	if !ok || delivery.Digest == nil {
		unlock()
		return
	}
	chain := *delivery.Digest
	cloudTrailDeliveries.Upsert(trail.key(), func(delivery *CloudTrailDelivery) {
		delivery.Digest = nil
		if next {
			delivery.Digest = &cloudTrailDigestChain{Start: end}
		}
	})
	unlock()

	object, hash, signature, err := cloudTrailWriteDigest(trail, chain, end)

	unlock = cloudTrailDigestLocks.Lock(trail.key())
	cloudTrailDeliveries.Upsert(trail.key(), func(delivery *CloudTrailDelivery) {
		delivery.LatestDigestDeliveryError = ""
		if err != nil {
			delivery.LatestDigestDeliveryError = err.Error()
			return
		}
		delivery.LatestDigestDelivery = end.Format(time.RFC3339)
		if following := delivery.Digest; following != nil && following.Start.Equal(end) {
			following.PreviousBucket = trail.S3BucketName
			following.PreviousObject = object
			following.PreviousHash = hash
			following.PreviousSignature = signature
		}
	})
	unlock()
	if next {
		cloudTrailDigestDue.Schedule(trail.key(), end.Add(cloudTrailDigestInterval))
	}
}

// cloudTrailDigestObjectKey names a digest as cloudtrail-digest-file-structure
// does: the Region it is delivered from, the trail's name, its home Region and
// the digest's end time.
func cloudTrailDigestObjectKey(trail CloudTrailTrail, end time.Time) string {
	return fmt.Sprintf("%sCloudTrail-Digest/%s/%04d/%02d/%02d/%s_CloudTrail-Digest_%s_%s_%s_%s.json.gz",
		cloudTrailLogPrefix(trail), awsRegion(), end.Year(), end.Month(), end.Day(),
		trail.account(), awsRegion(), trail.Name, trail.HomeRegion, end.Format("20060102T150405Z"))
}

// cloudTrailWriteDigest signs the digest of chain's period and writes it to
// the trail's bucket as cloudtrail.amazonaws.com, with its signature in the
// object's metadata. It returns the digest's key, the hex SHA-256 of its
// uncompressed content and its hex signature, for the next digest to chain to.
func cloudTrailWriteDigest(trail CloudTrailTrail, chain cloudTrailDigestChain, end time.Time) (string, string, string, error) {
	signingKey, private, err := cloudTrailCurrentSigningKey(end)
	if err != nil {
		return "", "", "", err
	}
	object := cloudTrailDigestObjectKey(trail, end)
	digest := cloudTrailDigestFile{
		AWSAccountID:               trail.account(),
		DigestStartTime:            chain.Start.UTC().Format(time.RFC3339),
		DigestEndTime:              end.Format(time.RFC3339),
		DigestS3Bucket:             trail.S3BucketName,
		DigestS3Object:             object,
		DigestPublicKeyFingerprint: signingKey.Fingerprint,
		DigestSignatureAlgorithm:   cloudTrailDigestSignatureAlgorithm,
		LogFiles:                   chain.LogFiles,
	}
	if digest.LogFiles == nil {
		digest.LogFiles = []cloudTrailDigestLogFile{}
	}
	for _, file := range chain.LogFiles {
		if digest.NewestEventTime == nil || file.NewestEventTime > *digest.NewestEventTime {
			digest.NewestEventTime = &file.NewestEventTime
		}
		if digest.OldestEventTime == nil || file.OldestEventTime < *digest.OldestEventTime {
			digest.OldestEventTime = &file.OldestEventTime
		}
	}
	if chain.PreviousObject != "" {
		algorithm := "SHA-256"
		digest.PreviousDigestS3Bucket = &chain.PreviousBucket
		digest.PreviousDigestS3Object = &chain.PreviousObject
		digest.PreviousDigestHashValue = &chain.PreviousHash
		digest.PreviousDigestHashAlgorithm = &algorithm
		digest.PreviousDigestSignature = &chain.PreviousSignature
	}
	raw, err := json.Marshal(digest)
	if err != nil {
		return "", "", "", err
	}
	contentHash := sha256.Sum256(raw)
	previousSignature := "null"
	if chain.PreviousObject != "" {
		previousSignature = chain.PreviousSignature
	}
	toSign := digest.DigestEndTime + "\n" + trail.S3BucketName + "/" + object + "\n" +
		hex.EncodeToString(contentHash[:]) + "\n" + previousSignature
	signed := sha256.Sum256([]byte(toSign))
	signature, err := rsa.SignPKCS1v15(rand.Reader, private, crypto.SHA256, signed[:])
	if err != nil {
		return "", "", "", err
	}
	var body bytes.Buffer
	gz := gzip.NewWriter(&body)
	if _, err := gz.Write(raw); err != nil {
		return "", "", "", err
	}
	if err := gz.Close(); err != nil {
		return "", "", "", err
	}
	header, err := cloudTrailObjectHeader(trail)
	if err != nil {
		return "", "", "", err
	}
	header.Set("X-Amz-Meta-Signature", hex.EncodeToString(signature))
	header.Set("X-Amz-Meta-Signature-Algorithm", cloudTrailDigestSignatureAlgorithm)
	status, _, response, err := awsCall(context.Background(),
		awsActor{Service: "cloudtrail.amazonaws.com", Source: trail.ARN}, "s3",
		http.MethodPut, "/"+trail.S3BucketName+"/"+(&url.URL{Path: object}).EscapedPath(), header, body.Bytes())
	if err != nil {
		return "", "", "", fmt.Errorf("write s3://%s/%s: %w", trail.S3BucketName, object, err)
	}
	if status >= http.StatusBadRequest {
		code, message := awsXMLError(response)
		return "", "", "", fmt.Errorf("write s3://%s/%s: %s: %s", trail.S3BucketName, object, code, message)
	}
	return object, hex.EncodeToString(contentHash[:]), hex.EncodeToString(signature), nil
}
