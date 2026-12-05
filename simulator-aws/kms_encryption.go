package main

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"encoding/binary"
	"errors"
	"net/http"
	"slices"
	"sort"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/simkms"
)

const kmsSymmetricAlgorithm = "SYMMETRIC_DEFAULT"

// kmsRequestError is a client error a cryptographic operation answers.
type kmsRequestError struct {
	Code    string
	Status  int
	Message string
}

func (e *kmsRequestError) write(w http.ResponseWriter) {
	AWSError(w, e.Code, e.Message, e.Status)
}

func kmsInvalidCiphertext() *kmsRequestError {
	return &kmsRequestError{"InvalidCiphertextException", http.StatusBadRequest,
		"The ciphertext blob is not in the expected format."}
}

// kmsContextAAD encodes an encryption context as the additional authenticated
// data the blob binds: each pair, in key order, as a length-prefixed key and
// a length-prefixed value. An empty context binds nothing.
func kmsContextAAD(context map[string]string) []byte {
	if len(context) == 0 {
		return nil
	}
	names := make([]string, 0, len(context))
	for name := range context {
		names = append(names, name)
	}
	sort.Strings(names)
	var out []byte
	for _, name := range names {
		out = binary.BigEndian.AppendUint32(out, uint32(len(name)))
		out = append(out, name...)
		out = binary.BigEndian.AppendUint32(out, uint32(len(context[name])))
		out = append(out, context[name]...)
	}
	return out
}

func kmsSealBlob(keyId string, plaintext []byte, context map[string]string) ([]byte, bool) {
	material, ok := kmsGetKeyMaterial(keyId)
	if !ok || len(keyId) > 65535 {
		return nil, false
	}
	sealed, err := simkms.Seal(material, plaintext, kmsContextAAD(context))
	if err != nil {
		return nil, false
	}
	out := make([]byte, 0, 3+1+2+len(keyId)+len(sealed))
	out = append(out, kmsBlobMagic...)
	out = append(out, kmsBlobVersion)
	out = binary.BigEndian.AppendUint16(out, uint16(len(keyId)))
	out = append(out, keyId...)
	return append(out, sealed...), true
}

// kmsOpenBlob opens a blob sealed under keyId; a tampered blob or a different
// encryption context fails GCM's authentication.
func kmsOpenBlob(keyId string, blob []byte, context map[string]string) ([]byte, bool) {
	material, ok := kmsGetKeyMaterial(keyId)
	if !ok {
		return nil, false
	}
	plaintext, err := simkms.Open(material, blob[3+1+2+len(keyId):], kmsContextAAD(context))
	if err != nil {
		return nil, false
	}
	return plaintext, true
}

// kmsEncryptionKey resolves a key for an operation that encrypts under it with
// algorithm, and checks its state, usage and spec.
func kmsEncryptionKey(keyIdRef, algorithm string) (string, KMSKey, *kmsRequestError) {
	keyId, ok := resolveKMSKey(keyIdRef)
	if !ok {
		return "", KMSKey{}, &kmsRequestError{"NotFoundException", http.StatusBadRequest,
			"Key '" + keyIdRef + "' does not exist"}
	}
	key, _ := kmsKeys.Get(keyId)
	if !kmsIsUsable(key) {
		return "", KMSKey{}, &kmsRequestError{"DisabledException", http.StatusConflict,
			kmsKeyArn(keyId) + " is disabled."}
	}
	if key.KeyUsage != "ENCRYPT_DECRYPT" {
		return "", KMSKey{}, &kmsRequestError{"InvalidKeyUsageException", http.StatusBadRequest,
			kmsKeyArn(keyId) + " key usage is " + key.KeyUsage + " which is not valid for this operation."}
	}
	if !slices.Contains(kmsEncryptionAlgorithmsFor(key.Spec, key.KeyUsage), algorithm) {
		return "", KMSKey{}, &kmsRequestError{"InvalidKeyUsageException", http.StatusBadRequest,
			"The operation failed because the KMS key " + kmsKeyArn(keyId) +
				" does not support the encryption algorithm " + algorithm + "."}
	}
	return keyId, key, nil
}

