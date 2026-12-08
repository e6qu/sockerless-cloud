package main

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
)

// s3BatchACLRequest is the PutObjectAcl request an S3PutObjectAcl task sends:
// the policy's canned ACL as x-amz-acl, or its access control list as the
// request's AccessControlPolicy.
func s3BatchACLRequest(operation s3ControlXMLNode) ([]byte, http.Header, error) {
	policy, ok := operation.Child("AccessControlPolicy")
	if !ok {
		return nil, nil, errors.New("the operation names no AccessControlPolicy")
	}
	if canned := policy.ChildText("CannedAccessControlList"); canned != "" {
		header := http.Header{}
		header.Set("x-amz-acl", canned)
		return nil, header, nil
	}
	list, ok := policy.Child("AccessControlList")
	if !ok {
		return nil, nil, errors.New("the AccessControlPolicy names neither a canned ACL nor an access control list")
	}
	var b strings.Builder
	b.WriteString(`<AccessControlPolicy xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
	if owner, ok := list.Child("Owner"); ok {
		fmt.Fprintf(&b, `<Owner><ID>%s</ID>`, xmlEscape(owner.ChildText("ID")))
		if name := owner.ChildText("DisplayName"); name != "" {
			fmt.Fprintf(&b, `<DisplayName>%s</DisplayName>`, xmlEscape(name))
		}
		b.WriteString(`</Owner>`)
	}
	b.WriteString(`<AccessControlList>`)
	if grants, ok := list.Child("Grants"); ok {
		for _, grant := range grants.Children {
			grantee, _ := grant.Child("Grantee")
			var kind, element string
			switch grantee.ChildText("TypeIdentifier") {
			case "id":
				kind, element = "CanonicalUser", "ID"
			case "emailAddress":
				kind, element = "AmazonCustomerByEmail", "EmailAddress"
			case "uri":
				kind, element = "Group", "URI"
			default:
				return nil, nil, fmt.Errorf("the grantee type %q is not one of id, emailAddress or uri", grantee.ChildText("TypeIdentifier"))
			}
			fmt.Fprintf(&b, `<Grant><Grantee xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="%s"><%s>%s</%s>`,
				kind, element, xmlEscape(grantee.ChildText("Identifier")), element)
			if name := grantee.ChildText("DisplayName"); name != "" {
				fmt.Fprintf(&b, `<DisplayName>%s</DisplayName>`, xmlEscape(name))
			}
			fmt.Fprintf(&b, `</Grantee><Permission>%s</Permission></Grant>`, xmlEscape(grant.ChildText("Permission")))
		}
	}
	b.WriteString(`</AccessControlList></AccessControlPolicy>`)
	return []byte(b.String()), http.Header{"Content-Type": {"application/xml"}}, nil
}

// s3BatchRestoreRequest is the RestoreObject request an
// S3InitiateRestoreObject task sends: ExpirationInDays as the restore's Days
// and GlacierJobTier as its retrieval tier.
func s3BatchRestoreRequest(operation s3ControlXMLNode) ([]byte, error) {
	var b strings.Builder
	b.WriteString(`<RestoreRequest xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
	if days := operation.ChildText("ExpirationInDays"); days != "" {
		if _, err := strconv.Atoi(days); err != nil {
			return nil, fmt.Errorf("ExpirationInDays %q is not a number", days)
		}
		fmt.Fprintf(&b, `<Days>%s</Days>`, days)
	}
	if tier := operation.ChildText("GlacierJobTier"); tier != "" {
		fmt.Fprintf(&b, `<GlacierJobParameters><Tier>%s</Tier></GlacierJobParameters>`, xmlEscape(strings.ToUpper(tier[:1])+strings.ToLower(tier[1:])))
	}
	b.WriteString(`</RestoreRequest>`)
	return []byte(b.String()), nil
}

// s3BatchEncryptionRequest is the UpdateObjectEncryption request an
// S3UpdateObjectEncryption task sends: the operation's ObjectEncryption.
func s3BatchEncryptionRequest(operation s3ControlXMLNode) ([]byte, error) {
	encryption, _ := operation.Child("ObjectEncryption")
	kms, ok := encryption.Child("SSE-KMS")
	if !ok {
		return nil, errors.New("the ObjectEncryption names no SSE-KMS")
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<ObjectEncryption xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><SSE-KMS><KMSKeyArn>%s</KMSKeyArn>`,
		xmlEscape(kms.ChildText("KMSKeyArn")))
	if enabled := kms.ChildText("BucketKeyEnabled"); enabled != "" {
		fmt.Fprintf(&b, `<BucketKeyEnabled>%s</BucketKeyEnabled>`, xmlEscape(enabled))
	}
	b.WriteString(`</SSE-KMS></ObjectEncryption>`)
	return []byte(b.String()), nil
}

// s3BatchChecksumResult is the result a Compute checksum task records,
// as s3-batch-ops-examples-reports shows it: a JSON object whose = signs are
// escaped as a JSON unicode escape.
type s3BatchChecksumResult struct {
	ChecksumBase64    string `json:"checksum_base64"`
	ETag              string `json:"etag"`
	ChecksumAlgorithm string `json:"checksumAlgorithm"`
	ChecksumType      string `json:"checksumType"`
	ChecksumHex       string `json:"checksum_hex"`
}

// s3BatchComputeChecksum runs one Compute checksum task: it reads the
// object's metadata as the job's role, which needs s3:GetObject or
// s3:GetObjectVersion, then checksums the stored bytes at rest, whatever
// their storage class. A composite checksum covers the parts the object was
// uploaded in.
func s3BatchComputeChecksum(job S3BatchJob, task S3BatchTask, query string) s3BatchTaskOutcome {
	operation, _ := job.Operation.Child("S3ComputeObjectChecksum")
	algorithm := operation.ChildText("ChecksumAlgorithm")
	kind := operation.ChildText("ChecksumType")
	if kind == "" {
		kind = "FULL_OBJECT"
	}
	if _, _, err := s3BatchCall(job, http.MethodHead, task.Bucket, task.Key, query, nil, nil); err != nil {
		var refused *s3BatchRefusal
		if errors.As(err, &refused) {
			return s3BatchChecksumFailure(task, refused.status, s3BatchChecksumFailureMessage(refused))
		}
		return s3BatchChecksumFailure(task, http.StatusInternalServerError, "Internal server error, please retry")
	}
	version, ok := s3LookupVersion(s3ObjectKey(task.Bucket, task.Key), s3VersionIDFromLabel(task.VersionID))
	if task.VersionID == "" {
		var current S3Object
		current, ok = s3Objects.Get(s3ObjectKey(task.Bucket, task.Key))
		version = s3ObjectVersion{Object: current}
	}
	if !ok || version.DeleteMarker {
		return s3BatchChecksumFailure(task, http.StatusNotFound, "Key not found")
	}
	data, err := s3ObjectData(version.Object)
	if err != nil {
		return s3BatchChecksumFailure(task, http.StatusInternalServerError, "Internal server error, please retry")
	}
	value, raw, err := s3ComputeChecksum(algorithm, kind, data, version.Object.PartSizes)
	if err != nil {
		return s3BatchChecksumFailure(task, http.StatusBadRequest, err.Error())
	}
	result := s3BatchChecksumResult{
		ChecksumBase64: value, ETag: strings.Trim(version.Object.ETag, `"`),
		ChecksumAlgorithm: algorithm, ChecksumType: kind, ChecksumHex: strings.ToUpper(hex.EncodeToString(raw)),
	}
	if suffix, composite := strings.CutPrefix(value, base64.StdEncoding.EncodeToString(raw)); composite && suffix != "" {
		result.ChecksumHex += suffix
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		return s3BatchChecksumFailure(task, http.StatusInternalServerError, "Internal server error, please retry")
	}
	return s3BatchTaskSuccess(strings.ReplaceAll(string(encoded), "=", "\\u003d"))
}

// s3ComputeChecksum checksums data with algorithm, whole for FULL_OBJECT and
// part by part for COMPOSITE, returning the checksum as S3 states it and the
// raw digest it encodes.
func s3ComputeChecksum(algorithm, kind string, data []byte, partSizes []int64) (string, []byte, error) {
	newHash, ok := s3ChecksumAlgorithms[algorithm]
	if !ok {
		return "", nil, fmt.Errorf("checksum algorithm %q is not supported", algorithm)
	}
	switch kind {
	case "FULL_OBJECT":
		h := newHash()
		_, _ = h.Write(data)
		raw := h.Sum(nil)
		return base64.StdEncoding.EncodeToString(raw), raw, nil
	case "COMPOSITE":
		if len(partSizes) == 0 {
			partSizes = []int64{int64(len(data))}
		}
		composite := newHash()
		offset := int64(0)
		for _, size := range partSizes {
			if offset+size > int64(len(data)) {
				return "", nil, errors.New("the object's parts do not cover its contents")
			}
			part := newHash()
			_, _ = part.Write(data[offset : offset+size])
			_, _ = composite.Write(part.Sum(nil))
			offset += size
		}
		raw := composite.Sum(nil)
		return base64.StdEncoding.EncodeToString(raw) + "-" + strconv.Itoa(len(partSizes)), raw, nil
	}
	return "", nil, fmt.Errorf("checksum type %q is neither FULL_OBJECT nor COMPOSITE", kind)
}

// s3BatchChecksumFailure is a Compute checksum task that failed, in the form
// s3-batch-ops-examples-reports shows: a PermanentFailure whose result names
// the task and carries the status S3 answered.
func s3BatchChecksumFailure(task S3BatchTask, status int, message string) s3BatchTaskOutcome {
	return s3BatchTaskFailure("PermanentFailure", http.StatusOK,
		fmt.Sprintf(`error details: {"failureMessage":"Task %s %s", "errorCode": "%d"}`, task.TaskID, message, status))
}

func s3BatchChecksumFailureMessage(refused *s3BatchRefusal) string {
	if refused.status == http.StatusNotFound {
		return "Key not found"
	}
	if refused.message != "" {
		return refused.message
	}
	return refused.code
}

// s3BatchComputeChecksumProblem names what is wrong with a Compute checksum
// operation CreateJob was given. Every algorithm computes both checksum
// types except CRC64NVME, which computes the full object checksum only.
func s3BatchComputeChecksumProblem(operation s3ControlXMLNode) string {
	algorithm := operation.ChildText("ChecksumAlgorithm")
	kind := operation.ChildText("ChecksumType")
	if _, known := s3ChecksumAlgorithms[algorithm]; !known {
		return "ChecksumAlgorithm must be one of the algorithms S3 computes checksums with"
	}
	switch kind {
	case "", "FULL_OBJECT":
	case "COMPOSITE":
		if algorithm == "CRC64NVME" {
			return "The COMPOSITE checksum type cannot be used with the CRC64NVME checksum algorithm."
		}
	default:
		return "ChecksumType must be FULL_OBJECT or COMPOSITE"
	}
	return ""
}
