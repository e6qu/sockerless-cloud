package main

import (
	"bytes"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/simkms"
)

// Symmetric keys follow keyvault-about-keys-details.md.gz and
// managedhsm-about-keys-details.md.gz: an oct-HSM key of 128, 192 or 256 bits
// encrypts, decrypts, wraps and unwraps with AES-KW (RFC 3394), AES-GCM and
// AES-CBC, and signs and verifies with HMAC (RFC 7518).

type kvAESMode int

const (
	kvAESGCM kvAESMode = iota
	kvAESCBC
	kvAESCBCPad
	kvAESKW
)

// kvAESAlgorithm is one AES member of JsonWebKeyEncryptionAlgorithm; bits is
// the key size its name fixes, zero for CKM_AES_KEY_WRAP, which takes any.
type kvAESAlgorithm struct {
	bits int
	mode kvAESMode
}

var kvAESAlgorithms = map[string]kvAESAlgorithm{
	"A128GCM":          {128, kvAESGCM},
	"A192GCM":          {192, kvAESGCM},
	"A256GCM":          {256, kvAESGCM},
	"A128CBC":          {128, kvAESCBC},
	"A192CBC":          {192, kvAESCBC},
	"A256CBC":          {256, kvAESCBC},
	"A128CBCPAD":       {128, kvAESCBCPad},
	"A192CBCPAD":       {192, kvAESCBCPad},
	"A256CBCPAD":       {256, kvAESCBCPad},
	"A128KW":           {128, kvAESKW},
	"A192KW":           {192, kvAESKW},
	"A256KW":           {256, kvAESKW},
	"CKM_AES_KEY_WRAP": {0, kvAESKW},
}

var kvHMACAlgorithms = map[string]crypto.Hash{
	"HS256": crypto.SHA256,
	"HS384": crypto.SHA384,
	"HS512": crypto.SHA512,
}

// kvSymmetricInputLimit is the 4,096 bytes before Base64 encoding that the
// input to an oct-HSM key's encrypt, decrypt, wrapKey or unwrapKey cannot
// exceed.
const kvSymmetricInputLimit = 4096

// kvGCMNonceSize and kvGCMTagSize are NIST SP 800-38D's recommended 96-bit IV
// and its full 128-bit tag.
const (
	kvGCMNonceSize = 12
	kvGCMTagSize   = 16
)

// kvSymmetricKey reads the material of an oct or oct-HSM key version.
func kvSymmetricKey(v kvKeyVersion) ([]byte, bool) {
	kty, _ := v.JsonWebKey["kty"].(string)
	if kty != "oct" && kty != "oct-HSM" {
		return nil, false
	}
	key, err := base64.RawURLEncoding.DecodeString(v.PrivateKeyPEM)
	return key, err == nil && len(key) > 0
}

type kvSymmetricRequest struct {
	Algorithm string `json:"alg"`
	Value     string `json:"value"`
	IV        string `json:"iv"`
	AAD       string `json:"aad"`
	Tag       string `json:"tag"`
}

// kvSymmetricResult is a KeyOperationResult: an AES-GCM or AES-CBC result
// carries the IV it used, and an AES-GCM one its tag and authenticated data.
type kvSymmetricResult struct {
	value, iv, tag, aad []byte
}

func handleKVSymmetricKey(w http.ResponseWriter, r *http.Request, version kvKeyVersion, key []byte, operation string) {
	switch operation {
	case "sign":
		handleKVHMACSign(w, r, version, key)
	case "verify":
		handleKVHMACVerify(w, r, key)
	case "encrypt", "wrapkey", "decrypt", "unwrapkey":
		handleKVAESTransform(w, r, version, key, operation == "encrypt" || operation == "wrapkey")
	default:
		AzureError(w, "MethodNotAllowed", "Method not supported", http.StatusMethodNotAllowed)
	}
}

