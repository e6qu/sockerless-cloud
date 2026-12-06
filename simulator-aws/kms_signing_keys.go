package main

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha512"
	"crypto/x509"
	"encoding/asn1"
	"fmt"
	"strings"

	"github.com/e6qu/sockerless-cloud/sim/simkms"
)

// ML-DSA keys (FIPS 204) keep their 32-byte seed; RSA, ECC, SM2 and Ed25519
// keys keep their PKCS#8 DER (kms-key-spec-reference.md.gz).

func kmsPQSignerFor(spec string) simkms.PQSigner {
	switch spec {
	case "ML_DSA_44":
		return simkms.MLDSA44
	case "ML_DSA_65":
		return simkms.MLDSA65
	case "ML_DSA_87":
		return simkms.MLDSA87
	}
	return ""
}

func kmsIsMLDSASpec(spec string) bool { return kmsPQSignerFor(spec) != "" }

// kmsSigningMessageError is a Sign or Verify request whose MessageType does
// not fit its signing algorithm.
type kmsSigningMessageError string

func (e kmsSigningMessageError) Error() string { return string(e) }

// kmsSigningInput reads Message as MessageType says: hashed by the algorithm
// for RAW, used as the digest for DIGEST, whose length must match the
// algorithm's hash.
func kmsSigningInput(alg, messageType string, message []byte) ([]byte, crypto.Hash, error) {
	digest, hash := kmsHashForSigningAlg(alg, message)
	switch messageType {
	case "", "RAW":
		return digest, hash, nil
	case "DIGEST":
		if len(message) != hash.Size() {
			return nil, 0, kmsSigningMessageError(fmt.Sprintf(
				"Digest is invalid length for algorithm %s.", alg))
		}
		return message, hash, nil
	}
	return nil, 0, kmsSigningMessageError(fmt.Sprintf("MessageType %s is not valid for %s.", messageType, alg))
}

// kmsSignWith signs per the key's spec. Ed25519 takes ED25519_SHA_512 over a
// RAW message and ED25519_PH_SHA_512 (HashEdDSA, still prehashing the digest
// with SHA-512) over a DIGEST; ML-DSA takes ML_DSA_SHAKE_256 over a RAW
// message; SM2DSA hashes a RAW message with the default distinguishing ID and
// signs a DIGEST as given.
func kmsSignWith(spec string, mat KMSKeyMaterial, alg, messageType string, message []byte) ([]byte, error) {
	if kmsIsMLDSASpec(spec) {
		if messageType != "" && messageType != "RAW" {
			return nil, kmsSigningMessageError("ML_DSA_SHAKE_256 signing takes MessageType RAW.")
		}
		return simkms.SignPQ(kmsPQSignerFor(spec), mat.MLDSASeed, message)
	}
	priv, err := simkms.ParsePrivateKey(mat.PrivateKeyDER)
	if err != nil {
		return nil, err
	}
	switch k := priv.(type) {
	case ed25519.PrivateKey:
		input, prehashed, err := kmsEd25519Input(alg, messageType, message)
		if err != nil {
			return nil, err
		}
		return simkms.SignEd25519(k, input, prehashed)
	case *rsa.PrivateKey:
		digest, hash, err := kmsSigningInput(alg, messageType, message)
		if err != nil {
			return nil, err
		}
		return simkms.SignRSA(k, kmsRSAPadding(alg), hash, digest)
	case *ecdsa.PrivateKey:
		if spec == "SM2" {
			digest, err := kmsSM2Input(alg, messageType, &k.PublicKey, message)
			if err != nil {
				return nil, err
			}
			return simkms.SignSM2(k, digest)
		}
		digest, _, err := kmsSigningInput(alg, messageType, message)
		if err != nil {
			return nil, err
		}
		return simkms.SignECDSA(k, digest, simkms.ECDSASignature{})
	}
	return nil, errKMSUnsupportedSpec
}

func kmsVerifyWith(spec string, mat KMSKeyMaterial, alg, messageType string, message, signature []byte) (bool, error) {
	if kmsIsMLDSASpec(spec) {
		if messageType != "" && messageType != "RAW" {
			return false, kmsSigningMessageError("ML_DSA_SHAKE_256 signing takes MessageType RAW.")
		}
		return simkms.VerifyPQ(kmsPQSignerFor(spec), mat.MLDSASeed, message, signature)
	}
	priv, err := simkms.ParsePrivateKey(mat.PrivateKeyDER)
	if err != nil {
		return false, err
	}
	switch k := priv.(type) {
	case ed25519.PrivateKey:
		input, prehashed, err := kmsEd25519Input(alg, messageType, message)
		if err != nil {
			return false, err
		}
		pub, ok := k.Public().(ed25519.PublicKey)
		if !ok {
			return false, fmt.Errorf("ed25519 private key yields a %T public key", k.Public())
		}
		return simkms.VerifyEd25519(pub, input, signature, prehashed), nil
	case *rsa.PrivateKey:
		digest, hash, err := kmsSigningInput(alg, messageType, message)
		if err != nil {
			return false, err
		}
		return simkms.VerifyRSA(&k.PublicKey, kmsRSAPadding(alg), hash, digest, signature), nil
	case *ecdsa.PrivateKey:
		if spec == "SM2" {
			digest, err := kmsSM2Input(alg, messageType, &k.PublicKey, message)
			if err != nil {
				return false, err
			}
			return simkms.VerifySM2(&k.PublicKey, digest, signature), nil
		}
		digest, _, err := kmsSigningInput(alg, messageType, message)
		if err != nil {
			return false, err
		}
		return simkms.VerifyECDSA(&k.PublicKey, digest, signature, simkms.ECDSASignature{}), nil
	}
	return false, errKMSUnsupportedSpec
}

