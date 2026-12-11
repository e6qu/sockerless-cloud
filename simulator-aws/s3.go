package main

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/blobstore"
)

type S3Bucket struct {
	Name         string `xml:"Name"`
	CreationDate string `xml:"CreationDate"`
	BucketRegion string `xml:"BucketRegion,omitempty" json:"-"`

	// DirectoryZone is the Availability Zone id a directory bucket is placed
	// in, empty for a general purpose bucket. It is what separates the two
	// listings — ListBuckets returns general purpose buckets and
	// ListDirectoryBuckets returns these — and it is not part of either
	// response body, which is why it carries no XML name.
	DirectoryZone string `xml:"-"`
	// DataRedundancy is how many zones a directory bucket's data is held in.
	DataRedundancy string `xml:"-"`
	// Owner is the account that owns the bucket, empty for the simulator's
	// default account.
	Owner string `xml:"-"`
}

type S3Object struct {
	Key string
	// Body references the object's contents in s3Bodies; empty for an empty
	// object. A row is decoded whole on every read, so the bytes are not in
	// it.
	Body string `json:"body,omitempty"`
	// LegacyData holds the contents an older row kept inline, under their original
	// JSON name; registerS3 moves them out.
	LegacyData   []byte `json:"Data,omitempty"`
	ContentType  string
	ETag         string
	LastModified time.Time
	Size         int64
	Metadata     map[string]string

	// ACL holds the raw <AccessControlPolicy> PutObjectAcl stored; when it is empty,
	// GetObjectAcl renders the owner-FULL_CONTROL default.
	ACL []byte
	// OwnerOverridden marks a replica the replication owner override handed
	// to the destination bucket owner.
	OwnerOverridden bool `json:",omitempty"`
	// LegalHoldStatus is the Object Lock legal-hold status ("ON"/"OFF"),
	// empty when never set.
	LegalHoldStatus string
	// RetentionMode / RetainUntilDate hold the Object Lock retention set
	// by PutObjectRetention. Mode is "GOVERNANCE"/"COMPLIANCE"; empty
	// when no retention is configured.
	RetentionMode   string
	RetainUntilDate string
	// EventHold ("ON"/"OFF") and its duration make the retention variable:
	// while the hold is on the version stays locked until now plus the
	// duration, and RetainUntilDate is the floor that date never drops under.
	EventHold         string              `json:",omitempty"`
	EventHoldDuration s3EventHoldDuration `json:",omitzero"`
	// RestoreRequested, RestoreInProgress and RestoreExpiryDate track a
	// RestoreObject request against an archived object.
	RestoreRequested  bool
	RestoreInProgress bool
	RestoreExpiryDate string
	// SSEAlgorithm and SSEKMSKeyID hold the encryption the write or
	// UpdateObjectEncryption gave the object; empty for an object written
	// before the simulator recorded it.
	SSEAlgorithm        string
	SSEKMSKeyID         string
	SSEBucketKeyEnabled bool              `json:",omitempty"`
	SSEContext          map[string]string `json:",omitempty"`
	// SSEDataKey is the object's data key as AWS KMS wrapped it.
	SSEDataKey []byte `json:",omitempty"`
	// SSECustomer is the SSE-C key the object was written with, as S3 keeps it.
	SSECustomer s3CustomerKey `json:",omitzero"`
	// StorageClass is the class the object was written in; a row without one was written STANDARD.
	StorageClass string `json:",omitempty"`
	// VersionID is the version id S3 assigned the object, empty for the null
	// version.
	VersionID string `json:",omitempty"`
	// VersionSeq orders a key's versions, the newest highest.
	VersionSeq int64 `json:",omitempty"`
	// Checksum is the additional checksum S3 validated and keeps with the object.
	Checksum s3ObjectChecksum `json:",omitzero"`
	System   s3SystemMetadata `json:",omitzero"`
	// PartSizes are the sizes of the parts a multipart upload assembled the
	// object from, in order; a composite checksum covers them part by part.
	PartSizes []int64 `json:",omitempty"`
	// ReplicationStatus is PENDING, COMPLETED or FAILED on a version
	// replication selected, and REPLICA on a replica.
	ReplicationStatus string `json:",omitempty"`
}

type s3ListAllMyBucketsResult struct {
	XMLName           xml.Name  `xml:"ListAllMyBucketsResult"`
	Xmlns             string    `xml:"xmlns,attr"`
	Owner             s3Owner   `xml:"Owner"`
	Buckets           s3Buckets `xml:"Buckets"`
	ContinuationToken string    `xml:"ContinuationToken,omitempty"`
	Prefix            string    `xml:"Prefix,omitempty"`
}

type s3Owner struct {
	ID          string `xml:"ID"`
	DisplayName string `xml:"DisplayName"`
}

type s3Buckets struct {
	Bucket []S3Bucket `xml:"Bucket"`
}

type s3ListBucketResult struct {
	XMLName               xml.Name         `xml:"ListBucketResult"`
	Xmlns                 string           `xml:"xmlns,attr"`
	Name                  string           `xml:"Name"`
	Prefix                string           `xml:"Prefix,omitempty"`
	MaxKeys               int              `xml:"MaxKeys"`
	KeyCount              int              `xml:"KeyCount"`
	IsTruncated           bool             `xml:"IsTruncated"`
	Contents              []s3ObjectInfo   `xml:"Contents"`
	CommonPrefixes        []s3CommonPrefix `xml:"CommonPrefixes,omitempty"`
	ContinuationToken     string           `xml:"ContinuationToken,omitempty"`
	NextContinuationToken string           `xml:"NextContinuationToken,omitempty"`
	StartAfter            string           `xml:"StartAfter,omitempty"`
}

type s3ObjectInfo struct {
	Key          string `xml:"Key"`
	LastModified string `xml:"LastModified"`
	ETag         string `xml:"ETag"`
	Size         int64  `xml:"Size"`
	StorageClass string `xml:"StorageClass"`
}

type s3CommonPrefix struct {
	Prefix string `xml:"Prefix"`
}

var (
	s3Buckets_ sim.Store[S3Bucket]
	s3Objects  sim.PrefixStore[S3Object]
)

func s3ObjectKey(bucket, key string) string {
	return bucket + "/" + key
}

// s3PutServiceObject stores bytes in a bucket an AWS service owns, such as the
// one AWS Glue serves system logs from, with PutObject's representation and
// notifications. A write into a customer's bucket goes through awsCall instead,
// so the bucket's policy and default encryption decide.
func s3PutServiceObject(bucket, key string, body []byte, contentType string, metadata map[string]string) (S3Object, error) {
	return s3PutObjectIf(nil, bucket, key, bytes.NewReader(body), contentType, metadata, s3SystemMetadata{}, "STANDARD", s3ObjectLock{}, nil, nil,
		s3SSE{Algorithm: s3SSES3Algorithm}, nil)
}

// s3EnsureServiceBucket creates, on first use, the bucket a service keeps the
// objects it hands out presigned URLs to, in the account AWS services own, and
// returns its name. A persisted bucket of that name without an owner moves to
// the service account.
func s3EnsureServiceBucket(bucket string) string {
	if b, ok := s3Buckets_.Get(bucket); ok && b.Owner == awsServiceAccountID {
		return bucket
	}
	if !s3Buckets_.Update(bucket, func(b *S3Bucket) { b.Owner = awsServiceAccountID }) {
		s3Buckets_.Put(bucket, S3Bucket{
			Name:         bucket,
			CreationDate: time.Now().UTC().Format(time.RFC3339),
			Owner:        awsServiceAccountID,
		})
	}
	return bucket
}

