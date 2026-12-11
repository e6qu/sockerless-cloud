package main

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	pkcs12 "software.sslmate.com/src/go-pkcs12"

	"github.com/e6qu/sockerless-cloud/sim/simca"
)

const (
	kvContentTypePKCS12 = "application/x-pkcs12"
	kvContentTypePEM    = "application/x-pem-file"
)

// kvCertKey is the key pair behind a certificate version: the signer, its
// public JWK and the private half in the form the key operations read.
type kvCertKey struct {
	signer        crypto.Signer
	jwk           map[string]any
	privateKeyPEM string
}

// kvCertKeyForPolicy generates the key pair the policy's key_props describe:
// RSA or EC, the two key types an exportable certificate key may have.
func kvCertKeyForPolicy(policy *kvCertPolicy) (kvCertKey, *kvKeyMaterialError) {
	kty, size, crv := "RSA", 0, ""
	if policy != nil && policy.KeyProps != nil {
		if policy.KeyProps.KeyType != "" {
			kty = policy.KeyProps.KeyType
		}
		size, crv = policy.KeyProps.KeySize, policy.KeyProps.Curve
	}
	switch kty {
	case "RSA", "RSA-HSM", "EC", "EC-HSM":
	default:
		return kvCertKey{}, &kvKeyMaterialError{"BadParameter",
			fmt.Sprintf("A certificate key is RSA or EC, not %s.", kty), http.StatusBadRequest}
	}
	jwk, privateKeyPEM, keyErr := generateKVKeyMaterial(kty, size, crv)
	if keyErr != nil {
		return kvCertKey{}, keyErr
	}
	signer, err := kvSignerFromPEM(privateKeyPEM)
	if err != nil {
		return kvCertKey{}, &kvKeyMaterialError{"InternalServerError", err.Error(), http.StatusInternalServerError}
	}
	return kvCertKey{signer: signer, jwk: jwk, privateKeyPEM: privateKeyPEM}, nil
}

func kvSignerFromPEM(privateKeyPEM string) (crypto.Signer, error) {
	if key, err := rsaPrivateKeyFromPEM(privateKeyPEM); err == nil {
		return key, nil
	}
	return kvECPrivateKeyFromPEM(privateKeyPEM)
}

// kvCertKeyFromSigner turns an imported certificate's private key into the
// key version a managed key stores.
func kvCertKeyFromSigner(signer crypto.Signer) (kvCertKey, error) {
	switch key := signer.(type) {
	case *rsa.PrivateKey:
		jwk := map[string]any{
			"kty": "RSA",
			"n":   base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e":   base64.RawURLEncoding.EncodeToString(bigEndianExponent(key.E)),
		}
		privateKeyPEM := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
		return kvCertKey{signer: key, jwk: jwk, privateKeyPEM: privateKeyPEM}, nil
	case *ecdsa.PrivateKey:
		jwk := map[string]any{"kty": "EC"}
		if err := kvECPublicJWK(jwk, key.Curve.Params().Name, &key.PublicKey); err != nil {
			return kvCertKey{}, err
		}
		privateKeyPEM, err := kvECPrivatePEM(key)
		if err != nil {
			return kvCertKey{}, err
		}
		return kvCertKey{signer: key, jwk: jwk, privateKeyPEM: privateKeyPEM}, nil
	}
	return kvCertKey{}, fmt.Errorf("a certificate's private key is RSA or EC, not %T", signer)
}

func bigEndianExponent(e int) []byte {
	var out []byte
	for ; e > 0; e >>= 8 {
		out = append([]byte{byte(e)}, out...)
	}
	return out
}

var kvKeyUsageBits = map[string]x509.KeyUsage{
	"digitalSignature": x509.KeyUsageDigitalSignature,
	"nonRepudiation":   x509.KeyUsageContentCommitment,
	"keyEncipherment":  x509.KeyUsageKeyEncipherment,
	"dataEncipherment": x509.KeyUsageDataEncipherment,
	"keyAgreement":     x509.KeyUsageKeyAgreement,
	"keyCertSign":      x509.KeyUsageCertSign,
	"cRLSign":          x509.KeyUsageCRLSign,
	"encipherOnly":     x509.KeyUsageEncipherOnly,
	"decipherOnly":     x509.KeyUsageDecipherOnly,
}

