package sim

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"errors"
	"fmt"
	"hash"
)

var (
	oidPKCS7Data           = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}
	oidPKCS12CertBag       = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 10, 1, 3}
	oidX509Certificate     = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 22, 1}
	oidFriendlyName        = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 20}
	oidJavaTrustedKeyUsage = asn1.ObjectIdentifier{2, 16, 840, 1, 113894, 746875, 1, 1}
	oidAnyExtendedKeyUsage = asn1.ObjectIdentifier{2, 5, 29, 37, 0}
	oidSHA1                = asn1.ObjectIdentifier{1, 3, 14, 3, 2, 26}
	oidSHA256              = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 1}
)

type p12PFX struct {
	Version  int
	AuthSafe p12ContentInfo
	MacData  asn1.RawValue `asn1:"optional"`
}

type p12ContentInfo struct {
	ContentType asn1.ObjectIdentifier
	Content     asn1.RawValue `asn1:"optional"`
}

type p12MacData struct {
	Mac        p12DigestInfo
	MacSalt    []byte
	Iterations int `asn1:"optional,default:1"`
}

type p12DigestInfo struct {
	Algorithm pkix.AlgorithmIdentifier
	Digest    []byte
}

type p12SafeBag struct {
	BagID      asn1.ObjectIdentifier
	BagValue   asn1.RawValue
	Attributes []p12Attribute `asn1:"set"`
}

type p12Attribute struct {
	ID     asn1.ObjectIdentifier
	Values asn1.RawValue
}

type p12CertBag struct {
	CertID    asn1.ObjectIdentifier
	CertValue asn1.RawValue
}

// explicitZero wraps inner in the [0] EXPLICIT tag PKCS #12 puts around a
// content and a bag's value.
func explicitZero(inner []byte) asn1.RawValue {
	return asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: inner}
}

// addPKCS12Roots adds a safe of trusted certificate bags, which the JDK
// reads as trusted certificate entries by their trusted key usage
// attribute, to a PKCS #12 keystore whose safes are unencrypted, as the
// JDK's cacerts keeps them, and computes its MAC again when it has one.
func addPKCS12Roots(store []byte, certs []*x509.Certificate) ([]byte, error) {
	var pfx p12PFX
	if rest, err := asn1.Unmarshal(store, &pfx); err != nil || len(rest) != 0 || pfx.Version != 3 {
		return nil, errors.New("the keystore is neither JKS nor PKCS #12")
	}
	if !pfx.AuthSafe.ContentType.Equal(oidPKCS7Data) {
		return nil, errors.New("the PKCS #12 keystore's safes are signed, which cacerts never is")
	}
	var authSafe []byte
	if _, err := asn1.Unmarshal(pfx.AuthSafe.Content.Bytes, &authSafe); err != nil {
		return nil, fmt.Errorf("read the PKCS #12 keystore's safes: %w", err)
	}
	var safes []asn1.RawValue
	if _, err := asn1.Unmarshal(authSafe, &safes); err != nil {
		return nil, fmt.Errorf("read the PKCS #12 keystore's safes: %w", err)
	}

	var bags []p12SafeBag
	for _, cert := range certs {
		value, err := asn1.Marshal(cert.Raw)
		if err != nil {
			return nil, err
		}
		bag, err := asn1.Marshal(p12CertBag{CertID: oidX509Certificate, CertValue: explicitZero(value)})
		if err != nil {
			return nil, err
		}
		name, err := asn1.Marshal(asn1.RawValue{Tag: asn1.TagBMPString, Bytes: bmpString(workloadRootAlias(cert))})
		if err != nil {
			return nil, err
		}
		usage, err := asn1.Marshal(oidAnyExtendedKeyUsage)
		if err != nil {
			return nil, err
		}
		bags = append(bags, p12SafeBag{
			BagID:    oidPKCS12CertBag,
			BagValue: explicitZero(bag),
			Attributes: []p12Attribute{
				{ID: oidFriendlyName, Values: asn1.RawValue{Tag: asn1.TagSet, IsCompound: true, Bytes: name}},
				{ID: oidJavaTrustedKeyUsage, Values: asn1.RawValue{Tag: asn1.TagSet, IsCompound: true, Bytes: usage}},
			},
		})
	}
	contents, err := asn1.Marshal(bags)
	if err != nil {
		return nil, err
	}
	octets, err := asn1.Marshal(contents)
	if err != nil {
		return nil, err
	}
	safe, err := asn1.Marshal(p12ContentInfo{ContentType: oidPKCS7Data, Content: explicitZero(octets)})
	if err != nil {
		return nil, err
	}
	safes = append(safes, asn1.RawValue{FullBytes: safe})
	newAuthSafe, err := asn1.Marshal(safes)
	if err != nil {
		return nil, err
	}

	if len(pfx.MacData.FullBytes) > 0 {
		var mac p12MacData
		if _, err := asn1.Unmarshal(pfx.MacData.FullBytes, &mac); err != nil {
			return nil, fmt.Errorf("read the PKCS #12 keystore's MAC: %w", err)
		}
		h, err := p12MacHash(mac.Mac.Algorithm.Algorithm)
		if err != nil {
			return nil, err
		}
		if !hmac.Equal(p12MAC(h, keystorePassword, mac.MacSalt, mac.Iterations, authSafe), mac.Mac.Digest) {
			return nil, errors.New("the PKCS #12 keystore's MAC takes a password other than the JDK's")
		}
		mac.Mac.Digest = p12MAC(h, keystorePassword, mac.MacSalt, mac.Iterations, newAuthSafe)
		if pfx.MacData.FullBytes, err = asn1.Marshal(mac); err != nil {
			return nil, err
		}
	}
	content, err := asn1.Marshal(newAuthSafe)
	if err != nil {
		return nil, err
	}
	pfx.AuthSafe.Content = explicitZero(content)
	return asn1.Marshal(pfx)
}

func p12MacHash(algorithm asn1.ObjectIdentifier) (func() hash.Hash, error) {
	switch {
	case algorithm.Equal(oidSHA1):
		return sha1.New, nil
	case algorithm.Equal(oidSHA256):
		return sha256.New, nil
	}
	return nil, fmt.Errorf("the PKCS #12 keystore's MAC uses digest %s", algorithm)
}

// p12MAC is the keystore's HMAC over the safes, keyed as RFC 7292 appendix
// B derives a MAC key from the password: ID 3 repeated over a block, then
// the salt and the password's BMPString, each repeated to whole blocks,
// hashed iterations times.
func p12MAC(h func() hash.Hash, password string, salt []byte, iterations int, data []byte) []byte {
	const block = 64
	fill := func(b []byte) []byte {
		if len(b) == 0 {
			return nil
		}
		n := (len(b) + block - 1) / block * block
		return bytes.Repeat(b, n/len(b)+1)[:n]
	}
	d := h()
	d.Write(bytes.Repeat([]byte{3}, block))
	d.Write(fill(salt))
	d.Write(fill(append(bmpString(password), 0, 0)))
	key := d.Sum(nil)
	for i := 1; i < iterations; i++ {
		d.Reset()
		d.Write(key)
		key = d.Sum(nil)
	}
	mac := hmac.New(h, key)
	mac.Write(data)
	return mac.Sum(nil)
}
