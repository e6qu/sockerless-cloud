package main

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/simkms"
)

// ecCurveByJWKName maps a JsonWebKeyCurveName to its curve.
func ecCurveByJWKName(name string) (simkms.Curve, bool) {
	switch name {
	case "P-256":
		return simkms.P256, true
	case "P-384":
		return simkms.P384, true
	case "P-521":
		return simkms.P521, true
	case "P-256K":
		return simkms.Secp256k1, true
	}
	return "", false
}

// kvECSignatureCurve is the curve and hash an ES* algorithm signs with (RFC
// 7518 section 3.4; ES256K from the JsonWebKeySignatureAlgorithm enum).
func kvECSignatureCurve(alg string) (simkms.Curve, crypto.Hash, bool) {
	switch alg {
	case "ES256":
		return simkms.P256, crypto.SHA256, true
	case "ES384":
		return simkms.P384, crypto.SHA384, true
	case "ES512":
		return simkms.P521, crypto.SHA512, true
	case "ES256K":
		return simkms.Secp256k1, crypto.SHA256, true
	}
	return "", 0, false
}

// kvECPrivatePEM encodes an EC key version's private half as PKCS #8.
func kvECPrivatePEM(key *ecdsa.PrivateKey) (string, error) {
	der, err := simkms.MarshalPrivateKey(key)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), nil
}

// kvECPublicJWK writes the JWK members of an EC public key, each coordinate
// the full length of its curve's field (RFC 7518 section 6.2.1.2).
func kvECPublicJWK(jwk map[string]any, curveName string, pub *ecdsa.PublicKey) error {
	point, err := simkms.UncompressedPoint(pub)
	if err != nil {
		return err
	}
	size := (len(point) - 1) / 2
	jwk["crv"] = curveName
	jwk["x"] = base64.RawURLEncoding.EncodeToString(point[1 : 1+size])
	jwk["y"] = base64.RawURLEncoding.EncodeToString(point[1+size:])
	return nil
}

// handleKVGetRandomBytes answers GetRandomBytes (POST /rng): `count` bytes
// drawn from crypto/rand, base64url-encoded, within the documented 1–128
// range.
func handleKVGetRandomBytes(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Count *int `json:"count"`
	}
	if err := azureReadRequiredJSON(r, &body); err != nil {
		AzureError(w, "BadParameter", "Failed to parse request body: "+err.Error(), http.StatusBadRequest)
		return
	}
	if body.Count == nil {
		AzureError(w, "BadParameter", "The 'count' property is required.", http.StatusBadRequest)
		return
	}
	if *body.Count < 1 || *body.Count > 128 {
		AzureErrorf(w, "BadParameter", http.StatusBadRequest,
			"The requested number of random bytes must be between 1 and 128; %d was requested.", *body.Count)
		return
	}
	buf := make([]byte, *body.Count)
	if _, err := rand.Read(buf); err != nil {
		AzureError(w, "InternalServerError", "failed to draw random bytes: "+err.Error(), http.StatusInternalServerError)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"value": base64.RawURLEncoding.EncodeToString(buf),
	})
}

// kvIsCryptoVerb reports whether the path segment names a Key Vault key
// cryptographic operation (the ops handleKVCryptoKey dispatches).
func kvIsCryptoVerb(verb string) bool {
	switch verb {
	case "encrypt", "decrypt", "sign", "verify", "wrapkey", "unwrapkey":
		return true
	}
	return false
}

// kvKeyOperationRefusal holds a key operation to the key's attributes: a
// disabled key serves none, and outside its nbf/exp window a key serves only
// decrypt, unwrap and verify.
func kvKeyOperationRefusal(a KeyVaultAttrs, operation string, now time.Time) (inner, message string) {
	if !a.Enabled {
		return "KeyDisabled", fmt.Sprintf("Operation %s is not allowed on a disabled key.", operation)
	}
	switch operation {
	case "decrypt", "unwrapkey", "verify":
		return "", ""
	}
	switch {
	case a.NotBefore != 0 && now.Unix() < a.NotBefore:
		return "KeyNotYetValid", fmt.Sprintf("Operation %s is not allowed on a key that is not yet valid.", operation)
	case a.Expires != 0 && now.Unix() >= a.Expires:
		return "KeyExpired", fmt.Sprintf("Operation %s is not allowed on an expired key.", operation)
	}
	return "", ""
}

