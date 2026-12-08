package main

import (
	"crypto/md5"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/e6qu/sockerless-cloud/sim"
)

// Amazon S3 object annotations: named payloads attached to one object
// version, addressed through the object's ?annotation subresource.
//
// PUT    /{bucket}/{key}?annotation&annotationName=…  PutObjectAnnotation
// GET    /{bucket}/{key}?annotation&annotationName=…  GetObjectAnnotation
// GET    /{bucket}/{key}?annotation                   ListObjectAnnotations
// DELETE /{bucket}/{key}?annotation&annotationName=…  DeleteObjectAnnotation

const (
	s3AnnotationDirectiveHeader = "x-amz-object-annotation-directive"
	s3AnnotationsPerObject      = 1000
	s3AnnotationPayloadLimit    = 1 << 20
	s3AnnotationNameLimit       = 512
)

// s3Annotation is one annotation of the object version Owner and VersionID
// name; Owner is the object's "<bucket>/<key>".
type s3Annotation struct {
	Owner        string           `json:"Owner"`
	VersionID    string           `json:"VersionID,omitempty"`
	Name         string           `json:"Name"`
	Payload      []byte           `json:"Payload"`
	ETag         string           `json:"ETag"`
	Checksum     s3ObjectChecksum `json:"Checksum,omitzero"`
	LastModified time.Time        `json:"LastModified"`
}

// s3ObjectAnnotations are keyed "<bucket>/<key>\x00<versionId>\x00<name>".
var s3ObjectAnnotations sim.Store[s3Annotation]

func s3AnnotationKey(storeKey, versionID, name string) string {
	return storeKey + "\x00" + versionID + "\x00" + name
}

// s3RekeyObjectAnnotations moves annotations a persistent state directory
// recorded per object, before they hung off a version, onto the version that
// was current.
func s3RekeyObjectAnnotations() {
	for _, row := range s3ObjectAnnotations.ListPrefix("") {
		annotation := row.Item
		if row.ID == s3AnnotationKey(annotation.Owner, annotation.VersionID, annotation.Name) {
			continue
		}
		if current, ok := s3Objects.Get(annotation.Owner); ok {
			annotation.VersionID = current.VersionID
		}
		s3ObjectAnnotations.Delete(row.ID)
		s3ObjectAnnotations.Put(s3AnnotationKey(annotation.Owner, annotation.VersionID, annotation.Name), annotation)
	}
}

// s3VersionAnnotations returns the annotations of one object version, keyed
// as stored and sorted by name.
func s3VersionAnnotations(storeKey, versionID string) []sim.Keyed[s3Annotation] {
	var found []sim.Keyed[s3Annotation]
	for _, row := range s3ObjectAnnotations.ListPrefix(storeKey + "\x00") {
		if row.Item.Owner == storeKey && row.Item.VersionID == versionID {
			found = append(found, row)
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].Item.Name < found[j].Item.Name })
	return found
}

// s3DropVersionAnnotations drops the annotations of a version that is gone or
// was replaced: annotations are not versioned on their own, so they leave
// with the version they hang off.
func s3DropVersionAnnotations(storeKey, versionID string) {
	for _, row := range s3VersionAnnotations(storeKey, versionID) {
		s3ObjectAnnotations.Delete(row.ID)
	}
}

// s3CopyAnnotations gives the version a copy stored the annotations its
// source version carried, keeping their checksums unless the copy asked for
// another algorithm, which then applies to the annotations too.
func s3CopyAnnotations(annotations []sim.Keyed[s3Annotation], storeKey, versionID, algorithm string, at time.Time) {
	for _, row := range annotations {
		copied := row.Item
		copied.Owner, copied.VersionID, copied.LastModified = storeKey, versionID, at
		if algorithm != "" && algorithm != copied.Checksum.Algorithm {
			h := s3ChecksumAlgorithms[algorithm]()
			_, _ = h.Write(copied.Payload)
			copied.Checksum = s3ObjectChecksum{Algorithm: algorithm, Value: s3ChecksumValue(h), Type: "FULL_OBJECT"}
		}
		s3ObjectAnnotations.Put(s3AnnotationKey(storeKey, versionID, copied.Name), copied)
	}
}

// s3CopyAnnotationDirective reads CopyObject's annotation directive from its
// header or, in a presigned URL, its query string: COPY, the default, or
// EXCLUDE. It reports not ok for any other value.
func s3CopyAnnotationDirective(r *http.Request) (copyAnnotations, ok bool) {
	directive := r.Header.Get(s3AnnotationDirectiveHeader)
	if directive == "" {
		directive = r.URL.Query().Get(s3AnnotationDirectiveHeader)
	}
	switch {
	case directive == "" || strings.EqualFold(directive, "COPY"):
		return true, true
	case strings.EqualFold(directive, "EXCLUDE"):
		return false, true
	}
	return false, false
}