// kvKeyUsageOps maps an X.509 key usage to the key operations of the
// certificate's managed key, as about-certificates tabulates it.
var kvKeyUsageOps = map[string][]string{
	"dataEncipherment": {"encrypt", "decrypt"},
	"decipherOnly":     {"decrypt"},
	"digitalSignature": {"sign", "verify"},
	"encipherOnly":     {"encrypt"},
	"keyCertSign":      {"sign", "verify"},
	"keyEncipherment":  {"wrapKey", "unwrapKey"},
	"nonRepudiation":   {"sign", "verify"},
	"cRLSign":          {"sign", "verify"},
}

// kvCertKeyUsage is the policy's key usage, or Key Vault's default of
// digitalSignature and keyEncipherment.
func kvCertKeyUsage(policy *kvCertPolicy) []string {
	if policy != nil && policy.X509Props != nil && len(policy.X509Props.KeyUsage) > 0 {
		return policy.X509Props.KeyUsage
	}
	return []string{"digitalSignature", "keyEncipherment"}
}

func kvKeyOpsForUsage(usage []string) []string {
	var ops []string
	for _, u := range usage {
		for name, mapped := range kvKeyUsageOps {
			if strings.EqualFold(name, u) {
				for _, op := range mapped {
					if !slices.Contains(ops, op) {
						ops = append(ops, op)
					}
				}
			}
		}
	}
	return ops
}

var kvExtKeyUsages = map[string]x509.ExtKeyUsage{
	"1.3.6.1.5.5.7.3.1": x509.ExtKeyUsageServerAuth,
	"1.3.6.1.5.5.7.3.2": x509.ExtKeyUsageClientAuth,
	"1.3.6.1.5.5.7.3.3": x509.ExtKeyUsageCodeSigning,
	"1.3.6.1.5.5.7.3.4": x509.ExtKeyUsageEmailProtection,
	"1.3.6.1.5.5.7.3.8": x509.ExtKeyUsageTimeStamping,
	"1.3.6.1.5.5.7.3.9": x509.ExtKeyUsageOCSPSigning,
}

// kvParseSubject reads an X.500 distinguished name such as "CN=api, O=Contoso".
func kvParseSubject(subject string) (pkix.Name, error) {
	var name pkix.Name
	for _, part := range strings.Split(subject, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		attr, value, ok := strings.Cut(part, "=")
		if !ok {
			return name, fmt.Errorf("the subject %q is not a distinguished name", subject)
		}
		value = strings.TrimSpace(value)
		switch strings.ToUpper(strings.TrimSpace(attr)) {
		case "CN":
			name.CommonName = value
		case "O":
			name.Organization = append(name.Organization, value)
		case "OU":
			name.OrganizationalUnit = append(name.OrganizationalUnit, value)
		case "L":
			name.Locality = append(name.Locality, value)
		case "S", "ST":
			name.Province = append(name.Province, value)
		case "C":
			name.Country = append(name.Country, value)
		case "STREET":
			name.StreetAddress = append(name.StreetAddress, value)
		case "POSTALCODE":
			name.PostalCode = append(name.PostalCode, value)
		case "SERIALNUMBER":
			name.SerialNumber = value
		case "E", "EMAIL", "EMAILADDRESS":
			name.ExtraNames = append(name.ExtraNames, pkix.AttributeTypeAndValue{
				Type: asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 1}, Value: value,
			})
		case "DC":
			name.ExtraNames = append(name.ExtraNames, pkix.AttributeTypeAndValue{
				Type: asn1.ObjectIdentifier{0, 9, 2342, 19200300, 100, 1, 25}, Value: value,
			})
		default:
			return name, fmt.Errorf("the subject attribute %q is not one Key Vault reads", attr)
		}
	}
	return name, nil
}