func handleKVCryptoKey(w http.ResponseWriter, r *http.Request, vault, name, version, operation string) {
	rec, ok := keyVaultKeys.Get(keyVaultKeyKey(vault, name))
	if !ok || rec.isDeleted() {
		AzureErrorf(w, "KeyNotFound", http.StatusNotFound,
			"A key with (name/id) %q was not found in this key vault.", name)
		return
	}
	keyVersion, ok := rec.findVersion(version)
	if !ok {
		AzureErrorf(w, "KeyNotFound", http.StatusNotFound,
			"Version %q of key %q was not found.", version, name)
		return
	}
	if inner, message := kvKeyOperationRefusal(keyVersion.Attributes, operation, time.Now()); inner != "" {
		kvForbidden(w, inner, message)
		return
	}
	if key, ok := kvSymmetricKey(keyVersion); ok {
		handleKVSymmetricKey(w, r, keyVersion, key, operation)
		return
	}
	if ecKey, err := kvECPrivateKeyFromPEM(keyVersion.PrivateKeyPEM); err == nil {
		switch operation {
		case "sign":
			handleKVECKeySign(w, r, keyVersion, ecKey)
		case "verify":
			handleKVECKeyVerify(w, r, &ecKey.PublicKey)
		default:
			AzureErrorf(w, "BadParameter", http.StatusBadRequest,
				"Operation %s is not supported by an EC key.", operation)
		}
		return
	}
	privateKey, err := rsaPrivateKeyFromPEM(keyVersion.PrivateKeyPEM)
	if err != nil {
		AzureError(w, "NotImplemented",
			"This key type does not support the requested local cryptographic operation.", http.StatusNotImplemented)
		return
	}
	switch operation {
	case "sign":
		handleKVRSAKeySign(w, r, keyVersion, privateKey)
	case "verify":
		handleKVRSAKeyVerify(w, r, privateKey)
	case "encrypt", "wrapkey":
		handleKVRSAKeyTransform(w, r, keyVersion, func(alg string, value []byte) ([]byte, error) {
			return rsaEncrypt(alg, &privateKey.PublicKey, value)
		})
	case "decrypt", "unwrapkey":
		handleKVRSAKeyTransform(w, r, keyVersion, func(alg string, value []byte) ([]byte, error) {
			return rsaDecrypt(alg, privateKey, value)
		})
	default:
		AzureError(w, "MethodNotAllowed", "Method not supported", http.StatusMethodNotAllowed)
	}
}

// kvECDigest checks that alg is an ES* algorithm for key's curve and that
// digest is as long as its hash.
func kvECDigest(alg string, pub *ecdsa.PublicKey, digest []byte) error {
	want, hash, ok := kvECSignatureCurve(alg)
	if !ok {
		return fmt.Errorf("unsupported signature algorithm %q", alg)
	}
	if got, _ := simkms.CurveOf(pub); got != want {
		return fmt.Errorf("algorithm %s does not match the key's curve", alg)
	}
	if len(digest) != hash.Size() {
		return fmt.Errorf("digest is %d bytes; %s takes a %d-byte digest", len(digest), alg, hash.Size())
	}
	return nil
}

// handleKVECKeySign signs a digest and returns the JWS signature r || s.
func handleKVECKeySign(w http.ResponseWriter, r *http.Request, version kvKeyVersion, key *ecdsa.PrivateKey) {
	var body struct {
		Algorithm string `json:"alg"`
		Value     string `json:"value"`
	}
	if err := azureReadRequiredJSON(r, &body); err != nil {
		AzureError(w, "InvalidRequest", err.Error(), http.StatusBadRequest)
		return
	}
	digest, err := decodeKVURLBytes(body.Value)
	if err != nil {
		AzureError(w, "BadParameter", "invalid value: "+err.Error(), http.StatusBadRequest)
		return
	}
	if err := kvECDigest(body.Algorithm, &key.PublicKey, digest); err != nil {
		AzureError(w, "BadParameter", err.Error(), http.StatusBadRequest)
		return
	}
	sig, err := simkms.SignECDSA(key, digest, simkms.ECDSASignature{Raw: true})
	if err != nil {
		AzureError(w, "InternalServerError", "signing failed: "+err.Error(), http.StatusInternalServerError)
		return
	}
	writeKVOperationResult(w, version.ID, sig)
}

