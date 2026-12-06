// Package simca issues the X.509 certificates the simulators hand out: the
// authorities a managed service signs with, the leaves it issues under them,
// and the self-signed certificates a service presents for its own keys.
//
// Each caller keeps the fields its cloud documents — subject, validity, key
// usage, the serial's width — in its template; simca draws serials, signs,
// parses the result back and encodes it.
package simca

import (
	"crypto"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"time"
)

const (
	pemCertificate = "CERTIFICATE"
	pemPrivateKey  = "PRIVATE KEY"
)

// Serial draws a random serial number in [1, 2^bits). RFC 5280 requires a
// positive serial; a zero draw would be refused by strict verifiers.
func Serial(bits uint) (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), bits)
	n, err := rand.Int(rand.Reader, limit.Sub(limit, big.NewInt(1)))
	if err != nil {
		return nil, fmt.Errorf("draw certificate serial: %w", err)
	}
	return n.Add(n, big.NewInt(1)), nil
}

// Certificate is an issued certificate in both its encodings.
type Certificate struct {
	DER  []byte
	Cert *x509.Certificate
}

// PEM is the certificate as one `CERTIFICATE` block.
func (c Certificate) PEM() string { return CertificatePEM(c.DER) }

// Sign issues template for public under issuer, signed with issuerKey; a nil
// issuer makes it self-signed. A template without a serial gets a 128-bit one.
func Sign(template *x509.Certificate, public crypto.PublicKey, issuer *x509.Certificate, issuerKey crypto.Signer) (Certificate, error) {
	if template.SerialNumber == nil {
		serial, err := Serial(128)
		if err != nil {
			return Certificate{}, err
		}
		template.SerialNumber = serial
	}
	parent := issuer
	if parent == nil {
		parent = template
	}
	der, err := x509.CreateCertificate(rand.Reader, template, parent, public, issuerKey)
	if err != nil {
		return Certificate{}, fmt.Errorf("sign certificate for %q: %w", template.Subject.CommonName, err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return Certificate{}, fmt.Errorf("parse certificate for %q: %w", template.Subject.CommonName, err)
	}
	return Certificate{DER: der, Cert: cert}, nil
}

// SelfSign issues template for key, signed by key itself.
func SelfSign(template *x509.Certificate, key crypto.Signer) (Certificate, error) {
	return Sign(template, key.Public(), nil, key)
}

// AuthorityTemplate is a certificate authority's template: a CA under basic
// constraints whose key signs certificates and revocation lists.
func AuthorityTemplate(subject pkix.Name, notBefore, notAfter time.Time) *x509.Certificate {
	return &x509.Certificate{
		Subject:               subject,
		NotBefore:             notBefore,
		NotAfter:              notAfter,
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
	}
}

// CertificatePEM encodes der as one `CERTIFICATE` block.
func CertificatePEM(der []byte) string {
	return string(pem.EncodeToMemory(&pem.Block{Type: pemCertificate, Bytes: der}))
}

// ParseCertificatePEM reads the first `CERTIFICATE` block of pemText.
func ParseCertificatePEM(pemText []byte) (*x509.Certificate, error) {
	for rest := pemText; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			return nil, errors.New("no PEM certificate block")
		}
		if block.Type == pemCertificate {
			return x509.ParseCertificate(block.Bytes)
		}
	}
}

// PrivateKeyPEM encodes key as a PKCS #8 `PRIVATE KEY` block.
func PrivateKeyPEM(key crypto.Signer) (string, error) {
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", fmt.Errorf("marshal private key: %w", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: pemPrivateKey, Bytes: der})), nil
}

// ParsePrivateKeyPEM reads a PKCS #8 `PRIVATE KEY` block a signer stands
// behind.
func ParsePrivateKeyPEM(pemText []byte) (crypto.Signer, error) {
	block, _ := pem.Decode(pemText)
	if block == nil || block.Type != pemPrivateKey {
		return nil, errors.New("no PEM PKCS #8 private key block")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse private key: %w", err)
	}
	signer, ok := key.(crypto.Signer)
	if !ok {
		return nil, fmt.Errorf("private key %T cannot sign", key)
	}
	return signer, nil
}