func handleKVAESTransform(w http.ResponseWriter, r *http.Request, version kvKeyVersion, key []byte, forward bool) {
	var body kvSymmetricRequest
	if err := azureReadRequiredJSON(r, &body); err != nil {
		AzureError(w, "InvalidRequest", err.Error(), http.StatusBadRequest)
		return
	}
	alg, ok := kvAESAlgorithms[body.Algorithm]
	if !ok {
		if body.Algorithm == "CKM_AES_KEY_WRAP_PAD" {
			AzureError(w, "NotImplemented",
				"This key type does not support the requested local cryptographic operation.", http.StatusNotImplemented)
			return
		}
		AzureErrorf(w, "BadParameter", http.StatusBadRequest,
			"Algorithm %s is not supported by a symmetric key.", body.Algorithm)
		return
	}
	if alg.bits != 0 && alg.bits != len(key)*8 {
		AzureErrorf(w, "BadParameter", http.StatusBadRequest,
			"The key size is incorrect for algorithm %s: the key is %d bits.", body.Algorithm, len(key)*8)
		return
	}
	var fields [4][]byte
	for i, raw := range []string{body.Value, body.IV, body.AAD, body.Tag} {
		decoded, err := decodeKVURLBytes(raw)
		if err != nil {
			AzureError(w, "BadParameter", "invalid base64url member: "+err.Error(), http.StatusBadRequest)
			return
		}
		fields[i] = decoded
	}
	value, iv, aad, tag := fields[0], fields[1], fields[2], fields[3]
	if len(value) > kvSymmetricInputLimit {
		AzureErrorf(w, "BadParameter", http.StatusBadRequest,
			"The input is %d bytes; a symmetric key operation takes at most %d.", len(value), kvSymmetricInputLimit)
		return
	}
	var res kvSymmetricResult
	var err error
	switch {
	case alg.mode == kvAESKW && forward:
		res.value, err = simkms.Wrap(key, value)
	case alg.mode == kvAESKW:
		res.value, err = simkms.Unwrap(key, value)
	case alg.mode == kvAESGCM:
		res, err = kvAESGCMTransform(key, value, iv, aad, tag, forward)
	default:
		res, err = kvAESCBCTransform(key, value, iv, alg.mode == kvAESCBCPad, forward)
	}
	if err != nil {
		AzureError(w, "BadParameter", err.Error(), http.StatusBadRequest)
		return
	}
	out := map[string]any{
		"kid":   version.ID,
		"value": base64.RawURLEncoding.EncodeToString(res.value),
	}
	for name, b := range map[string][]byte{"iv": res.iv, "tag": res.tag, "aad": res.aad} {
		if len(b) > 0 {
			out[name] = base64.RawURLEncoding.EncodeToString(b)
		}
	}
	sim.WriteJSON(w, http.StatusOK, out)
}

// kvAESGCMTransform seals under a fresh 96-bit nonce unless the request names
// one, as the Azure SDK for Python documents Key Vault generating the IV for
// remote encryption, and opens with the request's IV and tag.
func kvAESGCMTransform(key, value, iv, aad, tag []byte, forward bool) (kvSymmetricResult, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return kvSymmetricResult{}, err
	}
	if forward && len(iv) == 0 {
		iv = make([]byte, kvGCMNonceSize)
		if _, err := rand.Read(iv); err != nil {
			return kvSymmetricResult{}, err
		}
	}
	if len(iv) == 0 {
		return kvSymmetricResult{}, errors.New("AES-GCM decryption requires the iv the encryption returned")
	}
	gcm, err := cipher.NewGCMWithNonceSize(block, len(iv))
	if err != nil {
		return kvSymmetricResult{}, err
	}
	if forward {
		sealed := gcm.Seal(nil, iv, value, aad)
		cut := len(sealed) - kvGCMTagSize
		return kvSymmetricResult{value: sealed[:cut], iv: iv, tag: sealed[cut:], aad: aad}, nil
	}
	if len(tag) != kvGCMTagSize {
		return kvSymmetricResult{}, fmt.Errorf("AES-GCM decryption requires the %d-byte tag the encryption returned", kvGCMTagSize)
	}
	plain, err := gcm.Open(nil, iv, append(append([]byte(nil), value...), tag...), aad)
	if err != nil {
		return kvSymmetricResult{}, errors.New("AES-GCM authentication failed")
	}
	return kvSymmetricResult{value: plain}, nil
}

