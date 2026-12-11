package simca

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"testing"
	"time"
)

func TestSerialIsPositiveAndBelowItsWidth(t *testing.T) {
	limit := new(big.Int).Lsh(big.NewInt(1), 8)
	for range 2000 {
		s, err := Serial(8)
		if err != nil {
			t.Fatal(err)
		}
		if s.Sign() <= 0 || s.Cmp(limit) >= 0 {
			t.Fatalf("Serial(8) = %v, want 1..255", s)
		}
	}
}

// A leaf issued under an authority verifies against it and carries the
// template's fields.
func TestSignIssuesALeafThatVerifiesUnderItsAuthority(t *testing.T) {
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	ca, err := SelfSign(AuthorityTemplate(pkix.Name{CommonName: "Test Root"}, now, now.AddDate(1, 0, 0)), caKey)
	if err != nil {
		t.Fatal(err)
	}
	if !ca.Cert.IsCA || ca.Cert.SerialNumber.Sign() <= 0 {
		t.Fatalf("authority = IsCA %v serial %v", ca.Cert.IsCA, ca.Cert.SerialNumber)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := Sign(&x509.Certificate{
		Subject:     pkix.Name{CommonName: "svc.example"},
		DNSNames:    []string{"svc.example"},
		NotBefore:   now,
		NotAfter:    now.AddDate(0, 1, 0),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}, leafKey.Public(), ca.Cert, caKey)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(ca.Cert)
	if _, err := leaf.Cert.Verify(x509.VerifyOptions{DNSName: "svc.example", Roots: roots, CurrentTime: now.Add(time.Hour)}); err != nil {
		t.Fatalf("the leaf does not verify under its authority: %v", err)
	}

	parsed, err := ParseCertificatePEM([]byte(leaf.PEM()))
	if err != nil || !parsed.Equal(leaf.Cert) {
		t.Fatalf("PEM round trip = %v, %v", parsed, err)
	}
}

func TestSignKeepsTheTemplatesSerial(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	cert, err := SelfSign(&x509.Certificate{SerialNumber: big.NewInt(42), NotBefore: now, NotAfter: now.Add(time.Hour)}, key)
	if err != nil {
		t.Fatal(err)
	}
	if cert.Cert.SerialNumber.Int64() != 42 {
		t.Fatalf("serial = %v, want the template's", cert.Cert.SerialNumber)
	}
}

func TestPrivateKeyPEMRoundTrips(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	text, err := PrivateKeyPEM(key)
	if err != nil {
		t.Fatal(err)
	}
	back, err := ParsePrivateKeyPEM([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	if !key.Equal(back) {
		t.Fatal("the parsed key differs from the encoded one")
	}
	if _, err := ParsePrivateKeyPEM([]byte(CertificatePEM([]byte{1}))); err == nil {
		t.Fatal("ParsePrivateKeyPEM accepted a certificate block")
	}
}
