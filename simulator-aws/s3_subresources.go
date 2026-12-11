package main

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/blobstore"
)

// S3MultipartUpload tracks an upload between CreateMultipartUpload and
// CompleteMultipartUpload; Complete stitches the persisted parts.
type S3MultipartUpload struct {
	UploadID    string
	Bucket      string
	Key         string
	ContentType string
	Initiated   time.Time
	Parts       map[int]s3MultipartPart // partNumber → bytes+etag
	// StorageClass is the class CreateMultipartUpload asked for.
	StorageClass string `json:",omitempty"`
	// Lock is the Object Lock settings CreateMultipartUpload asked for, which
	// the completed object takes.
	Lock s3ObjectLock `json:",omitzero"`
	// ChecksumAlgorithm and ChecksumType are what CreateMultipartUpload named
	// for the parts and the completed object.
	ChecksumAlgorithm string `json:",omitempty"`
	ChecksumType      string `json:",omitempty"`
	// Metadata and SSE are the user metadata and encryption
	// CreateMultipartUpload gave the object the upload completes.
	Metadata map[string]string `json:",omitempty"`
	SSE      s3SSE             `json:",omitzero"`
	System   s3SystemMetadata  `json:",omitzero"`
	Tags     map[string]string `json:",omitempty"`
	ACL      []byte            `json:",omitempty"`
}

type s3MultipartPart struct {
	// Body references the part's contents in s3Bodies, as S3Object.Body does.
	Body string `json:"body,omitempty"`
	// LegacyData holds the contents an older row kept inline.
	LegacyData []byte `json:"Data,omitempty"`
	Size       int64  `json:"size,omitempty"`
	ETag       string
	// Checksum is the part's checksum under the upload's algorithm.
	Checksum string `json:",omitempty"`
}

var (
	s3MultipartUploads sim.Store[S3MultipartUpload]
	s3ObjectTags       sim.Store[map[string]string] // "bucket/key" → tag map
)

// handleS3PostObjectDispatch routes POST /{bucket}/{key...} by subresource
// query. That pattern is the greediest POST route on the shared mux and would
// shadow other services' two-segment POST paths (API Gateway v2
// `POST /v2/apis/{id}/deployments`), so a first segment that names no bucket
// gets a 404.
func handleS3PostObjectDispatch(w http.ResponseWriter, r *http.Request) {
	if s3PathIsBucketOnly(r) {
		handleS3PostBucketDispatch(w, r)
		return
	}
	if s3RefuseUnknownBucket(w, r) {
		return
	}
	q := r.URL.Query()
	switch {
	case q.Has("uploads"):
		handleS3InitiateMultipart(w, r)
	case q.Has("uploadId"):
		handleS3CompleteMultipart(w, r)
	case q.Has("restore"):
		handleS3RestoreObject(w, r)
	case q.Has("select"):
		handleS3SelectObjectContent(w, r)
	default:
		S3ErrorXML(w, "InvalidRequest",
			"POST on an object requires ?uploads (InitiateMultipartUpload), ?uploadId (CompleteMultipartUpload), ?restore (RestoreObject), or ?select (SelectObjectContent)",
			"", sim.RequestID(r.Context()), http.StatusBadRequest)
	}
}

// handleS3PostBucketDispatch routes bucket-level POSTs: `?delete`
// (DeleteObjects), `?metadataConfiguration` and `?metadataTable`.
func handleS3PostBucketDispatch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	switch {
	case q.Has("delete"):
		handleS3MultiObjectDelete(w, r)
	case q.Has("metadataConfiguration"):
		handleS3CreateBucketMetadataConfiguration(w, r)
	case q.Has("metadataTable"):
		handleS3CreateBucketMetadataTableConfiguration(w, r)
	default:
		S3ErrorXML(w, "InvalidRequest",
			"POST on a bucket requires ?delete, ?metadataConfiguration, or ?metadataTable",
			sim.PathParam(r, "bucket"), sim.RequestID(r.Context()),
			http.StatusBadRequest)
	}
}

// handleS3PutObjectDispatch routes PUT /{bucket}/{key...}: x-amz-copy-source is
// CopyObject, `?uploadId` with `?partNumber` UploadPart, `?tagging`
// PutObjectTagging, otherwise PutObject. It gates on a known bucket like
// handleS3PostObjectDispatch.
func handleS3PutObjectDispatch(w http.ResponseWriter, r *http.Request) {
	if s3PathIsBucketOnly(r) {
		handleS3PutBucketDispatch(w, r)
		return
	}
	if s3RefuseUnknownBucket(w, r) {
		return
	}
	q := r.URL.Query()
	if q.Has("renameObject") {
		handleS3RenameObject(w, r)
		return
	}
	if q.Has("encryption") {
		handleS3UpdateObjectEncryption(w, r)
		return
	}
	if r.Header.Get("x-amz-copy-source") != "" && q.Has("uploadId") && q.Has("partNumber") {
		handleS3UploadPartCopy(w, r)
		return
	}
	if r.Header.Get("x-amz-copy-source") != "" {
		handleS3CopyObject(w, r)
		return
	}
	switch {
	case q.Has("uploadId") && q.Has("partNumber"):
		handleS3UploadPart(w, r)
	case q.Has("annotation"):
		handleS3PutObjectAnnotation(w, r)
	case q.Has("tagging"):
		handleS3PutObjectTagging(w, r)
	case q.Has("acl"):
		handleS3PutObjectAcl(w, r)
	case q.Has("legal-hold"):
		handleS3PutObjectLegalHold(w, r)
	case q.Has("retention"):
		handleS3PutObjectRetention(w, r)
	default:
		handleS3PutObject(w, r)
	}
}