// s3CopyAnnotationTargets are what a copy that carries its source's
// annotations needs besides the copy itself: s3:GetObjectAnnotation on the
// source and s3:PutObjectAnnotation on the destination.
func s3CopyAnnotationTargets(r *http.Request, resources []string) []iamAuthorizationTarget {
	if copyAnnotations, ok := s3CopyAnnotationDirective(r); !ok || !copyAnnotations {
		return nil
	}
	bucket, key, ok := s3CopySource(r)
	if !ok {
		return nil
	}
	sourceARN, label, _ := s3CopySourceARN(r)
	storeKey := s3ObjectKey(bucket, key)
	versionID := s3VersionIDFromLabel(label)
	if label == "" {
		current, ok := s3Objects.Get(storeKey)
		if !ok {
			return nil
		}
		versionID = current.VersionID
	}
	if len(s3VersionAnnotations(storeKey, versionID)) == 0 {
		return nil
	}
	targets := []iamAuthorizationTarget{{action: "s3:GetObjectAnnotation", resource: sourceARN}}
	for _, arn := range resources {
		targets = append(targets, iamAuthorizationTarget{action: "s3:PutObjectAnnotation", resource: arn})
	}
	return targets
}

// s3XMLNamedText is an element whose name is known only at run time, such as
// the Checksum<algorithm> of a copy's result.
type s3XMLNamedText struct {
	XMLName xml.Name
	Text    string `xml:",chardata"`
}

// s3AnnotationNameProblem names what breaks the naming rules of
// s3-annotations-overview: 1 to 512 bytes of letters, digits, underscores,
// periods and hyphens, not starting with aws or s3 in any case.
func s3AnnotationNameProblem(name string) (code, message string) {
	lower := strings.ToLower(name)
	switch {
	case len(name) > s3AnnotationNameLimit:
		return "AnnotationNameTooLong", "The annotation name exceeds 512 bytes."
	case name == "" || !utf8.ValidString(name) || strings.ContainsFunc(name, s3AnnotationNameRefuses) ||
		strings.HasPrefix(lower, "aws") || strings.HasPrefix(lower, "s3"):
		return "InvalidAnnotationName", "The annotation name you provided is invalid."
	}
	return "", ""
}

func s3AnnotationNameRefuses(c rune) bool {
	return !unicode.IsLetter(c) && (c < '0' || c > '9') && c != '_' && c != '.' && c != '-'
}

// s3AnnotationTarget resolves the object version an annotation request
// addresses and checks its x-amz-object-if-match, writing S3's answer and
// reporting false when either fails. A version Object Lock protects takes no
// annotation changes, and s3-object-lock says bypassing governance retention
// does not apply to them.
func s3AnnotationTarget(w http.ResponseWriter, r *http.Request) (s3ObjectVersion, bool) {
	version, ok := s3AddressedVersion(w, r)
	if !ok {
		return s3ObjectVersion{}, false
	}
	if want := r.Header.Get("x-amz-object-if-match"); want != "" && strings.Trim(want, `"`) != strings.Trim(version.Object.ETag, `"`) {
		S3ErrorXML(w, "PreconditionFailed", "At least one of the pre-conditions you specified did not hold",
			sim.PathParam(r, "key"), sim.RequestID(r.Context()), http.StatusPreconditionFailed)
		return s3ObjectVersion{}, false
	}
	if s3VersionProtected(version.Object, false, time.Now()) {
		s3WriteObjectLocked(w, r, sim.PathParam(r, "key"))
		return s3ObjectVersion{}, false
	}
	return version, true
}

// s3SetAnnotationVersionHeader reports the version an annotation hangs off
// in x-amz-object-version-id, for an object in a bucket whose versioning was
// ever configured.
func s3SetAnnotationVersionHeader(w http.ResponseWriter, bucket string, obj S3Object) {
	if obj.VersionID != "" || s3VersioningStatus(bucket) != "" {
		w.Header().Set("x-amz-object-version-id", s3VersionLabel(obj.VersionID))
	}
}

// Annotations inherit their object's encryption, and an object without
// server-side encryption has its annotations encrypted with SSE-S3.
func s3AnnotationEncryption(obj S3Object) string {
	if obj.SSEAlgorithm != "" {
		return obj.SSEAlgorithm
	}
	return s3SSES3Algorithm
}

