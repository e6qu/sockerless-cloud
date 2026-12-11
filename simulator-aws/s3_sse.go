package main

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"net/http"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim"
)

// Amazon S3 encrypts every new object: with the encryption a write asks for in
// its x-amz-server-side-encryption headers, else with the bucket's default
// encryption, else with SSE-S3 (s3-default-bucket-encryption.md.gz). SSE-KMS and
// DSSE-KMS wrap the object's data key with AWS KMS as the caller, so a write
// needs kms:GenerateDataKey on the key and a read kms:Decrypt
// (s3-using-kms-encryption.md.gz).

const (
	s3SSEHeader          = "x-amz-server-side-encryption"
	s3SSEKMSKeyHeader    = "x-amz-server-side-encryption-aws-kms-key-id"
	s3SSEContextHeader   = "x-amz-server-side-encryption-context"
	s3SSEBucketKeyHeader = "x-amz-server-side-encryption-bucket-key-enabled"
	s3SSECustomerAlgo    = "x-amz-server-side-encryption-customer-algorithm"
	// s3SSECustomerPrefix and s3CopySourceSSECustomerPrefix name the three
	// SSE-C headers of a request's own object and of a copy's source.
	s3SSECustomerPrefix           = "x-amz-server-side-encryption-customer-"
	s3CopySourceSSECustomerPrefix = "x-amz-copy-source-server-side-encryption-customer-"
	s3SSES3Algorithm              = "AES256"
	s3SSEKMSAlgorithm             = "aws:kms"
	s3SSEDSSEKMSAlgorithm         = "aws:kms:dsse"
)

// s3SSE is the encryption a write gives an object.
type s3SSE struct {
	Algorithm        string
	KMSKeyID         string
	BucketKeyEnabled bool
	// Context is the full AWS KMS encryption context the data key is bound to;
	// RequestContext is the additional pairs the write sent, as it sent them.
	Context        map[string]string
	RequestContext string
	DataKey        []byte
	Customer       s3CustomerKey
}

// s3CustomerKey is an SSE-C key as S3 keeps it: never the key itself but a
// randomly salted HMAC of it, which every later request's key is checked
// against, and the key's MD5, which responses echo (s3-specifying-sse-c).
type s3CustomerKey struct {
	Algorithm string `json:",omitempty"`
	KeyMD5    string `json:",omitempty"`
	Salt      []byte `json:",omitempty"`
	HMAC      []byte `json:",omitempty"`
}

func s3SealCustomerKey(key []byte, keyMD5 string) s3CustomerKey {
	salt := make([]byte, 16)
	_, _ = rand.Read(salt)
	return s3CustomerKey{Algorithm: s3SSES3Algorithm, KeyMD5: keyMD5, Salt: salt, HMAC: s3CustomerKeyHMAC(salt, key)}
}

func s3CustomerKeyHMAC(salt, key []byte) []byte {
	mac := hmac.New(sha256.New, salt)
	mac.Write(key)
	return mac.Sum(nil)
}

func (k s3CustomerKey) matches(key []byte) bool {
	return hmac.Equal(s3CustomerKeyHMAC(k.Salt, key), k.HMAC)
}