// handleS3GetOrHeadObjectDispatch routes GET / HEAD /{bucket}/{key...}
// based on subresource query strings. Known-bucket gate.
func handleS3GetOrHeadObjectDispatch(w http.ResponseWriter, r *http.Request) {
	if s3ServeObjectLambdaRead(w, r) {
		return
	}
	if s3PathIsBucketOnly(r) {
		handleS3GetOrHeadBucket(w, r)
		return
	}
	if s3RefuseUnknownBucket(w, r) {
		return
	}
	q := r.URL.Query()
	switch {
	case q.Has("uploadId"):
		handleS3ListParts(w, r)
	case q.Has("annotation"):
		if q.Get("annotationName") != "" {
			handleS3GetObjectAnnotation(w, r)
		} else {
			handleS3ListObjectAnnotations(w, r)
		}
	case q.Has("tagging"):
		handleS3GetObjectTagging(w, r)
	case q.Has("acl"):
		handleS3GetObjectAcl(w, r)
	case q.Has("attributes"):
		handleS3GetObjectAttributes(w, r)
	case q.Has("legal-hold"):
		handleS3GetObjectLegalHold(w, r)
	case q.Has("retention"):
		handleS3GetObjectRetention(w, r)
	case q.Has("torrent"):
		handleS3GetObjectTorrent(w, r)
	default:
		handleS3GetOrHeadObject(w, r)
	}
}

// handleS3DeleteObjectDispatch routes DELETE /{bucket}/{key...} based on
// subresource query strings. Known-bucket gate.
func handleS3DeleteObjectDispatch(w http.ResponseWriter, r *http.Request) {
	if s3PathIsBucketOnly(r) {
		handleS3DeleteBucketDispatch(w, r)
		return
	}
	if s3RefuseUnknownBucket(w, r) {
		return
	}
	q := r.URL.Query()
	switch {
	case q.Has("uploadId"):
		handleS3AbortMultipart(w, r)
	case q.Has("annotation"):
		handleS3DeleteObjectAnnotation(w, r)
	case q.Has("tagging"):
		handleS3DeleteObjectTagging(w, r)
	default:
		handleS3DeleteObject(w, r)
	}
}

