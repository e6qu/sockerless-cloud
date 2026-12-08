package main

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// s3MetadataConfig holds a bucket's S3 Metadata configuration
// (?metadataConfiguration) and echoes the destination, journal and inventory the
// client asked for. No S3 Tables backend runs, so the tables report created and
// ACTIVE.
type s3MetadataConfig struct {
	// Always true: the journal table is required.
	JournalRecordExpirationDays int
	// InventoryEnabled mirrors the InventoryTableConfiguration's
	// ConfigurationState (ENABLED/DISABLED), empty when no inventory
	// table was requested.
	InventoryState string
	// AnnotationState mirrors the AnnotationTableConfiguration's
	// ConfigurationState (ENABLED/DISABLED), empty when no annotation
	// table was requested. AnnotationRole is the Role the configuration
	// names for the annotation table.
	AnnotationState string
	AnnotationRole  string
}

// s3MetadataTableConfig holds the legacy S3 Metadata table configuration
// (?metadataTable): the destination table bucket the client named.
type s3MetadataTableConfig struct {
	TableBucketArn string
	TableName      string
}

var (
	s3MetadataConfigs      sim.Store[s3MetadataConfig]
	s3MetadataTableConfigs sim.Store[s3MetadataTableConfig]
	s3AbacStatus           sim.Store[string]
)

// The MetadataConfiguration payload, modelled only as far as the simulator echoes it.
type s3MetadataConfigurationBody struct {
	XMLName                   xml.Name `xml:"MetadataConfiguration"`
	JournalTableConfiguration struct {
		RecordExpiration struct {
			Expiration string `xml:"Expiration"`
			Days       int    `xml:"Days"`
		} `xml:"RecordExpiration"`
	} `xml:"JournalTableConfiguration"`
	InventoryTableConfiguration struct {
		ConfigurationState string `xml:"ConfigurationState"`
	} `xml:"InventoryTableConfiguration"`
}

