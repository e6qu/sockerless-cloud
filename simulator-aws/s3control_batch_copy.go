package main

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// s3BatchCopyTarget is the bucket and key an S3PutObjectCopy task writes: the
// TargetResource bucket, under TargetKeyPrefix when the operation names one.
func s3BatchCopyTarget(operation s3ControlXMLNode, key string) (bucket, targetKey string, err error) {
	target := operation.ChildText("TargetResource")
	bucket, ok := strings.CutPrefix(target, "arn:aws:s3:::")
	if !ok || bucket == "" {
		return "", "", fmt.Errorf("the copy operation's TargetResource %q is not a bucket ARN", target)
	}
	bucket, arnPrefix, _ := strings.Cut(bucket, "/")
	targetKey = key
	for _, prefix := range []string{operation.ChildText("TargetKeyPrefix"), arnPrefix} {
		if prefix = strings.TrimSuffix(prefix, "/"); prefix != "" {
			targetKey = prefix + "/" + targetKey
		}
	}
	return bucket, targetKey, nil
}

// s3BatchCopyHeaders carries an S3CopyObjectOperation's settings onto the
// CopyObject request each task sends. NewObjectMetadata and NewObjectTagging
// replace the source's metadata and tags when present; otherwise CopyObject
// copies them.
func s3BatchCopyHeaders(operation s3ControlXMLNode) (http.Header, error) {
	h := http.Header{}
	set := func(header, value string) {
		if value != "" {
			h.Set(header, value)
		}
	}
	set("x-amz-acl", operation.ChildText("CannedAccessControlList"))
	if grants, ok := operation.Child("AccessControlGrants"); ok {
		for _, grant := range grants.Children {
			grantee, _ := grant.Child("Grantee")
			permission := strings.ToLower(strings.ReplaceAll(grant.ChildText("Permission"), "_", "-"))
			value := fmt.Sprintf("%s=%q", grantee.ChildText("TypeIdentifier"), grantee.ChildText("Identifier"))
			if existing := h.Get("x-amz-grant-" + permission); existing != "" {
				value = existing + ", " + value
			}
			h.Set("x-amz-grant-"+permission, value)
		}
	}
	set("x-amz-metadata-directive", operation.ChildText("MetadataDirective"))
	for member, header := range map[string]string{
		"ModifiedSinceConstraint":   "x-amz-copy-source-if-modified-since",
		"UnModifiedSinceConstraint": "x-amz-copy-source-if-unmodified-since",
	} {
		if value := operation.ChildText(member); value != "" {
			at, err := time.Parse(time.RFC3339, value)
			if err != nil {
				return nil, fmt.Errorf("the copy operation's %s %q is not a timestamp", member, value)
			}
			h.Set(header, at.UTC().Format(http.TimeFormat))
		}
	}
	if metadata, ok := operation.Child("NewObjectMetadata"); ok {
		if h.Get("x-amz-metadata-directive") == "" {
			h.Set("x-amz-metadata-directive", "REPLACE")
		}
		set("Cache-Control", metadata.ChildText("CacheControl"))
		set("Content-Disposition", metadata.ChildText("ContentDisposition"))
		set("Content-Encoding", metadata.ChildText("ContentEncoding"))
		set("Content-Language", metadata.ChildText("ContentLanguage"))
		set("Content-Type", metadata.ChildText("ContentType"))
		if expires := metadata.ChildText("HttpExpiresDate"); expires != "" {
			at, err := time.Parse(time.RFC3339, expires)
			if err != nil {
				return nil, fmt.Errorf("the copy operation's HttpExpiresDate %q is not a timestamp", expires)
			}
			h.Set("Expires", at.UTC().Format(http.TimeFormat))
		}
		if user, ok := metadata.Child("UserMetadata"); ok {
			for _, entry := range user.Children {
				h.Set("x-amz-meta-"+strings.ToLower(entry.ChildText("key")), entry.ChildText("value"))
			}
		}
		switch metadata.ChildText("SSEAlgorithm") {
		case "AES256":
			h.Set(s3SSEHeader, s3SSES3Algorithm)
		case "KMS":
			h.Set(s3SSEHeader, s3SSEKMSAlgorithm)
		}
	}
	if tagging, ok := operation.Child("NewObjectTagging"); ok {
		tags := url.Values{}
		for _, tag := range tagging.Children {
			tags.Add(tag.ChildText("Key"), tag.ChildText("Value"))
		}
		h.Set("x-amz-tagging-directive", "REPLACE")
		set("x-amz-tagging", tags.Encode())
	}
	set(s3WebsiteRedirectHeader, operation.ChildText("RedirectLocation"))
	if operation.ChildText("RequesterPays") == "true" {
		h.Set("x-amz-request-payer", "requester")
	}
	set("x-amz-storage-class", operation.ChildText("StorageClass"))
	if key := operation.ChildText("SSEAwsKmsKeyId"); key != "" {
		if h.Get(s3SSEHeader) == "" {
			h.Set(s3SSEHeader, s3SSEKMSAlgorithm)
		}
		h.Set(s3SSEKMSKeyHeader, key)
	}
	if operation.ChildText("BucketKeyEnabled") == "true" {
		h.Set(s3SSEBucketKeyHeader, "true")
	}
	set("x-amz-object-lock-legal-hold", operation.ChildText("ObjectLockLegalHoldStatus"))
	set("x-amz-object-lock-mode", operation.ChildText("ObjectLockMode"))
	set("x-amz-object-lock-retain-until-date", operation.ChildText("ObjectLockRetainUntilDate"))
	set("x-amz-object-lock-event-hold", operation.ChildText("ObjectLockEventHold"))
	if duration, ok := operation.Child("ObjectLockEventHoldDuration"); ok {
		set("x-amz-object-lock-event-hold-duration-days", duration.ChildText("Days"))
		set("x-amz-object-lock-event-hold-duration-years", duration.ChildText("Years"))
	}
	set("x-amz-checksum-algorithm", operation.ChildText("ChecksumAlgorithm"))
	set("x-amz-object-annotation-directive", operation.ChildText("AnnotationDirective"))
	return h, nil
}