func handleKVECKeyVerify(w http.ResponseWriter, r *http.Request, pub *ecdsa.PublicKey) {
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
	if err := kvECDigest(body.Algorithm, pub, digest); err != nil {
		AzureError(w, "BadParameter", err.Error(), http.StatusBadRequest)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"value": simkms.VerifyECDSA(pub, digest, signature, simkms.ECDSASignature{Raw: true}),
	})
}

func handleKVRSAKeySign(w http.ResponseWriter, r *http.Request, version kvKeyVersion, privateKey *rsa.PrivateKey) {
	var body struct {
		Algorithm string `json:"alg"`
		Value     string `json:"value"`
	}
	if err := azureReadRequiredJSON(r, &body); err != nil {
		AzureError(w, "InvalidRequest", err.Error(), http.StatusBadRequest)
		return
	}
	digest, err := decodeKVURLBytes(body.Value)
	if err != nil {
		AzureError(w, "BadParameter", "invalid value: "+err.Error(), http.StatusBadRequest)
		return
	}
	hashAlg, pss, err := signatureHash(body.Algorithm)
	if err != nil {
		AzureError(w, "BadParameter", err.Error(), http.StatusBadRequest)
		return
	}
	sig, err := simkms.SignRSA(privateKey, kvRSAPadding(pss), hashAlg, digest)
	if err != nil {
		AzureError(w, "BadParameter", err.Error(), http.StatusBadRequest)
		return
	}
	writeKVOperationResult(w, version.ID, sig)
}

func handleKVRSAKeyVerify(w http.ResponseWriter, r *http.Request, privateKey *rsa.PrivateKey) {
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
	hashAlg, pss, err := signatureHash(body.Algorithm)
	if err != nil {
		AzureError(w, "BadParameter", err.Error(), http.StatusBadRequest)
		return
	}
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"value": simkms.VerifyRSA(&privateKey.PublicKey, kvRSAPadding(pss), hashAlg, digest, signature),
	})
}

// handleKVRSAKeyTransform answers encrypt and decrypt: transform turns the
// request's value into the result under the request's algorithm.
func handleKVRSAKeyTransform(w http.ResponseWriter, r *http.Request, version kvKeyVersion, transform func(alg string, value []byte) ([]byte, error)) {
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
	result, err := transform(body.Algorithm, value)
	if err != nil {
		AzureError(w, "BadParameter", err.Error(), http.StatusBadRequest)
		return
	}
	writeKVOperationResult(w, version.ID, result)
}

// kvRSAPadding picks RSASSA-PSS with a salt as long as the hash, as RFC 7518
// section 3.5 requires of PS256, PS384 and PS512.
func kvRSAPadding(pss bool) simkms.RSAPadding {
	if pss {
		return simkms.PSS
	}
	return simkms.PKCS1v15
}

func publicJWK(in map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range in {
		switch k {
		case "d", "p", "q", "dp", "dq", "qi", "oth", "k":
			continue
		default:
			out[k] = v
		}
	}
	return out
}

func rsaPrivatePEMFromJWK(jwk map[string]any) string {
	nBytes, nOK := jwkBytes(jwk, "n")
	dBytes, dOK := jwkBytes(jwk, "d")
	pBytes, pOK := jwkBytes(jwk, "p")
	qBytes, qOK := jwkBytes(jwk, "q")
	if !nOK || !dOK || !pOK || !qOK {
		return ""
	}
	eBytes, eOK := jwkBytes(jwk, "e")
	if !eOK {
		return ""
	}
	e := int(new(big.Int).SetBytes(eBytes).Int64())
	if e == 0 {
		e = 65537
	}
	key := &rsa.PrivateKey{
		PublicKey: rsa.PublicKey{N: new(big.Int).SetBytes(nBytes), E: e},
		D:         new(big.Int).SetBytes(dBytes),
		Primes:    []*big.Int{new(big.Int).SetBytes(pBytes), new(big.Int).SetBytes(qBytes)},
	}
	if err := key.Validate(); err != nil {
		return ""
	}
	key.Precompute()
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
}