// kvCertTemplate is the X.509 certificate and request content the policy's
// x509_props describe: subject, subject alternative names, key usage,
// extended key usage and validity.
func kvCertTemplate(name string, policy *kvCertPolicy, now time.Time) (*x509.Certificate, error) {
	props := kvCertX509Props{}
	if policy != nil && policy.X509Props != nil {
		props = *policy.X509Props
	}
	subject := pkix.Name{CommonName: name}
	if props.Subject != "" {
		parsed, err := kvParseSubject(props.Subject)
		if err != nil {
			return nil, err
		}
		subject = parsed
	}
	months := props.ValidityInMonths
	if months <= 0 {
		months = 12
	}
	tmpl := &x509.Certificate{
		Subject:   subject,
		NotBefore: now,
		NotAfter:  now.AddDate(0, months, 0),
	}
	for _, usage := range kvCertKeyUsage(policy) {
		bit, ok := kvKeyUsageBitByName(usage)
		if !ok {
			return nil, fmt.Errorf("the key usage %q is not an X.509 key usage", usage)
		}
		tmpl.KeyUsage |= bit
	}
	for _, eku := range props.EKUs {
		if known, ok := kvExtKeyUsages[eku]; ok {
			tmpl.ExtKeyUsage = append(tmpl.ExtKeyUsage, known)
			continue
		}
		oid, err := kvParseOID(eku)
		if err != nil {
			return nil, err
		}
		tmpl.UnknownExtKeyUsage = append(tmpl.UnknownExtKeyUsage, oid)
	}
	if sans := props.SANs; sans != nil {
		tmpl.DNSNames = sans.DNSNames
		tmpl.EmailAddresses = sans.Emails
		for _, raw := range sans.URIs {
			u, err := url.Parse(raw)
			if err != nil {
				return nil, fmt.Errorf("the subject alternative name %q is not a URI", raw)
			}
			tmpl.URIs = append(tmpl.URIs, u)
		}
		for _, raw := range sans.IPAddresses {
			ip := net.ParseIP(raw)
			if ip == nil {
				return nil, fmt.Errorf("the subject alternative name %q is not an IP address", raw)
			}
			tmpl.IPAddresses = append(tmpl.IPAddresses, ip)
		}
	}
	return tmpl, nil
}

func kvKeyUsageBitByName(usage string) (x509.KeyUsage, bool) {
	for name, bit := range kvKeyUsageBits {
		if strings.EqualFold(name, usage) {
			return bit, true
		}
	}
	return 0, false
}

func kvParseOID(s string) (asn1.ObjectIdentifier, error) {
	var oid asn1.ObjectIdentifier
	for _, arc := range strings.Split(s, ".") {
		var n int
		if _, err := fmt.Sscanf(arc, "%d", &n); err != nil || n < 0 {
			return nil, fmt.Errorf("the extended key usage %q is not an object identifier", s)
		}
		oid = append(oid, n)
	}
	if len(oid) < 2 {
		return nil, fmt.Errorf("the extended key usage %q is not an object identifier", s)
	}
	return oid, nil
}

// kvCertificateSigningRequest is the PKCS #10 request a pending certificate
// answers, signed by the pending key.
func kvCertificateSigningRequest(tmpl *x509.Certificate, signer crypto.Signer) ([]byte, error) {
	return x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:        tmpl.Subject,
		DNSNames:       tmpl.DNSNames,
		EmailAddresses: tmpl.EmailAddresses,
		IPAddresses:    tmpl.IPAddresses,
		URIs:           tmpl.URIs,
	}, signer)
}

func kvSelfSignCertificate(tmpl *x509.Certificate, signer crypto.Signer) (*x509.Certificate, error) {
	issued, err := simca.SelfSign(tmpl, signer)
	if err != nil {
		return nil, err
	}
	return x509.ParseCertificate(issued.DER)
}

func kvCertExportable(policy *kvCertPolicy) bool {
	return policy == nil || policy.KeyProps == nil || policy.KeyProps.Exportable == nil || *policy.KeyProps.Exportable
}

// kvCertSecretValue renders the managed secret's value: a base64 PFX or a
// PEM bundle, holding the private key only when the policy makes it
// exportable.
func kvCertSecretValue(contentType string, signer crypto.Signer, chain []*x509.Certificate, exportable bool) (string, error) {
	if contentType == kvContentTypePEM {
		var b strings.Builder
		if exportable {
			keyPEM, err := simca.PrivateKeyPEM(signer)
			if err != nil {
				return "", err
			}
			b.WriteString(keyPEM)
		}
		for _, c := range chain {
			b.WriteString(simca.CertificatePEM(c.Raw))
		}
		return b.String(), nil
	}
	var (
		pfx []byte
		err error
	)
	if exportable {
		pfx, err = pkcs12.Modern.Encode(signer, chain[0], chain[1:], "")
	} else {
		pfx, err = pkcs12.Modern.EncodeTrustStore(chain, "")
	}
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(pfx), nil
}

