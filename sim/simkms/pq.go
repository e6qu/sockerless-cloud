package simkms

import (
	"crypto/rand"
	"encoding/asn1"
	"fmt"
	"io"

	"github.com/cloudflare/circl/sign"
	"github.com/cloudflare/circl/sign/mldsa/mldsa44"
	"github.com/cloudflare/circl/sign/mldsa/mldsa65"
	"github.com/cloudflare/circl/sign/mldsa/mldsa87"
	"github.com/cloudflare/circl/sign/slhdsa"
	gmslhdsa "github.com/emmansun/gmsm/slhdsa"
)

// PQSigner names a post-quantum signature parameter set.
type PQSigner string

const (
	MLDSA44         PQSigner = "ML-DSA-44"
	MLDSA65         PQSigner = "ML-DSA-65"
	MLDSA87         PQSigner = "ML-DSA-87"
	SLHDSASHA2_128s PQSigner = "SLH-DSA-SHA2-128s"
)

func (p PQSigner) scheme() sign.Scheme {
	switch p {
	case MLDSA44:
		return mldsa44.Scheme()
	case MLDSA65:
		return mldsa65.Scheme()
	case MLDSA87:
		return mldsa87.Scheme()
	case SLHDSASHA2_128s:
		return slhdsa.SHA2_128s.Scheme()
	}
	return nil
}

func (p PQSigner) isMLDSA() bool { return p == MLDSA44 || p == MLDSA65 || p == MLDSA87 }

// NewPQKey returns the stored form of a fresh key: an ML-DSA key's 32-byte
// seed ξ (FIPS 204), or an SLH-DSA key's private key encoding (FIPS 205).
func NewPQKey(p PQSigner) ([]byte, error) {
	s := p.scheme()
	if s == nil {
		return nil, fmt.Errorf("unknown post-quantum signer %q", p)
	}
	if p.isMLDSA() {
		seed := make([]byte, s.SeedSize())
		if _, err := io.ReadFull(rand.Reader, seed); err != nil {
			return nil, err
		}
		return seed, nil
	}
	_, priv, err := s.GenerateKey()
	if err != nil {
		return nil, err
	}
	return priv.MarshalBinary()
}

func (p PQSigner) keys(stored []byte) (sign.Scheme, sign.PublicKey, sign.PrivateKey, error) {
	s := p.scheme()
	if s == nil {
		return nil, nil, nil, fmt.Errorf("unknown post-quantum signer %q", p)
	}
	if p.isMLDSA() {
		if len(stored) != s.SeedSize() {
			return nil, nil, nil, fmt.Errorf("%s seed must be %d bytes", p, s.SeedSize())
		}
		pub, priv := s.DeriveKey(stored)
		return s, pub, priv, nil
	}
	priv, err := s.UnmarshalBinaryPrivateKey(stored)
	if err != nil {
		return nil, nil, nil, err
	}
	pub, ok := priv.Public().(sign.PublicKey)
	if !ok {
		return nil, nil, nil, fmt.Errorf("%s private key yields a %T public key", p, priv.Public())
	}
	return s, pub, priv, nil
}

// PQPublicKey returns the public key in its FIPS 204 or FIPS 205 encoding.
func PQPublicKey(p PQSigner, stored []byte) ([]byte, error) {
	_, pub, _, err := p.keys(stored)
	if err != nil {
		return nil, err
	}
	return pub.MarshalBinary()
}

// PQPublicKeyDER returns the public key as a SubjectPublicKeyInfo under the
// parameter set's NIST algorithm OID, with absent parameters.
func PQPublicKeyDER(p PQSigner, stored []byte) ([]byte, error) {
	raw, err := PQPublicKey(p, stored)
	if err != nil {
		return nil, err
	}
	oid := gmslhdsa.SLHDSA128SmallSHA2.OID()
	if identified, ok := p.scheme().(interface{ Oid() asn1.ObjectIdentifier }); ok {
		oid = identified.Oid()
	}
	return SPKI(oid, raw)
}

// SPKI encodes a raw public key under an algorithm OID with absent
// parameters, as the ML-DSA, SLH-DSA and ML-KEM SubjectPublicKeyInfo do.
func SPKI(oid asn1.ObjectIdentifier, raw []byte) ([]byte, error) {
	return asn1.Marshal(struct {
		Algorithm struct{ Algorithm asn1.ObjectIdentifier }
		PublicKey asn1.BitString
	}{
		Algorithm: struct{ Algorithm asn1.ObjectIdentifier }{oid},
		PublicKey: asn1.BitString{Bytes: raw, BitLength: 8 * len(raw)},
	})
}

// SignPQ signs message in the pure (non-prehash) mode with an empty context,
// hedged with fresh randomness.
func SignPQ(p PQSigner, stored, message []byte) ([]byte, error) {
	s, _, priv, err := p.keys(stored)
	if err != nil {
		return nil, err
	}
	sig := s.Sign(priv, message, nil)
	if len(sig) == 0 {
		return nil, fmt.Errorf("%s signing failed", p)
	}
	return sig, nil
}

// VerifyPQ checks a signature SignPQ made against the stored key.
func VerifyPQ(p PQSigner, stored, message, signature []byte) (bool, error) {
	s, pub, _, err := p.keys(stored)
	if err != nil {
		return false, err
	}
	return s.Verify(pub, message, signature, nil), nil
}
