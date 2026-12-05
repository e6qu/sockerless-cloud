package simkms

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/asn1"
	"errors"
	"math/big"

	"github.com/emmansun/gmsm/sm2"
)

// ECDSASignature chooses how SignECDSA encodes a signature.
type ECDSASignature struct {
	// Raw writes r || s, each padded to the curve's coordinate size, as JSON
	// Web Signature (RFC 7518 section 3.4) does; otherwise the signature is
	// the ASN.1 DER Ecdsa-Sig-Value.
	Raw bool
	// LowS replaces s with n - s when s exceeds n/2 (BIP 62).
	LowS bool
}

type ecdsaSigValue struct {
	R, S *big.Int
}

// SignECDSA signs digest with key on any curve but SM2, whose signature
// differs (SignSM2).
func SignECDSA(key *ecdsa.PrivateKey, digest []byte, opts ECDSASignature) ([]byte, error) {
	c, ok := CurveOf(&key.PublicKey)
	if !ok || c == SM2 {
		return nil, errors.New("ECDSA signs on P-256, P-384, P-521 or secp256k1")
	}
	der, err := ecdsa.SignASN1(rand.Reader, key, digest)
	if err != nil {
		return nil, err
	}
	var sig ecdsaSigValue
	if _, err := asn1.Unmarshal(der, &sig); err != nil {
		return nil, err
	}
	if opts.LowS {
		n := key.Curve.Params().N
		if sig.S.Cmp(new(big.Int).Rsh(n, 1)) > 0 {
			sig.S.Sub(n, sig.S)
		}
	}
	if opts.Raw {
		size := c.CoordinateSize()
		out := make([]byte, 2*size)
		sig.R.FillBytes(out[:size])
		sig.S.FillBytes(out[size:])
		return out, nil
	}
	return asn1.Marshal(sig)
}

// VerifyECDSA checks a signature SignECDSA made with the same opts.Raw.
func VerifyECDSA(pub *ecdsa.PublicKey, digest, signature []byte, opts ECDSASignature) bool {
	c, ok := CurveOf(pub)
	if !ok || c == SM2 {
		return false
	}
	if !opts.Raw {
		return ecdsa.VerifyASN1(pub, digest, signature)
	}
	size := c.CoordinateSize()
	if len(signature) != 2*size {
		return false
	}
	der, err := asn1.Marshal(ecdsaSigValue{
		R: new(big.Int).SetBytes(signature[:size]),
		S: new(big.Int).SetBytes(signature[size:]),
	})
	if err != nil {
		return false
	}
	return ecdsa.VerifyASN1(pub, digest, der)
}

// SM2DefaultID is the distinguishing ID GM/T 0009-2012 defines, which AWS KMS
// hashes into every SM2DSA digest it computes (kms-offline-operations.md.gz).
const SM2DefaultID = "1234567812345678"

// SM2Digest computes the SM2DSA message digest SM3(Z_A || message), Z_A
// hashing the distinguishing ID with the curve and pub.
func SM2Digest(pub *ecdsa.PublicKey, id, message []byte) ([]byte, error) {
	if c, ok := CurveOf(pub); !ok || c != SM2 {
		return nil, errors.New("SM2DSA takes an SM2 key")
	}
	return sm2.CalculateSM2Hash(pub, message, id)
}

// SignSM2 signs an SM2DSA digest (SM2Digest) and returns the ASN.1 DER
// signature.
func SignSM2(key *ecdsa.PrivateKey, digest []byte) ([]byte, error) {
	sm2Key, err := new(sm2.PrivateKey).FromECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	return sm2.SignASN1(rand.Reader, sm2Key, digest, nil)
}

// VerifySM2 checks an SM2DSA signature over a digest.
func VerifySM2(pub *ecdsa.PublicKey, digest, signature []byte) bool {
	if c, ok := CurveOf(pub); !ok || c != SM2 {
		return false
	}
	return sm2.VerifyASN1(pub, digest, signature)
}

// RSAPadding names an RSA signature scheme.
type RSAPadding int

const (
	// PSS uses a salt as long as the hash, as every cloud's PSS algorithms do.
	PSS RSAPadding = iota
	PKCS1v15
)

// SignRSA signs a digest of hash. A zero hash with PKCS1v15 signs the input
// unhashed and without a DigestInfo prefix (raw PKCS #1).
func SignRSA(key *rsa.PrivateKey, padding RSAPadding, hash crypto.Hash, digest []byte) ([]byte, error) {
	if padding == PSS {
		return rsa.SignPSS(rand.Reader, key, hash, digest, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: hash})
	}
	return rsa.SignPKCS1v15(nil, key, hash, digest)
}

// VerifyRSA checks a signature SignRSA made.
func VerifyRSA(pub *rsa.PublicKey, padding RSAPadding, hash crypto.Hash, digest, signature []byte) bool {
	if padding == PSS {
		return rsa.VerifyPSS(pub, hash, digest, signature, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash, Hash: hash}) == nil
	}
	return rsa.VerifyPKCS1v15(pub, hash, digest, signature) == nil
}

// SignEd25519 signs message with PureEdDSA, or with HashEdDSA (Ed25519ph)
// over a SHA-512 prehash when prehashed is set.
func SignEd25519(key ed25519.PrivateKey, message []byte, prehashed bool) ([]byte, error) {
	opts := &ed25519.Options{}
	if prehashed {
		opts.Hash = crypto.SHA512
	}
	return key.Sign(nil, message, opts)
}

// VerifyEd25519 checks a signature SignEd25519 made.
func VerifyEd25519(pub ed25519.PublicKey, message, signature []byte, prehashed bool) bool {
	opts := &ed25519.Options{}
	if prehashed {
		opts.Hash = crypto.SHA512
	}
	return ed25519.VerifyWithOptions(pub, message, signature, opts) == nil
}