// s3BucketOwnedElsewhere reports whether bucket exists in an account other
// than the caller's.
func s3BucketOwnedElsewhere(bucket string) bool {
	b, ok := s3Buckets_.Get(bucket)
	return ok && b.Owner != ""
}

// s3RefuseForeignBucket answers AccessDenied for a request against a bucket
// another account owns, unless the bucket owner signed it. No bucket policy
// grants the caller's account anything on a service-owned bucket, so S3
// refuses every operation but CreateBucket, which reports the name taken.
func s3RefuseForeignBucket(w http.ResponseWriter, r *http.Request, op string) bool {
	if op == "CreateBucket" || !s3BucketOwnedElsewhere(sim.PathParam(r, "bucket")) {
		return false
	}
	if iamAccessKeyIDFromRequest(r) == awsServiceCredential.accessKeyID {
		return false
	}
	S3ErrorXML(w, "AccessDenied", "Access Denied",
		strings.TrimPrefix(r.URL.Path, "/"), sim.RequestID(r.Context()), http.StatusForbidden)
	return true
}

var (
	errS3NoSuchBucket       = errors.New("the specified bucket does not exist")
	errS3PreconditionFailed = errors.New("at least one of the pre-conditions you specified did not hold")
)

// s3ObjectWriters serializes the writes to one object: S3 evaluates a
// conditional write's If-Match or If-None-Match and applies the write as one
// step, so of two writers that each require the version they read, exactly
// one succeeds.
var s3ObjectWriters = sim.NewKeyedLocks()

// s3ListLimit is the most keys one page of a listing holds; a larger max-keys
// is cut to it.
const s3ListLimit = 1000

// s3ListPage lists one page of a bucket: the objects under prefix after
// marker, with the keys that continue past prefix to delimiter rolled up into
// common prefixes, at most maxKeys entries of both kinds. It returns the
// cursor the next page resumes from when the page is truncated.
func s3ListPage(bucket, prefix, delimiter, marker string, maxKeys int) (contents []s3ObjectInfo, prefixes []s3CommonPrefix, truncated bool, next string) {
	bucketPrefix := bucket + "/"
	entries := blobstore.RollUp(s3Objects.ListPrefix(bucketPrefix+prefix),
		func(row sim.Keyed[S3Object]) string { return row.ID[len(bucketPrefix):] }, nil, prefix, delimiter)
	page, truncated, next := blobstore.PageAfter(entries, marker, min(maxKeys, s3ListLimit))
	contents = []s3ObjectInfo{}
	for _, entry := range page {
		if entry.Prefix {
			prefixes = append(prefixes, s3CommonPrefix{Prefix: entry.Key})
			continue
		}
		obj := entry.Item.Item
		contents = append(contents, s3ObjectInfo{
			Key:          entry.Key,
			LastModified: obj.LastModified.UTC().Format(time.RFC3339),
			ETag:         obj.ETag,
			Size:         obj.Size,
			StorageClass: obj.storageClassOf(),
		})
	}
	return contents, prefixes, truncated, next
}

// s3WriteCondition is the condition a write's If-Match and If-None-Match
// state on the object it replaces. S3 evaluates no date condition on a write.
func s3WriteCondition(h http.Header) func(existing S3Object, exists bool) bool {
	conditional := http.Header{}
	for _, name := range []string{"If-Match", "If-None-Match"} {
		if value := h.Get(name); value != "" {
			conditional.Set(name, value)
		}
	}
	return func(existing S3Object, exists bool) bool {
		return blobstore.EvaluateHTTP(conditional, blobstore.Validators{ETag: existing.ETag, Exists: exists},
			blobstore.Create) == blobstore.Proceed
	}
}

