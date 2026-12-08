package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// s3EmptyObjectETag is the MD5 of no bytes, which ev-events prints as a
// delete marker's etag.
const s3EmptyObjectETag = "d41d8cd98f00b204e9800998ecf8427e"

// s3EventBridgeDetailTypes maps an S3 event type to the detail type
// ev-mapping-troubleshooting gives it on Amazon EventBridge. An event type
// it does not list, such as a replication event, does not reach EventBridge.
var s3EventBridgeDetailTypes = map[string]string{
	"ObjectCreated:Put":                       "Object Created",
	"ObjectCreated:Post":                      "Object Created",
	"ObjectCreated:Copy":                      "Object Created",
	"ObjectCreated:CompleteMultipartUpload":   "Object Created",
	"MultipartUpload:PartUploaded":            "Object Multipart Upload Part Created",
	"MultipartUpload:PartCopied":              "Object Multipart Upload Part Created",
	"MultipartUpload:Aborted":                 "Object Multipart Upload Aborted",
	"ObjectRemoved:Delete":                    "Object Deleted",
	"ObjectRemoved:DeleteMarkerCreated":       "Object Deleted",
	"LifecycleExpiration:Delete":              "Object Deleted",
	"LifecycleExpiration:DeleteMarkerCreated": "Object Deleted",
	"ObjectRestore:Post":                      "Object Restore Initiated",
	"ObjectRestore:Completed":                 "Object Restore Completed",
	"ObjectRestore:Delete":                    "Object Restore Expired",
	"LifecycleTransition":                     "Object Storage Class Changed",
	"IntelligentTiering":                      "Object Access Tier Changed",
	"ObjectTagging:Put":                       "Object Tags Added",
	"ObjectTagging:Delete":                    "Object Tags Deleted",
	"ObjectAcl:Put":                           "Object ACL Updated",
	"ObjectAnnotation:Put":                    "Object Annotation Created",
	"ObjectAnnotation:Delete":                 "Object Annotation Removed",
	"ObjectRetention:Put":                     "Object Retention Updated",
}

// s3EventBridgeReasons is each event type's reason member, as ev-events
// names the API behind it.
var s3EventBridgeReasons = map[string]string{
	"ObjectCreated:Put":                       "PutObject",
	"ObjectCreated:Post":                      "POST Object",
	"ObjectCreated:Copy":                      "CopyObject",
	"ObjectCreated:CompleteMultipartUpload":   "CompleteMultipartUpload",
	"MultipartUpload:PartUploaded":            "UploadPart",
	"MultipartUpload:PartCopied":              "UploadPartCopy",
	"ObjectRemoved:Delete":                    "DeleteObject",
	"ObjectRemoved:DeleteMarkerCreated":       "DeleteObject",
	"LifecycleExpiration:Delete":              "Lifecycle Expiration",
	"LifecycleExpiration:DeleteMarkerCreated": "Lifecycle Expiration",
	"ObjectAnnotation:Put":                    "PutObjectAnnotation",
	"ObjectAnnotation:Delete":                 "DeleteObjectAnnotation",
}

// s3EventBridgeCarriesSize reports whether an event's object names its size:
// ev-events prints none for a delete or an annotation or retention change.
func s3EventBridgeCarriesSize(eventName string) bool {
	switch {
	case strings.HasPrefix(eventName, "ObjectRemoved:"), strings.HasPrefix(eventName, "LifecycleExpiration:"),
		strings.HasPrefix(eventName, "ObjectAnnotation:"), eventName == "ObjectRetention:Put":
		return false
	}
	return true
}