// kmsEncryptUnder encrypts plaintext under a key kmsEncryptionKey checked.
// Symmetric keys bind the encryption context; the asymmetric algorithms take
// none (kms.smithy.json.gz, EncryptionContext).
func kmsEncryptUnder(keyId string, key KMSKey, algorithm string, plaintext []byte, context map[string]string) ([]byte, *kmsRequestError) {
	if algorithm == kmsSymmetricAlgorithm {
		blob, ok := kmsSealBlob(keyId, plaintext, context)
		if !ok {
			return nil, &kmsRequestError{"KMSInternalException", http.StatusInternalServerError,
				"failed to encrypt under " + kmsKeyArn(keyId)}
		}
		return blob, nil
	}
	if len(context) > 0 {
		return nil, &kmsRequestError{"ValidationException", http.StatusBadRequest,
			"EncryptionContext is not supported with the asymmetric encryption algorithm " + algorithm + "."}
	}
	priv, err := kmsAsymmetricPrivateKey(keyId, key.Spec)
	if err != nil {
		return nil, &kmsRequestError{"KMSInternalException", http.StatusInternalServerError, "failed to load key material"}
	}
	var ciphertext []byte
	switch k := priv.(type) {
	case *rsa.PrivateKey:
		ciphertext, err = simkms.EncryptRSA(&k.PublicKey, kmsRSAEncryption(algorithm), plaintext)
	case *ecdsa.PrivateKey:
		ciphertext, err = simkms.EncryptSM2(&k.PublicKey, plaintext)
	default:
		err = errKMSUnsupportedSpec
	}
	if errors.Is(err, rsa.ErrMessageTooLong) {
		return nil, &kmsRequestError{"ValidationException", http.StatusBadRequest,
			"Plaintext is too long for " + key.Spec + " with " + algorithm + "."}
	}
	if err != nil {
		return nil, &kmsRequestError{"KMSInternalException", http.StatusInternalServerError, "failed to encrypt"}
	}
	return ciphertext, nil
}

func kmsRSAEncryption(algorithm string) simkms.RSAEncryption {
	if algorithm == "RSAES_OAEP_SHA_1" {
		return simkms.OAEPSHA1
	}
	return simkms.OAEPSHA256
}

func kmsAsymmetricPrivateKey(keyId, spec string) (any, error) {
	mat, err := kmsEnsureAsymmetricMaterial(keyId, spec)
	if err != nil {
		return nil, err
	}
	return simkms.ParsePrivateKey(mat.PrivateKeyDER)
}

type kmsDecryption struct {
	KeyId     string
	Plaintext []byte
	Algorithm string
}

// kmsDecryptCiphertext decrypts what Encrypt, ReEncrypt or a data key
// operation returned. A symmetric blob names its key; asymmetric ciphertext
// carries no metadata, so its key comes from keyIdRef alone.
func kmsDecryptCiphertext(keyIdRef, algorithm string, blob []byte, context map[string]string) (kmsDecryption, *kmsRequestError) {
	if algorithm == "" {
		algorithm = kmsSymmetricAlgorithm
	}
	if algorithm != kmsSymmetricAlgorithm {
		if keyIdRef == "" {
			return kmsDecryption{}, kmsInvalidCiphertext()
		}
		keyId, key, reqErr := kmsEncryptionKey(keyIdRef, algorithm)
		if reqErr != nil {
			return kmsDecryption{}, reqErr
		}
		if len(context) > 0 {
			return kmsDecryption{}, &kmsRequestError{"ValidationException", http.StatusBadRequest,
				"EncryptionContext is not supported with the asymmetric encryption algorithm " + algorithm + "."}
		}
		priv, err := kmsAsymmetricPrivateKey(keyId, key.Spec)
		if err != nil {
			return kmsDecryption{}, &kmsRequestError{"KMSInternalException", http.StatusInternalServerError, "failed to load key material"}
		}
		var plaintext []byte
		switch k := priv.(type) {
		case *rsa.PrivateKey:
			plaintext, err = simkms.DecryptRSA(k, kmsRSAEncryption(algorithm), blob)
		case *ecdsa.PrivateKey:
			plaintext, err = simkms.DecryptSM2(k, blob)
		default:
			err = errKMSUnsupportedSpec
		}
		if err != nil {
			return kmsDecryption{}, kmsInvalidCiphertext()
		}
		return kmsDecryption{keyId, plaintext, algorithm}, nil
	}
	blobKeyId, ok := kmsCiphertextKeyID(blob)
	if !ok {
		return kmsDecryption{}, kmsInvalidCiphertext()
	}
	if keyIdRef != "" {
		if resolved, ok := resolveKMSKey(keyIdRef); !ok || resolved != blobKeyId {
			return kmsDecryption{}, &kmsRequestError{"IncorrectKeyException", http.StatusBadRequest,
				"The key ID in the request does not match the key ID of the ciphertext."}
		}
	}
	keyId, _, reqErr := kmsEncryptionKey(blobKeyId, algorithm)
	if reqErr != nil {
		return kmsDecryption{}, reqErr
	}
	plaintext, ok := kmsOpenBlob(keyId, blob, context)
	if !ok {
		return kmsDecryption{}, kmsInvalidCiphertext()
	}
	return kmsDecryption{keyId, plaintext, algorithm}, nil
}