// s3PutObjectIf stores what body yields under bucket/key, with the Object
// Lock settings lock, when condition, given the object as it stands, holds; a
// nil condition always does. It fails with errS3NoSuchBucket or
// errS3PreconditionFailed.
func s3PutObjectIf(q *s3Requester, bucket, key string, body io.Reader, contentType string, metadata map[string]string,
	system s3SystemMetadata, storageClass string, lock s3ObjectLock, condition func(existing S3Object, exists bool) bool,
	checksum *s3ObjectChecksum, sse s3SSE, acl []byte,
) (S3Object, error) {
	if _, ok := s3Buckets_.Get(bucket); !ok {
		return S3Object{}, fmt.Errorf("bucket %q: %w", bucket, errS3NoSuchBucket)
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	storeKey := s3ObjectKey(bucket, key)
	ref, digests, err := s3Bodies.WriteFrom(body)
	if err != nil {
		return S3Object{}, fmt.Errorf("store %s: %w", storeKey, err)
	}
	etag := `"` + digests.MD5Hex() + `"`
	release := s3ObjectWriters.Lock(storeKey)
	if condition != nil {
		existing, exists := s3Objects.Get(storeKey)
		if !condition(existing, exists) {
			release()
			return S3Object{}, errors.Join(errS3PreconditionFailed, s3Bodies.Remove(ref))
		}
	}
	stored := S3Object{
		Key:          storeKey,
		ContentType:  contentType,
		ETag:         etag,
		LastModified: time.Now(),
		Metadata:     metadata,
		System:       system,
		StorageClass: storageClass,
		ACL:          acl,
	}
	lock.apply(&stored)
	sse.apply(&stored)
	if checksum != nil {
		stored.Checksum = *checksum
	}
	obj, err := s3StoreObject(stored, ref, digests)
	release()
	if err != nil {
		return S3Object{}, err
	}
	s3FireObjectNotifications(q, bucket, key, "ObjectCreated:Put", etag, obj.Size, s3VersionLabel(obj.VersionID))
	return obj, nil
}

// s3IsBucketARN reports whether arn names a bucket, arn:<partition>:s3:::<bucket>,
// rather than an access point, an Access Grants instance or another resource
// of the s3 service.
func s3IsBucketARN(arn string) bool {
	_, ok := awsBareARNResource(arn, "s3")
	return ok
}

// s3BucketARN returns the bucket's ARN; S3 bucket ARNs are global (arn:aws:s3:::bucket-name).
func s3BucketARN(bucket string) string {
	return awsARNOf("s3", "", "", bucket)
}

func registerS3(srv *sim.Server) {
	s3ReplicationServer = srv
	// Object-level ops are CloudTrail DATA events (excluded from LookupEvents);
	// bucket-level ops (ListBuckets, CreateBucket, …) are management events.
	cloudTrailDeclareDataEvents("s3.amazonaws.com",
		"GetObject", "PutObject", "DeleteObject", "HeadObject", "CopyObject",
		"DeleteObjects", "GetObjectTagging", "PutObjectTagging", "DeleteObjectTagging",
		"ListParts", "UploadPart", "CreateMultipartUpload", "CompleteMultipartUpload",
		"AbortMultipartUpload")
	s3Buckets_ = sim.MakeStore[S3Bucket](srv.DB(), "s3_buckets")
	s3Objects = sim.MakeStore[S3Object](srv.DB(), "s3_objects")
	s3ObjectVersions = sim.MakeStore[s3ObjectVersion](srv.DB(), "s3_object_versions")
	s3ObjectAnnotations = sim.MakeStore[s3Annotation](srv.DB(), "s3_object_annotations")
	s3RekeyObjectAnnotations()
	s3BucketConfigs = sim.MakeStore[S3BucketConfig](srv.DB(), "s3_bucket_configs")
	s3MultipartUploads = sim.MakeStore[S3MultipartUpload](srv.DB(), "s3_multipart_uploads")
	s3ObjectTags = sim.MakeStore[map[string]string](srv.DB(), "s3_object_tags")
	s3MetadataConfigs = sim.MakeStore[s3MetadataConfig](srv.DB(), "s3_metadata_configs")
	s3MetadataTableConfigs = sim.MakeStore[s3MetadataTableConfig](srv.DB(), "s3_metadata_table_configs")
	s3AbacStatus = sim.MakeStore[string](srv.DB(), "s3_abac_status")
	s3OpenBodies(srv)
	registerS3Lifecycle(srv)
	startS3ReplicationMetricsPublisher(srv)

	mux := srv

	// S3 serves path-style URLs at the endpoint root: GET / is ListBuckets, and PUT,
	// HEAD, DELETE and GET address /{bucket} and /{bucket}/{key...}. POST / belongs
	// to the JSON and Query dispatcher in main.go, and S3 has no POST-at-root
	// operation. Other REST services mount under API-version prefixes, and ServeMux
	// prefers literal segments, so `PUT /2015-03-31/functions/...` reaches Lambda; a
	// bucket named after one of those literals is a known collision.
	s3BucketResource := cloudTrailRESTResource("AWS::S3::Bucket", "bucket")
	s3ObjectResourceOrBucket := cloudTrailRESTResource("AWS::S3::Object", "key", "bucket")
	// "/{bucket}/" carries no key and is the bucket itself, so it is recorded
	// as a bucket rather than as an object with an empty name.
	s3ObjectResource := func(r *http.Request, body []byte) []CloudTrailResource {
		if s3PathIsBucketOnly(r) {
			return s3BucketResource(r, body)
		}
		return s3ObjectResourceOrBucket(r, body)
	}
	staticOp := func(name string) func(*http.Request, []byte) string {
		return func(*http.Request, []byte) string { return name }
	}
	mux.HandleFunc("GET /{$}", cloudTrailRecordedREST("ListBuckets", "s3.amazonaws.com", nil, s3Enforced(staticOp("ListBuckets"), handleS3ListBuckets)))
	mux.HandleFunc("PUT /{bucket}", cloudTrailRecordedRESTDynamic(s3BucketOperationName, "s3.amazonaws.com", s3BucketResource, s3Enforced(s3BucketOperationName, handleS3PutBucketDispatch)))
	mux.HandleFunc("DELETE /{bucket}", cloudTrailRecordedRESTDynamic(s3BucketOperationName, "s3.amazonaws.com", s3BucketResource, s3Enforced(s3BucketOperationName, handleS3DeleteBucketDispatch)))
	mux.HandleFunc("GET /{bucket}", cloudTrailRecordedRESTDynamic(s3BucketOperationName, "s3.amazonaws.com", s3BucketResource, s3Enforced(s3BucketOperationName, handleS3GetOrHeadBucket)))
	mux.HandleFunc("PUT /{bucket}/{key...}", cloudTrailRecordedRESTDynamic(s3ObjectOperationName, "s3.amazonaws.com", s3ObjectResource, s3Enforced(s3ObjectOperationName, handleS3PutObjectDispatch)))
	mux.HandleFunc("GET /{bucket}/{key...}", cloudTrailRecordedRESTDynamic(s3ObjectOperationName, "s3.amazonaws.com", s3ObjectResource, s3Enforced(s3ObjectOperationName, handleS3GetOrHeadObjectDispatch)))
	mux.HandleFunc("DELETE /{bucket}/{key...}", cloudTrailRecordedRESTDynamic(s3ObjectOperationName, "s3.amazonaws.com", s3ObjectResource, s3Enforced(s3ObjectOperationName, handleS3DeleteObjectDispatch)))
	// Route S3's POST subresources here; otherwise the catch-all `POST /` reads them
	// as awsQuery and answers MissingAction.
	mux.HandleFunc("POST /{bucket}/{key...}", cloudTrailRecordedRESTDynamic(s3ObjectOperationName, "s3.amazonaws.com", s3ObjectResource, s3Enforced(s3ObjectOperationName, handleS3PostObjectDispatch)))
	mux.HandleFunc("POST /{bucket}", cloudTrailRecordedRESTDynamic(s3BucketOperationName, "s3.amazonaws.com", s3BucketResource, s3Enforced(s3BucketOperationName, handleS3PostBucketDispatch)))
	// Register no HEAD routes: ServeMux sends HEAD to the matching GET handler, and
	// HEAD patterns beside the literal routes (`GET /health`) conflict. The GET
	// handlers dispatch HEAD by method.
}

// s3Enforced applies call-time IAM enforcement to an S3 REST handler. The IAM
// action is "s3:" + the request's S3 operation name; the resource is the
// bucket/object ARN. A signed caller is held to its own policies and the
// bucket policy; an unsigned one is the anonymous principal, which only the
// bucket's grants to everyone authorize (s3RefuseAnonymous).
func s3Enforced(opName func(*http.Request, []byte) string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Amazon S3 names a request by x-amz-request-id and x-amz-id-2, not
		// x-amzn-RequestId.
		w.Header().Del("x-amzn-RequestId")
		w.Header().Set("x-amz-request-id", sim.RequestID(r.Context()))
		r = s3WithHostID(w, r)
		// Authenticate first. A request with no credential is anonymous, and only what
		// its bucket grants everyone authorizes it; an invalid signature is refused. S3
		// clients declare the payload hash in x-amz-content-sha256, so the body is never
		// buffered here.
		result, serr := sigv4VerifyS3(r, nil)
		if serr != nil {
			sigv4WriteS3Error(w, r, serr)
			return
		}
		op := opName(r, nil)
		if s3RefuseForeignBucket(w, r, op) {
			return
		}
		if result == sigv4NoCredential {
			if op == "" {
				s3WriteAnonymousDeny(w, r)
				return
			}
			var refused bool
			if r, refused = s3RefuseAnonymous(w, r, op, s3AuthorizationTargets(r, op, []string{s3RequestResourceARN(r)})); refused {
				return
			}
			h(w, r)
			return
		}
		if op != "" {
			// A request signed with a session credential is authorized by that
			// session first: it opens one directory bucket, in one mode, until
			// it expires.
			if s3EnforceExpressSession(w, r, op, sim.PathParam(r, "bucket")) {
				return
			}
			// An access point narrows what can be done through it, whatever
			// the caller's own policies allow on the bucket behind it.
			if s3EnforceAccessPointScope(w, r, op) {
				return
			}
			var refused []s3ObjectIdentifier
			for _, target := range s3AuthorizationTargets(r, op, []string{s3RequestResourceARN(r)}) {
				if target.entry != nil {
					if allowed, _, registered := iamAuthorizeWithContext(r, target.action, target.resource, target.context); registered && !allowed {
						refused = append(refused, *target.entry)
					}
					continue
				}
				if !iamEnforceREST(w, r, target, s3WriteIAMDeny) {
					return
				}
			}
			if len(refused) > 0 {
				r = r.WithContext(context.WithValue(r.Context(), s3RefusedEntriesKey{}, refused))
			}
		}
		h(w, r)
	}
}

