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
	"strings"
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

// cloudTrailChainKey names the digest chain of account's files under trail:
// the trail's own account's by the trail's key, and each member account's of
// an organization trail by the trail's key and the account.
func cloudTrailChainKey(trail CloudTrailTrail, account string) string {
	if account == trail.account() {
		return trail.key()
	}
	return trail.key() + "|" + account
}

func cloudTrailChainOf(delivery CloudTrailDelivery, trail CloudTrailTrail, account string) *cloudTrailDigestChain {
	if account == trail.account() {
		return delivery.Digest
	}
	return delivery.MemberDigests[account]
}

func cloudTrailSetChain(delivery *CloudTrailDelivery, trail CloudTrailTrail, account string, chain *cloudTrailDigestChain) {
	switch {
	case account == trail.account():
		delivery.Digest = chain
	case chain == nil:
		delete(delivery.MemberDigests, account)
	default:
		if delivery.MemberDigests == nil {
			delivery.MemberDigests = map[string]*cloudTrailDigestChain{}
		}
		delivery.MemberDigests[account] = chain
	}
}

// cloudTrailOpenDigestChain starts a trail's digest chains when the trail
// logs with validation on: one for its own account and, for an organization
// trail, one for each member account, as cloudtrail-digest-file-structure
// delivers an organization trail's digests per account. The first digest of
// a chain, an hour later, is its starting digest file.
func cloudTrailOpenDigestChain(trail CloudTrailTrail) {
	if !trail.Logging || !trail.LogFileValidationEnabled {
		return
	}
	accounts := []string{trail.account()}
	if trail.IsOrganizationTrail {
		for _, member := range orgAccounts.List() {
			if member.Id != trail.account() && trail.coversAccount(member.Id) {
				accounts = append(accounts, member.Id)
			}
		}
	}
	for _, account := range accounts {
		cloudTrailOpenAccountChain(trail, account)
	}
}

func cloudTrailOpenAccountChain(trail CloudTrailTrail, account string) {
	unlock := cloudTrailDigestLocks.Lock(trail.key())
	defer unlock()
	if delivery, ok := cloudTrailDeliveries.Get(trail.key()); ok && cloudTrailChainOf(delivery, trail, account) != nil {
		return
	}
	now := time.Now().UTC().Truncate(time.Second)
	cloudTrailDeliveries.Upsert(trail.key(), func(delivery *CloudTrailDelivery) {
		cloudTrailSetChain(delivery, trail, account, &cloudTrailDigestChain{Start: now})
	})
	cloudTrailDigestDue.Schedule(cloudTrailChainKey(trail, account), now.Add(cloudTrailDigestInterval))
}

// cloudTrailRecordDigestLogFile adds a log file of account's events to its
// open digest period, hashing its uncompressed content. An account that
// joined the organization after the trail started logging starts its chain
// with its first log file.
func cloudTrailRecordDigestLogFile(trail CloudTrailTrail, account, key string, raw []byte, eventTime string) {
	if !trail.LogFileValidationEnabled {
		return
	}
	if trail.Logging {
		cloudTrailOpenAccountChain(trail, account)
	}
	unlock := cloudTrailDigestLocks.Lock(trail.key())
	defer unlock()
	sum := sha256.Sum256(raw)
	cloudTrailDeliveries.Upsert(trail.key(), func(delivery *CloudTrailDelivery) {
		chain := cloudTrailChainOf(*delivery, trail, account)
		if chain == nil {
			return
		}
		chain.LogFiles = append(chain.LogFiles, cloudTrailDigestLogFile{
			S3Bucket: trail.S3BucketName, S3Object: key,
			HashValue: hex.EncodeToString(sum[:]), HashAlgorithm: "SHA-256",
			NewestEventTime: eventTime, OldestEventTime: eventTime,
		})
	})
}

// cloudTrailSettleDigest delivers a chain's hourly digest and, while the trail
// still logs with validation on and still covers the chain's account, opens
// the next hour's period; otherwise the chain ends with this digest.
func cloudTrailSettleDigest(chainKey string, due time.Time) {
	key, account, member := strings.Cut(chainKey, "|")
	trail, ok := cloudTrailTrails.Get(key)
	if !ok {
		cloudTrailDigestDue.Cancel(chainKey)
		return
	}
	if !member {
		account = trail.account()
	}
	next := trail.Logging && trail.LogFileValidationEnabled && (!member || trail.coversAccount(account))
	cloudTrailDeliverDigest(trail, account, due, next)
}

