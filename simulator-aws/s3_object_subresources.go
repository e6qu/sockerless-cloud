package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/blobstore"
)

// handleS3PutObjectAcl stores the raw <AccessControlPolicy> body or the canned
// ACL on the object; PutObjectAcl's output is header-only, so the body is empty.
func handleS3PutObjectAcl(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	key := sim.PathParam(r, "key")
	version, ok := s3AddressedVersion(w, r)
	if !ok {
		return
	}
	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		S3ErrorXML(w, "IncompleteBody", "Failed to read ACL body: "+err.Error(),
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	if body, ok = s3RequestACL(w, r, body); !ok || s3ACLWriteRefused(w, r, bucket, body) {
		return
	}
	changed := false
	if !s3UpdateVersion(s3ObjectKey(bucket, key), version.Object.VersionID, func(obj *S3Object, _ *map[string]string) {
		changed = !s3SameACLGrants(obj.ACL, body)
		obj.ACL = body
	}) {
		S3ErrorXML(w, "NoSuchKey", "The specified key does not exist.",
			key, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	if changed {
		s3NotifyVersion(s3RequesterOf(r), bucket, key, "ObjectAcl:Put", version.Object)
	}
	s3ScheduleACLReplication(bucket, key, version.Object)
	s3SetVersionHeader(w, bucket, version.Object.VersionID)
	w.WriteHeader(http.StatusOK)
}

// handleS3GetObjectAcl returns the object ACL, or, with none set, the
// FULL_CONTROL default S3 gives the bucket owner on an object created without
// one or on a replica the owner override handed to it.
func handleS3GetObjectAcl(w http.ResponseWriter, r *http.Request) {
	version, ok := s3AddressedVersion(w, r)
	if !ok {
		return
	}
	obj := version.Object
	s3SetVersionHeader(w, sim.PathParam(r, "bucket"), obj.VersionID)
	w.Header().Set("Content-Type", "application/xml")
	if len(obj.ACL) > 0 && !s3BucketOwnerEnforced(sim.PathParam(r, "bucket")) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(obj.ACL)
		return
	}
	owner := awsAccountID()
	if b, ok := s3Buckets_.Get(sim.PathParam(r, "bucket")); ok {
		owner = s3BucketOwner(b)
	}
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><AccessControlPolicy xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Owner><ID>` + owner + `</ID><DisplayName>simulator</DisplayName></Owner><AccessControlList><Grant><Grantee xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="CanonicalUser"><ID>` + owner + `</ID><DisplayName>simulator</DisplayName></Grantee><Permission>FULL_CONTROL</Permission></Grant></AccessControlList></AccessControlPolicy>`))
}

func handleS3PutObjectLegalHold(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	key := sim.PathParam(r, "key")
	if !s3RequireObjectLock(w, r) {
		return
	}
	version, ok := s3AddressedVersion(w, r)
	if !ok {
		return
	}
	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		S3ErrorXML(w, "IncompleteBody", "Failed to read LegalHold body: "+err.Error(),
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	var req struct {
		XMLName xml.Name `xml:"LegalHold"`
		Status  string   `xml:"Status"`
	}
	if err := xml.Unmarshal(body, &req); err != nil || (req.Status != s3LegalHoldOn && req.Status != s3LegalHoldOff) {
		S3ErrorXML(w, "MalformedXML",
			"The XML you provided was not well-formed or did not validate against our published schema",
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	if !s3UpdateVersion(s3ObjectKey(bucket, key), version.Object.VersionID, func(obj *S3Object, _ *map[string]string) { obj.LegalHoldStatus = req.Status }) {
		S3ErrorXML(w, "NoSuchKey", "The specified key does not exist.",
			key, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	s3ScheduleLockReplication(bucket, key, version.Object)
	w.WriteHeader(http.StatusOK)
}

func handleS3GetObjectLegalHold(w http.ResponseWriter, r *http.Request) {
	if !s3RequireObjectLock(w, r) {
		return
	}
	version, ok := s3AddressedVersion(w, r)
	if !ok {
		return
	}
	obj := version.Object
	s3SetVersionHeader(w, sim.PathParam(r, "bucket"), obj.VersionID)
	if obj.LegalHoldStatus == "" {
		S3ErrorXML(w, "NoSuchObjectLockConfiguration",
			"The specified object does not have a ObjectLock configuration",
			sim.PathParam(r, "key"), sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	out := struct {
		XMLName xml.Name `xml:"LegalHold"`
		Xmlns   string   `xml:"xmlns,attr"`
		Status  string   `xml:"Status"`
	}{
		Xmlns:  "http://s3.amazonaws.com/doc/2006-03-01/",
		Status: obj.LegalHoldStatus,
	}
	WriteXML(w, http.StatusOK, out)
}

// handleS3PutObjectRetention sets, extends or removes a version's retention,
// fixed or variable. An active retention only grows stricter, unless it is
// GOVERNANCE and the request bypasses governance retention. Changing the
// duration of an event hold that is on never moves the retain-until date
// earlier than it stands, and releasing the hold fixes the date at the
// release time plus the duration, or the retention's floor when that is later.
func handleS3PutObjectRetention(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	key := sim.PathParam(r, "key")
	if !s3RequireObjectLock(w, r) {
		return
	}
	version, ok := s3AddressedVersion(w, r)
	if !ok {
		return
	}
	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		S3ErrorXML(w, "IncompleteBody", "Failed to read Retention body: "+err.Error(),
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	var req struct {
		XMLName           xml.Name             `xml:"Retention"`
		Mode              string               `xml:"Mode"`
		RetainUntilDate   string               `xml:"RetainUntilDate"`
		EventHold         string               `xml:"EventHold"`
		EventHoldDuration *s3EventHoldDuration `xml:"EventHoldDuration"`
	}
	malformed := func() {
		S3ErrorXML(w, "MalformedXML",
			"The XML you provided was not well-formed or did not validate against our published schema",
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
	}
	invalid := func(message string) {
		S3ErrorXML(w, "InvalidArgument", message, key, sim.RequestID(r.Context()), http.StatusBadRequest)
	}
	if err := xml.Unmarshal(body, &req); err != nil ||
		(req.Mode != "" && req.Mode != s3LockGovernance && req.Mode != s3LockCompliance) {
		malformed()
		return
	}
	switch req.EventHold {
	case "":
		if (req.Mode == "") != (req.RetainUntilDate == "") || req.EventHoldDuration != nil {
			malformed()
			return
		}
	case s3LegalHoldOn:
		if req.Mode == "" || req.EventHoldDuration == nil {
			malformed()
			return
		}
		if problem := req.EventHoldDuration.problem(); problem != "" {
			invalid(problem)
			return
		}
	case s3LegalHoldOff:
		if req.Mode == "" || req.EventHoldDuration != nil {
			malformed()
			return
		}
	default:
		malformed()
		return
	}
	now := time.Now()
	var requested time.Time
	if req.RetainUntilDate != "" {
		if requested, err = time.Parse(time.RFC3339, req.RetainUntilDate); err != nil {
			malformed()
			return
		}
		if !requested.After(now) {
			invalid("The retain until date must be in the future!")
			return
		}
	}
	bypass, refusal, updated := s3BypassesGovernance(r), "", version.Object
	if !s3UpdateVersion(s3ObjectKey(bucket, key), version.Object.VersionID, func(obj *S3Object, _ *map[string]string) {
		next := *obj
		next.RetentionMode, next.RetainUntilDate = req.Mode, ""
		if !requested.IsZero() {
			next.RetainUntilDate = requested.UTC().Format(s3LockDateFormat)
		}
		current, held := s3LockedUntil(*obj, now)
		held = held && obj.EventHold == s3LegalHoldOn
		switch req.EventHold {
		case "":
			next.EventHold, next.EventHoldDuration = "", s3EventHoldDuration{}
		case s3LegalHoldOn:
			next.EventHold, next.EventHoldDuration = s3LegalHoldOn, *req.EventHoldDuration
			if held && current.After(requested) && (obj.RetentionMode != s3LockGovernance || !bypass) {
				next.RetainUntilDate = current.UTC().Format(s3LockDateFormat)
			}
		case s3LegalHoldOff:
			if !held {
				refusal = "InvalidRequest"
				return
			}
			next.EventHold = s3LegalHoldOff
			if requested.IsZero() {
				next.RetainUntilDate = current.UTC().Format(s3LockDateFormat)
			}
		}
		until, _ := s3LockedUntil(next, now)
		if !s3RetentionChangeAllowed(*obj, next.RetentionMode, until, bypass, now) {
			refusal = "AccessDenied"
			return
		}
		*obj = next
		updated = next
	}) {
		S3ErrorXML(w, "NoSuchKey", "The specified key does not exist.",
			key, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	switch refusal {
	case "AccessDenied":
		s3WriteObjectLocked(w, r, key)
		return
	case "InvalidRequest":
		S3ErrorXML(w, "InvalidRequest", "The object version has no event hold to release.",
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	s3NotifyVersion(s3RequesterOf(r), sim.PathParam(r, "bucket"), key, "ObjectRetention:Put", updated)
	s3ScheduleLockReplication(sim.PathParam(r, "bucket"), key, updated)
	w.WriteHeader(http.StatusOK)
}

func handleS3GetObjectRetention(w http.ResponseWriter, r *http.Request) {
	key := sim.PathParam(r, "key")
	if !s3RequireObjectLock(w, r) {
		return
	}
	version, ok := s3AddressedVersion(w, r)
	if !ok {
		return
	}
	obj := version.Object
	s3SetVersionHeader(w, sim.PathParam(r, "bucket"), obj.VersionID)
	until, ok := s3LockedUntil(obj, time.Now())
	if !ok {
		S3ErrorXML(w, "NoSuchObjectLockConfiguration",
			"The specified object does not have a ObjectLock configuration",
			key, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	out := struct {
		XMLName           xml.Name             `xml:"Retention"`
		Xmlns             string               `xml:"xmlns,attr"`
		Mode              string               `xml:"Mode"`
		RetainUntilDate   string               `xml:"RetainUntilDate"`
		EventHold         string               `xml:"EventHold,omitempty"`
		EventHoldDuration *s3EventHoldDuration `xml:"EventHoldDuration,omitempty"`
	}{
		Xmlns:           "http://s3.amazonaws.com/doc/2006-03-01/",
		Mode:            obj.RetentionMode,
		RetainUntilDate: until.UTC().Format(s3LockDateFormat),
		EventHold:       obj.EventHold,
	}
	if obj.EventHold != "" {
		out.EventHoldDuration = &obj.EventHoldDuration
	}
	WriteXML(w, http.StatusOK, out)
}

// handleS3GetObjectAttributes returns the body members (ETag, Checksum,
// ObjectParts, StorageClass, ObjectSize) x-amz-object-attributes names, and only
// those, as S3 does.
func handleS3GetObjectAttributes(w http.ResponseWriter, r *http.Request) {
	version, ok := s3AddressedVersion(w, r)
	if !ok {
		return
	}
	obj := version.Object
	if refusal := s3OpenCustomerKey(r, obj.SSECustomer, s3SSECustomerPrefix); refusal != nil {
		refusal.write(w, r, sim.PathParam(r, "key"))
		return
	}
	s3SetVersionHeader(w, sim.PathParam(r, "bucket"), obj.VersionID)
	// aws-sdk-go-v2 repeats the x-amz-object-attributes header per value while the
	// CLI comma-joins them; split every value on commas.
	want := map[string]bool{}
	for _, hv := range r.Header.Values("x-amz-object-attributes") {
		for _, a := range strings.Split(hv, ",") {
			if a = strings.TrimSpace(a); a != "" {
				want[a] = true
			}
		}
	}

	w.Header().Set("Last-Modified", obj.LastModified.UTC().Format(http.TimeFormat))
	w.Header().Set("Content-Type", "application/xml")

	// The output shape's root xmlName is GetObjectAttributesResponse.
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
	b.WriteString(`<GetObjectAttributesResponse xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
	if want["ETag"] {
		// The ETag attribute is the bare hex (no surrounding quotes),
		// unlike the ETag response header.
		fmt.Fprintf(&b, "<ETag>%s</ETag>", strings.Trim(obj.ETag, `"`))
	}
	if want["StorageClass"] {
		fmt.Fprintf(&b, "<StorageClass>%s</StorageClass>", obj.storageClassOf())
	}
	if want["ObjectSize"] {
		fmt.Fprintf(&b, "<ObjectSize>%d</ObjectSize>", obj.Size)
	}
	b.WriteString(`</GetObjectAttributesResponse>`)

	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(b.String()))
}

// handleS3GetObjectTorrent returns a bencoded BitTorrent metainfo dictionary as
// the raw httpPayload Body. Its info names only the object's length and name: no
// piece length, pieces or announce URL.
func handleS3GetObjectTorrent(w http.ResponseWriter, r *http.Request) {
	key := sim.PathParam(r, "key")
	version, ok := s3AddressedVersion(w, r)
	if !ok {
		return
	}
	obj := version.Object
	s3SetVersionHeader(w, sim.PathParam(r, "bucket"), obj.VersionID)
	torrent := fmt.Sprintf("d4:infod6:lengthi%de4:name%d:%see",
		obj.Size, len(key), key)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Length", fmt.Sprintf("%d", len(torrent)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(torrent))
}

// handleS3RestoreObject restores an archived object. S3 answers 202 Accepted for
// a new restore and 200 OK for one already in progress; the output is
// header-only.
func handleS3RestoreObject(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	key := sim.PathParam(r, "key")
	version, ok := s3AddressedVersion(w, r)
	if !ok {
		return
	}
	obj := version.Object
	defer r.Body.Close()
	var req struct {
		Days                 *int   `xml:"Days"`
		Tier                 string `xml:"Tier"`
		GlacierJobParameters struct {
			Tier string `xml:"Tier"`
		} `xml:"GlacierJobParameters"`
	}
	if err := xml.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		S3ErrorXML(w, "MalformedXML", "The XML you provided was not well-formed or did not validate against our published schema",
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	tier := req.GlacierJobParameters.Tier
	if tier == "" {
		tier = req.Tier
	}
	switch tier {
	case "", "Standard", "Bulk", "Expedited":
	default:
		S3ErrorXML(w, "MalformedXML", "The XML you provided was not well-formed or did not validate against our published schema",
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	if !s3ArchiveStorageClasses[obj.storageClassOf()] {
		S3ErrorXML(w, "ObjectAlreadyInActiveTierError", "This action is not allowed against this storage tier.",
			key, sim.RequestID(r.Context()), http.StatusForbidden)
		return
	}
	if req.Days == nil || *req.Days < 1 {
		S3ErrorXML(w, "MalformedXML", "The XML you provided was not well-formed or did not validate against our published schema",
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}

	// A first restore is accepted; a restore of an object already restored
	// answers 200 and moves its expiry, counted from now.
	status := http.StatusAccepted
	expiry := s3RestoreExpiry(time.Now().UTC(), *req.Days).Format(time.RFC3339)
	inProgress := false
	if !s3UpdateVersion(s3ObjectKey(bucket, key), obj.VersionID, func(o *S3Object, _ *map[string]string) {
		if o.RestoreInProgress {
			inProgress = true
			return
		}
		if o.RestoreRequested {
			status = http.StatusOK
		}
		o.RestoreRequested = true
		o.RestoreExpiryDate = expiry
	}) {
		S3ErrorXML(w, "NoSuchKey", "The specified key does not exist.",
			key, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	if inProgress {
		S3ErrorXML(w, "RestoreAlreadyInProgress", "Object restore is already in progress",
			key, sim.RequestID(r.Context()), http.StatusConflict)
		return
	}
	if status == http.StatusAccepted {
		obj.RestoreRequested, obj.RestoreExpiryDate = true, expiry
		s3NotifyVersion(s3RequesterOf(r), bucket, key, "ObjectRestore:Post", obj)
		s3NotifyVersion(s3RequesterOf(r), bucket, key, "ObjectRestore:Completed", obj)
	}
	w.WriteHeader(status)
}

// handleS3UploadPartCopy copies a byte range from the x-amz-copy-source
// object into a multipart upload part — UploadPart + CopyObject combined.
// The output's CopyPartResult httpPayload carries the part ETag and last
// modified time.
func handleS3UploadPartCopy(w http.ResponseWriter, r *http.Request) {
	uploadID := r.URL.Query().Get("uploadId")
	partNumStr := r.URL.Query().Get("partNumber")
	var partNum int
	_, _ = fmt.Sscanf(partNumStr, "%d", &partNum)
	if partNum < 1 || partNum > 10000 {
		S3ErrorXML(w, "InvalidArgument", "Part number must be between 1 and 10000",
			sim.PathParam(r, "bucket"), sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}

	srcBucket, srcKey, ok := s3CopySource(r)
	if !ok {
		S3ErrorXML(w, "InvalidArgument",
			"x-amz-copy-source must be of the form /<bucket>/<key>",
			"", sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	src, ok := s3CopySourceObject(w, r, srcBucket, srcKey)
	if !ok {
		return
	}
	if s3CopySourceConditions(r.Header, src) != blobstore.Proceed {
		S3ErrorXML(w, "PreconditionFailed", "At least one of the pre-conditions you specified did not hold",
			srcKey, sim.RequestID(r.Context()), http.StatusPreconditionFailed)
		return
	}

	mp, ok := s3MultipartUploads.Get(uploadID)
	if !ok {
		S3ErrorXML(w, "NoSuchUpload", "The specified multipart upload does not exist",
			sim.PathParam(r, "bucket"), sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	// The copy reads the source as the caller and writes into the upload as
	// UploadPart does, so each SSE-KMS data key needs the caller's kms:Decrypt.
	if refusal := s3OpenCustomerKey(r, src.SSECustomer, s3CopySourceSSECustomerPrefix); refusal != nil {
		refusal.write(w, r, srcKey)
		return
	}
	if refusal := s3MatchUploadCustomerKey(r, mp.SSE.Customer); refusal != nil {
		refusal.write(w, r, mp.Key)
		return
	}
	if refusal := s3OpenDataKey(r, s3ObjectSSE(src)); refusal != nil {
		refusal.write(w, r, srcKey)
		return
	}
	if refusal := s3OpenDataKey(r, mp.SSE); refusal != nil {
		refusal.write(w, r, mp.Key)
		return
	}

	src, reader, err := s3OpenObject(src)
	if err != nil {
		S3ErrorXML(w, "InternalError", err.Error(), srcBucket, sim.RequestID(r.Context()), http.StatusInternalServerError)
		return
	}
	defer func() { _ = reader.Close() }()
	start, end := int64(0), src.Size-1
	// x-amz-copy-source-range names both ends, and both must fall in the
	// source.
	if raw := r.Header.Get("x-amz-copy-source-range"); raw != "" {
		requested, err := blobstore.ParseRange(raw, blobstore.RangeOpts{})
		resolved := err == nil
		if resolved {
			start, end, resolved = requested.Resolve(src.Size)
		}
		if !resolved {
			S3ErrorXML(w, "InvalidArgument",
				"The x-amz-copy-source-range value must be of the form bytes=first-last",
				"", sim.RequestID(r.Context()), http.StatusBadRequest)
			return
		}
	}
	ref, digests, err := s3Bodies.WriteFrom(io.NewSectionReader(reader, start, end-start+1))
	if err != nil {
		S3ErrorXML(w, "InternalError", err.Error(), srcBucket, sim.RequestID(r.Context()), http.StatusInternalServerError)
		return
	}
	etag := `"` + digests.MD5Hex() + `"`
	now := time.Now().UTC()

	stored, err := s3StorePart(uploadID, partNum, ref, digests, etag, s3PartChecksum(uploadID, ref))
	if !stored {
		S3ErrorXML(w, "NoSuchUpload", "The specified multipart upload does not exist",
			sim.PathParam(r, "bucket"), sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	if err != nil {
		S3ErrorXML(w, "InternalError", err.Error(), sim.PathParam(r, "bucket"), sim.RequestID(r.Context()), http.StatusInternalServerError)
		return
	}

	if upload, found := s3MultipartUploads.Get(uploadID); found {
		s3NotifyPart(s3RequesterOf(r), upload, "MultipartUpload:PartCopied", partNum, end-start+1, etag)
	}
	// httpPayload member CopyPartResult serializes as <CopyPartResult>.
	out := struct {
		XMLName      xml.Name `xml:"CopyPartResult"`
		Xmlns        string   `xml:"xmlns,attr"`
		ETag         string   `xml:"ETag"`
		LastModified string   `xml:"LastModified"`
	}{
		Xmlns:        "http://s3.amazonaws.com/doc/2006-03-01/",
		ETag:         etag,
		LastModified: now.Format(time.RFC3339),
	}
	s3SetCopySourceVersionHeader(w, r, srcBucket, src)
	WriteXML(w, http.StatusOK, out)
}

// s3CopySource reads the object a copy reads from its x-amz-copy-source
// header, "/bucket/key" with the key URL-encoded, as the SDKs and the CLI
// send it, and optionally a versionId query.
func s3CopySource(r *http.Request) (bucket, key string, ok bool) {
	path, _, _ := strings.Cut(strings.TrimPrefix(r.Header.Get("x-amz-copy-source"), "/"), "?")
	path, err := url.PathUnescape(path)
	if err != nil {
		return "", "", false
	}
	bucket, key, ok = strings.Cut(path, "/")
	return bucket, key, ok && bucket != "" && key != ""
}

type s3ListBucketResultV1 struct {
	XMLName        xml.Name         `xml:"ListBucketResult"`
	Xmlns          string           `xml:"xmlns,attr"`
	Name           string           `xml:"Name"`
	Prefix         string           `xml:"Prefix"`
	Marker         string           `xml:"Marker"`
	NextMarker     string           `xml:"NextMarker,omitempty"`
	MaxKeys        int              `xml:"MaxKeys"`
	Delimiter      string           `xml:"Delimiter,omitempty"`
	IsTruncated    bool             `xml:"IsTruncated"`
	Contents       []s3ObjectInfo   `xml:"Contents"`
	CommonPrefixes []s3CommonPrefix `xml:"CommonPrefixes,omitempty"`
}

// handleS3ListObjectsV1 serves the legacy ListObjects: ListObjectsV2's filtering
// and paging in the V1 shape (Marker and NextMarker, no ContinuationToken or
// KeyCount).
func handleS3ListObjectsV1(w http.ResponseWriter, r *http.Request, bucket string) {
	q := r.URL.Query()
	prefix := q.Get("prefix")
	delimiter := q.Get("delimiter")
	marker := q.Get("marker")
	maxKeys := 1000
	if v := q.Get("max-keys"); v != "" {
		if _, err := fmt.Sscanf(v, "%d", &maxKeys); err != nil {
			maxKeys = 1000
		}
	}
	if maxKeys < 0 {
		maxKeys = 0
	}

	outContents, commonPrefixes, isTruncated, nextMarker := s3ListPage(bucket, prefix, delimiter, marker, maxKeys)

	result := s3ListBucketResultV1{
		Xmlns:          "http://s3.amazonaws.com/doc/2006-03-01/",
		Name:           bucket,
		Prefix:         prefix,
		Marker:         marker,
		MaxKeys:        maxKeys,
		Delimiter:      delimiter,
		IsTruncated:    isTruncated,
		Contents:       outContents,
		CommonPrefixes: commonPrefixes,
	}
	// S3 returns NextMarker for any truncated listing, delimited or not.
	if isTruncated {
		result.NextMarker = nextMarker
	}
	WriteXML(w, http.StatusOK, result)
}

// SelectObjectContent (POST /{bucket}/{key}?select&select-type=2) runs SQL over
// an object and streams SelectObjectContentEventStream: Records events with the
// rows per OutputSerialization, one Stats event (BytesScanned, BytesProcessed,
// BytesReturned) and a terminal End, each with :message-type=event. Only
// `SELECT * FROM S3Object[ alias]` is evaluated, over CSV and JSON input;
// projections and WHERE get an S3-shaped error rather than rows that do not
// match the query.

type selectInputSerialization struct {
	XMLName xml.Name `xml:"InputSerialization"`
	CSV     *struct {
		FileHeaderInfo string `xml:"FileHeaderInfo"`
		RecordDelim    string `xml:"RecordDelimiter"`
		FieldDelim     string `xml:"FieldDelimiter"`
		QuoteChar      string `xml:"QuoteCharacter"`
	} `xml:"CSV"`
	JSON *struct {
		Type string `xml:"Type"`
	} `xml:"JSON"`
	CompressionType string `xml:"CompressionType"`
}

type selectOutputSerialization struct {
	XMLName xml.Name `xml:"OutputSerialization"`
	CSV     *struct {
		FieldDelim  string `xml:"FieldDelimiter"`
		RecordDelim string `xml:"RecordDelimiter"`
		QuoteChar   string `xml:"QuoteCharacter"`
	} `xml:"CSV"`
	JSON *struct {
		RecordDelim string `xml:"RecordDelimiter"`
	} `xml:"JSON"`
}

type selectObjectContentRequest struct {
	XMLName             xml.Name                  `xml:"SelectObjectContentRequest"`
	Expression          string                    `xml:"Expression"`
	ExpressionType      string                    `xml:"ExpressionType"`
	InputSerialization  selectInputSerialization  `xml:"InputSerialization"`
	OutputSerialization selectOutputSerialization `xml:"OutputSerialization"`
}

// selectStatsXML is the <Stats> payload of the Stats event. The field names
// and order mirror com.amazonaws.s3#Stats so aws-sdk-go-v2's XML deserializer
// reads BytesScanned/BytesProcessed/BytesReturned.
type selectStatsXML struct {
	XMLName        xml.Name `xml:"Stats"`
	BytesScanned   int64    `xml:"BytesScanned"`
	BytesProcessed int64    `xml:"BytesProcessed"`
	BytesReturned  int64    `xml:"BytesReturned"`
}

func handleS3SelectObjectContent(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	key := sim.PathParam(r, "key")
	storeKey := s3ObjectKey(bucket, key)
	obj, ok := s3Objects.Get(storeKey)
	if !ok {
		S3ErrorXML(w, "NoSuchKey", "The specified key does not exist.",
			key, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}

	body, err := io.ReadAll(r.Body)
	if err != nil {
		S3ErrorXML(w, "InvalidRequest", "failed to read request body: "+err.Error(),
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	var req selectObjectContentRequest
	if err := xml.Unmarshal(body, &req); err != nil {
		S3ErrorXML(w, "MalformedXML", "the SelectObjectContentRequest XML is malformed: "+err.Error(),
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	if req.ExpressionType != "" && !strings.EqualFold(req.ExpressionType, "SQL") {
		S3ErrorXML(w, "InvalidExpressionType",
			"The ExpressionType is not valid. Only SQL expressions are supported.",
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	if req.InputSerialization.CompressionType != "" &&
		!strings.EqualFold(req.InputSerialization.CompressionType, "NONE") {
		S3ErrorXML(w, "InvalidCompressionFormat",
			"The compression type is not supported by this simulator. Use CompressionType NONE.",
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	if !selectIsStar(req.Expression) {
		S3ErrorXML(w, "InvalidExpression",
			"This simulator faithfully supports only `SELECT * FROM S3Object` queries; "+
				"projection and WHERE filtering are not evaluated.",
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}

	if refusal := s3OpenCustomerKey(r, obj.SSECustomer, s3SSECustomerPrefix); refusal != nil {
		refusal.write(w, r, key)
		return
	}
	if refusal := s3OpenDataKey(r, s3ObjectSSE(obj)); refusal != nil {
		refusal.write(w, r, key)
		return
	}
	// Parse the stored bytes per InputSerialization and reserialize them per OutputSerialization.
	_, content, err := s3OpenObjectData(obj)
	if err != nil {
		S3ErrorXML(w, "InternalError", err.Error(), key, sim.RequestID(r.Context()), http.StatusInternalServerError)
		return
	}
	rows, err := selectParseRows(content, req.InputSerialization)
	if err != nil {
		S3ErrorXML(w, "InvalidTextEncoding", err.Error(),
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	records := selectSerializeRows(rows, req.OutputSerialization)

	bytesScanned := int64(len(content))
	bytesProcessed := int64(len(content))
	bytesReturned := int64(len(records))

	w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)

	if len(records) > 0 {
		_, _ = w.Write(awsEventStreamMessage(map[string]string{
			":message-type": "event",
			":event-type":   "Records",
			":content-type": "application/octet-stream",
		}, records))
		if flusher != nil {
			flusher.Flush()
		}
	}

	statsXML, _ := xml.Marshal(selectStatsXML{
		BytesScanned:   bytesScanned,
		BytesProcessed: bytesProcessed,
		BytesReturned:  bytesReturned,
	})
	_, _ = w.Write(awsEventStreamMessage(map[string]string{
		":message-type": "event",
		":event-type":   "Stats",
		":content-type": "text/xml",
	}, statsXML))
	if flusher != nil {
		flusher.Flush()
	}

	// End event: empty payload terminates the stream deterministically.
	_, _ = w.Write(awsEventStreamMessage(map[string]string{
		":message-type": "event",
		":event-type":   "End",
	}, nil))
	if flusher != nil {
		flusher.Flush()
	}
}

// selectIsStar reports whether the expression is a plain
// `SELECT * FROM S3Object[ alias]` (case-insensitive, whitespace-tolerant),
// i.e. an unfiltered, unprojected echo of every row.
func selectIsStar(expr string) bool {
	fields := strings.Fields(strings.ToUpper(strings.TrimSpace(expr)))
	// Minimum: SELECT * FROM S3OBJECT
	if len(fields) < 4 {
		return false
	}
	if fields[0] != "SELECT" || fields[1] != "*" || fields[2] != "FROM" {
		return false
	}
	if fields[3] != "S3OBJECT" {
		return false
	}
	// Allow an optional table alias; reject WHERE / LIMIT / anything else.
	for _, f := range fields[4:] {
		if f == "WHERE" || f == "LIMIT" || f == "GROUP" || f == "ORDER" {
			return false
		}
	}
	return true
}

// selectParseRows turns the raw object bytes into rows of string fields,
// honoring the InputSerialization (CSV vs JSON-Lines/Document). For JSON
// each parsed record's object is preserved as a row so JSON output can be
// reserialized faithfully; CSV output flattens object values in key order.
func selectParseRows(data []byte, in selectInputSerialization) ([]selectRow, error) {
	switch {
	case in.JSON != nil:
		return selectParseJSON(data, in.JSON.Type)
	default:
		// CSV is the default when neither CSV nor JSON is named; honoring
		// an explicit CSV block is identical.
		return selectParseCSV(data, in)
	}
}

// selectRow carries both shapes a row can take: csv holds the raw ordered
// fields (CSV input), json holds the decoded record (JSON input). Exactly
// one is populated per row depending on the input serialization.
type selectRow struct {
	csv  []string
	json json.RawMessage
}

func selectParseCSV(data []byte, in selectInputSerialization) ([]selectRow, error) {
	rd := csv.NewReader(bytes.NewReader(data))
	rd.FieldsPerRecord = -1
	if in.CSV != nil && in.CSV.FieldDelim != "" {
		rd.Comma = rune(in.CSV.FieldDelim[0])
	}
	var rows []selectRow
	first := true
	skipHeader := in.CSV != nil && strings.EqualFold(in.CSV.FileHeaderInfo, "USE")
	for {
		rec, err := rd.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("failed to parse CSV input: %v", err)
		}
		if first && skipHeader {
			first = false
			continue
		}
		first = false
		rows = append(rows, selectRow{csv: rec})
	}
	return rows, nil
}

func selectParseJSON(data []byte, jsonType string) ([]selectRow, error) {
	// JSON-Lines (Type=LINES, the default) and Document (Type=DOCUMENT) both
	// decode a stream of top-level JSON values via a streaming decoder, which
	// transparently handles whitespace/newlines between records.
	_ = jsonType
	dec := json.NewDecoder(bytes.NewReader(data))
	var rows []selectRow
	for {
		var raw json.RawMessage
		err := dec.Decode(&raw)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("failed to parse JSON input: %v", err)
		}
		rows = append(rows, selectRow{json: raw})
	}
	return rows, nil
}

// selectSerializeRows reserializes the rows per OutputSerialization: CSV joins
// fields with the field delimiter and ends each row with the record delimiter,
// JSON emits one compact value per record delimiter. S3's defaults are a comma
// and a newline.
func selectSerializeRows(rows []selectRow, out selectOutputSerialization) []byte {
	var buf bytes.Buffer
	if out.JSON != nil {
		recDelim := "\n"
		if out.JSON.RecordDelim != "" {
			recDelim = out.JSON.RecordDelim
		}
		for _, row := range rows {
			buf.Write(selectRowToJSON(row))
			buf.WriteString(recDelim)
		}
		return buf.Bytes()
	}
	// CSV output (the default when neither block is present).
	field := ","
	rec := "\n"
	if out.CSV != nil {
		if out.CSV.FieldDelim != "" {
			field = out.CSV.FieldDelim
		}
		if out.CSV.RecordDelim != "" {
			rec = out.CSV.RecordDelim
		}
	}
	for _, row := range rows {
		buf.WriteString(strings.Join(selectRowToCSVFields(row), field))
		buf.WriteString(rec)
	}
	return buf.Bytes()
}

// selectRowToJSON renders a row as a compact JSON value. JSON-input rows are
// echoed verbatim (compacted); CSV-input rows become a JSON object keyed by
// column position (_1, _2, …), matching S3 Select's CSV→JSON column naming.
func selectRowToJSON(row selectRow) []byte {
	if row.json != nil {
		var compact bytes.Buffer
		if err := json.Compact(&compact, row.json); err != nil {
			return row.json
		}
		return compact.Bytes()
	}
	obj := make(map[string]string, len(row.csv))
	for i, v := range row.csv {
		obj["_"+strconv.Itoa(i+1)] = v
	}
	b, _ := json.Marshal(obj)
	return b
}

// selectRowToCSVFields renders a row as ordered CSV fields. CSV-input rows
// pass through; JSON-input objects flatten to their values in key order.
func selectRowToCSVFields(row selectRow) []string {
	if row.csv != nil {
		return row.csv
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(row.json, &m); err != nil {
		// A non-object JSON value (array/scalar) serializes as a single field.
		return []string{strings.TrimSpace(string(row.json))}
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fields := make([]string, 0, len(keys))
	for _, k := range keys {
		v := strings.Trim(string(m[k]), `"`)
		fields = append(fields, v)
	}
	return fields
}