func kmsRSAPadding(alg string) simkms.RSAPadding {
	if strings.HasPrefix(alg, "RSASSA_PSS") {
		return simkms.PSS
	}
	return simkms.PKCS1v15
}

// kmsSM2Input is the SM2DSA digest: SM3(Z_A || message) under the default
// distinguishing ID for a RAW message, and the message itself, an SM3 digest
// the caller computed with an ID of its choosing, for a DIGEST
// (kms-offline-operations.md.gz).
func kmsSM2Input(alg, messageType string, pub *ecdsa.PublicKey, message []byte) ([]byte, error) {
	if alg != "SM2DSA" {
		return nil, kmsSigningMessageError(fmt.Sprintf("%s is not a signing algorithm for SM2.", alg))
	}
	switch messageType {
	case "", "RAW":
		return simkms.SM2Digest(pub, []byte(simkms.SM2DefaultID), message)
	case "DIGEST":
		if len(message) != 32 {
			return nil, kmsSigningMessageError("Digest is invalid length for algorithm SM2DSA.")
		}
		return message, nil
	}
	return nil, kmsSigningMessageError(fmt.Sprintf("MessageType %s is not valid for %s.", messageType, alg))
}

func kmsEd25519Input(alg, messageType string, message []byte) ([]byte, bool, error) {
	switch alg {
	case "ED25519_SHA_512":
		if messageType != "" && messageType != "RAW" {
			return nil, false, kmsSigningMessageError("ED25519_SHA_512 signing requires MessageType RAW.")
		}
		return message, false, nil
	case "ED25519_PH_SHA_512":
		if messageType != "DIGEST" {
			return nil, false, kmsSigningMessageError("ED25519_PH_SHA_512 signing requires MessageType DIGEST.")
		}
		if len(message) != sha512.Size {
			return nil, false, kmsSigningMessageError("Digest is invalid length for algorithm ED25519_PH_SHA_512.")
		}
		prehash := sha512.Sum512(message)
		return prehash[:], true, nil
	}
	return nil, false, kmsSigningMessageError(fmt.Sprintf("%s is not a signing algorithm for ECC_NIST_EDWARDS25519.", alg))
}

// kmsMLKEMPrivateKeyDER encodes an ML-KEM data key pair's private key as the
// PKCS#8 PrivateKeyInfo KMS returns: the key in seed format, the 64-byte seed
// as the [0] choice of ML-KEM-PrivateKey.
func kmsMLKEMPrivateKeyDER(oid asn1.ObjectIdentifier, seed []byte) ([]byte, error) {
	inner, err := asn1.Marshal(asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, Bytes: seed})
	if err != nil {
		return nil, err
	}
	return asn1.Marshal(struct {
		Version    int
		Algorithm  struct{ Algorithm asn1.ObjectIdentifier }
		PrivateKey []byte
	}{0, struct{ Algorithm asn1.ObjectIdentifier }{oid}, inner})
}

// kmsGeneratePQDataKeyPair makes an Ed25519 or ML-KEM data key pair.
func kmsGeneratePQDataKeyPair(spec string) (pubDER, privDER []byte, err error) {
	if spec == "ECC_NIST_EDWARDS25519" {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, nil, err
		}
		if pubDER, err = x509.MarshalPKIXPublicKey(pub); err != nil {
			return nil, nil, err
		}
		privDER, err = x509.MarshalPKCS8PrivateKey(priv)
		return pubDER, privDER, err
	}
	scheme, oid := kmsMLKEMSchemeFor(spec)
	if scheme == nil {
		return nil, nil, errKMSUnsupportedSpec
	}
	seed, err := kmsNewMLKEMSeed(spec)
	if err != nil {
		return nil, nil, err
	}
	pub, _ := scheme.DeriveKeyPair(seed)
	if pubDER, err = kmsMLKEMPublicKeyDER(spec, pub); err != nil {
		return nil, nil, err
	}
	privDER, err = kmsMLKEMPrivateKeyDER(oid, seed)
	return pubDER, privDER, err
}
