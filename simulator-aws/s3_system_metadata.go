package main

import (
	"net/http"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/blobstore"
)

// s3SystemMetadata is the system-defined metadata PutObject,
// CreateMultipartUpload and CopyObject take as request headers and GetObject
// and HeadObject answer as the same headers.
type s3SystemMetadata struct {
	CacheControl            string `json:",omitempty"`
	ContentDisposition      string `json:",omitempty"`
	ContentEncoding         string `json:",omitempty"`
	ContentLanguage         string `json:",omitempty"`
	Expires                 string `json:",omitempty"`
	WebsiteRedirectLocation string `json:",omitempty"`
}

const s3WebsiteRedirectHeader = "x-amz-website-redirect-location"

func s3RequestSystemMetadata(h http.Header) s3SystemMetadata {
	return s3SystemMetadata{
		CacheControl:            h.Get("Cache-Control"),
		ContentDisposition:      h.Get("Content-Disposition"),
		ContentEncoding:         s3StoredContentEncoding(h.Get("Content-Encoding")),
		ContentLanguage:         h.Get("Content-Language"),
		Expires:                 h.Get("Expires"),
		WebsiteRedirectLocation: h.Get(s3WebsiteRedirectHeader),
	}
}

// aws-chunked names the upload's chunk framing, which S3 unwraps; the
// encodings listed with it describe the object's content
// (s3-checking-object-integrity-upload: "Content-Encoding: aws-chunked, gzip").
func s3StoredContentEncoding(value string) string {
	var kept []string
	for _, encoding := range strings.Split(value, ",") {
		if encoding = strings.TrimSpace(encoding); encoding != "" && !strings.EqualFold(encoding, "aws-chunked") {
			kept = append(kept, encoding)
		}
	}
	return strings.Join(kept, ",")
}

func (m s3SystemMetadata) setHeaders(h http.Header) {
	for name, value := range map[string]string{
		"Cache-Control":         m.CacheControl,
		"Content-Disposition":   m.ContentDisposition,
		"Content-Encoding":      m.ContentEncoding,
		"Content-Language":      m.ContentLanguage,
		"Expires":               m.Expires,
		s3WebsiteRedirectHeader: m.WebsiteRedirectLocation,
	} {
		if value != "" {
			h.Set(name, value)
		}
	}
}

// s3ResponseOverrides are GetObject's and HeadObject's response-* query
// parameters, each setting the response header it names.
var s3ResponseOverrides = map[string]string{
	"response-cache-control":       "Cache-Control",
	"response-content-disposition": "Content-Disposition",
	"response-content-encoding":    "Content-Encoding",
	"response-content-language":    "Content-Language",
	"response-content-type":        "Content-Type",
	"response-expires":             "Expires",
}

// s3RefuseAnonymousOverrides answers the 400 S3 gives an unsigned GetObject
// or HeadObject carrying response-* parameters, which only a signed request
// or a presigned URL may set, and reports whether it did.
func s3RefuseAnonymousOverrides(w http.ResponseWriter, r *http.Request, key string) bool {
	if iamAccessKeyIDFromRequest(r) != "" || iamDeliverySource(r) != nil {
		return false
	}
	query := r.URL.Query()
	for parameter := range s3ResponseOverrides {
		if query.Has(parameter) {
			S3ErrorXML(w, "InvalidRequest", "Request specific response headers cannot be used for anonymous GET requests.",
				key, sim.RequestID(r.Context()), http.StatusBadRequest)
			return true
		}
	}
	return false
}

func s3ApplyResponseOverrides(h http.Header, r *http.Request) {
	query := r.URL.Query()
	for parameter, header := range s3ResponseOverrides {
		if query.Has(parameter) {
			h.Set(header, query.Get(parameter))
		}
	}
}

// s3CopySourceConditions evaluates CopyObject's x-amz-copy-source-if-*
// headers against the source the way the matching HTTP conditions are: an
// If-Match that holds overrides a failing If-Unmodified-Since, and an
// If-None-Match that fails overrides a holding If-Modified-Since, each unmet
// condition answering 412.
func s3CopySourceConditions(h http.Header, src S3Object) blobstore.Outcome {
	conditions := http.Header{}
	for header, condition := range map[string]string{
		"x-amz-copy-source-if-match":            "If-Match",
		"x-amz-copy-source-if-none-match":       "If-None-Match",
		"x-amz-copy-source-if-modified-since":   "If-Modified-Since",
		"x-amz-copy-source-if-unmodified-since": "If-Unmodified-Since",
	} {
		if value := h.Get(header); value != "" {
			conditions.Set(condition, value)
		}
	}
	return blobstore.EvaluateHTTP(conditions, blobstore.Validators{ETag: src.ETag, Modified: src.LastModified, Exists: true}, blobstore.Modify)
}

// s3RequestedTags reads a write's x-amz-tagging header, answering the refusal
// itself when the header does not parse.
func s3RequestedTags(w http.ResponseWriter, r *http.Request, key string) (map[string]string, bool) {
	tags, err := s3RequestObjectTagging(r.Header.Get("x-amz-tagging"))
	if err != nil {
		S3ErrorXML(w, "InvalidArgument", "The header 'x-amz-tagging' shall be encoded as UTF-8 then URLEncoded URL query parameters without tag name duplicates.",
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return nil, false
	}
	return tags, true
}

// The tags belong to the object a write made, so an overwrite that carries
// none leaves the new object untagged.
func s3SetObjectTags(bucket, key string, tags map[string]string) {
	if len(tags) > 0 {
		s3ObjectTags.Put(bucket+"/"+key, tags)
	} else {
		s3ObjectTags.Delete(bucket + "/" + key)
	}
}