// cloudTrailFinishDigestChain delivers the final digest StopLogging ends each
// of the trail's chains with, covering the log files delivered since the last
// digest.
func cloudTrailFinishDigestChain(trail CloudTrailTrail) {
	end := time.Now().UTC().Truncate(time.Second)
	for _, account := range cloudTrailChainAccounts(trail) {
		cloudTrailDigestDue.Cancel(cloudTrailChainKey(trail, account))
		cloudTrailDeliverDigest(trail, account, end, false)
	}
}

// cloudTrailChainAccounts lists the accounts whose chains the trail has open.
func cloudTrailChainAccounts(trail CloudTrailTrail) []string {
	delivery, ok := cloudTrailDeliveries.Get(trail.key())
	if !ok {
		return nil
	}
	var accounts []string
	if delivery.Digest != nil {
		accounts = append(accounts, trail.account())
	}
	for account := range delivery.MemberDigests {
		accounts = append(accounts, account)
	}
	sort.Strings(accounts)
	return accounts
}

// cloudTrailCloseDigestChains drops a deleted trail's chains: CloudTrail
// delivers no digest for it.
func cloudTrailCloseDigestChains(trail CloudTrailTrail) {
	for _, account := range cloudTrailChainAccounts(trail) {
		cloudTrailDigestDue.Cancel(cloudTrailChainKey(trail, account))
	}
	unlock := cloudTrailDigestLocks.Lock(trail.key())
	defer unlock()
	cloudTrailDeliveries.Upsert(trail.key(), func(delivery *CloudTrailDelivery) {
		delivery.Digest = nil
		delivery.MemberDigests = nil
	})
}

// cloudTrailDeliverDigest ends account's open period at end and writes its
// digest. The trail's lock covers only the swap of periods, not the write: the
// write records events of its own, which may reach this trail.
func cloudTrailDeliverDigest(trail CloudTrailTrail, account string, end time.Time, next bool) {
	end = end.UTC()
	unlock := cloudTrailDigestLocks.Lock(trail.key())
	delivery, ok := cloudTrailDeliveries.Get(trail.key())
	open := cloudTrailChainOf(delivery, trail, account)
	if !ok || open == nil {
		unlock()
		return
	}
	chain := *open
	cloudTrailDeliveries.Upsert(trail.key(), func(delivery *CloudTrailDelivery) {
		var following *cloudTrailDigestChain
		if next {
			following = &cloudTrailDigestChain{Start: end}
		}
		cloudTrailSetChain(delivery, trail, account, following)
	})
	unlock()

	object, hash, signature, err := cloudTrailWriteDigest(trail, account, chain, end)

	unlock = cloudTrailDigestLocks.Lock(trail.key())
	cloudTrailDeliveries.Upsert(trail.key(), func(delivery *CloudTrailDelivery) {
		delivery.LatestDigestDeliveryError = ""
		if err != nil {
			delivery.LatestDigestDeliveryError = err.Error()
			return
		}
		delivery.LatestDigestDelivery = end.Format(time.RFC3339)
		if following := cloudTrailChainOf(*delivery, trail, account); following != nil && following.Start.Equal(end) {
			following.PreviousBucket = trail.S3BucketName
			following.PreviousObject = object
			following.PreviousHash = hash
			following.PreviousSignature = signature
		}
	})
	unlock()
	if next {
		cloudTrailDigestDue.Schedule(cloudTrailChainKey(trail, account), end.Add(cloudTrailDigestInterval))
	}
}

// cloudTrailDigestObjectKey names a digest as cloudtrail-digest-file-structure
// does: the Region it is delivered from, the trail's name, its home Region and
// the digest's end time.
func cloudTrailDigestObjectKey(trail CloudTrailTrail, account string, end time.Time) string {
	return fmt.Sprintf("%sCloudTrail-Digest/%s/%04d/%02d/%02d/%s_CloudTrail-Digest_%s_%s_%s_%s.json.gz",
		cloudTrailLogPrefix(trail, account), awsRegion(), end.Year(), end.Month(), end.Day(),
		account, awsRegion(), trail.Name, trail.HomeRegion, end.Format("20060102T150405Z"))
}

// cloudTrailWriteDigest signs the digest of chain's period and writes it to
// the trail's bucket as cloudtrail.amazonaws.com, with its signature in the
// object's metadata. It returns the digest's key, the hex SHA-256 of its
// uncompressed content and its hex signature, for the next digest to chain to.
func cloudTrailWriteDigest(trail CloudTrailTrail, account string, chain cloudTrailDigestChain, end time.Time) (string, string, string, error) {
	signingKey, private, err := cloudTrailCurrentSigningKey(end)
	if err != nil {
		return "", "", "", err
	}
	object := cloudTrailDigestObjectKey(trail, account, end)
	digest := cloudTrailDigestFile{
		AWSAccountID:               account,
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
