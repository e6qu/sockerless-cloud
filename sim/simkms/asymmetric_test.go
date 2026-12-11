package simkms

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"math/big"
	"testing"
)

var allCurves = []Curve{P256, P384, P521, Secp256k1, SM2}

func TestECKeysRoundTripThroughPKCS8AndSPKI(t *testing.T) {
	for _, c := range allCurves {
		t.Run(string(c), func(t *testing.T) {
			key, err := GenerateECKey(c)
			if err != nil {
				t.Fatal(err)
			}
			if got, ok := CurveOf(&key.PublicKey); !ok || got != c {
				t.Fatalf("CurveOf = %q, %v", got, ok)
			}
			der, err := MarshalPrivateKey(key)
			if err != nil {
				t.Fatal(err)
			}
			parsed, err := ParsePrivateKey(der)
			if err != nil {
				t.Fatal(err)
			}
			back, ok := parsed.(*ecdsa.PrivateKey)
			if !ok || back.D.Cmp(key.D) != 0 {
				t.Fatalf("private key did not round-trip: %T", parsed)
			}
			if got, _ := CurveOf(&back.PublicKey); got != c {
				t.Fatalf("parsed key is on %q", got)
			}
			spki, err := MarshalPublicKey(&key.PublicKey)
			if err != nil {
				t.Fatal(err)
			}
			pub, err := ParsePublicKey(spki)
			if err != nil {
				t.Fatal(err)
			}
			if p := pub.(*ecdsa.PublicKey); p.X.Cmp(key.X) != 0 || p.Y.Cmp(key.Y) != 0 {
				t.Fatal("public key did not round-trip")
			}
			size := c.CoordinateSize()
			fromXY, err := ECPublicKeyFromCoordinates(c, key.X.Bytes(), key.Y.Bytes())
			if err != nil || fromXY.X.Cmp(key.X) != 0 {
				t.Fatalf("ECPublicKeyFromCoordinates: %v", err)
			}
			scalar := make([]byte, size)
			key.D.FillBytes(scalar)
			fromD, err := ECPrivateKeyFromScalar(c, scalar)
			if err != nil || fromD.X.Cmp(key.X) != 0 {
				t.Fatalf("ECPrivateKeyFromScalar: %v", err)
			}
		})
	}
}

func TestSecp256k1KeysCarryTheNamedCurveOID(t *testing.T) {
	key, err := GenerateECKey(Secp256k1)
	if err != nil {
		t.Fatal(err)
	}
	spki, err := MarshalPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	var info subjectPublicKeyInfo
	if _, err := asn1.Unmarshal(spki, &info); err != nil {
		t.Fatal(err)
	}
	var named asn1.ObjectIdentifier
	if _, err := asn1.Unmarshal(info.Algorithm.Parameters.FullBytes, &named); err != nil {
		t.Fatal(err)
	}
	if !info.Algorithm.Algorithm.Equal(oidPublicKeyECDSA) || !named.Equal(asn1.ObjectIdentifier{1, 3, 132, 0, 10}) {
		t.Fatalf("SPKI names %v on %v", info.Algorithm.Algorithm, named)
	}
	if len(info.PublicKey.Bytes) != 65 || info.PublicKey.Bytes[0] != 4 {
		t.Fatalf("public key is not an uncompressed point: % x", info.PublicKey.Bytes[:1])
	}
}

func TestECDSASignaturesVerifyInBothEncodings(t *testing.T) {
	digest := sha256.Sum256([]byte("message"))
	for _, c := range []Curve{P256, P384, P521, Secp256k1} {
		t.Run(string(c), func(t *testing.T) {
			key, err := GenerateECKey(c)
			if err != nil {
				t.Fatal(err)
			}
			for _, opts := range []ECDSASignature{{}, {Raw: true}, {LowS: true}} {
				sig, err := SignECDSA(key, digest[:], opts)
				if err != nil {
					t.Fatal(err)
				}
				if opts.Raw && len(sig) != 2*c.CoordinateSize() {
					t.Fatalf("raw signature is %d bytes", len(sig))
				}
				if !VerifyECDSA(&key.PublicKey, digest[:], sig, opts) {
					t.Fatalf("%+v signature does not verify", opts)
				}
				tampered := sha256.Sum256([]byte("other"))
				if VerifyECDSA(&key.PublicKey, tampered[:], sig, opts) {
					t.Fatalf("%+v signature verifies another digest", opts)
				}
			}
		})
	}
}