// s3PresentedCustomerKey reads the three SSE-C headers under prefix and
// returns the key they carry, nil when the request sends none of them.
func s3PresentedCustomerKey(h http.Header, prefix string) ([]byte, string, *s3SSERefusal) {
	algorithm, encoded, keyMD5 := h.Get(prefix+"algorithm"), h.Get(prefix+"key"), h.Get(prefix+"key-MD5")
	if algorithm == "" && encoded == "" && keyMD5 == "" {
		return nil, "", nil
	}
	invalid := func(message string) ([]byte, string, *s3SSERefusal) {
		return nil, "", &s3SSERefusal{http.StatusBadRequest, "InvalidArgument", message}
	}
	if algorithm == "" {
		return invalid("Requests specifying Server Side Encryption with Customer provided keys must provide a valid encryption algorithm.")
	}
	if algorithm != s3SSES3Algorithm {
		return nil, "", &s3SSERefusal{http.StatusBadRequest, "InvalidEncryptionAlgorithmError",
			"The encryption request you specified is not valid. The valid value is AES256."}
	}
	if encoded == "" {
		return invalid("Requests specifying Server Side Encryption with Customer provided keys must provide an appropriate secret key.")
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) != 32 {
		return invalid("The secret key was invalid for the specified algorithm.")
	}
	if keyMD5 == "" {
		return invalid("Requests specifying Server Side Encryption with Customer provided keys must provide the client calculated MD5 of the secret key.")
	}
	if sum := md5.Sum(key); base64.StdEncoding.EncodeToString(sum[:]) != keyMD5 {
		return invalid("The calculated MD5 hash of the key did not match the hash that was provided.")
	}
	return key, keyMD5, nil
}

// s3OpenCustomerKey checks the SSE-C key a read presents under prefix against
// the object's: an SSE-C object opens only to the key it was written with, and
// any other object refuses one.
func s3OpenCustomerKey(r *http.Request, stored s3CustomerKey, prefix string) *s3SSERefusal {
	key, _, refusal := s3PresentedCustomerKey(r.Header, prefix)
	switch {
	case refusal != nil:
		return refusal
	case stored.Algorithm == "" && key == nil:
		return nil
	case stored.Algorithm == "":
		return &s3SSERefusal{http.StatusBadRequest, "InvalidRequest", "The encryption parameters are not applicable to this object."}
	case key == nil:
		return &s3SSERefusal{http.StatusBadRequest, "InvalidRequest",
			"The object was stored using a form of Server Side Encryption. The correct parameters must be provided to retrieve the object."}
	case !stored.matches(key):
		return &s3SSERefusal{http.StatusForbidden, "AccessDenied", "Access Denied"}
	}
	return nil
}

// s3MatchUploadCustomerKey holds a part of a multipart upload to the SSE-C key
// the upload was initiated with: each part must present it again.
func s3MatchUploadCustomerKey(r *http.Request, upload s3CustomerKey) *s3SSERefusal {
	key, _, refusal := s3PresentedCustomerKey(r.Header, s3SSECustomerPrefix)
	switch {
	case refusal != nil:
		return refusal
	case upload.Algorithm == "" && key == nil:
		return nil
	case upload.Algorithm == "":
		return &s3SSERefusal{http.StatusBadRequest, "InvalidRequest",
			"The multipart upload initiate did not request encryption. Subsequent part requests must not include encryption parameters."}
	case key == nil:
		return &s3SSERefusal{http.StatusBadRequest, "InvalidRequest",
			"The multipart upload initiate requested encryption. Subsequent part requests must include the appropriate encryption parameters."}
	case !upload.matches(key):
		return &s3SSERefusal{http.StatusBadRequest, "InvalidRequest",
			"The provided encryption parameters did not match the ones used originally."}
	}
	return nil
}

func (e s3SSE) kms() bool {
	return e.Algorithm == s3SSEKMSAlgorithm || e.Algorithm == s3SSEDSSEKMSAlgorithm
}

func (e s3SSE) apply(obj *S3Object) {
	obj.SSEAlgorithm, obj.SSEKMSKeyID = e.Algorithm, e.KMSKeyID
	obj.SSEBucketKeyEnabled, obj.SSEContext, obj.SSEDataKey = e.BucketKeyEnabled, e.Context, e.DataKey
	obj.SSECustomer = e.Customer
}

func s3ObjectSSE(obj S3Object) s3SSE {
	return s3SSE{Algorithm: obj.SSEAlgorithm, KMSKeyID: obj.SSEKMSKeyID, BucketKeyEnabled: obj.SSEBucketKeyEnabled,
		Context: obj.SSEContext, DataKey: obj.SSEDataKey, Customer: obj.SSECustomer}
}