func s3RequestResourceARN(r *http.Request) string {
	bucket := sim.PathParam(r, "bucket")
	if bucket == "" {
		return "*"
	}
	if key := sim.PathParam(r, "key"); key != "" {
		return awsARNOf("s3", "", "", bucket+"/"+key)
	}
	return awsARNOf("s3", "", "", bucket)
}

func s3WriteIAMDeny(w http.ResponseWriter, r *http.Request, d iamDenial) {
	message := d.message()
	if d.Policy == iamIdentityBasedPolicy && !d.Explicit {
		message = d.head() +
			" because no identity-based policy or resource-based policy allows the " + d.Action + " action"
	}
	S3ErrorXML(w, "AccessDenied", message, strings.TrimPrefix(r.URL.Path, "/"), sim.NewUUID(), http.StatusForbidden)
}

func s3BucketOperationName(r *http.Request, _ []byte) string {
	// A read addressed to an Object Lambda access point arrives on the access
	// point's own host with the object key as the whole path, so it matches the
	// bucket route even though the operation is GetObject.
	if _, ok := s3ObjectLambdaHostAccessPoint(r.Host); ok &&
		(r.Method == http.MethodGet || r.Method == http.MethodHead) {
		return "GetObject"
	}
	q := r.URL.Query()
	switch r.Method {
	case http.MethodHead:
		return "HeadBucket"
	case http.MethodPut:
		if q.Has("object-lock") {
			// The Object Lock configuration's API operation name has no
			// "Bucket" infix (PutObjectLockConfiguration), unlike the
			// generic PutBucket<Subresource> family.
			return "PutObjectLockConfiguration"
		}
		switch {
		case q.Has("metadataInventoryTable"):
			return "UpdateBucketMetadataInventoryTableConfiguration"
		case q.Has("metadataJournalTable"):
			return "UpdateBucketMetadataJournalTableConfiguration"
		case q.Has("metadataAnnotationTable"):
			return "UpdateBucketMetadataAnnotationTableConfiguration"
		case q.Has("abac"):
			return "PutBucketAbac"
		}
		if name, _, ok := firstBucketSubresource(q); ok {
			return "PutBucket" + s3SubresourceOperationSuffix(name)
		}
		return "CreateBucket"
	case http.MethodDelete:
		switch {
		case q.Has("metadataConfiguration"):
			return "DeleteBucketMetadataConfiguration"
		case q.Has("metadataTable"):
			return "DeleteBucketMetadataTableConfiguration"
		}
		if name, _, ok := firstBucketSubresource(q); ok {
			return "DeleteBucket" + s3SubresourceOperationSuffix(name)
		}
		return "DeleteBucket"
	case http.MethodPost:
		if q.Has("delete") {
			return "DeleteObjects"
		}
		if q.Has("metadataConfiguration") {
			return "CreateBucketMetadataConfiguration"
		}
		if q.Has("metadataTable") {
			return "CreateBucketMetadataTableConfiguration"
		}
	case http.MethodGet:
		switch {
		case q.Has("session"):
			return "CreateSession"
		case q.Has("metadataConfiguration"):
			return "GetBucketMetadataConfiguration"
		case q.Has("metadataTable"):
			return "GetBucketMetadataTableConfiguration"
		case q.Has("abac"):
			return "GetBucketAbac"
		case q.Has("policy"):
			return "GetBucketPolicy"
		case q.Has("uploads"):
			return "ListMultipartUploads"
		case q.Has("versions"):
			return "ListObjectVersions"
		case q.Has("location"):
			return "GetBucketLocation"
		case q.Has("policyStatus"):
			return "GetBucketPolicyStatus"
		case q.Has("intelligent-tiering"):
			if q.Get("id") != "" {
				return "GetBucketIntelligentTieringConfiguration"
			}
			return "ListBucketIntelligentTieringConfigurations"
		case q.Has("inventory"):
			if q.Get("id") != "" {
				return "GetBucketInventoryConfiguration"
			}
			return "ListBucketInventoryConfigurations"
		case q.Has("analytics"):
			if q.Get("id") != "" {
				return "GetBucketAnalyticsConfiguration"
			}
			return "ListBucketAnalyticsConfigurations"
		case q.Has("metrics"):
			if q.Get("id") != "" {
				return "GetBucketMetricsConfiguration"
			}
			return "ListBucketMetricsConfigurations"
		case q.Has("object-lock"):
			// GetObjectLockConfiguration — no "Bucket" infix, unlike the
			// generic GetBucket<Subresource> family.
			return "GetObjectLockConfiguration"
		}
		if name, _, ok := firstBucketSubresource(q); ok {
			return "GetBucket" + s3SubresourceOperationSuffix(name)
		}
		// The legacy V1 list (ListObjects) is selected by the absence of
		// `list-type=2`; ListObjectsV2 sets it. Both share GET /{bucket}
		// with no subresource selector.
		if q.Get("list-type") == "2" {
			return "ListObjectsV2"
		}
		return "ListObjects"
	}
	return ""
}

// s3PathIsBucketOnly reports a path-style request that names a bucket and no
// key: "/{bucket}/". ServeMux routes it to "/{bucket}/{key...}" with an empty
// key, because "/{bucket}" does not match a trailing slash and a "{$}" pattern
// collides with another service's fixed "/v2/" prefix. S3 treats both forms as
// the bucket, and clients send either (aws-sdk-go-v2 1.47 adds the trailing
// slash on CreateBucket).
func s3PathIsBucketOnly(r *http.Request) bool {
	path := strings.TrimPrefix(r.URL.Path, "/")
	return strings.HasSuffix(path, "/") && strings.Count(path, "/") == 1
}

func s3ObjectOperationName(r *http.Request, body []byte) string {
	if s3PathIsBucketOnly(r) {
		return s3BucketOperationName(r, body)
	}
	q := r.URL.Query()
	switch r.Method {
	case http.MethodHead:
		return "HeadObject"
	case http.MethodPut:
		switch {
		case q.Has("renameObject"):
			return "RenameObject"
		case q.Has("encryption"):
			// Object-level ?encryption is UpdateObjectEncryption (the
			// bucket-level ?encryption op is PutBucketEncryption, routed
			// by s3BucketOperationName on the no-key path).
			return "UpdateObjectEncryption"
		case r.Header.Get("x-amz-copy-source") != "" && q.Has("uploadId") && q.Has("partNumber"):
			return "UploadPartCopy"
		case r.Header.Get("x-amz-copy-source") != "":
			return "CopyObject"
		case q.Has("uploadId") && q.Has("partNumber"):
			return "UploadPart"
		case q.Has("annotation"):
			return "PutObjectAnnotation"
		case q.Has("tagging"):
			return "PutObjectTagging"
		case q.Has("acl"):
			return "PutObjectAcl"
		case q.Has("legal-hold"):
			return "PutObjectLegalHold"
		case q.Has("retention"):
			return "PutObjectRetention"
		default:
			return "PutObject"
		}
	case http.MethodGet:
		switch {
		case q.Has("uploadId"):
			return "ListParts"
		case q.Has("annotation"):
			// The annotation subresource resolves to the single-annotation
			// read when AnnotationName names one, and to the list otherwise.
			if q.Get("annotationName") != "" {
				return "GetObjectAnnotation"
			}
			return "ListObjectAnnotations"
		case q.Has("tagging"):
			return "GetObjectTagging"
		case q.Has("acl"):
			return "GetObjectAcl"
		case q.Has("attributes"):
			return "GetObjectAttributes"
		case q.Has("legal-hold"):
			return "GetObjectLegalHold"
		case q.Has("retention"):
			return "GetObjectRetention"
		case q.Has("torrent"):
			return "GetObjectTorrent"
		default:
			return "GetObject"
		}
	case http.MethodPost:
		switch {
		case q.Has("uploads"):
			return "CreateMultipartUpload"
		case q.Has("uploadId"):
			return "CompleteMultipartUpload"
		case q.Has("restore"):
			return "RestoreObject"
		case q.Has("select"):
			return "SelectObjectContent"
		}
	case http.MethodDelete:
		switch {
		case q.Has("uploadId"):
			return "AbortMultipartUpload"
		case q.Has("annotation"):
			return "DeleteObjectAnnotation"
		case q.Has("tagging"):
			return "DeleteObjectTagging"
		default:
			return "DeleteObject"
		}
	}
	return ""
}