func handleS3InitiateMultipart(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	key := sim.PathParam(r, "key")
	if _, ok := s3Buckets_.Get(bucket); !ok {
		S3ErrorXML(w, "NoSuchBucket", "The specified bucket does not exist",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	storageClass, err := s3RequestedStorageClass(r)
	if err != nil {
		S3ErrorXML(w, "InvalidStorageClass", "The storage class you specified is not valid",
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	lock, ok := s3RequestedObjectLock(w, r, bucket)
	if !ok {
		return
	}
	tags, ok := s3RequestedTags(w, r, key)
	if !ok {
		return
	}
	acl, ok := s3WriteRequestACL(w, r, bucket)
	if !ok {
		return
	}
	sse, refusal := s3RequestedEncryption(r, bucket, key)
	if refusal != nil {
		refusal.write(w, r, key)
		return
	}
	checksumAlgorithm := strings.ToUpper(r.Header.Get("x-amz-checksum-algorithm"))
	checksumType := strings.ToUpper(r.Header.Get("x-amz-checksum-type"))
	if problem := s3MultipartChecksumProblem(checksumAlgorithm, checksumType); problem != "" {
		S3ErrorXML(w, "InvalidRequest", problem, key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	uploadID := sim.NewUUID()
	contentType := r.Header.Get("Content-Type")
	s3MultipartUploads.Put(uploadID, S3MultipartUpload{
		UploadID:     uploadID,
		Bucket:       bucket,
		Key:          key,
		ContentType:  contentType,
		StorageClass: storageClass,
		Lock:         lock,
		Initiated:    time.Now().UTC(),
		Parts:        map[int]s3MultipartPart{},
		Metadata:     s3RequestMetadata(r.Header),
		SSE:          sse,
		System:       s3RequestSystemMetadata(r.Header),
		Tags:         tags,
		ACL:          acl,

		ChecksumAlgorithm: checksumAlgorithm,
		ChecksumType:      checksumType,
	})
	result := struct {
		XMLName  xml.Name `xml:"InitiateMultipartUploadResult"`
		Xmlns    string   `xml:"xmlns,attr"`
		Bucket   string   `xml:"Bucket"`
		Key      string   `xml:"Key"`
		UploadID string   `xml:"UploadId"`
	}{
		Xmlns:    "http://s3.amazonaws.com/doc/2006-03-01/",
		Bucket:   bucket,
		Key:      key,
		UploadID: uploadID,
	}
	s3SetSSEHeaders(w, sse)
	if sse.RequestContext != "" {
		w.Header().Set(s3SSEContextHeader, sse.RequestContext)
	}
	WriteXML(w, http.StatusOK, result)
}

func handleS3UploadPart(w http.ResponseWriter, r *http.Request) {
	uploadID := r.URL.Query().Get("uploadId")
	partNumStr := r.URL.Query().Get("partNumber")
	var partNum int
	// Malformed partNumber leaves partNum=0; the [1, 10000] bounds
	// check below catches both empty/garbage input and out-of-range
	// values with the same canonical InvalidArgument response.
	_, _ = fmt.Sscanf(partNumStr, "%d", &partNum)
	if partNum < 1 || partNum > 10000 {
		S3ErrorXML(w, "InvalidArgument",
			"Part number must be between 1 and 10000",
			sim.PathParam(r, "bucket"), sim.RequestID(r.Context()),
			http.StatusBadRequest)
		return
	}

	mp, ok := s3MultipartUploads.Get(uploadID)
	if !ok {
		S3ErrorXML(w, "NoSuchUpload",
			"The specified multipart upload does not exist",
			sim.PathParam(r, "bucket"), sim.RequestID(r.Context()),
			http.StatusNotFound)
		return
	}

	// An upload to an SSE-KMS object decrypts the upload's data key, so a part
	// needs kms:Decrypt as well as the kms:GenerateDataKey
	// CreateMultipartUpload needed.
	if refusal := s3MatchUploadCustomerKey(r, mp.SSE.Customer); refusal != nil {
		refusal.write(w, r, mp.Key)
		return
	}
	if refusal := s3OpenDataKey(r, mp.SSE); refusal != nil {
		refusal.write(w, r, mp.Key)
		return
	}
	defer r.Body.Close()
	bodyReader, err := s3UploadBody(r)
	if s3UploadBodyRefused(w, r, "", err) {
		return
	}
	if mp.ChecksumAlgorithm != "" {
		// "If the checksum algorithm ... doesn't match the checksum algorithm you
		// set through x-amz-sdk-checksum-algorithm, Amazon S3 fails the request
		// with a BadDigest error."
		if named := bodyReader.namedAlgorithm; named != "" && named != mp.ChecksumAlgorithm {
			s3UploadBodyRefused(w, r, "", errS3BadDigest)
			return
		}
		bodyReader.use(mp.ChecksumAlgorithm)
	}
	ref, digests, err := s3Bodies.WriteFrom(bodyReader)
	if s3UploadBodyRefused(w, r, "", err) {
		return
	}
	if err != nil {
		S3ErrorXML(w, "InternalError", "Failed to read part body: "+err.Error(),
			mp.Bucket, sim.RequestID(r.Context()), http.StatusInternalServerError)
		return
	}
	etag := `"` + digests.MD5Hex() + `"`

	stored, err := s3StorePart(uploadID, partNum, ref, digests, etag, bodyReader.Result.Value)
	if !stored {
		S3ErrorXML(w, "NoSuchUpload", "The specified multipart upload does not exist",
			mp.Bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	if err != nil {
		S3ErrorXML(w, "InternalError", err.Error(), mp.Bucket, sim.RequestID(r.Context()), http.StatusInternalServerError)
		return
	}
	s3NotifyPart(s3RequesterOf(r), mp, "MultipartUpload:PartUploaded", partNum, digests.Size, etag)
	w.Header().Set("ETag", etag)
	if mp.ChecksumAlgorithm != "" {
		w.Header().Set("x-amz-checksum-"+strings.ToLower(mp.ChecksumAlgorithm), bodyReader.Result.Value)
	}
	s3SetSSEHeaders(w, mp.SSE)
	w.WriteHeader(http.StatusOK)
}

func handleS3CompleteMultipart(w http.ResponseWriter, r *http.Request) {
	uploadID := r.URL.Query().Get("uploadId")
	bucket := sim.PathParam(r, "bucket")
	key := sim.PathParam(r, "key")

	mp, ok := s3MultipartUploads.Get(uploadID)
	if !ok {
		S3ErrorXML(w, "NoSuchUpload",
			"The specified multipart upload does not exist",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}

	// Stitch the parts in the order the <CompleteMultipartUpload> document lists
	// them; S3 checks each client-supplied ETag against the stored one, and so does
	// the simulator.
	var req struct {
		XMLName xml.Name `xml:"CompleteMultipartUpload"`
		Parts   []struct {
			PartNumber int    `xml:"PartNumber"`
			ETag       string `xml:"ETag"`
		} `xml:"Part"`
	}
	defer r.Body.Close()
	// The CompleteMultipartUpload body is a small XML document aws-sdk-go-v2 sends
	// without aws-chunked or gzip framing, so read it directly.
	rawBody, err := io.ReadAll(r.Body)
	if err != nil {
		S3ErrorXML(w, "IncompleteBody",
			"Failed to read request body: "+err.Error(),
			bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	if err := xml.Unmarshal(rawBody, &req); err != nil {
		S3ErrorXML(w, "MalformedXML",
			"Failed to parse CompleteMultipartUpload body: "+err.Error(),
			bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	if len(req.Parts) == 0 {
		S3ErrorXML(w, "MalformedXML",
			"CompleteMultipartUpload requires at least one Part",
			bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	statedAlgorithm, statedChecksum, _, _ := s3RequestedChecksum(r.Header)
	if statedChecksum != "" && mp.ChecksumAlgorithm == "" && !s3UnnamedCompleteChecksums[statedAlgorithm] {
		S3ErrorXML(w, "InvalidRequest", "The upload was created without the "+statedAlgorithm+" checksum algorithm.",
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}

	refs := make([]string, 0, len(req.Parts))
	partSizes := make([]int64, 0, len(req.Parts))
	// partMD5s accumulates the raw 16-byte MD5 digests of each part
	// in part-number order; the final ETag hashes their concatenation.
	partMD5s := make([]byte, 0, len(req.Parts)*md5.Size)
	for _, p := range req.Parts {
		part, ok := mp.Parts[p.PartNumber]
		if !ok {
			S3ErrorXML(w, "InvalidPart",
				fmt.Sprintf("Part number %d not found", p.PartNumber),
				bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
			return
		}
		// S3 compares part ETags without their quotes: the CLI's shorthand parser strips
		// them and the SDK keeps them.
		if p.ETag != "" && strings.Trim(p.ETag, `"`) != strings.Trim(part.ETag, `"`) {
			S3ErrorXML(w, "InvalidPart",
				fmt.Sprintf("ETag mismatch for part %d: got %s want %s", p.PartNumber, p.ETag, part.ETag),
				bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
			return
		}
		partMD5, err := hex.DecodeString(strings.Trim(part.ETag, `"`))
		if err != nil || len(partMD5) != md5.Size {
			S3ErrorXML(w, "InternalError", fmt.Sprintf("part %d carries the ETag %s", p.PartNumber, part.ETag),
				bucket, sim.RequestID(r.Context()), http.StatusInternalServerError)
			return
		}
		refs = append(refs, part.Body)
		partSizes = append(partSizes, part.Size)
		partMD5s = append(partMD5s, partMD5...)
	}
	assembled, digests, err := s3Bodies.Concat(refs...)
	if err != nil {
		S3ErrorXML(w, "InternalError", err.Error(), bucket, sim.RequestID(r.Context()), http.StatusInternalServerError)
		return
	}

	// S3 multipart ETag: `"<hex(md5(concat(part_md5_bytes)))>-<numParts>"`.
	// Distinct from a single-shot PUT ETag (hex(md5(body))) — SDKs
	// and the `aws s3api` CLI use the `-N` suffix as a multipart marker.
	finalHash := md5.Sum(partMD5s)
	finalETag := fmt.Sprintf(`"%x-%d"`, finalHash, len(req.Parts))

	storeKey := s3ObjectKey(bucket, key)
	assembledObject := S3Object{
		Key:          storeKey,
		ETag:         finalETag,
		ContentType:  mp.ContentType,
		Metadata:     mp.Metadata,
		System:       mp.System,
		LastModified: time.Now().UTC(),
		StorageClass: mp.StorageClass,
		PartSizes:    partSizes,
		ACL:          mp.ACL,
	}
	mp.Lock.apply(&assembledObject)
	mp.SSE.apply(&assembledObject)
	checksum, err := s3MultipartChecksum(mp, req.Parts, assembled)
	if err != nil {
		S3ErrorXML(w, "InternalError", err.Error(), bucket, sim.RequestID(r.Context()), http.StatusInternalServerError)
		return
	}
	if checksum.Type == "FULL_OBJECT" && statedAlgorithm == checksum.Algorithm && statedChecksum != "" && statedChecksum != checksum.Value {
		if err := s3Bodies.Remove(assembled); err != nil {
			S3ErrorXML(w, "InternalError", err.Error(), bucket, sim.RequestID(r.Context()), http.StatusInternalServerError)
			return
		}
		S3ErrorXML(w, "BadDigest", "The checksum you specified did not match the calculated checksum.",
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	assembledObject.Checksum = checksum
	release := s3ObjectWriters.Lock(storeKey)
	completed, err := s3StoreObject(assembledObject, assembled, digests)
	release()
	if err != nil {
		S3ErrorXML(w, "InternalError", err.Error(), bucket, sim.RequestID(r.Context()), http.StatusInternalServerError)
		return
	}
	s3DeleteUpload(uploadID)
	s3SetObjectTags(bucket, key, mp.Tags)
	s3ScheduleReplication(bucket, key, completed, mp.Tags)
	completeRecord := s3EventNotificationRecord(bucket, key, "ObjectCreated:CompleteMultipartUpload", completed.ETag, completed.Size, s3VersionLabel(completed.VersionID))
	completeRecord["multipartUploadEventData"] = map[string]any{"uploadId": uploadID}
	s3Publish(s3RequesterOf(r), bucket, key, "ObjectCreated:CompleteMultipartUpload", completeRecord, "")

	// Location is AWS's `https://<bucket>.s3.amazonaws.com/<key>` URL. Clients treat
	// it as metadata and use the bucket and key, though the host resolves to AWS
	// rather than the simulator.
	result := struct {
		XMLName  xml.Name `xml:"CompleteMultipartUploadResult"`
		Xmlns    string   `xml:"xmlns,attr"`
		Location string   `xml:"Location"` // external: real-AWS canonical *.s3.amazonaws.com URL
		Bucket   string   `xml:"Bucket"`
		Key      string   `xml:"Key"`
		ETag     string   `xml:"ETag"`
	}{
		Xmlns:    "http://s3.amazonaws.com/doc/2006-03-01/",
		Location: fmt.Sprintf("https://%s.s3.amazonaws.com/%s", bucket, key),
		Bucket:   bucket,
		Key:      key,
		ETag:     finalETag,
	}
	s3SetVersionHeader(w, bucket, completed.VersionID)
	s3SetObjectEncryptionHeaders(w, completed)
	WriteXML(w, http.StatusOK, result)
}

func handleS3AbortMultipart(w http.ResponseWriter, r *http.Request) {
	uploadID := r.URL.Query().Get("uploadId")
	upload, found := s3MultipartUploads.Get(uploadID)
	ok := s3DeleteUpload(uploadID)
	if ok && found {
		s3NotifyPart(s3RequesterOf(r), upload, "MultipartUpload:Aborted", 0, 0, "")
	}
	if !ok {
		S3ErrorXML(w, "NoSuchUpload",
			"The specified multipart upload does not exist",
			sim.PathParam(r, "bucket"), sim.RequestID(r.Context()),
			http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func handleS3ListMultipartUploads(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	q := r.URL.Query()
	prefix := q.Get("prefix")
	keyMarker := q.Get("key-marker")
	uploadIDMarker := q.Get("upload-id-marker")
	maxUploads := parsePositiveQueryInt(q.Get("max-uploads"), 1000)

	type uploadXML struct {
		Key          string  `xml:"Key"`
		UploadID     string  `xml:"UploadId"`
		Initiator    s3Owner `xml:"Initiator"`
		Owner        s3Owner `xml:"Owner"`
		StorageClass string  `xml:"StorageClass"`
		Initiated    string  `xml:"Initiated"`
	}
	type uploadEntry struct {
		key          string
		uploadID     string
		initiated    time.Time
		storageClass string
	}

	var entries []uploadEntry
	for _, upload := range s3MultipartUploads.List() {
		if upload.Bucket != bucket {
			continue
		}
		if prefix != "" && !strings.HasPrefix(upload.Key, prefix) {
			continue
		}
		if keyMarker != "" {
			switch {
			case upload.Key < keyMarker:
				continue
			case upload.Key == keyMarker && upload.UploadID <= uploadIDMarker:
				continue
			}
		}
		entries = append(entries, uploadEntry{
			key:          upload.Key,
			uploadID:     upload.UploadID,
			initiated:    upload.Initiated,
			storageClass: upload.storageClassOf(),
		})
	}

	sort.Slice(entries, func(i, j int) bool {
		if entries[i].key == entries[j].key {
			return entries[i].initiated.Before(entries[j].initiated)
		}
		return entries[i].key < entries[j].key
	})

	result := struct {
		XMLName            xml.Name    `xml:"ListMultipartUploadsResult"`
		Xmlns              string      `xml:"xmlns,attr"`
		Bucket             string      `xml:"Bucket"`
		KeyMarker          string      `xml:"KeyMarker,omitempty"`
		UploadIDMarker     string      `xml:"UploadIdMarker,omitempty"`
		NextKeyMarker      string      `xml:"NextKeyMarker,omitempty"`
		NextUploadIDMarker string      `xml:"NextUploadIdMarker,omitempty"`
		MaxUploads         int         `xml:"MaxUploads"`
		IsTruncated        bool        `xml:"IsTruncated"`
		Uploads            []uploadXML `xml:"Upload"`
	}{
		Xmlns:          "http://s3.amazonaws.com/doc/2006-03-01/",
		Bucket:         bucket,
		KeyMarker:      keyMarker,
		UploadIDMarker: uploadIDMarker,
		MaxUploads:     maxUploads,
	}

	limit := len(entries)
	if maxUploads > 0 && limit > maxUploads {
		limit = maxUploads
		result.IsTruncated = true
		result.NextKeyMarker = entries[limit-1].key
		result.NextUploadIDMarker = entries[limit-1].uploadID
	}
	owner := s3Owner{ID: awsAccountID(), DisplayName: "simulator"}
	for _, entry := range entries[:limit] {
		result.Uploads = append(result.Uploads, uploadXML{
			Key:          entry.key,
			UploadID:     entry.uploadID,
			Initiator:    owner,
			Owner:        owner,
			StorageClass: entry.storageClass,
			Initiated:    entry.initiated.UTC().Format(time.RFC3339),
		})
	}

	WriteXML(w, http.StatusOK, result)
}

// handleS3ListParts returns an in-flight upload's parts; aws-sdk-go-v2's
// manager.Uploader reads them on retry to skip the parts it already sent.
func handleS3ListParts(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	key := sim.PathParam(r, "key")
	uploadID := r.URL.Query().Get("uploadId")
	partNumberMarker := parsePositiveQueryInt(r.URL.Query().Get("part-number-marker"), 0)
	maxParts := parsePositiveQueryInt(r.URL.Query().Get("max-parts"), 1000)

	mp, ok := s3MultipartUploads.Get(uploadID)
	if !ok || mp.Bucket != bucket || mp.Key != key {
		S3ErrorXML(w, "NoSuchUpload",
			"The specified multipart upload does not exist",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}

	type partXML struct {
		PartNumber   int    `xml:"PartNumber"`
		LastModified string `xml:"LastModified"`
		ETag         string `xml:"ETag"`
		Size         int    `xml:"Size"`
	}
	result := struct {
		XMLName   xml.Name `xml:"ListPartsResult"`
		Xmlns     string   `xml:"xmlns,attr"`
		Bucket    string   `xml:"Bucket"`
		Key       string   `xml:"Key"`
		UploadID  string   `xml:"UploadId"`
		Initiator struct {
			ID          string `xml:"ID"`
			DisplayName string `xml:"DisplayName"`
		} `xml:"Initiator"`
		Owner struct {
			ID          string `xml:"ID"`
			DisplayName string `xml:"DisplayName"`
		} `xml:"Owner"`
		StorageClass         string    `xml:"StorageClass"`
		PartNumberMarker     int       `xml:"PartNumberMarker"`
		NextPartNumberMarker int       `xml:"NextPartNumberMarker"`
		MaxParts             int       `xml:"MaxParts"`
		IsTruncated          bool      `xml:"IsTruncated"`
		Parts                []partXML `xml:"Part"`
	}{
		Xmlns:                "http://s3.amazonaws.com/doc/2006-03-01/",
		Bucket:               bucket,
		Key:                  key,
		UploadID:             uploadID,
		StorageClass:         mp.storageClassOf(),
		NextPartNumberMarker: 0,
		PartNumberMarker:     partNumberMarker,
		MaxParts:             maxParts,
		IsTruncated:          false,
	}
	result.Initiator.ID = awsAccountID()
	result.Initiator.DisplayName = "simulator"
	result.Owner.ID = awsAccountID()
	result.Owner.DisplayName = "simulator"

	partNumbers := make([]int, 0, len(mp.Parts))
	for n := range mp.Parts {
		if n > partNumberMarker {
			partNumbers = append(partNumbers, n)
		}
	}
	sort.Ints(partNumbers)
	if maxParts > 0 && len(partNumbers) > maxParts {
		result.IsTruncated = true
		partNumbers = partNumbers[:maxParts]
	}
	for _, n := range partNumbers {
		part := mp.Parts[n]
		result.Parts = append(result.Parts, partXML{
			PartNumber:   n,
			LastModified: mp.Initiated.UTC().Format(time.RFC3339),
			ETag:         part.ETag,
			Size:         int(part.Size),
		})
		if n > result.NextPartNumberMarker {
			result.NextPartNumberMarker = n
		}
	}

	WriteXML(w, http.StatusOK, result)
}

func parsePositiveQueryInt(raw string, fallback int) int {
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

func handleS3PutObjectTagging(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	key := sim.PathParam(r, "key")
	version, ok := s3AddressedVersion(w, r)
	if !ok {
		return
	}
	defer r.Body.Close()
	var req struct {
		XMLName xml.Name `xml:"Tagging"`
		TagSet  struct {
			Tags []struct {
				Key   string `xml:"Key"`
				Value string `xml:"Value"`
			} `xml:"Tag"`
		} `xml:"TagSet"`
	}
	// Object Tagging body is a fixed-shape XML document; aws-sdk-go-v2
	// sends it without aws-chunked or gzip framing.
	body, err := io.ReadAll(r.Body)
	if err != nil {
		S3ErrorXML(w, "IncompleteBody",
			"Failed to read Tagging body: "+err.Error(),
			bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	if err := xml.Unmarshal(body, &req); err != nil {
		S3ErrorXML(w, "MalformedXML",
			"Failed to parse Tagging body: "+err.Error(),
			bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	tags := make(map[string]string, len(req.TagSet.Tags))
	for _, t := range req.TagSet.Tags {
		tags[t.Key] = t.Value
	}
	if !s3UpdateVersion(s3ObjectKey(bucket, key), version.Object.VersionID, func(_ *S3Object, stored *map[string]string) {
		*stored = tags
	}) {
		S3ErrorXML(w, "NoSuchKey", "The specified key does not exist.", key, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	s3NotifyVersion(s3RequesterOf(r), bucket, key, "ObjectTagging:Put", version.Object)
	s3ScheduleTagReplication(bucket, key, version.Object)
	s3SetVersionHeader(w, bucket, version.Object.VersionID)
	// PutObjectTagging answers 200, as its smithy.api#http trait declares, though
	// several bucket subresources answer 204; with an empty body the code is the
	// only difference.
	w.WriteHeader(http.StatusOK)
}

func handleS3GetObjectTagging(w http.ResponseWriter, r *http.Request) {
	version, ok := s3AddressedVersion(w, r)
	if !ok {
		return
	}
	type tag struct {
		Key   string `xml:"Key"`
		Value string `xml:"Value"`
	}
	out := struct {
		XMLName xml.Name `xml:"Tagging"`
		Xmlns   string   `xml:"xmlns,attr"`
		TagSet  struct {
			Tags []tag `xml:"Tag"`
		} `xml:"TagSet"`
	}{
		Xmlns: "http://s3.amazonaws.com/doc/2006-03-01/",
	}
	keys := slices.Sorted(maps.Keys(version.Tags))
	for _, k := range keys {
		out.TagSet.Tags = append(out.TagSet.Tags, tag{Key: k, Value: version.Tags[k]})
	}
	s3SetVersionHeader(w, sim.PathParam(r, "bucket"), version.Object.VersionID)
	WriteXML(w, http.StatusOK, out)
}

func handleS3DeleteObjectTagging(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	key := sim.PathParam(r, "key")
	version, ok := s3AddressedVersion(w, r)
	if !ok {
		return
	}
	s3UpdateVersion(s3ObjectKey(bucket, key), version.Object.VersionID, func(_ *S3Object, stored *map[string]string) {
		*stored = nil
	})
	if len(version.Tags) > 0 {
		s3NotifyVersion(s3RequesterOf(r), bucket, key, "ObjectTagging:Delete", version.Object)
		s3ScheduleTagReplication(bucket, key, version.Object)
	}
	s3SetVersionHeader(w, bucket, version.Object.VersionID)
	w.WriteHeader(http.StatusNoContent)
}

func handleS3CopyObject(w http.ResponseWriter, r *http.Request) {
	srcBucket, srcKey, ok := s3CopySource(r)
	if !ok {
		S3ErrorXML(w, "InvalidArgument",
			"x-amz-copy-source must be of the form /<bucket>/<key>",
			"", sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	dstBucket := sim.PathParam(r, "bucket")
	dstKey := sim.PathParam(r, "key")

	src, ok := s3CopySourceObject(w, r, srcBucket, srcKey)
	if !ok {
		return
	}
	if s3CopySourceConditions(r.Header, src) != blobstore.Proceed {
		S3ErrorXML(w, "PreconditionFailed", "At least one of the pre-conditions you specified did not hold",
			srcKey, sim.RequestID(r.Context()), http.StatusPreconditionFailed)
		return
	}
	if !src.readable(time.Now().UTC()) {
		S3ErrorXML(w, "ObjectNotInActiveTierError",
			"The source object of the COPY action is not in the active tier and is only stored in Amazon S3 Glacier.",
			srcKey, sim.RequestID(r.Context()), http.StatusForbidden)
		return
	}
	storageClass, err := s3RequestedStorageClass(r)
	if err != nil {
		S3ErrorXML(w, "InvalidStorageClass", "The storage class you specified is not valid",
			dstKey, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	if _, ok := s3Buckets_.Get(dstBucket); !ok {
		S3ErrorXML(w, "NoSuchBucket", "The specified bucket does not exist",
			dstBucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	lock, ok := s3RequestedObjectLock(w, r, dstBucket)
	if !ok {
		return
	}
	acl, ok := s3WriteRequestACL(w, r, dstBucket)
	if !ok {
		return
	}
	sourceTags, _ := s3ObjectTags.Get(srcBucket + "/" + srcKey)
	tags := maps.Clone(sourceTags)
	switch directive := r.Header.Get("x-amz-tagging-directive"); {
	case strings.EqualFold(directive, "REPLACE"):
		if tags, ok = s3RequestedTags(w, r, dstKey); !ok {
			return
		}
	case directive != "" && !strings.EqualFold(directive, "COPY"):
		S3ErrorXML(w, "InvalidArgument", "Unknown tagging directive.",
			dstKey, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	copyAnnotations, ok := s3CopyAnnotationDirective(r)
	if !ok {
		S3ErrorXML(w, "InvalidArgument", "Unknown annotation directive.",
			dstKey, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	if strings.HasSuffix(dstBucket, s3DirectoryBucketSuffix) {
		if copyAnnotations && r.Header.Get(s3AnnotationDirectiveHeader)+r.URL.Query().Get(s3AnnotationDirectiveHeader) != "" {
			S3ErrorXML(w, "NotImplemented", "Directory buckets do not support annotations.",
				dstKey, sim.RequestID(r.Context()), http.StatusNotImplemented)
			return
		}
		copyAnnotations = false
	}
	requestedAlgorithm := strings.ToUpper(r.Header.Get("x-amz-checksum-algorithm"))
	if _, known := s3ChecksumAlgorithms[requestedAlgorithm]; requestedAlgorithm != "" && !known {
		S3ErrorXML(w, "InvalidRequest", "Checksum algorithm provided is unsupported.",
			dstKey, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}

	if refusal := s3OpenCustomerKey(r, src.SSECustomer, s3CopySourceSSECustomerPrefix); refusal != nil {
		refusal.write(w, r, srcKey)
		return
	}
	if refusal := s3OpenDataKey(r, s3ObjectSSE(src)); refusal != nil {
		refusal.write(w, r, srcKey)
		return
	}
	sse, refusal := s3RequestedEncryption(r, dstBucket, dstKey)
	if refusal != nil {
		refusal.write(w, r, dstKey)
		return
	}

	src, copied, digests, checksum, err := s3CopyContents(src, s3CopyChecksumAlgorithm(requestedAlgorithm, src))
	if err != nil {
		S3ErrorXML(w, "InternalError", err.Error(), srcBucket, sim.RequestID(r.Context()), http.StatusInternalServerError)
		return
	}
	// The COPY metadata directive, the default, carries the source's user and
	// system metadata over; REPLACE takes them from this request. Neither
	// copies x-amz-website-redirect-location, which only the request sets.
	contentType, metadata, system := src.ContentType, maps.Clone(src.Metadata), src.System
	if strings.EqualFold(r.Header.Get("x-amz-metadata-directive"), "REPLACE") {
		contentType, metadata, system = r.Header.Get("Content-Type"), s3RequestMetadata(r.Header), s3RequestSystemMetadata(r.Header)
	}
	system.WebsiteRedirectLocation = r.Header.Get(s3WebsiteRedirectHeader)
	now := time.Now().UTC()
	dstKeyStore := s3ObjectKey(dstBucket, dstKey)
	copyObject := S3Object{
		Key:          dstKeyStore,
		ETag:         src.ETag,
		ContentType:  contentType,
		Metadata:     metadata,
		System:       system,
		LastModified: now,
		StorageClass: storageClass,
		Checksum:     checksum,
		ACL:          acl,
	}
	lock.apply(&copyObject)
	sse.apply(&copyObject)
	var annotations []sim.Keyed[s3Annotation]
	if copyAnnotations {
		annotations = s3VersionAnnotations(s3ObjectKey(srcBucket, srcKey), src.VersionID)
	}
	release := s3ObjectWriters.Lock(dstKeyStore)
	stored, err := s3StoreObject(copyObject, copied, digests)
	if err == nil {
		s3CopyAnnotations(annotations, dstKeyStore, stored.VersionID, requestedAlgorithm, now)
	}
	release()
	if err != nil {
		S3ErrorXML(w, "InternalError", err.Error(), dstBucket, sim.RequestID(r.Context()), http.StatusInternalServerError)
		return
	}
	s3SetObjectTags(dstBucket, dstKey, tags)
	s3ScheduleReplication(dstBucket, dstKey, stored, tags)
	copyRecord := s3EventNotificationRecord(dstBucket, dstKey, "ObjectCreated:Copy", stored.ETag, stored.Size, s3VersionLabel(stored.VersionID))
	s3RecordObject(copyRecord)["hasObjectAnnotation"] =
		len(s3VersionAnnotations(s3ObjectKey(srcBucket, srcKey), src.VersionID)) > 0
	s3Publish(s3RequesterOf(r), dstBucket, dstKey, "ObjectCreated:Copy", copyRecord, "")
	result := struct {
		XMLName      xml.Name       `xml:"CopyObjectResult"`
		Xmlns        string         `xml:"xmlns,attr"`
		ETag         string         `xml:"ETag"`
		LastModified string         `xml:"LastModified"`
		ChecksumType string         `xml:"ChecksumType"`
		Checksum     s3XMLNamedText `xml:""`
	}{
		Xmlns:        "http://s3.amazonaws.com/doc/2006-03-01/",
		ETag:         src.ETag,
		LastModified: now.Format(time.RFC3339),
		ChecksumType: checksum.Type,
		Checksum:     s3XMLNamedText{XMLName: xml.Name{Local: "Checksum" + checksum.Algorithm}, Text: checksum.Value},
	}
	s3SetCopySourceVersionHeader(w, r, srcBucket, src)
	s3SetVersionHeader(w, dstBucket, stored.VersionID)
	s3SetObjectEncryptionHeaders(w, stored)
	if sse.RequestContext != "" {
		w.Header().Set(s3SSEContextHeader, sse.RequestContext)
	}
	WriteXML(w, http.StatusOK, result)
}

// s3ObjectIdentifier is one entry of a DeleteObjects request.
type s3ObjectIdentifier struct {
	Key       string `xml:"Key"`
	VersionID string `xml:"VersionId"`
}

// s3RefusedEntriesKey carries, on a DeleteObjects request's context, the
// entries the caller may not delete.
type s3RefusedEntriesKey struct{}

func s3RefusedEntries(r *http.Request) []s3ObjectIdentifier {
	refused, _ := r.Context().Value(s3RefusedEntriesKey{}).([]s3ObjectIdentifier)
	return refused
}

func handleS3MultiObjectDelete(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	if _, ok := s3Buckets_.Get(bucket); !ok {
		S3ErrorXML(w, "NoSuchBucket", "The specified bucket does not exist",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	var req struct {
		XMLName xml.Name             `xml:"Delete"`
		Quiet   bool                 `xml:"Quiet"`
		Objects []s3ObjectIdentifier `xml:"Object"`
	}
	defer r.Body.Close()
	// Multi-object delete body is a fixed-shape XML document
	// (<Delete><Object>...</Object>...); aws-sdk-go-v2 sends it
	// without aws-chunked or gzip framing.
	body, err := io.ReadAll(r.Body)
	if err != nil {
		S3ErrorXML(w, "IncompleteBody",
			"Failed to read Delete body: "+err.Error(),
			bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	if err := xml.Unmarshal(body, &req); err != nil {
		S3ErrorXML(w, "MalformedXML",
			"Failed to parse Delete body: "+err.Error(),
			bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	type deleted struct {
		Key                   string `xml:"Key"`
		VersionID             string `xml:"VersionId,omitempty"`
		DeleteMarker          bool   `xml:"DeleteMarker,omitempty"`
		DeleteMarkerVersionID string `xml:"DeleteMarkerVersionId,omitempty"`
	}
	type failed struct {
		Key       string `xml:"Key"`
		VersionID string `xml:"VersionId,omitempty"`
		Code      string `xml:"Code"`
		Message   string `xml:"Message"`
	}
	out := struct {
		XMLName xml.Name  `xml:"DeleteResult"`
		Xmlns   string    `xml:"xmlns,attr"`
		Deleted []deleted `xml:"Deleted"`
		Errors  []failed  `xml:"Error"`
	}{
		Xmlns: "http://s3.amazonaws.com/doc/2006-03-01/",
	}
	refused := s3RefusedEntries(r)
	bypassGovernance := s3BypassesGovernance(r)
	for _, o := range req.Objects {
		// An entry the caller may not delete is refused on its own; the rest
		// of the request goes ahead. Quiet mode still reports errors.
		if slices.Contains(refused, o) {
			out.Errors = append(out.Errors, failed{Key: o.Key, VersionID: o.VersionID,
				Code: "AccessDenied", Message: "Access Denied"})
			continue
		}
		result, err := s3DeleteObject(s3RequesterOf(r), bucket, o.Key, o.VersionID, bypassGovernance)
		if errors.Is(err, errS3ObjectLocked) {
			out.Errors = append(out.Errors, failed{Key: o.Key, VersionID: o.VersionID,
				Code: "AccessDenied", Message: "Access Denied because object protected by object lock."})
			continue
		}
		if err != nil {
			// The rows are gone and nothing references the contents; the
			// next start's sweep removes the file. The delete succeeded.
			log.Printf("s3: release the contents of %s: %v", s3ObjectKey(bucket, o.Key), err)
		}
		if result.MarkerCreated {
			s3ScheduleDeleteMarkerReplication(bucket, o.Key, result.VersionID)
		}
		if req.Quiet {
			continue
		}
		entry := deleted{Key: o.Key, DeleteMarker: result.DeleteMarker}
		if o.VersionID != "" {
			entry.VersionID = o.VersionID
		}
		if result.DeleteMarker {
			entry.DeleteMarkerVersionID = result.VersionID
		}
		out.Deleted = append(out.Deleted, entry)
	}
	WriteXML(w, http.StatusOK, out)
}

// s3RefuseUnknownBucket answers a request on an object of a bucket that does
// not exist. The object routes are the greediest on the shared mux and also
// catch other services' unrouted paths, so only a request signed for Amazon
// S3 gets S3's NoSuchBucket; any other gets the mux's 404.
func s3RefuseUnknownBucket(w http.ResponseWriter, r *http.Request) bool {
	bucket := sim.PathParam(r, "bucket")
	if _, ok := s3Buckets_.Get(bucket); ok {
		return false
	}
	if awsRequestSigningName(r) == "s3" {
		S3ErrorXML(w, "NoSuchBucket", "The specified bucket does not exist", bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return true
	}
	http.NotFound(w, r)
	return true
}