// s3BatchRetentionRequest is the PutObjectRetention body and headers an
// S3PutObjectRetention task sends: the operation's Retention as the request's
// Retention, and its BypassGovernanceRetention as the bypass header.
func s3BatchRetentionRequest(operation s3ControlXMLNode) ([]byte, http.Header, error) {
	retention, _ := operation.Child("Retention")
	out := struct {
		XMLName           xml.Name             `xml:"Retention"`
		Xmlns             string               `xml:"xmlns,attr"`
		Mode              string               `xml:"Mode,omitempty"`
		RetainUntilDate   string               `xml:"RetainUntilDate,omitempty"`
		EventHold         string               `xml:"EventHold,omitempty"`
		EventHoldDuration *s3EventHoldDuration `xml:"EventHoldDuration,omitempty"`
	}{
		Xmlns: "http://s3.amazonaws.com/doc/2006-03-01/",
		Mode:  retention.ChildText("Mode"), RetainUntilDate: retention.ChildText("RetainUntilDate"),
		EventHold: retention.ChildText("EventHold"),
	}
	if duration, ok := retention.Child("EventHoldDuration"); ok {
		out.EventHoldDuration = &s3EventHoldDuration{}
		for member, period := range map[string]*int{"Days": &out.EventHoldDuration.Days, "Years": &out.EventHoldDuration.Years} {
			if value := duration.ChildText(member); value != "" {
				n, err := strconv.Atoi(value)
				if err != nil {
					return nil, nil, fmt.Errorf("the retention's EventHoldDuration %s %q is not a number", member, value)
				}
				*period = n
			}
		}
	}
	body, err := xml.Marshal(out)
	if err != nil {
		return nil, nil, err
	}
	header := http.Header{"Content-Type": {"application/xml"}}
	if operation.ChildText("BypassGovernanceRetention") == "true" {
		header.Set("x-amz-bypass-governance-retention", "true")
	}
	return body, header, nil
}