// kvECPrivatePEMFromJWK rebuilds an imported EC key's private half from its
// crv and d, refusing a d whose public point is not the JWK's x and y.
func kvECPrivatePEMFromJWK(jwk map[string]any) (string, error) {
	curveName, _ := jwk["crv"].(string)
	curve, ok := ecCurveByJWKName(curveName)
	if !ok {
		return "", fmt.Errorf("unsupported curve %q", curveName)
	}
	d, dOK := jwkBytes(jwk, "d")
	x, xOK := jwkBytes(jwk, "x")
	y, yOK := jwkBytes(jwk, "y")
	if !dOK || !xOK || !yOK {
		return "", errors.New("an EC key needs d, x and y")
	}
	key, err := simkms.ECPrivateKeyFromScalar(curve, d)
	if err != nil {
		return "", err
	}
	pub, err := simkms.ECPublicKeyFromCoordinates(curve, x, y)
	if err != nil {
		return "", err
	}
	if !key.PublicKey.Equal(pub) {
		return "", errors.New("the private key d does not match the public key x, y")
	}
	return kvECPrivatePEM(key)
}

func kvECPrivateKeyFromPEM(privateKeyPEM string) (*ecdsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(privateKeyPEM))
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, errors.New("missing EC private key")
	}
	key, err := simkms.ParsePrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	ecKey, ok := key.(*ecdsa.PrivateKey)
	if !ok {
		return nil, errors.New("not an EC private key")
	}
	return ecKey, nil
}

func jwkBytes(jwk map[string]any, name string) ([]byte, bool) {
	v, ok := jwk[name]
	if !ok {
		return nil, false
	}
	s, ok := v.(string)
	if !ok {
		return nil, false
	}
	b, err := decodeKVURLBytes(s)
	return b, err == nil
}

func rsaPrivateKeyFromPEM(privateKeyPEM string) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode([]byte(privateKeyPEM))
	if block == nil {
		return nil, errors.New("missing RSA private key")
	}
	return x509.ParsePKCS1PrivateKey(block.Bytes)
}

func writeKVOperationResult(w http.ResponseWriter, kid string, value []byte) {
	sim.WriteJSON(w, http.StatusOK, map[string]any{
		"kid":   kid,
		"value": base64.RawURLEncoding.EncodeToString(value),
	})
}

func signatureHash(alg string) (crypto.Hash, bool, error) {
	switch alg {
	case "RS256":
		return crypto.SHA256, false, nil
	case "RS384":
		return crypto.SHA384, false, nil
	case "RS512":
		return crypto.SHA512, false, nil
	case "PS256":
		return crypto.SHA256, true, nil
	case "PS384":
		return crypto.SHA384, true, nil
	case "PS512":
		return crypto.SHA512, true, nil
	default:
		return 0, false, fmt.Errorf("unsupported signature algorithm %q", alg)
	}
}

// kvRSAEncryption maps a JsonWebKeyEncryptionAlgorithm for RSA keys to its
// scheme: RSA-OAEP uses SHA-1 (RFC 7518 section 4.3).
func kvRSAEncryption(alg string) (simkms.RSAEncryption, error) {
	switch alg {
	case "RSA-OAEP":
		return simkms.OAEPSHA1, nil
	case "RSA-OAEP-256":
		return simkms.OAEPSHA256, nil
	case "RSA1_5":
		return simkms.RSAESPKCS1v15, nil
	}
	return 0, fmt.Errorf("unsupported encryption algorithm %q", alg)
}

func rsaEncrypt(alg string, publicKey *rsa.PublicKey, value []byte) ([]byte, error) {
	scheme, err := kvRSAEncryption(alg)
	if err != nil {
		return nil, err
	}
	return simkms.EncryptRSA(publicKey, scheme, value)
}

func rsaDecrypt(alg string, privateKey *rsa.PrivateKey, value []byte) ([]byte, error) {
	scheme, err := kvRSAEncryption(alg)
	if err != nil {
		return nil, err
	}
	return simkms.DecryptRSA(privateKey, scheme, value)
}