// s3SSERefusal is the S3 error a write's or read's encryption ends in.
type s3SSERefusal struct {
	Status  int
	Code    string
	Message string
}

func (e *s3SSERefusal) write(w http.ResponseWriter, r *http.Request, resource string) {
	S3ErrorXML(w, e.Code, e.Message, resource, sim.RequestID(r.Context()), e.Status)
}

type s3BucketEncryptionConfig struct {
	XMLName xml.Name `xml:"ServerSideEncryptionConfiguration"`
	Rules   []struct {
		Default struct {
			SSEAlgorithm   string `xml:"SSEAlgorithm"`
			KMSMasterKeyID string `xml:"KMSMasterKeyID"`
		} `xml:"ApplyServerSideEncryptionByDefault"`
		BucketKeyEnabled bool `xml:"BucketKeyEnabled"`
		Blocked          struct {
			EncryptionType []string `xml:"EncryptionType"`
		} `xml:"BlockedEncryptionTypes"`
	} `xml:"Rule"`
}

// s3BucketDefaultEncryption is the bucket's PutBucketEncryption rule, and
// whether SSE-C stays blocked: it is unless a rule sets BlockedEncryptionTypes
// to NONE (s3-sse-c.md.gz).
func s3BucketDefaultEncryption(bucket string) (algorithm, kmsKeyID string, bucketKey, sseCBlocked bool) {
	sseCBlocked = true
	body, _, _, ok := getStoredBucketSubresource(bucket, "encryption")
	if !ok {
		return s3SSES3Algorithm, "", false, true
	}
	var config s3BucketEncryptionConfig
	if xml.Unmarshal(body, &config) != nil || len(config.Rules) == 0 {
		return s3SSES3Algorithm, "", false, true
	}
	rule := config.Rules[0]
	for _, blocked := range rule.Blocked.EncryptionType {
		if strings.EqualFold(blocked, "NONE") {
			sseCBlocked = false
		}
	}
	algorithm = rule.Default.SSEAlgorithm
	if algorithm == "" {
		algorithm = s3SSES3Algorithm
	}
	return algorithm, rule.Default.KMSMasterKeyID, rule.BucketKeyEnabled, sseCBlocked
}