func s3SubresourceOperationSuffix(name string) string {
	switch name {
	case "acl":
		return "Acl"
	case "cors":
		return "Cors"
	case "lifecycle":
		return "LifecycleConfiguration"
	case "policy":
		return "Policy"
	case "versioning":
		return "Versioning"
	case "website":
		return "Website"
	case "logging":
		return "Logging"
	case "requestPayment":
		return "RequestPayment"
	case "accelerate":
		return "AccelerateConfiguration"
	case "replication":
		return "Replication"
	case "encryption":
		return "Encryption"
	case "tagging":
		return "Tagging"
	case "notification":
		return "NotificationConfiguration"
	case "publicAccessBlock":
		return "PublicAccessBlock"
	case "object-lock":
		return "ObjectLockConfiguration"
	case "ownershipControls":
		return "OwnershipControls"
	case "intelligent-tiering":
		return "IntelligentTieringConfiguration"
	case "inventory":
		return "InventoryConfiguration"
	case "analytics":
		return "AnalyticsConfiguration"
	case "metrics":
		return "MetricsConfiguration"
	}
	return ""
}

// handleS3GetOrHeadBucket dispatches `HEAD /{bucket}` to HeadBucket
// (metadata-only existence check) and otherwise runs the GET-flavor
// sub-resource dispatch in handleS3GetBucket.
func handleS3GetOrHeadBucket(w http.ResponseWriter, r *http.Request) {
	if s3ServeObjectLambdaRead(w, r) {
		return
	}
	if r.Method == http.MethodHead {
		handleS3HeadBucket(w, r)
		return
	}
	handleS3GetBucket(w, r)
}

// handleS3GetOrHeadObject dispatches `HEAD /{bucket}/{key...}` to
// HeadObject (headers-only) and otherwise runs the full GetObject.
func handleS3GetOrHeadObject(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodHead {
		handleS3HeadObject(w, r)
		return
	}
	handleS3GetObject(w, r)
}

func handleS3ListBuckets(w http.ResponseWriter, r *http.Request) {
	if s3ServeListDirectoryBuckets(w, r) {
		return
	}
	// A directory bucket is returned by ListDirectoryBuckets and not by this
	// listing, which is what separates the two surfaces.
	caller := iamRequestAccount(r)
	q := r.URL.Query()
	// A request naming any of the four parameters is paginated: it pages at
	// max-buckets, 10,000 by default, and each bucket carries its Region.
	paginated := q.Has("max-buckets") || q.Has("prefix") || q.Has("bucket-region") || q.Has("continuation-token")
	pageSize := 10000
	if v := q.Get("max-buckets"); q.Has("max-buckets") {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 10000 {
			S3ErrorXML(w, "InvalidArgument", "max-buckets must be an integer between 1 and 10000", "/", sim.RequestID(r.Context()), http.StatusBadRequest)
			return
		}
		pageSize = n
	}
	after := ""
	if tok := q.Get("continuation-token"); tok != "" {
		raw, err := base64.RawURLEncoding.DecodeString(tok)
		if err != nil {
			S3ErrorXML(w, "InvalidArgument", "The continuation token provided is incorrect", "/", sim.RequestID(r.Context()), http.StatusBadRequest)
			return
		}
		after = string(raw)
	}
	prefix, region := q.Get("prefix"), q.Get("bucket-region")
	buckets := []S3Bucket{}
	for _, b := range s3Buckets_.List() {
		if b.DirectoryZone != "" || s3BucketOwner(b) != caller {
			continue
		}
		if !strings.HasPrefix(b.Name, prefix) || (region != "" && region != awsRegion()) || b.Name <= after && after != "" {
			continue
		}
		if paginated {
			b.BucketRegion = awsRegion()
		}
		buckets = append(buckets, b)
	}
	sort.Slice(buckets, func(i, j int) bool { return buckets[i].Name < buckets[j].Name })

	result := s3ListAllMyBucketsResult{
		Xmlns: "http://s3.amazonaws.com/doc/2006-03-01/",
		Owner: s3Owner{
			ID:          caller,
			DisplayName: "simulator",
		},
		Prefix: prefix,
	}
	if paginated && len(buckets) > pageSize {
		buckets = buckets[:pageSize]
		result.ContinuationToken = base64.RawURLEncoding.EncodeToString([]byte(buckets[pageSize-1].Name))
	}
	result.Buckets = s3Buckets{Bucket: buckets}

	WriteXML(w, http.StatusOK, result)
}

