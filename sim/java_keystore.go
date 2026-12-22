package sim

import (
	"bytes"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"unicode/utf16"
)

// jksMagic opens a Java KeyStore file; any other cacerts is PKCS #12.
const jksMagic = 0xFEEDFEED

// keystorePassword is the password the JDK's cacerts carries, which every
// distribution keeps.
const keystorePassword = "changeit"

// addKeystoreRoots returns the cacerts keystore with the PEM roots added as
// trusted certificate entries, in the keystore's own format, keeping every
// entry it holds byte for byte.
func addKeystoreRoots(store, roots []byte) ([]byte, error) {
	certs, err := pemCertificates(roots)
	if err != nil {
		return nil, err
	}
	if len(store) >= 4 && binary.BigEndian.Uint32(store) == jksMagic {
		return addJKSRoots(store, certs)
	}
	return addPKCS12Roots(store, certs)
}

func pemCertificates(data []byte) ([]*x509.Certificate, error) {
	var out []*x509.Certificate
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			return out, nil
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, err
		}
		out = append(out, cert)
	}
}

// addJKSRoots appends trusted certificate entries to a JKS keystore: the
// magic, the version, the entry count, the entries, then the SHA-1 digest
// of the password's UTF-16 bytes, "Mighty Aphrodite" and everything before
// the digest.
func addJKSRoots(store []byte, certs []*x509.Certificate) ([]byte, error) {
	if len(store) < 12+sha1.Size {
		return nil, errors.New("the JKS keystore is truncated")
	}
	version := binary.BigEndian.Uint32(store[4:])
	if version != 1 && version != 2 {
		return nil, fmt.Errorf("the JKS keystore has version %d", version)
	}
	var body bytes.Buffer
	body.Write(store[:len(store)-sha1.Size])
	out := body.Bytes()
	binary.BigEndian.PutUint32(out[8:], binary.BigEndian.Uint32(out[8:])+uint32(len(certs)))
	for _, cert := range certs {
		_ = binary.Write(&body, binary.BigEndian, uint32(2))
		writeJavaUTF(&body, workloadRootAlias(cert))
		_ = binary.Write(&body, binary.BigEndian, cert.NotBefore.UnixMilli())
		if version == 2 {
			writeJavaUTF(&body, "X.509")
		}
		_ = binary.Write(&body, binary.BigEndian, uint32(len(cert.Raw)))
		body.Write(cert.Raw)
	}
	digest := sha1.New()
	digest.Write(bmpString(keystorePassword))
	digest.Write([]byte("Mighty Aphrodite"))
	digest.Write(body.Bytes())
	return digest.Sum(body.Bytes()), nil
}

// writeJavaUTF writes s as DataOutputStream.writeUTF does, a two-byte length
// before the bytes; the aliases written here are ASCII, which modified UTF-8
// spells as UTF-8 does.
func writeJavaUTF(w *bytes.Buffer, s string) {
	_ = binary.Write(w, binary.BigEndian, uint16(len(s)))
	w.WriteString(s)
}

// bmpString spells s as UTF-16BE, as JKS digests and PKCS #12 names take it.
func bmpString(s string) []byte {
	var out []byte
	for _, unit := range utf16.Encode([]rune(s)) {
		out = append(out, byte(unit>>8), byte(unit))
	}
	return out
}

// workloadRootAlias names a workload root's keystore entry.
func workloadRootAlias(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return "workload-root-" + hex.EncodeToString(sum[:8])
}