// kvParseImportedCertificate reads the certificate and private key an import
// carries: a base64 PFX, protected by password when it has one, or a PEM
// bundle.
func kvParseImportedCertificate(value, password string) (crypto.Signer, []*x509.Certificate, error) {
	trimmed := strings.TrimSpace(value)
	if strings.HasPrefix(trimmed, "-----BEGIN") {
		return kvParsePEMBundle([]byte(trimmed))
	}
	blob, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		if blob, err = base64.RawStdEncoding.DecodeString(trimmed); err != nil {
			return nil, nil, errors.New("the certificate value is neither a base64 PFX nor a PEM bundle")
		}
	}
	key, leaf, cas, err := pkcs12.DecodeChain(blob, password)
	if err != nil {
		return nil, nil, fmt.Errorf("the PFX could not be read: %v", err)
	}
	signer, ok := key.(crypto.Signer)
	if !ok {
		return nil, nil, errors.New("the PFX holds no private key")
	}
	return signer, append([]*x509.Certificate{leaf}, cas...), nil
}

func kvParsePEMBundle(text []byte) (crypto.Signer, []*x509.Certificate, error) {
	var (
		signer crypto.Signer
		chain  []*x509.Certificate
	)
	for rest := text; ; {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		switch block.Type {
		case "CERTIFICATE":
			c, err := x509.ParseCertificate(block.Bytes)
			if err != nil {
				return nil, nil, fmt.Errorf("the PEM certificate could not be read: %v", err)
			}
			chain = append(chain, c)
		case "PRIVATE KEY", "RSA PRIVATE KEY", "EC PRIVATE KEY":
			key, err := kvParsePrivateKeyBlock(block)
			if err != nil {
				return nil, nil, err
			}
			signer = key
		}
	}
	if len(chain) == 0 {
		return nil, nil, errors.New("the PEM bundle holds no certificate")
	}
	if signer == nil {
		return nil, nil, errors.New("the PEM bundle holds no private key")
	}
	return signer, chain, nil
}

func kvParsePrivateKeyBlock(block *pem.Block) (crypto.Signer, error) {
	var (
		key any
		err error
	)
	switch block.Type {
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	case "EC PRIVATE KEY":
		key, err = x509.ParseECPrivateKey(block.Bytes)
	default:
		key, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	}
	if err != nil {
		return nil, fmt.Errorf("the PEM private key could not be read: %v", err)
	}
	signer, ok := key.(crypto.Signer)
	if !ok {
		return nil, fmt.Errorf("the PEM private key is a %T, not a signing key", key)
	}
	return signer, nil
}

func kvSamePublicKey(a, b crypto.PublicKey) bool {
	eq, ok := a.(interface{ Equal(crypto.PublicKey) bool })
	return ok && eq.Equal(b)
}

// kvCertNameTaken reports whether a key or secret that is not a
// certificate's own holds name, live or soft-deleted.
func kvCertNameTaken(vault, name string) bool {
	if k, ok := keyVaultKeys.Get(keyVaultKeyKey(vault, name)); ok && !kvKeyRecordManaged(k) {
		return true
	}
	if s, ok := keyVaultData.Get(keyVaultSecretKey(vault, name)); ok && !kvSecretRecordManaged(s) {
		return true
	}
	return false
}

func kvKeyRecordManaged(k kvKeyStored) bool {
	v, ok := k.latest()
	return ok && v.Managed
}

func kvSecretRecordManaged(s kvSecretStored) bool {
	return len(s.Versions) > 0 && s.latest().Managed
}

// kvCertNameHeldByDeletedCertificate reports whether a soft-deleted
// certificate still holds name for its key and secret.
func kvCertNameHeldByDeletedCertificate(vault, name string) bool {
	c, ok := keyVaultCertificates.Get(keyVaultCertKey(vault, name))
	return ok && c.isDeleted()
}

func kvManagedRefusal(w http.ResponseWriter, kind, operation string) {
	kvForbidden(w, "Managed"+kind, fmt.Sprintf("Operation %s is not allowed on a managed %s.", operation, strings.ToLower(kind)))
}