// handleS3PutObjectAnnotation stores the request payload under the
// annotation name on the addressed object version: 1 byte to 1 MiB of UTF-8,
// at most 1,000 annotations a version.
func handleS3PutObjectAnnotation(w http.ResponseWriter, r *http.Request) {
	bucket, key := sim.PathParam(r, "bucket"), sim.PathParam(r, "key")
	name := r.URL.Query().Get("annotationName")
	if code, message := s3AnnotationNameProblem(name); code != "" {
		S3ErrorXML(w, code, message, key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	version, ok := s3AnnotationTarget(w, r)
	if !ok {
		return
	}
	// s3-annotations-overview: an object encrypted with SSE-C takes no
	// annotation.
	if version.Object.SSECustomer.Algorithm != "" {
		S3ErrorXML(w, "InvalidRequest", "Annotations are not supported for objects encrypted with SSE-C.",
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	defer r.Body.Close()
	body, err := s3UploadBody(r)
	if s3UploadBodyRefused(w, r, key, err) {
		return
	}
	payload, err := io.ReadAll(io.LimitReader(body, s3AnnotationPayloadLimit+1))
	if s3UploadBodyRefused(w, r, key, err) {
		return
	}
	if len(payload) > s3AnnotationPayloadLimit {
		_, _ = io.Copy(io.Discard, body)
	}
	switch {
	case len(payload) == 0 || len(payload) > s3AnnotationPayloadLimit:
		S3ErrorXML(w, "InvalidRequest", "The annotation payload must be between 1 byte and 1 MiB.",
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	case !utf8.Valid(payload):
		S3ErrorXML(w, "UnsupportedMediaType", "The annotation payload is not valid UTF-8 encoded text.",
			key, sim.RequestID(r.Context()), http.StatusUnsupportedMediaType)
		return
	}
	storeKey := s3ObjectKey(bucket, key)
	annotation := s3Annotation{
		Owner: storeKey, VersionID: version.Object.VersionID, Name: name, Payload: payload,
		ETag: fmt.Sprintf("\"%x\"", md5.Sum(payload)), Checksum: body.Result, LastModified: time.Now().UTC(),
	}
	release := s3ObjectWriters.Lock(storeKey)
	existing := s3VersionAnnotations(storeKey, annotation.VersionID)
	_, replacing := s3ObjectAnnotations.Get(s3AnnotationKey(storeKey, annotation.VersionID, name))
	if !replacing && len(existing) >= s3AnnotationsPerObject {
		release()
		S3ErrorXML(w, "AnnotationLimitExceeded", "The request would exceed the maximum number of annotations allowed per object.",
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	s3ObjectAnnotations.Put(s3AnnotationKey(storeKey, annotation.VersionID, name), annotation)
	release()
	s3ScheduleAnnotationReplication(bucket, key, version.Object)
	s3NotifyAnnotation(s3RequesterOf(r), bucket, key, "ObjectAnnotation:Put", version.Object,
		map[string]any{"name": name, "size": len(payload), "eTag": strings.Trim(annotation.ETag, `"`)})

	s3SetAnnotationVersionHeader(w, bucket, version.Object)
	w.Header().Set("ETag", annotation.ETag)
	w.Header().Set("x-amz-checksum-"+strings.ToLower(annotation.Checksum.Algorithm), annotation.Checksum.Value)
	w.Header().Set("x-amz-checksum-type", annotation.Checksum.Type)
	w.Header().Set(s3SSEHeader, s3AnnotationEncryption(version.Object))
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusOK)
	fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><PutObjectAnnotationOutput xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Key>%s</Key><AnnotationName>%s</AnnotationName></PutObjectAnnotationOutput>`,
		xmlEscape(key), xmlEscape(name))
}

// handleS3GetObjectAnnotation answers the annotation's payload, with its
// checksum when x-amz-checksum-mode is ENABLED.
func handleS3GetObjectAnnotation(w http.ResponseWriter, r *http.Request) {
	bucket, key := sim.PathParam(r, "bucket"), sim.PathParam(r, "key")
	name := r.URL.Query().Get("annotationName")
	version, ok := s3AddressedVersion(w, r)
	if !ok {
		return
	}
	annotation, ok := s3ObjectAnnotations.Get(s3AnnotationKey(s3ObjectKey(bucket, key), version.Object.VersionID, name))
	if !ok {
		S3ErrorXML(w, "NoSuchAnnotation", "The specified annotation does not exist on this object.",
			name, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	s3SetAnnotationVersionHeader(w, bucket, version.Object)
	w.Header().Set("ETag", annotation.ETag)
	w.Header().Set("Last-Modified", annotation.LastModified.Format(http.TimeFormat))
	w.Header().Set("Content-Length", strconv.Itoa(len(annotation.Payload)))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set(s3SSEHeader, s3AnnotationEncryption(version.Object))
	s3WriteChecksumHeaders(w, r, annotation.Checksum)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(annotation.Payload)
}

// handleS3DeleteObjectAnnotation removes one annotation for good, answering
// 204 whether or not it was there.
func handleS3DeleteObjectAnnotation(w http.ResponseWriter, r *http.Request) {
	bucket, key := sim.PathParam(r, "bucket"), sim.PathParam(r, "key")
	version, ok := s3AnnotationTarget(w, r)
	if !ok {
		return
	}
	annotationKey := s3AnnotationKey(s3ObjectKey(bucket, key), version.Object.VersionID, r.URL.Query().Get("annotationName"))
	if _, existed := s3ObjectAnnotations.Get(annotationKey); existed {
		s3ObjectAnnotations.Delete(annotationKey)
		s3NotifyAnnotation(s3RequesterOf(r), bucket, key, "ObjectAnnotation:Delete", version.Object,
			map[string]any{"name": r.URL.Query().Get("annotationName")})
	}
	s3SetAnnotationVersionHeader(w, bucket, version.Object)
	w.WriteHeader(http.StatusNoContent)
}

var errS3AnnotationResults = errors.New("max-annotation-results must be between 1 and 1000")

func s3AnnotationPageSize(value string) (int, error) {
	if value == "" {
		return s3AnnotationsPerObject, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < 1 || n > s3AnnotationsPerObject {
		return 0, errS3AnnotationResults
	}
	return n, nil
}

// handleS3ListObjectAnnotations lists a version's annotations in name order,
// under AnnotationPrefix, a page of max-annotation-results at a time.
func handleS3ListObjectAnnotations(w http.ResponseWriter, r *http.Request) {
	bucket, key := sim.PathParam(r, "bucket"), sim.PathParam(r, "key")
	version, ok := s3AddressedVersion(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	prefix := q.Get("annotation-prefix")
	maxResults, err := s3AnnotationPageSize(q.Get("max-annotation-results"))
	if err != nil {
		S3ErrorXML(w, "InvalidArgument", err.Error(), key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	var found []s3Annotation
	for _, row := range s3VersionAnnotations(s3ObjectKey(bucket, key), version.Object.VersionID) {
		if strings.HasPrefix(row.Item.Name, prefix) {
			found = append(found, row.Item)
		}
	}
	continuationToken := q.Get("continuation-token")
	start := 0
	if continuationToken != "" {
		start = sort.Search(len(found), func(i int) bool { return found[i].Name >= continuationToken })
	}
	end, nextToken := start+maxResults, ""
	if end < len(found) {
		nextToken = found[end].Name
	} else {
		end = len(found)
	}
	page := found[start:end]

	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
	sb.WriteString(`<ListObjectAnnotationsOutput xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
	fmt.Fprintf(&sb, `<Bucket>%s</Bucket><Key>%s</Key>`, xmlEscape(bucket), xmlEscape(key))
	if prefix != "" {
		fmt.Fprintf(&sb, `<AnnotationPrefix>%s</AnnotationPrefix>`, xmlEscape(prefix))
	}
	fmt.Fprintf(&sb, `<MaxAnnotationResults>%d</MaxAnnotationResults>`, maxResults)
	fmt.Fprintf(&sb, `<AnnotationCount>%d</AnnotationCount>`, len(page))
	if continuationToken != "" {
		fmt.Fprintf(&sb, `<ContinuationToken>%s</ContinuationToken>`, xmlEscape(continuationToken))
	}
	if nextToken != "" {
		fmt.Fprintf(&sb, `<NextContinuationToken>%s</NextContinuationToken>`, xmlEscape(nextToken))
	}
	sb.WriteString(`<Annotations>`)
	for _, annotation := range page {
		sb.WriteString(`<AnnotationEntry>`)
		fmt.Fprintf(&sb, `<AnnotationName>%s</AnnotationName>`, xmlEscape(annotation.Name))
		fmt.Fprintf(&sb, `<LastModified>%s</LastModified>`, annotation.LastModified.Format(time.RFC3339))
		fmt.Fprintf(&sb, `<ETag>%s</ETag>`, xmlEscape(annotation.ETag))
		if annotation.Checksum.Algorithm != "" {
			fmt.Fprintf(&sb, `<ChecksumAlgorithm>%s</ChecksumAlgorithm>`, annotation.Checksum.Algorithm)
		}
		fmt.Fprintf(&sb, `<Size>%d</Size>`, len(annotation.Payload))
		sb.WriteString(`</AnnotationEntry>`)
	}
	sb.WriteString(`</Annotations>`)
	sb.WriteString(`</ListObjectAnnotationsOutput>`)

	s3SetAnnotationVersionHeader(w, bucket, version.Object)
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, sb.String())
}