func handleS3CreateBucket(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	if bucket == "" {
		S3ErrorXML(w, "InvalidBucketName", "Bucket name is required", "/", sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}

	caller := iamRequestAccount(r)
	if existing, exists := s3Buckets_.Get(bucket); exists {
		if s3BucketOwner(existing) != caller {
			S3ErrorXML(w, "BucketAlreadyExists",
				"The requested bucket name is not available. The bucket namespace is shared by all users of the system. Please select a different name and try again.",
				bucket, sim.RequestID(r.Context()), http.StatusConflict)
			return
		}
		// "Amazon S3 returns this error in all Amazon Web Services Regions
		// except in the North Virginia Region", the Region the request is sent
		// to, where a repeat by the owner answers 200 and resets the ACLs.
		if s3RequestRegion(r) == "us-east-1" {
			s3ResetBucketACL(bucket)
			w.Header().Set("Location", "/"+bucket)
			w.WriteHeader(http.StatusOK)
			return
		}
		S3ErrorXML(w, "BucketAlreadyOwnedByYou",
			"Your previous request to create the named bucket succeeded and you already own it.",
			bucket, sim.RequestID(r.Context()), http.StatusConflict)
		return
	}

	b := S3Bucket{
		Name:         bucket,
		CreationDate: time.Now().UTC().Format(time.RFC3339),
	}
	if caller != awsAccountID() {
		b.Owner = caller
	}
	var createConfig struct {
		Tags []struct {
			Key   string `xml:"Key"`
			Value string `xml:"Value"`
		} `xml:"Tags>Tag"`
		Location struct {
			Type string `xml:"Type"`
			Name string `xml:"Name"`
		} `xml:"Location"`
		Bucket struct {
			Type           string `xml:"Type"`
			DataRedundancy string `xml:"DataRedundancy"`
		} `xml:"Bucket"`
	}
	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		S3ErrorXML(w, "IncompleteBody", "The request body could not be read",
			bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	if len(bytes.TrimSpace(bodyBytes)) > 0 {
		if err := xml.Unmarshal(bodyBytes, &createConfig); err != nil {
			S3ErrorXML(w, "MalformedXML", "The XML you provided was not well-formed",
				bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
			return
		}
	}
	if createConfig.Bucket.Type != "Directory" && !s3ValidGeneralPurposeBucketName(bucket) {
		S3ErrorXML(w, "InvalidBucketName", "The specified bucket is not valid.",
			bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	if createConfig.Bucket.Type == "Directory" {
		if !s3ApplyDirectoryBucketConfiguration(w, r, &b, createConfig.Location.Type,
			createConfig.Location.Name, createConfig.Bucket.DataRedundancy) {
			return
		}
	}
	ownership := cmp.Or(r.Header.Get("x-amz-object-ownership"), s3DefaultObjectOwnership)
	var acl []byte
	if r.Header.Get("x-amz-acl") != "" || len(s3HeaderGrants(r)) > 0 {
		var ok bool
		if acl, ok = s3RequestACL(w, r, nil); !ok {
			return
		}
		if ownership == "BucketOwnerEnforced" && !s3OwnerOnlyACL(acl) {
			s3InvalidBucketACLWithOwnership(w, r, bucket)
			return
		}
		if s3ACLIsPublic(acl) {
			S3ErrorXML(w, "AccessDenied", "Access Denied", bucket, sim.RequestID(r.Context()), http.StatusForbidden)
			return
		}
	}
	s3Buckets_.Put(bucket, b)
	if createConfig.Bucket.Type != "Directory" {
		s3ApplyNewBucketDefaults(bucket, ownership)
	}
	if acl != nil {
		s3PutBucketConfig(bucket, "acl", acl)
	}
	if strings.EqualFold(r.Header.Get("x-amz-bucket-object-lock-enabled"), "true") {
		s3EnableObjectLockAtCreate(bucket)
	}
	if len(createConfig.Tags) > 0 {
		var body strings.Builder
		body.WriteString(`<Tagging xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><TagSet>`)
		sort.Slice(createConfig.Tags, func(i, j int) bool {
			return createConfig.Tags[i].Key < createConfig.Tags[j].Key
		})
		for _, tag := range createConfig.Tags {
			fmt.Fprintf(&body, "<Tag><Key>%s</Key><Value>%s</Value></Tag>",
				xmlEscape(tag.Key), xmlEscape(tag.Value))
		}
		body.WriteString(`</TagSet></Tagging>`)
		configKey := s3BucketConfigKeyID(bucket, "tagging", "")
		s3BucketConfigs.Put(configKey, S3BucketConfig{
			Key: configKey, Bucket: bucket, Subresource: "tagging",
			Body: []byte(body.String()), ContentType: "application/xml",
		})
	}

	w.Header().Set("Location", "/"+bucket)
	w.WriteHeader(http.StatusOK)
}

func handleS3HeadBucket(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")

	if _, ok := s3Buckets_.Get(bucket); !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}

	// HeadBucket answers with the bucket's Region — the header a client that
	// reached the wrong regional endpoint reads to learn where the bucket is.
	w.Header().Set("x-amz-bucket-region", awsRegion())
	w.WriteHeader(http.StatusOK)
}

func handleS3DeleteBucket(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")

	if _, ok := s3Buckets_.Get(bucket); !ok {
		S3ErrorXML(w, "NoSuchBucket", "The specified bucket does not exist",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}

	// A bucket holding any version or delete marker is not empty.
	if len(s3Objects.ListPrefix(bucket+"/")) > 0 || s3BucketHoldsVersions(bucket) {
		S3ErrorXML(w, "BucketNotEmpty", "The bucket you tried to delete is not empty",
			bucket, sim.RequestID(r.Context()), http.StatusConflict)
		return
	}

	s3Buckets_.Delete(bucket)
	for _, config := range s3BucketConfigs.Filter(func(config S3BucketConfig) bool {
		return config.Bucket == bucket
	}) {
		s3BucketConfigs.Delete(config.Key)
	}
	for _, upload := range s3MultipartUploads.Filter(func(upload S3MultipartUpload) bool {
		return upload.Bucket == bucket
	}) {
		s3DeleteUpload(upload.UploadID)
	}
	s3MetadataConfigs.Delete(bucket)
	s3MetadataTableConfigs.Delete(bucket)
	s3AbacStatus.Delete(bucket)
	for _, row := range s3ObjectAnnotations.ListPrefix(bucket + "/") {
		s3ObjectAnnotations.Delete(row.ID)
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleS3GetBucket dispatches GET /{bucket} on the subresource query parameter
// (`?policy`, `?versioning`), or lists objects when there is none.
func handleS3GetBucket(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")

	if _, ok := s3Buckets_.Get(bucket); !ok {
		S3ErrorXML(w, "NoSuchBucket", "The specified bucket does not exist",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}

	// S3 selects the action by the key's presence, empty or not, so test with Has.
	q := r.URL.Query()
	switch {
	case q.Has("session"):
		handleS3CreateSession(w, r)
		return
	case q.Has("metadataConfiguration"):
		handleS3GetBucketMetadataConfiguration(w, r)
		return
	case q.Has("metadataTable"):
		handleS3GetBucketMetadataTableConfiguration(w, r)
		return
	case q.Has("abac"):
		handleS3GetBucketAbac(w, r)
		return
	case q.Has("policy"):
		emitStoredOr404(w, r, bucket, "policy", "NoSuchBucketPolicy", "The bucket policy does not exist")
		return
	case q.Has("uploads"):
		handleS3ListMultipartUploads(w, r)
		return
	case q.Has("versions"):
		handleS3ListObjectVersions(w, r)
		return
	case q.Has("versioning"):
		emitStoredOrEmptyXML(w, bucket, "versioning", "VersioningConfiguration")
		return
	case q.Has("accelerate"):
		emitStoredOrEmptyXML(w, bucket, "accelerate", "AccelerateConfiguration")
		return
	case q.Has("logging"):
		emitStoredOrEmptyXML(w, bucket, "logging", "BucketLoggingStatus")
		return
	case q.Has("location"):
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/">` + awsRegion() + `</LocationConstraint>`))
		return
	case q.Has("lifecycle"):
		emitStoredOr404(w, r, bucket, "lifecycle", "NoSuchLifecycleConfiguration", "The lifecycle configuration does not exist")
		return
	case q.Has("cors"):
		emitStoredOr404(w, r, bucket, "cors", "NoSuchCORSConfiguration", "The CORS configuration does not exist")
		return
	case q.Has("website"):
		emitStoredOr404(w, r, bucket, "website", "NoSuchWebsiteConfiguration", "The website configuration does not exist")
		return
	case q.Has("replication"):
		emitStoredOr404(w, r, bucket, "replication", "ReplicationConfigurationNotFoundError", "The replication configuration was not found")
		return
	case q.Has("encryption"):
		emitStoredOr404(w, r, bucket, "encryption", "ServerSideEncryptionConfigurationNotFoundError", "The server side encryption configuration was not found")
		return
	case q.Has("tagging"):
		emitStoredOr404(w, r, bucket, "tagging", "NoSuchTagSet", "The TagSet does not exist")
		return
	case q.Has("policyStatus"):
		policy, _, _, ok := getStoredBucketSubresource(bucket, "policy")
		if !ok {
			S3ErrorXML(w, "NoSuchBucketPolicy", "The bucket policy does not exist",
				bucket, sim.RequestID(r.Context()), http.StatusNotFound)
			return
		}
		isPublic := s3PolicyIsPublic(string(policy))
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w,
			`<?xml version="1.0" encoding="UTF-8"?><PolicyStatus xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><IsPublic>%t</IsPublic></PolicyStatus>`,
			isPublic)
		return
	case q.Has("publicAccessBlock"):
		emitStoredOr404(w, r, bucket, "publicAccessBlock", "NoSuchPublicAccessBlockConfiguration", "The public access block configuration was not found")
		return
	case q.Has("object-lock"):
		emitStoredOr404(w, r, bucket, "object-lock", "ObjectLockConfigurationNotFoundError", "Object Lock configuration does not exist for this bucket")
		return
	case q.Has("ownershipControls"):
		emitStoredOr404(w, r, bucket, "ownershipControls", "OwnershipControlsNotFoundError", "The bucket ownership controls were not found")
		return
	case q.Has("intelligent-tiering"):
		if id := q.Get("id"); id != "" {
			emitStoredIDOr404(w, r, bucket, "intelligent-tiering", id)
			return
		}
		emitBucketConfigurationList(w, bucket, "intelligent-tiering", "ListBucketIntelligentTieringConfigurationsOutput")
		return
	case q.Has("inventory"):
		if id := q.Get("id"); id != "" {
			emitStoredIDOr404(w, r, bucket, "inventory", id)
			return
		}
		emitBucketConfigurationList(w, bucket, "inventory", "ListInventoryConfigurationsResult")
		return
	case q.Has("analytics"):
		if id := q.Get("id"); id != "" {
			emitStoredIDOr404(w, r, bucket, "analytics", id)
			return
		}
		emitBucketConfigurationList(w, bucket, "analytics", "ListBucketAnalyticsConfigurationResult")
		return
	case q.Has("metrics"):
		if id := q.Get("id"); id != "" {
			emitStoredIDOr404(w, r, bucket, "metrics", id)
			return
		}
		emitBucketConfigurationList(w, bucket, "metrics", "ListMetricsConfigurationsResult")
		return
	case q.Has("requestPayment"):
		if body, ct, _, ok := getStoredBucketSubresource(bucket, "requestPayment"); ok {
			if ct == "" {
				ct = "application/xml"
			}
			w.Header().Set("Content-Type", ct)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><RequestPaymentConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Payer>BucketOwner</Payer></RequestPaymentConfiguration>`))
		return
	case q.Has("notification"):
		emitStoredOrEmptyXML(w, bucket, "notification", "NotificationConfiguration")
		return
	case q.Has("acl"):
		// GetBucketAcl returns the owner-only ACL even on a BucketOwnerEnforced bucket
		// (200, where PutBucketAcl answers 400).
		if body, ct, _, ok := getStoredBucketSubresource(bucket, "acl"); ok && !s3BucketOwnerEnforced(bucket) {
			if ct == "" {
				ct = "application/xml"
			}
			w.Header().Set("Content-Type", ct)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(body)
			return
		}
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?><AccessControlPolicy xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Owner><ID>` + awsAccountID() + `</ID><DisplayName>simulator</DisplayName></Owner><AccessControlList><Grant><Grantee xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="CanonicalUser"><ID>` + awsAccountID() + `</ID><DisplayName>simulator</DisplayName></Grantee><Permission>FULL_CONTROL</Permission></Grant></AccessControlList></AccessControlPolicy>`))
		return
	}

	// No sub-resource → list operation. ListObjectsV2 sets `list-type=2`;
	// the legacy V1 ListObjects omits it and carries a distinct response
	// shape (Marker / NextMarker instead of ContinuationToken).
	if r.URL.Query().Get("list-type") != "2" {
		handleS3ListObjectsV1(w, r, bucket)
		return
	}

	prefix := r.URL.Query().Get("prefix")
	delimiter := r.URL.Query().Get("delimiter")
	continuationToken := r.URL.Query().Get("continuation-token")
	startAfter := r.URL.Query().Get("start-after")
	maxKeysStr := r.URL.Query().Get("max-keys")
	maxKeys := 1000
	if maxKeysStr != "" {
		if _, err := fmt.Sscanf(maxKeysStr, "%d", &maxKeys); err != nil {
			maxKeys = 1000
		}
	}
	if maxKeys < 0 {
		maxKeys = 0
	}

	cursor := continuationToken
	if cursor == "" {
		cursor = startAfter
	}
	contents, commonPrefixes, isTruncated, nextContinuationToken := s3ListPage(bucket, prefix, delimiter, cursor, maxKeys)

	result := s3ListBucketResult{
		Xmlns:                 "http://s3.amazonaws.com/doc/2006-03-01/",
		Name:                  bucket,
		Prefix:                prefix,
		MaxKeys:               maxKeys,
		KeyCount:              len(contents) + len(commonPrefixes),
		IsTruncated:           isTruncated,
		Contents:              contents,
		CommonPrefixes:        commonPrefixes,
		ContinuationToken:     continuationToken,
		NextContinuationToken: nextContinuationToken,
		StartAfter:            startAfter,
	}

	WriteXML(w, http.StatusOK, result)
}

func handleS3PutObject(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	key := sim.PathParam(r, "key")

	if _, ok := s3Buckets_.Get(bucket); !ok {
		S3ErrorXML(w, "NoSuchBucket", "The specified bucket does not exist",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}

	// Conditional write (optimistic concurrency): If-None-Match: * fails if the
	// object already exists; If-Match: <etag> fails if the current ETag
	// differs. s3PutObjectIf evaluates it under the object's write lock.
	storageClass, err := s3RequestedStorageClass(r)
	if err != nil {
		S3ErrorXML(w, "InvalidStorageClass", "The storage class you specified is not valid",
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	condition := s3WriteCondition(r.Header)
	tags, ok := s3RequestedTags(w, r, key)
	if !ok {
		return
	}

	lock, ok := s3RequestedObjectLock(w, r, bucket)
	if !ok {
		return
	}
	if lock != (s3ObjectLock{}) && !s3HasIntegrityCheck(r.Header) {
		S3ErrorXML(w, "InvalidRequest", "Content-MD5 OR x-amz-checksum- HTTP header is required for Put Object requests with Object Lock parameters",
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	acl, ok := s3WriteRequestACL(w, r, bucket)
	if !ok {
		return
	}

	defer r.Body.Close()
	// AWS SDKs send aws-chunked framing for a non-seekable body (Content-Encoding:
	// aws-chunked, x-amz-content-sha256: STREAMING-*, or
	// x-amz-decoded-content-length); S3 unwraps it, and so must the simulator.
	bodyReader, err := s3UploadBody(r)
	if s3UploadBodyRefused(w, r, key, err) {
		return
	}
	contentType := r.Header.Get("Content-Type")

	metadata := s3RequestMetadata(r.Header)

	sse, refusal := s3RequestedEncryption(r, bucket, key)
	if refusal != nil {
		refusal.write(w, r, key)
		return
	}
	obj, err := s3PutObjectIf(s3RequesterOf(r), bucket, key, bodyReader, contentType, metadata, s3RequestSystemMetadata(r.Header), storageClass, lock, condition, &bodyReader.Result, sse, acl)
	if s3UploadBodyRefused(w, r, key, err) {
		return
	}
	switch {
	case errors.Is(err, errS3NoSuchBucket):
		S3ErrorXML(w, "NoSuchBucket", "The specified bucket does not exist",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	case errors.Is(err, errS3PreconditionFailed):
		S3ErrorXML(w, "PreconditionFailed", "At least one of the pre-conditions you specified did not hold",
			key, sim.RequestID(r.Context()), http.StatusPreconditionFailed)
		return
	case err != nil:
		S3ErrorXML(w, "InternalError", err.Error(), key, sim.RequestID(r.Context()), http.StatusInternalServerError)
		return
	}

	s3SetObjectTags(bucket, key, tags)
	s3ScheduleReplication(bucket, key, obj, tags)

	w.Header().Set("ETag", obj.ETag)
	if obj.Checksum.Algorithm != "" {
		w.Header().Set("x-amz-checksum-"+strings.ToLower(obj.Checksum.Algorithm), obj.Checksum.Value)
		w.Header().Set("x-amz-checksum-type", obj.Checksum.Type)
	}
	s3SetVersionHeader(w, bucket, obj.VersionID)
	s3SetExpirationHeader(w, obj)
	s3SetObjectEncryptionHeaders(w, obj)
	if sse.RequestContext != "" {
		w.Header().Set(s3SSEContextHeader, sse.RequestContext)
	}
	w.WriteHeader(http.StatusOK)
}

// s3RequestMetadata reads a write's x-amz-meta-* headers; S3 stores the keys
// in lowercase.
func s3RequestMetadata(h http.Header) map[string]string {
	metadata := map[string]string{}
	for name, values := range h {
		if lower := strings.ToLower(name); strings.HasPrefix(lower, "x-amz-meta-") && len(values) > 0 {
			metadata[strings.TrimPrefix(lower, "x-amz-meta-")] = values[0]
		}
	}
	return metadata
}

// s3RequestObjectTagging parses the x-amz-tagging header: URL-encoded
// key=value pairs, each key at most once.
func s3RequestObjectTagging(header string) (map[string]string, error) {
	if header == "" {
		return nil, nil
	}
	values, err := url.ParseQuery(header)
	if err != nil {
		return nil, err
	}
	tags := make(map[string]string, len(values))
	for key, list := range values {
		if key == "" || len(list) != 1 {
			return nil, fmt.Errorf("tag %q is empty or repeated", key)
		}
		tags[key] = list[0]
	}
	return tags, nil
}

func handleS3GetObject(w http.ResponseWriter, r *http.Request) {
	key := sim.PathParam(r, "key")
	version, ok := s3AddressedVersion(w, r)
	if !ok {
		return
	}
	if !version.Object.readable(time.Now().UTC()) {
		s3InvalidObjectState(w, r, key, version.Object)
		return
	}
	if refusal := s3RefuseReadEncryptionHeaders(r, version.Object); refusal != nil {
		refusal.write(w, r, key)
		return
	}
	if refusal := s3OpenDataKey(r, s3ObjectSSE(version.Object)); refusal != nil {
		refusal.write(w, r, key)
		return
	}
	s3ServeObject(w, r, version.Object, key)
}

func handleS3HeadObject(w http.ResponseWriter, r *http.Request) {
	version, ok := s3AddressedVersion(w, r)
	if !ok {
		return
	}
	if refusal := s3RefuseReadEncryptionHeaders(r, version.Object); refusal != nil {
		refusal.write(w, r, sim.PathParam(r, "key"))
		return
	}
	s3ServeObject(w, r, version.Object, sim.PathParam(r, "key"))
}

// s3RangeGrammar is the Range grammar GetObject and HeadObject accept.
var s3RangeGrammar = blobstore.RangeOpts{AllowSuffix: true, AllowOpenEnd: true, ClampEnd: true}

// s3ServeObject answers GetObject or HeadObject for obj: the conditional
// headers first, then a Range. S3 serves a single range and serves the whole
// object for a Range it cannot parse, a list of ranges included.
func s3ServeObject(w http.ResponseWriter, r *http.Request, obj S3Object, key string) {
	if s3RefuseAnonymousOverrides(w, r, key) {
		return
	}
	obj, body, err := s3OpenObject(obj)
	if err != nil {
		S3ErrorXML(w, "InternalError", err.Error(), key, sim.RequestID(r.Context()), http.StatusInternalServerError)
		return
	}
	defer func() { _ = body.Close() }()

	outcome := blobstore.EvaluateHTTP(r.Header, blobstore.Validators{ETag: obj.ETag, Modified: obj.LastModified, Exists: true}, blobstore.Read)
	if outcome == blobstore.PreconditionFailed {
		S3ErrorXML(w, "PreconditionFailed", "At least one of the pre-conditions you specified did not hold",
			key, sim.RequestID(r.Context()), http.StatusPreconditionFailed)
		return
	}
	h := w.Header()
	h.Set("ETag", obj.ETag)
	h.Set("Last-Modified", obj.LastModified.UTC().Format(http.TimeFormat))
	s3SetVersionHeader(w, sim.PathParam(r, "bucket"), obj.VersionID)
	if outcome == blobstore.NotModified {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	h.Set("Content-Type", obj.ContentType)
	h.Set("Accept-Ranges", "bytes")
	if r.Header.Get("Range") == "" {
		s3WriteChecksumHeaders(w, r, obj.Checksum)
	}
	// S3 stores user-defined metadata keys in lowercase and returns them so;
	// Set would canonicalize them, and clients that keep a header's case, such
	// as botocore, would read the capitalized key.
	for k, v := range obj.Metadata {
		h["x-amz-meta-"+k] = []string{v}
	}
	obj.System.setHeaders(h)
	s3ApplyResponseOverrides(h, r)
	s3SetObjectStateHeaders(w, obj)

	if raw := r.Header.Get("Range"); raw != "" {
		if requested, err := blobstore.ParseRange(raw, s3RangeGrammar); err == nil {
			start, end, ok := requested.Resolve(obj.Size)
			if !ok {
				S3ErrorXML(w, "InvalidRange", "The requested range is not satisfiable",
					key, sim.RequestID(r.Context()), http.StatusRequestedRangeNotSatisfiable)
				return
			}
			if err := blobstore.ServeRange(w, r, body, start, end, obj.Size); err != nil {
				S3ErrorXML(w, "InternalError", err.Error(), key, sim.RequestID(r.Context()), http.StatusInternalServerError)
			}
			return
		}
	}
	blobstore.ServeWhole(w, r, body, obj.Size)
}

func handleS3DeleteObject(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	key := sim.PathParam(r, "key")
	result, err := s3DeleteObject(s3RequesterOf(r), bucket, key, r.URL.Query().Get("versionId"), s3BypassesGovernance(r))
	if errors.Is(err, errS3ObjectLocked) {
		s3WriteObjectLocked(w, r, key)
		return
	}
	if err != nil {
		// The rows are gone and nothing references the contents any more;
		// the next start's sweep removes the file. The delete succeeded.
		log.Printf("s3: release the contents of %s: %v", s3ObjectKey(bucket, key), err)
	}
	if result.MarkerCreated {
		s3ScheduleDeleteMarkerReplication(bucket, key, result.VersionID)
	}
	s3SetDeleteHeaders(w, result)
	// S3 answers 204 whether or not there was anything to delete.
	w.WriteHeader(http.StatusNoContent)
}