// s3RequestedEncryption resolves the encryption a write of bucket/key gets and,
// for SSE-KMS and DSSE-KMS, wraps a data key for it with AWS KMS as the caller.
func s3RequestedEncryption(r *http.Request, bucket, key string) (s3SSE, *s3SSERefusal) {
	h := r.Header
	defaultAlgorithm, defaultKey, defaultBucketKey, sseCBlocked := s3BucketDefaultEncryption(bucket)
	if h.Get(s3SSECustomerAlgo) != "" || h.Get(s3SSECustomerPrefix+"key") != "" || h.Get(s3SSECustomerPrefix+"key-MD5") != "" {
		if sseCBlocked {
			return s3SSE{}, &s3SSERefusal{http.StatusForbidden, "AccessDenied",
				"Requests specifying Server Side Encryption with Customer provided keys are blocked for this bucket."}
		}
		customer, keyMD5, refusal := s3PresentedCustomerKey(h, s3SSECustomerPrefix)
		if refusal != nil {
			return s3SSE{}, refusal
		}
		if h.Get(s3SSEHeader) != "" || h.Get(s3SSEKMSKeyHeader) != "" {
			return s3SSE{}, &s3SSERefusal{http.StatusBadRequest, "InvalidArgument",
				"Server Side Encryption with Customer provided key is incompatible with the encryption method specified"}
		}
		return s3SSE{Customer: s3SealCustomerKey(customer, keyMD5)}, nil
	}
	sse := s3SSE{Algorithm: h.Get(s3SSEHeader), KMSKeyID: h.Get(s3SSEKMSKeyHeader), RequestContext: h.Get(s3SSEContextHeader),
		BucketKeyEnabled: defaultBucketKey}
	if sse.Algorithm == "" {
		if sse.KMSKeyID != "" || sse.RequestContext != "" {
			return s3SSE{}, &s3SSERefusal{http.StatusBadRequest, "InvalidArgument",
				"Server Side Encryption with AWS KMS managed key requires HTTP header x-amz-server-side-encryption : aws:kms"}
		}
		sse.Algorithm, sse.KMSKeyID = defaultAlgorithm, defaultKey
	}
	if bucketKey := h.Get(s3SSEBucketKeyHeader); bucketKey != "" {
		sse.BucketKeyEnabled = strings.EqualFold(bucketKey, "true")
	}
	switch sse.Algorithm {
	case s3SSES3Algorithm:
		if sse.KMSKeyID != "" || sse.RequestContext != "" {
			return s3SSE{}, &s3SSERefusal{http.StatusBadRequest, "InvalidArgument",
				"Server Side Encryption with AWS KMS managed key requires HTTP header x-amz-server-side-encryption : aws:kms"}
		}
		sse.BucketKeyEnabled = false
		return sse, nil
	case s3SSEKMSAlgorithm, s3SSEDSSEKMSAlgorithm:
	default:
		return s3SSE{}, &s3SSERefusal{http.StatusBadRequest, "InvalidArgument", "The encryption method specified is not supported"}
	}
	// "S3 Bucket Keys aren't supported for DSSE-KMS."
	if sse.Algorithm == s3SSEDSSEKMSAlgorithm {
		sse.BucketKeyEnabled = false
	}
	sse.Context = map[string]string{}
	if sse.RequestContext != "" {
		raw, err := base64.StdEncoding.DecodeString(sse.RequestContext)
		if err != nil || json.Unmarshal(raw, &sse.Context) != nil {
			return s3SSE{}, &s3SSERefusal{http.StatusBadRequest, "InvalidArgument",
				"The header 'x-amz-server-side-encryption-context' shall be Base64-encoded UTF-8 JSON"}
		}
	}
	return s3SealKMS(r, bucket, key, sse)
}

// s3SealKMS wraps a data key for an SSE-KMS or DSSE-KMS object with AWS KMS as
// the caller, under the AWS managed key aws/s3 when the encryption names no
// key.
func s3SealKMS(r *http.Request, bucket, key string, sse s3SSE) (s3SSE, *s3SSERefusal) {
	if sse.Context == nil {
		sse.Context = map[string]string{}
	}
	// The object's ARN, or the bucket's under an S3 Bucket Key, is the default
	// encryption context S3 appends.
	sse.Context["aws:s3:arn"] = awsARNOf("s3", "", "", bucket)
	if !sse.BucketKeyEnabled {
		sse.Context["aws:s3:arn"] += "/" + key
	}
	if sse.KMSKeyID == "" {
		managed, err := kmsAWSManagedKey("s3")
		if err != nil {
			return s3SSE{}, &s3SSERefusal{http.StatusInternalServerError, "InternalError", err.Error()}
		}
		sse.KMSKeyID = managed.Arn
	}
	var generated struct {
		KeyId          string `json:"KeyId"`
		CiphertextBlob []byte `json:"CiphertextBlob"`
	}
	if refusal := s3CallKMS(r, "TrentService.GenerateDataKey", map[string]any{
		"KeyId": sse.KMSKeyID, "KeySpec": "AES_256", "EncryptionContext": sse.Context,
	}, &generated); refusal != nil {
		return s3SSE{}, refusal
	}
	sse.KMSKeyID, sse.DataKey = generated.KeyId, generated.CiphertextBlob
	return sse, nil
}