func TestLowSSignaturesStayInTheLowerHalf(t *testing.T) {
	key, err := GenerateECKey(Secp256k1)
	if err != nil {
		t.Fatal(err)
	}
	half := new(big.Int).Rsh(key.Curve.Params().N, 1)
	for i := range 64 {
		digest := sha256.Sum256([]byte{byte(i)})
		sig, err := SignECDSA(key, digest[:], ECDSASignature{LowS: true})
		if err != nil {
			t.Fatal(err)
		}
		var v ecdsaSigValue
		if _, err := asn1.Unmarshal(sig, &v); err != nil {
			t.Fatal(err)
		}
		if v.S.Cmp(half) > 0 {
			t.Fatalf("signature %d has s above n/2", i)
		}
	}
}

func TestSM2SignaturesBindTheDistinguishingID(t *testing.T) {
	key, err := GenerateECKey(SM2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SignECDSA(key, make([]byte, 32), ECDSASignature{}); err == nil {
		t.Fatal("SignECDSA accepted an SM2 key")
	}
	digest, err := SM2Digest(&key.PublicKey, []byte(SM2DefaultID), []byte("message"))
	if err != nil {
		t.Fatal(err)
	}
	sig, err := SignSM2(key, digest)
	if err != nil {
		t.Fatal(err)
	}
	if !VerifySM2(&key.PublicKey, digest, sig) {
		t.Fatal("SM2 signature does not verify")
	}
	otherID, err := SM2Digest(&key.PublicKey, []byte("another-id"), []byte("message"))
	if err != nil {
		t.Fatal(err)
	}
	if VerifySM2(&key.PublicKey, otherID, sig) {
		t.Fatal("SM2 signature verifies under another distinguishing ID")
	}
}

func TestSM2PKERoundTripsInASN1(t *testing.T) {
	key, err := GenerateECKey(SM2)
	if err != nil {
		t.Fatal(err)
	}
	ct, err := EncryptSM2(&key.PublicKey, []byte("plaintext"))
	if err != nil {
		t.Fatal(err)
	}
	var seq struct {
		X, Y       *big.Int
		Hash, Body []byte
	}
	if rest, err := asn1.Unmarshal(ct, &seq); err != nil || len(rest) != 0 {
		t.Fatalf("ciphertext is not GM/T 0009 ASN.1: %v", err)
	}
	if len(seq.Hash) != 32 || len(seq.Body) != len("plaintext") {
		t.Fatalf("hash %d bytes, body %d bytes", len(seq.Hash), len(seq.Body))
	}
	pt, err := DecryptSM2(key, ct)
	if err != nil || string(pt) != "plaintext" {
		t.Fatalf("DecryptSM2 = %q, %v", pt, err)
	}
	other, _ := GenerateECKey(SM2)
	if _, err := DecryptSM2(other, ct); err == nil {
		t.Fatal("another key decrypted the ciphertext")
	}
}

func TestECDHAgreesOnEveryCurve(t *testing.T) {
	for _, c := range allCurves {
		t.Run(string(c), func(t *testing.T) {
			a, _ := GenerateECKey(c)
			b, _ := GenerateECKey(c)
			ab, err := ECDH(a, &b.PublicKey)
			if err != nil {
				t.Fatal(err)
			}
			ba, err := ECDH(b, &a.PublicKey)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(ab, ba) || len(ab) != c.CoordinateSize() {
				t.Fatalf("shared secrets differ or are %d bytes", len(ab))
			}
		})
	}
	a, _ := GenerateECKey(P256)
	b, _ := GenerateECKey(P384)
	if _, err := ECDH(a, &b.PublicKey); err == nil {
		t.Fatal("ECDH accepted a peer on another curve")
	}
}

func TestRSASchemes(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for _, scheme := range []RSAEncryption{OAEPSHA1, OAEPSHA256, OAEPSHA512, RSAESPKCS1v15} {
		ct, err := EncryptRSA(&key.PublicKey, scheme, []byte("secret"))
		if err != nil {
			t.Fatal(err)
		}
		pt, err := DecryptRSA(key, scheme, ct)
		if err != nil || string(pt) != "secret" {
			t.Fatalf("scheme %d: %q, %v", scheme, pt, err)
		}
	}
	ct, _ := EncryptRSA(&key.PublicKey, OAEPSHA256, []byte("secret"))
	if _, err := DecryptRSA(key, OAEPSHA1, ct); err == nil {
		t.Fatal("OAEP-SHA1 decrypted an OAEP-SHA256 ciphertext")
	}
	digest := sha256.Sum256([]byte("m"))
	for _, padding := range []RSAPadding{PSS, PKCS1v15} {
		sig, err := SignRSA(key, padding, crypto.SHA256, digest[:])
		if err != nil {
			t.Fatal(err)
		}
		if !VerifyRSA(&key.PublicKey, padding, crypto.SHA256, digest[:], sig) {
			t.Fatalf("padding %d does not verify", padding)
		}
	}
	raw, err := SignRSA(key, PKCS1v15, 0, []byte("unhashed"))
	if err != nil || !VerifyRSA(&key.PublicKey, PKCS1v15, 0, []byte("unhashed"), raw) {
		t.Fatalf("raw PKCS #1: %v", err)
	}
	der, err := MarshalPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := x509.ParsePKCS8PrivateKey(der); err != nil {
		t.Fatalf("crypto/x509 cannot read an RSA key MarshalPrivateKey wrote: %v", err)
	}
}

func TestEd25519Modes(t *testing.T) {
	_, key, _ := ed25519.GenerateKey(rand.Reader)
	pub := key.Public().(ed25519.PublicKey)
	sig, err := SignEd25519(key, []byte("m"), false)
	if err != nil || !VerifyEd25519(pub, []byte("m"), sig, false) {
		t.Fatalf("PureEdDSA: %v", err)
	}
	prehash := sha512Sum([]byte("m"))
	sig, err = SignEd25519(key, prehash, true)
	if err != nil || !VerifyEd25519(pub, prehash, sig, true) {
		t.Fatalf("Ed25519ph: %v", err)
	}
	if VerifyEd25519(pub, prehash, sig, false) {
		t.Fatal("an Ed25519ph signature verified as PureEdDSA")
	}
}

func TestPostQuantumSigners(t *testing.T) {
	for _, p := range []PQSigner{MLDSA44, MLDSA65, MLDSA87, SLHDSASHA2_128s} {
		t.Run(string(p), func(t *testing.T) {
			stored, err := NewPQKey(p)
			if err != nil {
				t.Fatal(err)
			}
			sig, err := SignPQ(p, stored, []byte("message"))
			if err != nil {
				t.Fatal(err)
			}
			if ok, err := VerifyPQ(p, stored, []byte("message"), sig); err != nil || !ok {
				t.Fatalf("signature does not verify: %v", err)
			}
			if ok, _ := VerifyPQ(p, stored, []byte("other"), sig); ok {
				t.Fatal("signature verifies another message")
			}
			raw, err := PQPublicKey(p, stored)
			if err != nil {
				t.Fatal(err)
			}
			der, err := PQPublicKeyDER(p, stored)
			if err != nil {
				t.Fatal(err)
			}
			var info subjectPublicKeyInfo
			if _, err := asn1.Unmarshal(der, &info); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(info.PublicKey.Bytes, raw) {
				t.Fatal("SPKI does not carry the raw public key")
			}
		})
	}
}

func sha512Sum(b []byte) []byte {
	h := crypto.SHA512.New()
	h.Write(b)
	return h.Sum(nil)
}
