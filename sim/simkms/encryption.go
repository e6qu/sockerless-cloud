package simkms

import (
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"errors"
	"fmt"
	"hash"

	"github.com/emmansun/gmsm/sm2"
)

// RSAEncryption names an RSA encryption scheme.
type RSAEncryption int

const (
	OAEPSHA1 RSAEncryption = iota
	OAEPSHA256
	OAEPSHA512
	// RSAESPKCS1v15 is RSAES-PKCS1-v1_5 (RFC 8017 section 7.2).
	RSAESPKCS1v15
)

func (e RSAEncryption) hash() hash.Hash {
	switch e {
	case OAEPSHA1:
		return sha1.New()
	case OAEPSHA256:
		return sha256.New()
	case OAEPSHA512:
		return sha512.New()
	}
	return nil
}

// EncryptRSA encrypts plaintext to pub. OAEP schemes use the same hash for
// MGF1 and an empty label.
func EncryptRSA(pub *rsa.PublicKey, scheme RSAEncryption, plaintext []byte) ([]byte, error) {
	if scheme == RSAESPKCS1v15 {
		return rsa.EncryptPKCS1v15(rand.Reader, pub, plaintext)
	}
	h := scheme.hash()
	if h == nil {
		return nil, fmt.Errorf("unknown RSA encryption scheme %d", scheme)
	}
	return rsa.EncryptOAEP(h, rand.Reader, pub, plaintext, nil)
}

// DecryptRSA decrypts a ciphertext EncryptRSA made.
func DecryptRSA(key *rsa.PrivateKey, scheme RSAEncryption, ciphertext []byte) ([]byte, error) {
	if scheme == RSAESPKCS1v15 {
		return rsa.DecryptPKCS1v15(nil, key, ciphertext)
	}
	h := scheme.hash()
	if h == nil {
		return nil, fmt.Errorf("unknown RSA encryption scheme %d", scheme)
	}
	return rsa.DecryptOAEP(h, nil, key, ciphertext, nil)
}

// EncryptSM2 encrypts plaintext to an SM2 public key with SM2PKE (GM/T
// 0003.4) and encodes the ciphertext as GM/T 0009's ASN.1 SEQUENCE of the
// point's x and y, the SM3 hash and the ciphertext, the form AWS KMS decrypts
// (kms-offline-operations.md.gz).
func EncryptSM2(pub *ecdsa.PublicKey, plaintext []byte) ([]byte, error) {
	if c, ok := CurveOf(pub); !ok || c != SM2 {
		return nil, errors.New("SM2PKE takes an SM2 key")
	}
	return sm2.EncryptASN1(rand.Reader, pub, plaintext)
}

// DecryptSM2 decrypts an ASN.1 SM2PKE ciphertext.
func DecryptSM2(key *ecdsa.PrivateKey, ciphertext []byte) ([]byte, error) {
	sm2Key, err := new(sm2.PrivateKey).FromECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	return sm2.Decrypt(sm2Key, ciphertext)
}

// ECDH derives the shared secret of key and peer, the x-coordinate of their
// product (NIST SP 800-56A's cofactor Diffie-Hellman primitive; every curve
// here has cofactor 1), fixed to the curve's coordinate size.
func ECDH(key *ecdsa.PrivateKey, peer *ecdsa.PublicKey) ([]byte, error) {
	c, ok := CurveOf(&key.PublicKey)
	if !ok {
		return nil, errors.New("private key on an unknown curve")
	}
	if pc, ok := CurveOf(peer); !ok || pc != c {
		return nil, fmt.Errorf("peer public key is not on %s", c)
	}
	switch c {
	case P256, P384, P521:
		priv, err := key.ECDH()
		if err != nil {
			return nil, err
		}
		pub, err := peer.ECDH()
		if err != nil {
			return nil, err
		}
		return priv.ECDH(pub)
	case SM2:
		sm2Key, err := new(sm2.PrivateKey).FromECPrivateKey(key)
		if err != nil {
			return nil, err
		}
		priv, err := sm2Key.ECDH()
		if err != nil {
			return nil, err
		}
		pub, err := sm2.PublicKeyToECDH(peer)
		if err != nil {
			return nil, err
		}
		return priv.ECDH(pub)
	}
	return secp256k1ECDH(key, peer)
}