// kvAESCBCTransform encrypts under the request's IV, or a fresh one when the
// request names none, and pads to the block with PKCS #7 for the PAD
// algorithms.
func kvAESCBCTransform(key, value, iv []byte, pad, forward bool) (kvSymmetricResult, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return kvSymmetricResult{}, err
	}
	if forward && len(iv) == 0 {
		iv = make([]byte, aes.BlockSize)
		if _, err := rand.Read(iv); err != nil {
			return kvSymmetricResult{}, err
		}
	}
	if len(iv) != aes.BlockSize {
		return kvSymmetricResult{}, fmt.Errorf("AES-CBC takes a %d-byte iv", aes.BlockSize)
	}
	if forward {
		if pad {
			n := aes.BlockSize - len(value)%aes.BlockSize
			value = append(append([]byte(nil), value...), bytes.Repeat([]byte{byte(n)}, n)...)
		}
		if len(value)%aes.BlockSize != 0 {
			return kvSymmetricResult{}, fmt.Errorf("AES-CBC without padding takes whole %d-byte blocks", aes.BlockSize)
		}
		out := make([]byte, len(value))
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, value)
		return kvSymmetricResult{value: out, iv: iv}, nil
	}
	if len(value) == 0 || len(value)%aes.BlockSize != 0 {
		return kvSymmetricResult{}, fmt.Errorf("AES-CBC ciphertext is whole %d-byte blocks", aes.BlockSize)
	}
	out := make([]byte, len(value))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, value)
	if pad {
		n := int(out[len(out)-1])
		if n == 0 || n > aes.BlockSize || !bytes.Equal(out[len(out)-n:], bytes.Repeat([]byte{byte(n)}, n)) {
			return kvSymmetricResult{}, errors.New("AES-CBC padding is invalid")
		}
		out = out[:len(out)-n]
	}
	return kvSymmetricResult{value: out, iv: iv}, nil
}

func kvHMAC(alg string, key, value []byte) ([]byte, error) {
	hash, ok := kvHMACAlgorithms[alg]
	if !ok {
		return nil, fmt.Errorf("algorithm %s is not supported by a symmetric key", alg)
	}
	mac := hmac.New(hash.New, key)
	mac.Write(value)
	return mac.Sum(nil), nil
}

func handleKVHMACSign(w http.ResponseWriter, r *http.Request, version kvKeyVersion, key []byte) {
	var body struct {
		Algorithm string `json:"alg"`
		Value     string `json:"value"`
	}
	if err := azureReadRequiredJSON(r, &body); err != nil {
		AzureError(w, "InvalidRequest", err.Error(), http.StatusBadRequest)
		return
	}
	value, err := decodeKVURLBytes(body.Value)
	if err != nil {
		AzureError(w, "BadParameter", "invalid value: "+err.Error(), http.StatusBadRequest)
		return
	}
	mac, err := kvHMAC(body.Algorithm, key, value)
	if err != nil {
		AzureError(w, "BadParameter", err.Error(), http.StatusBadRequest)
		return
	}
	writeKVOperationResult(w, version.ID, mac)
}

func handleKVHMACVerify(w http.ResponseWriter, r *http.Request, key []byte) {
	var body struct {
		Algorithm string `json:"alg"`
		Digest    string `json:"digest"`
		Signature string `json:"value"`
	}
	if err := azureReadRequiredJSON(r, &body); err != nil {
		AzureError(w, "InvalidRequest", err.Error(), http.StatusBadRequest)
		return
	}
	digest, err := decodeKVURLBytes(body.Digest)
	if err != nil {
		AzureError(w, "BadParameter", "invalid digest: "+err.Error(), http.StatusBadRequest)
		return
	}
	signature, err := decodeKVURLBytes(body.Signature)
	if err != nil {
		AzureError(w, "BadParameter", "invalid signature: "+err.Error(), http.StatusBadRequest)
		return
	}
	mac, err := kvHMAC(body.Algorithm, key, digest)
	if err != nil {
		AzureError(w, "BadParameter", err.Error(), http.StatusBadRequest)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{"value": hmac.Equal(mac, signature)})
}