// s3OpenDataKey decrypts an SSE-KMS object's data key with AWS KMS as the
// caller, which a read of the object's data needs.
func s3OpenDataKey(r *http.Request, sse s3SSE) *s3SSERefusal {
	if !sse.kms() || len(sse.DataKey) == 0 {
		return nil
	}
	return s3CallKMS(r, "TrentService.Decrypt", map[string]any{
		"CiphertextBlob": sse.DataKey, "KeyId": sse.KMSKeyID, "EncryptionContext": sse.Context,
	}, nil)
}

func s3CallKMS(r *http.Request, target string, input map[string]any, output any) *s3SSERefusal {
	// S3 calls AWS KMS on the caller's behalf: the caller signs, and the call
	// carries kms:ViaService s3.<region>.amazonaws.com. A service principal
	// writing as itself reaches the key as itself, as the key policy
	// statement logs-delivery-s3 gives delivery.logs.amazonaws.com expects.
	var actor awsActor
	if accessKey := iamAccessKeyIDFromRequest(r); accessKey != "" {
		actor = awsActor{Service: "s3.amazonaws.com", AccessKeyID: accessKey, SessionToken: sigv4PresentedSessionToken(r)}
	} else if caller, ok := sim.CallerOf(r.Context()); ok && caller.Service != "" {
		actor = awsActor{Service: caller.Service, Source: caller.Source}
	} else {
		return &s3SSERefusal{http.StatusBadRequest, "InvalidArgument",
			"Requests specifying Server Side Encryption with AWS KMS managed keys require AWS Signature Version 4."}
	}
	status, header, body, err := awsCallJSON(r.Context(), actor, "kms", target, "application/x-amz-json-1.1", input)
	if err != nil && status == 0 {
		return &s3SSERefusal{http.StatusInternalServerError, "InternalError", err.Error()}
	}
	if err != nil || status >= http.StatusBadRequest {
		code, message := awsJSONError(header, body)
		if err != nil && code == "" {
			code, message = "AccessDeniedException", err.Error()
		}
		if code == "AccessDeniedException" {
			return &s3SSERefusal{http.StatusForbidden, "AccessDenied", message}
		}
		return &s3SSERefusal{http.StatusBadRequest, "KMS." + code, message}
	}
	if output != nil {
		if err := json.Unmarshal(body, output); err != nil {
			return &s3SSERefusal{http.StatusInternalServerError, "InternalError", err.Error()}
		}
	}
	return nil
}

// s3SetObjectEncryptionHeaders reports an object's encryption on a write or a
// read.
func s3SetObjectEncryptionHeaders(w http.ResponseWriter, obj S3Object) {
	s3SetSSEHeaders(w, s3ObjectSSE(obj))
}

func s3SetSSEHeaders(w http.ResponseWriter, sse s3SSE) {
	h := w.Header()
	if sse.Customer.Algorithm != "" {
		h.Set(s3SSECustomerAlgo, sse.Customer.Algorithm)
		h.Set(s3SSECustomerPrefix+"key-MD5", sse.Customer.KeyMD5)
	}
	if sse.Algorithm == "" {
		return
	}
	h.Set(s3SSEHeader, sse.Algorithm)
	if sse.KMSKeyID != "" {
		h.Set(s3SSEKMSKeyHeader, sse.KMSKeyID)
	}
	if sse.BucketKeyEnabled {
		h.Set(s3SSEBucketKeyHeader, "true")
	}
}

// A GET or HEAD of an SSE-S3 or SSE-KMS object refuses encryption request
// headers with 400, and one of an SSE-C object needs the object's key.
func s3RefuseReadEncryptionHeaders(r *http.Request, obj S3Object) *s3SSERefusal {
	if refusal := s3OpenCustomerKey(r, obj.SSECustomer, s3SSECustomerPrefix); refusal != nil {
		return refusal
	}
	if obj.SSEAlgorithm == "" || r.Header.Get(s3SSEHeader) == "" {
		return nil
	}
	return &s3SSERefusal{http.StatusBadRequest, "InvalidArgument",
		"x-amz-server-side-encryption header is not supported for this operation."}
}