func handleKMSEncrypt(w http.ResponseWriter, r *http.Request) {
	var req struct {
		KeyId               string            `json:"KeyId"`
		Plaintext           []byte            `json:"Plaintext"`
		EncryptionContext   map[string]string `json:"EncryptionContext"`
		EncryptionAlgorithm string            `json:"EncryptionAlgorithm"`
		DryRun              bool              `json:"DryRun"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequest", "Invalid request body", http.StatusBadRequest)
		return
	}
	if req.EncryptionAlgorithm == "" {
		req.EncryptionAlgorithm = kmsSymmetricAlgorithm
	}
	keyId, key, reqErr := kmsEncryptionKey(req.KeyId, req.EncryptionAlgorithm)
	if reqErr != nil {
		reqErr.write(w)
		return
	}
	if req.DryRun {
		kmsDryRunError(w)
		return
	}
	blob, reqErr := kmsEncryptUnder(keyId, key, req.EncryptionAlgorithm, req.Plaintext, req.EncryptionContext)
	if reqErr != nil {
		reqErr.write(w)
		return
	}
	kmsRecordUsage(keyId, "Encrypt")
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"KeyId":               kmsKeyArn(keyId),
		"CiphertextBlob":      blob,
		"EncryptionAlgorithm": req.EncryptionAlgorithm,
	})
}

func handleKMSDecrypt(w http.ResponseWriter, r *http.Request) {
	var req struct {
		KeyId               string            `json:"KeyId"`
		CiphertextBlob      []byte            `json:"CiphertextBlob"`
		EncryptionContext   map[string]string `json:"EncryptionContext"`
		EncryptionAlgorithm string            `json:"EncryptionAlgorithm"`
		DryRun              bool              `json:"DryRun"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequest", "Invalid request body", http.StatusBadRequest)
		return
	}
	decrypted, reqErr := kmsDecryptCiphertext(req.KeyId, req.EncryptionAlgorithm, req.CiphertextBlob, req.EncryptionContext)
	if reqErr != nil {
		reqErr.write(w)
		return
	}
	if req.DryRun {
		kmsDryRunError(w)
		return
	}
	kmsRecordUsage(decrypted.KeyId, "Decrypt")
	resp := map[string]any{
		"KeyId":               kmsKeyArn(decrypted.KeyId),
		"Plaintext":           decrypted.Plaintext,
		"EncryptionAlgorithm": decrypted.Algorithm,
	}
	if decrypted.Algorithm == kmsSymmetricAlgorithm {
		resp["KeyMaterialId"] = kmsKeyMaterialID(decrypted.KeyId)
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

func handleKMSReEncrypt(w http.ResponseWriter, r *http.Request) {
	var req struct {
		CiphertextBlob                 []byte            `json:"CiphertextBlob"`
		SourceEncryptionContext        map[string]string `json:"SourceEncryptionContext"`
		SourceKeyId                    string            `json:"SourceKeyId"`
		DestinationKeyId               string            `json:"DestinationKeyId"`
		DestinationEncryptionContext   map[string]string `json:"DestinationEncryptionContext"`
		SourceEncryptionAlgorithm      string            `json:"SourceEncryptionAlgorithm"`
		DestinationEncryptionAlgorithm string            `json:"DestinationEncryptionAlgorithm"`
		DryRun                         bool              `json:"DryRun"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequest", "Invalid request body", http.StatusBadRequest)
		return
	}
	source, reqErr := kmsDecryptCiphertext(req.SourceKeyId, req.SourceEncryptionAlgorithm, req.CiphertextBlob, req.SourceEncryptionContext)
	if reqErr != nil {
		reqErr.write(w)
		return
	}
	if req.DestinationEncryptionAlgorithm == "" {
		req.DestinationEncryptionAlgorithm = kmsSymmetricAlgorithm
	}
	destKeyId, destKey, reqErr := kmsEncryptionKey(req.DestinationKeyId, req.DestinationEncryptionAlgorithm)
	if reqErr != nil {
		reqErr.write(w)
		return
	}
	if req.DryRun {
		kmsDryRunError(w)
		return
	}
	blob, reqErr := kmsEncryptUnder(destKeyId, destKey, req.DestinationEncryptionAlgorithm, source.Plaintext, req.DestinationEncryptionContext)
	if reqErr != nil {
		reqErr.write(w)
		return
	}
	kmsRecordUsage(source.KeyId, "ReEncrypt")
	kmsRecordUsage(destKeyId, "ReEncrypt")
	resp := map[string]any{
		"CiphertextBlob":                 blob,
		"KeyId":                          kmsKeyArn(destKeyId),
		"SourceKeyId":                    kmsKeyArn(source.KeyId),
		"SourceEncryptionAlgorithm":      source.Algorithm,
		"DestinationEncryptionAlgorithm": req.DestinationEncryptionAlgorithm,
	}
	if source.Algorithm == kmsSymmetricAlgorithm {
		resp["SourceKeyMaterialId"] = kmsKeyMaterialID(source.KeyId)
	}
	if req.DestinationEncryptionAlgorithm == kmsSymmetricAlgorithm {
		resp["DestinationKeyMaterialId"] = kmsKeyMaterialID(destKeyId)
	}
	sim.WriteJSON(w, http.StatusOK, resp)
}

type kmsGenerateDataKeyRequest struct {
	KeyId             string            `json:"KeyId"`
	EncryptionContext map[string]string `json:"EncryptionContext"`
	NumberOfBytes     int               `json:"NumberOfBytes"`
	KeySpec           string            `json:"KeySpec"`
	DryRun            bool              `json:"DryRun"`
}

// kmsGenerateDataKey makes a data key and seals it under the request's
// symmetric encryption key, writing the error it answers on failure.
func kmsGenerateDataKey(w http.ResponseWriter, r *http.Request, operation string) (req kmsGenerateDataKeyRequest, keyId string, plaintext, blob []byte, ok bool) {
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidRequest", "Invalid request body", http.StatusBadRequest)
		return req, "", nil, nil, false
	}
	keyId, key, reqErr := kmsEncryptionKey(req.KeyId, kmsSymmetricAlgorithm)
	if reqErr != nil {
		reqErr.write(w)
		return req, "", nil, nil, false
	}
	if req.DryRun {
		kmsDryRunError(w)
		return req, "", nil, nil, false
	}
	size := req.NumberOfBytes
	if size == 0 {
		size = 32
		if req.KeySpec == "AES_128" {
			size = 16
		}
	}
	plaintext = make([]byte, size)
	if _, err := rand.Read(plaintext); err != nil {
		AWSError(w, "KMSInternalException", "failed to generate random data key", http.StatusInternalServerError)
		return req, "", nil, nil, false
	}
	blob, reqErr = kmsEncryptUnder(keyId, key, kmsSymmetricAlgorithm, plaintext, req.EncryptionContext)
	if reqErr != nil {
		reqErr.write(w)
		return req, "", nil, nil, false
	}
	kmsRecordUsage(keyId, operation)
	return req, keyId, plaintext, blob, true
}

func handleKMSGenerateDataKey(w http.ResponseWriter, r *http.Request) {
	_, keyId, plaintext, blob, ok := kmsGenerateDataKey(w, r, "GenerateDataKey")
	if !ok {
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"KeyId":          kmsKeyArn(keyId),
		"Plaintext":      plaintext,
		"CiphertextBlob": blob,
		"KeyMaterialId":  kmsKeyMaterialID(keyId),
	})
}

func handleKMSGenerateDataKeyWithoutPlaintext(w http.ResponseWriter, r *http.Request) {
	_, keyId, _, blob, ok := kmsGenerateDataKey(w, r, "GenerateDataKeyWithoutPlaintext")
	if !ok {
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"KeyId":          kmsKeyArn(keyId),
		"CiphertextBlob": blob,
		"KeyMaterialId":  kmsKeyMaterialID(keyId),
	})
}