// kvIssueCertificateVersion stores a certificate version with the managed
// key and secret versions of the same version ID, whose attributes mirror the
// certificate's.
func kvIssueCertificateVersion(r *http.Request, vault, name string, key kvCertKey, chain []*x509.Certificate,
	policy *kvCertPolicy, enabled *bool, tags map[string]string, preserve *bool) (KeyVaultCertificate, error) {
	leaf := chain[0]
	contentType := certificateContentType(policy)
	value, err := kvCertSecretValue(contentType, key.signer, chain, kvCertExportable(policy))
	if err != nil {
		return KeyVaultCertificate{}, err
	}
	c := newKVCertificate(r, vault, name, leaf, policy, enabled, tags, preserve)
	version := kvVersionFromID(c.ID)
	now := time.Now().Unix()
	attrs := KeyVaultAttrs{Enabled: c.Attributes.Enabled, Created: now, Updated: now,
		NotBefore: c.Attributes.NotBefore, Expires: c.Attributes.Expires}

	jwk := make(map[string]any, len(key.jwk)+2)
	for k, v := range key.jwk {
		jwk[k] = v
	}
	jwk["kid"] = c.KeyID
	jwk["key_ops"] = kvKeyOpsForUsage(kvCertKeyUsage(policy))
	keyVersion := kvKeyVersion{
		Version:       version,
		KeyVaultKey:   KeyVaultKey{ID: c.KeyID, JsonWebKey: jwk, Attributes: attrs, Managed: true},
		PrivateKeyPEM: key.privateKeyPEM,
	}
	keyVaultKeys.Upsert(keyVaultKeyKey(vault, name), func(rec *kvKeyStored) {
		rec.Vault, rec.Name = vault, name
		rec.Versions = append(rec.Versions, keyVersion)
		rec.KeyVaultKey = keyVersion.KeyVaultKey
		rec.PrivateKeyPEM = keyVersion.PrivateKeyPEM
	})
	keyVaultData.Upsert(keyVaultSecretKey(vault, name), func(rec *kvSecretStored) {
		rec.Vault, rec.Name = vault, name
		rec.Versions = append(rec.Versions, kvSecretVersion{
			Version: version, Value: value, Attributes: attrs, ContentType: contentType,
			Managed: true, KeyID: c.KeyID,
		})
	})
	return c, nil
}

// kvMirrorCertificateAttributes carries a certificate version's enabled
// attribute to the managed key and secret versions of the same ID.
func kvMirrorCertificateAttributes(vault, name, version string, enabled bool) {
	now := time.Now().Unix()
	keyVaultKeys.Update(keyVaultKeyKey(vault, name), func(rec *kvKeyStored) {
		for i := range rec.Versions {
			if rec.Versions[i].Version == version && rec.Versions[i].Managed {
				rec.Versions[i].Attributes.Enabled = enabled
				rec.Versions[i].Attributes.Updated = now
				if i == len(rec.Versions)-1 {
					rec.KeyVaultKey = rec.Versions[i].KeyVaultKey
				}
			}
		}
	})
	keyVaultData.Update(keyVaultSecretKey(vault, name), func(rec *kvSecretStored) {
		for i := range rec.Versions {
			if rec.Versions[i].Version == version && rec.Versions[i].Managed {
				rec.Versions[i].Attributes.Enabled = enabled
				rec.Versions[i].Attributes.Updated = now
			}
		}
	})
}

// kvParkManagedObjects takes a deleted certificate's managed key and secret
// out of the key and secret collections and into the certificate record, so
// recovery restores them and a purge destroys them with it.
func kvParkManagedObjects(rec *kvCertStored) {
	keyID, secretID := keyVaultKeyKey(rec.Vault, rec.Name), keyVaultSecretKey(rec.Vault, rec.Name)
	if k, ok := keyVaultKeys.Get(keyID); ok && kvKeyRecordManaged(k) {
		rec.ParkedKey = &k
		keyVaultKeys.Delete(keyID)
	}
	if s, ok := keyVaultData.Get(secretID); ok && kvSecretRecordManaged(s) {
		rec.ParkedSecret = &s
		keyVaultData.Delete(secretID)
	}
}

func kvRestoreManagedObjects(rec *kvCertStored) {
	if rec.ParkedKey != nil {
		rec.ParkedKey.Vault = rec.Vault
		keyVaultKeys.Put(keyVaultKeyKey(rec.Vault, rec.Name), *rec.ParkedKey)
		rec.ParkedKey = nil
	}
	if rec.ParkedSecret != nil {
		rec.ParkedSecret.Vault = rec.Vault
		keyVaultData.Put(keyVaultSecretKey(rec.Vault, rec.Name), *rec.ParkedSecret)
		rec.ParkedSecret = nil
	}
}