// s3SendToEventBridge puts record's event on the default event bus as
// ev-events shapes it, when the bucket's configuration turns EventBridge on.
func s3SendToEventBridge(q *s3Requester, bucket, eventName string, record map[string]any, storageClass string) {
	detailType, ok := s3EventBridgeDetailTypes[eventName]
	if !ok {
		return
	}
	if cfg, ok := s3StoredNotification(bucket); !ok || cfg.EventBridge == nil {
		return
	}
	source := s3RecordObject(record)
	object := map[string]any{"key": source["key"]}
	deleted := strings.HasPrefix(eventName, "ObjectRemoved:") || strings.HasPrefix(eventName, "LifecycleExpiration:")
	marker := strings.HasSuffix(eventName, "DeleteMarkerCreated")
	if s3EventBridgeCarriesSize(eventName) {
		object["size"] = source["size"]
	}
	switch {
	case marker:
		object["etag"] = s3EmptyObjectETag
	case !deleted:
		object["etag"] = source["eTag"]
	}
	if v, ok := source["versionId"]; ok {
		object["version-id"] = v
	}
	// ev-events prints a sequencer on an annotation or retention change too,
	// where the notification record carries none.
	if v, ok := source["sequencer"]; ok {
		object["sequencer"] = v
	} else if strings.HasPrefix(eventName, "ObjectAnnotation:") || eventName == "ObjectRetention:Put" {
		object["sequencer"] = fmt.Sprintf("%016X", time.Now().UnixNano())
	}
	if v, ok := source["hasObjectAnnotation"]; ok {
		object["has-object-annotation"] = v
	}

	detail := map[string]any{
		"version":       "0",
		"event-version": "1.3",
		"bucket":        map[string]any{"name": bucket},
		"object":        object,
	}
	switch {
	case eventName == "ObjectRestore:Completed":
		detail["requester"] = "s3.amazonaws.com"
		if q != nil {
			detail["request-id"] = q.RequestID
		}
	case q != nil:
		detail["request-id"] = q.RequestID
		detail["requester"] = q.Requester
		if !q.Lifecycle {
			detail["source-ip-address"] = q.SourceIP
		}
	}
	if reason, ok := s3EventBridgeReasons[eventName]; ok {
		detail["reason"] = reason
	}
	if deleted {
		detail["deletion-type"] = "Permanently Deleted"
		if marker {
			detail["deletion-type"] = "Delete Marker Created"
		}
	}
	if strings.HasPrefix(eventName, "ObjectRestore:") && eventName != "ObjectRestore:Delete" {
		detail["source-storage-class"] = storageClass
	}
	if eventName == "LifecycleTransition" {
		detail["destination-storage-class"] = storageClass
	}
	if glacier, ok := record["glacierEventData"].(map[string]any); ok {
		restore, _ := glacier["restoreEventData"].(map[string]any)
		if expiry, ok := restore["lifecycleRestorationExpiryTime"].(string); ok {
			if t, err := time.Parse("2006-01-02T15:04:05.000Z", expiry); err == nil {
				detail["restore-expiry-time"] = t.UTC().Format(time.RFC3339)
			}
		}
	}
	if retention, ok := record["objectRetentionEventData"].(map[string]any); ok {
		data := map[string]any{"mode": retention["mode"]}
		for from, to := range map[string]string{"retainUntilDate": "retain-until-date", "eventHold": "event-hold", "eventHoldDuration": "event-hold-duration"} {
			if v, ok := retention[from]; ok {
				data[to] = v
			}
		}
		detail["object-retention-event-data"] = data
	}
	if upload, ok := record["multipartUploadEventData"].(map[string]any); ok {
		data := map[string]any{}
		for from, to := range map[string]string{"uploadId": "upload-id", "partNumber": "part-number", "partSize": "part-size", "partETag": "part-etag"} {
			if v, ok := upload[from]; ok {
				data[to] = v
			}
		}
		detail["multipart-upload-event-data"] = data
	}
	if annotation, ok := record["objectAnnotation"].(map[string]any); ok {
		data := map[string]any{"name": annotation["name"]}
		if v, ok := annotation["size"]; ok {
			data["size"] = v
		}
		if v, ok := annotation["eTag"]; ok {
			data["etag"] = v
		}
		detail["object-annotation"] = data
	}
	body, err := json.Marshal(detail)
	if err != nil {
		panic(err)
	}
	ebPutServiceEvent("aws.s3", detailType, string(body), []string{s3BucketARN(bucket)})
}