func handleS3CreateBucketMetadataConfiguration(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	if _, ok := s3Buckets_.Get(bucket); !ok {
		S3ErrorXML(w, "NoSuchBucket", "The specified bucket does not exist",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	if _, exists := s3MetadataConfigs.Get(bucket); exists {
		S3ErrorXML(w, "MetadataTableAlreadyExistsError",
			"A metadata configuration already exists for this bucket. Delete it before creating a new one.",
			bucket, sim.RequestID(r.Context()), http.StatusConflict)
		return
	}

	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		S3ErrorXML(w, "IncompleteBody", "Failed to read request body: "+err.Error(),
			bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	var doc s3MetadataConfigurationBody
	if len(body) > 0 {
		if err := xml.Unmarshal(body, &doc); err != nil {
			S3ErrorXML(w, "MalformedXML", "The XML you provided was not well-formed: "+err.Error(),
				bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
			return
		}
	}
	cfg := s3MetadataConfig{
		JournalRecordExpirationDays: doc.JournalTableConfiguration.RecordExpiration.Days,
		InventoryState:              doc.InventoryTableConfiguration.ConfigurationState,
	}
	s3MetadataConfigs.Put(bucket, cfg)

	w.WriteHeader(http.StatusOK)
}

func handleS3GetBucketMetadataConfiguration(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	if _, ok := s3Buckets_.Get(bucket); !ok {
		S3ErrorXML(w, "NoSuchBucket", "The specified bucket does not exist",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	cfg, ok := s3MetadataConfigs.Get(bucket)
	if !ok {
		S3ErrorXML(w, "MetadataTableConfigNotFoundError",
			"The metadata configuration does not exist for this bucket.",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}

	tableBucketArn := fmt.Sprintf("arn:aws:s3tables:%s:%s:bucket/aws-s3", awsRegion(), awsAccountID())
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
	sb.WriteString(`<GetBucketMetadataConfigurationResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
	sb.WriteString(`<MetadataConfigurationResult>`)
	sb.WriteString(`<DestinationResult>`)
	sb.WriteString(`<TableBucketType>aws</TableBucketType>`)
	fmt.Fprintf(&sb, `<TableBucketArn>%s</TableBucketArn>`, tableBucketArn)
	sb.WriteString(`<TableNamespace>aws_s3_metadata</TableNamespace>`)
	sb.WriteString(`</DestinationResult>`)
	sb.WriteString(`<JournalTableConfigurationResult>`)
	sb.WriteString(`<TableStatus>ACTIVE</TableStatus>`)
	fmt.Fprintf(&sb, `<TableName>%s-journal</TableName>`, bucket)
	fmt.Fprintf(&sb, `<TableArn>%s/table/%s-journal</TableArn>`, tableBucketArn, bucket)
	sb.WriteString(`<RecordExpiration>`)
	if cfg.JournalRecordExpirationDays > 0 {
		sb.WriteString(`<Expiration>ENABLED</Expiration>`)
		fmt.Fprintf(&sb, `<Days>%d</Days>`, cfg.JournalRecordExpirationDays)
	} else {
		sb.WriteString(`<Expiration>DISABLED</Expiration>`)
	}
	sb.WriteString(`</RecordExpiration>`)
	sb.WriteString(`</JournalTableConfigurationResult>`)
	if cfg.InventoryState != "" {
		sb.WriteString(`<InventoryTableConfigurationResult>`)
		fmt.Fprintf(&sb, `<ConfigurationState>%s</ConfigurationState>`, xmlEscape(cfg.InventoryState))
		if strings.EqualFold(cfg.InventoryState, "ENABLED") {
			sb.WriteString(`<TableStatus>ACTIVE</TableStatus>`)
			fmt.Fprintf(&sb, `<TableName>%s-inventory</TableName>`, bucket)
			fmt.Fprintf(&sb, `<TableArn>%s/table/%s-inventory</TableArn>`, tableBucketArn, bucket)
		}
		sb.WriteString(`</InventoryTableConfigurationResult>`)
	}
	if cfg.AnnotationState != "" {
		sb.WriteString(`<AnnotationTableConfigurationResult>`)
		fmt.Fprintf(&sb, `<ConfigurationState>%s</ConfigurationState>`, xmlEscape(cfg.AnnotationState))
		if strings.EqualFold(cfg.AnnotationState, "ENABLED") {
			sb.WriteString(`<TableStatus>ACTIVE</TableStatus>`)
			fmt.Fprintf(&sb, `<TableName>%s-annotation</TableName>`, bucket)
			fmt.Fprintf(&sb, `<TableArn>%s/table/%s-annotation</TableArn>`, tableBucketArn, bucket)
		}
		if cfg.AnnotationRole != "" {
			fmt.Fprintf(&sb, `<Role>%s</Role>`, xmlEscape(cfg.AnnotationRole))
		}
		sb.WriteString(`</AnnotationTableConfigurationResult>`)
	}
	sb.WriteString(`</MetadataConfigurationResult>`)
	sb.WriteString(`</GetBucketMetadataConfigurationResult>`)

	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, sb.String())
}

func handleS3DeleteBucketMetadataConfiguration(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	if _, ok := s3Buckets_.Get(bucket); !ok {
		S3ErrorXML(w, "NoSuchBucket", "The specified bucket does not exist",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	s3MetadataConfigs.Delete(bucket)
	w.WriteHeader(http.StatusNoContent)
}

// UpdateBucketMetadataInventoryTableConfiguration /
// UpdateBucketMetadataJournalTableConfiguration mutate sub-configs of
// an existing V2 metadata configuration. Both return 200 with no body.

type s3InventoryTableUpdateBody struct {
	XMLName            xml.Name `xml:"InventoryTableConfiguration"`
	ConfigurationState string   `xml:"ConfigurationState"`
}

func handleS3UpdateBucketMetadataInventoryTable(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	if _, ok := s3Buckets_.Get(bucket); !ok {
		S3ErrorXML(w, "NoSuchBucket", "The specified bucket does not exist",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	cfg, ok := s3MetadataConfigs.Get(bucket)
	if !ok {
		S3ErrorXML(w, "MetadataTableConfigNotFoundError",
			"The metadata configuration does not exist for this bucket.",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	defer r.Body.Close()
	body, _ := io.ReadAll(r.Body)
	var doc s3InventoryTableUpdateBody
	if len(body) > 0 {
		if err := xml.Unmarshal(body, &doc); err != nil {
			S3ErrorXML(w, "MalformedXML", "The XML you provided was not well-formed: "+err.Error(),
				bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
			return
		}
	}
	cfg.InventoryState = doc.ConfigurationState
	s3MetadataConfigs.Put(bucket, cfg)
	w.WriteHeader(http.StatusOK)
}

// UpdateBucketMetadataAnnotationTableConfiguration turns the annotation table
// of an existing metadata configuration on or off (?metadataAnnotationTable).

type s3AnnotationTableUpdateBody struct {
	XMLName            xml.Name `xml:"AnnotationTableConfiguration"`
	ConfigurationState string   `xml:"ConfigurationState"`
	Role               string   `xml:"Role"`
}

func handleS3UpdateBucketMetadataAnnotationTable(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	if _, ok := s3Buckets_.Get(bucket); !ok {
		S3ErrorXML(w, "NoSuchBucket", "The specified bucket does not exist",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	cfg, ok := s3MetadataConfigs.Get(bucket)
	if !ok {
		S3ErrorXML(w, "MetadataTableConfigNotFoundError",
			"The metadata configuration does not exist for this bucket.",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	defer r.Body.Close()
	body, _ := io.ReadAll(r.Body)
	var doc s3AnnotationTableUpdateBody
	if len(body) > 0 {
		if err := xml.Unmarshal(body, &doc); err != nil {
			S3ErrorXML(w, "MalformedXML", "The XML you provided was not well-formed: "+err.Error(),
				bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
			return
		}
	}
	if doc.ConfigurationState == "" {
		S3ErrorXML(w, "MalformedXML", "AnnotationTableConfiguration requires a ConfigurationState.",
			bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	cfg.AnnotationState = doc.ConfigurationState
	cfg.AnnotationRole = doc.Role
	s3MetadataConfigs.Put(bucket, cfg)
	w.WriteHeader(http.StatusOK)
}

type s3JournalTableUpdateBody struct {
	XMLName          xml.Name `xml:"JournalTableConfiguration"`
	RecordExpiration struct {
		Expiration string `xml:"Expiration"`
		Days       int    `xml:"Days"`
	} `xml:"RecordExpiration"`
}

func handleS3UpdateBucketMetadataJournalTable(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	if _, ok := s3Buckets_.Get(bucket); !ok {
		S3ErrorXML(w, "NoSuchBucket", "The specified bucket does not exist",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	cfg, ok := s3MetadataConfigs.Get(bucket)
	if !ok {
		S3ErrorXML(w, "MetadataTableConfigNotFoundError",
			"The metadata configuration does not exist for this bucket.",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	defer r.Body.Close()
	body, _ := io.ReadAll(r.Body)
	var doc s3JournalTableUpdateBody
	if len(body) > 0 {
		if err := xml.Unmarshal(body, &doc); err != nil {
			S3ErrorXML(w, "MalformedXML", "The XML you provided was not well-formed: "+err.Error(),
				bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
			return
		}
	}
	cfg.JournalRecordExpirationDays = doc.RecordExpiration.Days
	s3MetadataConfigs.Put(bucket, cfg)
	w.WriteHeader(http.StatusOK)
}

type s3MetadataTableBody struct {
	XMLName             xml.Name `xml:"MetadataTableConfiguration"`
	S3TablesDestination struct {
		TableBucketArn string `xml:"TableBucketArn"`
		TableName      string `xml:"TableName"`
	} `xml:"S3TablesDestination"`
}

func handleS3CreateBucketMetadataTableConfiguration(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	if _, ok := s3Buckets_.Get(bucket); !ok {
		S3ErrorXML(w, "NoSuchBucket", "The specified bucket does not exist",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	if _, exists := s3MetadataTableConfigs.Get(bucket); exists {
		S3ErrorXML(w, "MetadataTableAlreadyExistsError",
			"A metadata table configuration already exists for this bucket. Delete it before creating a new one.",
			bucket, sim.RequestID(r.Context()), http.StatusConflict)
		return
	}

	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		S3ErrorXML(w, "IncompleteBody", "Failed to read request body: "+err.Error(),
			bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	var doc s3MetadataTableBody
	if len(body) > 0 {
		if err := xml.Unmarshal(body, &doc); err != nil {
			S3ErrorXML(w, "MalformedXML", "The XML you provided was not well-formed: "+err.Error(),
				bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
			return
		}
	}
	s3MetadataTableConfigs.Put(bucket, s3MetadataTableConfig{
		TableBucketArn: doc.S3TablesDestination.TableBucketArn,
		TableName:      doc.S3TablesDestination.TableName,
	})
	w.WriteHeader(http.StatusOK)
}

func handleS3GetBucketMetadataTableConfiguration(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	if _, ok := s3Buckets_.Get(bucket); !ok {
		S3ErrorXML(w, "NoSuchBucket", "The specified bucket does not exist",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	cfg, ok := s3MetadataTableConfigs.Get(bucket)
	if !ok {
		S3ErrorXML(w, "MetadataTableConfigNotFoundError",
			"The metadata table configuration does not exist for this bucket.",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	tableArn := cfg.TableBucketArn + "/table/" + cfg.TableName
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
	sb.WriteString(`<GetBucketMetadataTableConfigurationResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
	sb.WriteString(`<MetadataTableConfigurationResult>`)
	sb.WriteString(`<S3TablesDestinationResult>`)
	fmt.Fprintf(&sb, `<TableBucketArn>%s</TableBucketArn>`, xmlEscape(cfg.TableBucketArn))
	fmt.Fprintf(&sb, `<TableName>%s</TableName>`, xmlEscape(cfg.TableName))
	fmt.Fprintf(&sb, `<TableArn>%s</TableArn>`, xmlEscape(tableArn))
	sb.WriteString(`<TableNamespace>aws_s3_metadata</TableNamespace>`)
	sb.WriteString(`</S3TablesDestinationResult>`)
	sb.WriteString(`</MetadataTableConfigurationResult>`)
	sb.WriteString(`<Status>ACTIVE</Status>`)
	sb.WriteString(`</GetBucketMetadataTableConfigurationResult>`)

	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, sb.String())
}

func handleS3DeleteBucketMetadataTableConfiguration(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	if _, ok := s3Buckets_.Get(bucket); !ok {
		S3ErrorXML(w, "NoSuchBucket", "The specified bucket does not exist",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	s3MetadataTableConfigs.Delete(bucket)
	w.WriteHeader(http.StatusNoContent)
}

type s3AbacStatusBody struct {
	XMLName xml.Name `xml:"AbacStatus"`
	Status  string   `xml:"Status"`
}

func handleS3PutBucketAbac(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	if _, ok := s3Buckets_.Get(bucket); !ok {
		S3ErrorXML(w, "NoSuchBucket", "The specified bucket does not exist",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		S3ErrorXML(w, "IncompleteBody", "Failed to read request body: "+err.Error(),
			bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	var doc s3AbacStatusBody
	if len(body) > 0 {
		if err := xml.Unmarshal(body, &doc); err != nil {
			S3ErrorXML(w, "MalformedXML", "The XML you provided was not well-formed: "+err.Error(),
				bucket, sim.RequestID(r.Context()), http.StatusBadRequest)
			return
		}
	}
	s3AbacStatus.Put(bucket, doc.Status)
	w.WriteHeader(http.StatusOK)
}

func handleS3GetBucketAbac(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	if _, ok := s3Buckets_.Get(bucket); !ok {
		S3ErrorXML(w, "NoSuchBucket", "The specified bucket does not exist",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	status, _ := s3AbacStatus.Get(bucket)
	if status == "" {
		// S3 reports ABAC Disabled until it is enabled.
		status = "Disabled"
	}
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
	sb.WriteString(`<AbacStatus xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
	fmt.Fprintf(&sb, `<Status>%s</Status>`, xmlEscape(status))
	sb.WriteString(`</AbacStatus>`)

	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, sb.String())
}

func handleS3RenameObject(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	destKey := sim.PathParam(r, "key")
	if _, ok := s3Buckets_.Get(bucket); !ok {
		S3ErrorXML(w, "NoSuchBucket", "The specified bucket does not exist",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	rename := r.Header.Get("x-amz-rename-source")
	if rename == "" {
		S3ErrorXML(w, "InvalidRequest",
			"The x-amz-rename-source header is required for RenameObject.",
			destKey, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	// x-amz-rename-source is URL-encoded "/<bucket>/<key>" (or "<bucket>/<key>").
	srcKey := s3RenameSourceKey(rename)
	if srcKey == "" {
		S3ErrorXML(w, "InvalidArgument",
			"The x-amz-rename-source header value is malformed.",
			destKey, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	srcStoreKey := s3ObjectKey(bucket, srcKey)
	// Destination conditional headers (optimistic concurrency on the target).
	condition := s3WriteCondition(r.Header)
	annotations := s3VersionAnnotations(srcStoreKey, "")
	_, err := s3MoveObject(srcStoreKey, s3ObjectKey(bucket, destKey), condition)
	switch {
	case errors.Is(err, errS3NoSuchKey):
		S3ErrorXML(w, "NoSuchKey", "The specified key does not exist.",
			srcKey, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	case errors.Is(err, errS3PreconditionFailed):
		S3ErrorXML(w, "PreconditionFailed", "At least one of the pre-conditions you specified did not hold",
			destKey, sim.RequestID(r.Context()), http.StatusPreconditionFailed)
		return
	case err != nil:
		S3ErrorXML(w, "InternalError", err.Error(), destKey, sim.RequestID(r.Context()), http.StatusInternalServerError)
		return
	}
	destStoreKey := s3ObjectKey(bucket, destKey)
	s3DropVersionAnnotations(destStoreKey, "")
	for _, row := range annotations {
		s3ObjectAnnotations.Delete(row.ID)
		moved := row.Item
		moved.Owner = destStoreKey
		s3ObjectAnnotations.Put(s3AnnotationKey(destStoreKey, "", moved.Name), moved)
	}

	w.WriteHeader(http.StatusOK)
}

// s3RenameSourceKey extracts the object key from an x-amz-rename-source
// header value ("/bucket/key" or "bucket/key", URL-encoded).
func s3RenameSourceKey(header string) string {
	decoded, err := url.QueryUnescape(header)
	if err != nil {
		decoded = header
	}
	decoded = strings.TrimPrefix(decoded, "/")
	idx := strings.Index(decoded, "/")
	if idx < 0 {
		return ""
	}
	return decoded[idx+1:]
}

type s3ObjectEncryptionBody struct {
	XMLName xml.Name `xml:"ObjectEncryption"`
	SSEKMS  *struct {
		KMSKeyArn        string `xml:"KMSKeyArn"`
		BucketKeyEnabled *bool  `xml:"BucketKeyEnabled"`
	} `xml:"SSE-KMS"`
}

// handleS3UpdateObjectEncryption re-keys an SSE-S3 or SSE-KMS version to the
// SSE-KMS key the request names, with the refusals the operation's model
// documents: SSE-KMS is the only new type, the key is a full key ARN of the
// bucket owner's account, and a version under Object Lock keeps its key.
func handleS3UpdateObjectEncryption(w http.ResponseWriter, r *http.Request) {
	bucket := sim.PathParam(r, "bucket")
	key := sim.PathParam(r, "key")
	invalid := func(message string) {
		S3ErrorXML(w, "InvalidRequest", message, key, sim.RequestID(r.Context()), http.StatusBadRequest)
	}
	denied := func(message string) {
		S3ErrorXML(w, "AccessDenied", message, key, sim.RequestID(r.Context()), http.StatusForbidden)
	}
	b, ok := s3Buckets_.Get(bucket)
	if !ok {
		S3ErrorXML(w, "NoSuchBucket", "The specified bucket does not exist",
			bucket, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	version, ok := s3AddressedVersion(w, r)
	if !ok {
		return
	}
	defer r.Body.Close()
	body, err := io.ReadAll(r.Body)
	if err != nil {
		S3ErrorXML(w, "IncompleteBody", "Failed to read request body: "+err.Error(),
			key, sim.RequestID(r.Context()), http.StatusBadRequest)
		return
	}
	var doc s3ObjectEncryptionBody
	if len(body) > 0 {
		if err := xml.Unmarshal(body, &doc); err != nil {
			S3ErrorXML(w, "MalformedXML", "The XML you provided was not well-formed: "+err.Error(),
				key, sim.RequestID(r.Context()), http.StatusBadRequest)
			return
		}
	}
	if doc.SSEKMS == nil {
		invalid("Requests that modify an object encryption configuration require a valid new encryption type. Valid values are SSEKMS. Modify the request to specify SSE-KMS for the updated encryption type, and then try again.")
		return
	}
	if version.Object.SSECustomer.Algorithm != "" {
		invalid("The UpdateObjectEncryption operation doesn't support source objects with the encryption type DSSE-KMS or SSE-C. Only source objects encrypted with SSE-S3 or SSE-KMS are supported.")
		return
	}
	switch version.Object.SSEAlgorithm {
	case s3SSES3Algorithm, s3SSEKMSAlgorithm:
	case "":
		invalid("The UpdateObjectEncryption operation doesn't supported unencrypted source objects. Only source objects encrypted with SSE-S3 or SSE-KMS are supported.")
		return
	default:
		invalid("The UpdateObjectEncryption operation doesn't support source objects with the encryption type DSSE-KMS or SSE-C. Only source objects encrypted with SSE-S3 or SSE-KMS are supported.")
		return
	}
	keyArn := doc.SSEKMS.KMSKeyArn
	if keyArn == "" {
		invalid("Requests that modify an object's encryption type to SSE-KMS require an AWS KMS key Amazon Resource Name (ARN). Modify the request to specify a KMS key ARN, and then try again.")
		return
	}
	// arn:partition:kms:region:account:key/id
	parts := strings.SplitN(keyArn, ":", 6)
	if len(parts) != 6 || parts[0] != "arn" || parts[2] != "kms" || parts[4] == "" || !strings.HasPrefix(parts[5], "key/") {
		invalid("Requests that modify an object's encryption type to SSE-KMS require a valid AWS KMS key Amazon Resource Name (ARN). Confirm that you have a correctly formatted KMS key ARN in your request, and then try again.")
		return
	}
	owner := b.Owner
	if owner == "" {
		owner = awsAccountID()
	}
	if parts[4] != owner {
		denied("The AWS KMS key in the request must be owned by the same account as the bucket. Modify the request to specify a KMS key from the same account, and then try again.")
		return
	}
	if s3VersionProtected(version.Object, false, time.Now()) {
		denied("The encryption type for the specified object can't be updated because that object is protected by S3 Object Lock. If the object has a governance-mode retention period or a legal hold, you must first remove the Object Lock status on the object before you issue your UpdateObjectEncryption request.")
		return
	}
	sse := s3SSE{Algorithm: s3SSEKMSAlgorithm, KMSKeyID: keyArn}
	if doc.SSEKMS.BucketKeyEnabled != nil {
		sse.BucketKeyEnabled = *doc.SSEKMS.BucketKeyEnabled
	}
	var refusal *s3SSERefusal
	if sse, refusal = s3SealKMS(r, bucket, key, sse); refusal != nil {
		refusal.write(w, r, key)
		return
	}
	obj := version.Object
	if !s3UpdateVersion(s3ObjectKey(bucket, key), obj.VersionID, func(current *S3Object, _ *map[string]string) {
		sse.apply(current)
		obj = *current
	}) {
		S3ErrorXML(w, "NoSuchKey", "The specified key does not exist.",
			key, sim.RequestID(r.Context()), http.StatusNotFound)
		return
	}
	s3SetVersionHeader(w, bucket, obj.VersionID)
	s3SetObjectEncryptionHeaders(w, obj)
	w.WriteHeader(http.StatusOK)
}
