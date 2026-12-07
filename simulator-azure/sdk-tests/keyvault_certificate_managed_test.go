package azure_sdk_test

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/to"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azcertificates"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azkeys"
	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	pkcs12 "software.sslmate.com/src/go-pkcs12"
)

func kvCertificatesClient(t *testing.T, vault string) *azcertificates.Client {
	t.Helper()
	client, err := azcertificates.NewClient(kvVaultURL(vault), &clientCredential{},
		&azcertificates.ClientOptions{ClientOptions: kvClientOptions(), DisableChallengeResourceVerification: true})
	require.NoError(t, err)
	return client
}

func requireKVStatus(t *testing.T, err error, status int, code string) {
	t.Helper()
	var respErr *azcore.ResponseError
	require.True(t, errors.As(err, &respErr), "want *azcore.ResponseError, got %T: %v", err, err)
	assert.Equal(t, status, respErr.StatusCode)
	assert.Equal(t, code, respErr.ErrorCode)
}

// TestKeyVault_SDK_CertificateManagedKeyAndSecret expects a created
// certificate to come with an addressable key and secret of its name and
// version: the secret serves the certificate and its exportable key in the
// policy's content type, the key signs with the operations the key usage
// maps to, both mirror the certificate's attributes and both are read-only.
func TestKeyVault_SDK_CertificateManagedKeyAndSecret(t *testing.T) {
	t.Parallel()
	vault := "kv-sdk-cert-managed"
	createKVViaARM(t, "kv-sdk-cert-managed-rg", vault)
	certs := kvCertificatesClient(t, vault)
	secrets := kvSecretsClient(t, vault)
	keys := kvKeysClient(t, vault)

	policy := &azcertificates.CertificatePolicy{
		IssuerParameters: &azcertificates.IssuerParameters{Name: to.Ptr("Self")},
		KeyProperties: &azcertificates.KeyProperties{
			KeyType: to.Ptr(azcertificates.KeyTypeRSA), KeySize: to.Ptr[int32](3072), Exportable: to.Ptr(true),
		},
		SecretProperties: &azcertificates.SecretProperties{ContentType: to.Ptr("application/x-pem-file")},
		X509CertificateProperties: &azcertificates.X509CertificateProperties{
			Subject:                 to.Ptr("CN=api.contoso.test, O=Contoso"),
			SubjectAlternativeNames: &azcertificates.SubjectAlternativeNames{DNSNames: []*string{to.Ptr("api.contoso.test")}},
			KeyUsage:                []*azcertificates.KeyUsageType{to.Ptr(azcertificates.KeyUsageTypeDigitalSignature)},
			ValidityInMonths:        to.Ptr[int32](6),
		},
	}
	created, err := certs.CreateCertificate(ctx, "tls", azcertificates.CreateCertificateParameters{CertificatePolicy: policy}, nil)
	require.NoError(t, err)
	assert.Equal(t, "completed", *created.Status)

	cert, err := certs.GetCertificate(ctx, "tls", "", nil)
	require.NoError(t, err)
	leaf, err := x509.ParseCertificate(cert.CER)
	require.NoError(t, err)
	assert.Equal(t, "api.contoso.test", leaf.Subject.CommonName)
	assert.Equal(t, []string{"Contoso"}, leaf.Subject.Organization)
	assert.Equal(t, []string{"api.contoso.test"}, leaf.DNSNames)
	assert.Equal(t, 3072, leaf.PublicKey.(*rsa.PublicKey).N.BitLen())
	assert.Equal(t, leaf.NotAfter.Unix(), cert.Attributes.Expires.Unix(), "the certificate's exp is the X.509 validity")
	assert.Equal(t, leaf.NotBefore.AddDate(0, 6, 0).Unix(), leaf.NotAfter.Unix())
	version := cert.ID.Version()
	assert.Equal(t, version, cert.KID.Version())
	assert.Equal(t, version, cert.SID.Version())

	secret, err := secrets.GetSecret(ctx, "tls", version, nil)
	require.NoError(t, err)
	assert.True(t, *secret.Managed)
	assert.Equal(t, string(*cert.KID), string(*secret.KID))
	assert.Equal(t, "application/x-pem-file", *secret.ContentType)
	keyBlock, rest := pem.Decode([]byte(*secret.Value))
	require.NotNil(t, keyBlock)
	assert.Equal(t, "PRIVATE KEY", keyBlock.Type, "an exportable key travels in the secret")
	certBlock, _ := pem.Decode(rest)
	require.NotNil(t, certBlock)
	assert.Equal(t, cert.CER, certBlock.Bytes)

	key, err := keys.GetKey(ctx, "tls", version, nil)
	require.NoError(t, err)
	assert.True(t, *key.Managed)
	var ops []string
	for _, op := range key.Key.KeyOps {
		ops = append(ops, string(*op))
	}
	assert.ElementsMatch(t, []string{"sign", "verify"}, ops, "digitalSignature maps to sign and verify")
	digest := sha256.Sum256([]byte("signed by the certificate's key"))
	signed, err := keys.Sign(ctx, "tls", version, azkeys.SignParameters{
		Algorithm: to.Ptr(azkeys.SignatureAlgorithmRS256), Value: digest[:],
	}, nil)
	require.NoError(t, err)
	require.NoError(t, rsa.VerifyPKCS1v15(leaf.PublicKey.(*rsa.PublicKey), crypto.SHA256, digest[:], signed.Result),
		"the managed key is the certificate's key")

	_, err = secrets.SetSecret(ctx, "tls", azsecrets.SetSecretParameters{Value: to.Ptr("overwrite")}, nil)
	requireKVStatus(t, err, http.StatusForbidden, "Forbidden")
	_, err = secrets.DeleteSecret(ctx, "tls", nil)
	requireKVStatus(t, err, http.StatusForbidden, "Forbidden")
	_, err = keys.DeleteKey(ctx, "tls", nil)
	requireKVStatus(t, err, http.StatusForbidden, "Forbidden")

	_, err = certs.UpdateCertificate(ctx, "tls", version, azcertificates.UpdateCertificateParameters{
		CertificateAttributes: &azcertificates.CertificateAttributes{Enabled: to.Ptr(false)},
	}, nil)
	require.NoError(t, err)
	_, err = secrets.GetSecret(ctx, "tls", version, nil)
	requireKVRefused(t, err, "SecretDisabled", "disabled secret")
	_, err = keys.Sign(ctx, "tls", version, azkeys.SignParameters{Algorithm: to.Ptr(azkeys.SignatureAlgorithmRS256), Value: digest[:]}, nil)
	requireKVRefused(t, err, "KeyDisabled", "disabled key")
	_, err = certs.UpdateCertificate(ctx, "tls", version, azcertificates.UpdateCertificateParameters{
		CertificateAttributes: &azcertificates.CertificateAttributes{Enabled: to.Ptr(true)},
	}, nil)
	require.NoError(t, err)

	_, err = certs.DeleteCertificate(ctx, "tls", nil)
	require.NoError(t, err)
	_, err = secrets.GetSecret(ctx, "tls", "", nil)
	requireKVStatus(t, err, http.StatusNotFound, "SecretNotFound")
	_, err = keys.GetKey(ctx, "tls", "", nil)
	requireKVStatus(t, err, http.StatusNotFound, "KeyNotFound")
	_, err = secrets.SetSecret(ctx, "tls", azsecrets.SetSecretParameters{Value: to.Ptr("squat")}, nil)
	requireKVStatus(t, err, http.StatusConflict, "Conflict")
	_, err = certs.RecoverDeletedCertificate(ctx, "tls", nil)
	require.NoError(t, err)
	recovered, err := secrets.GetSecret(ctx, "tls", "", nil)
	require.NoError(t, err, "recovery restores the managed secret")
	assert.Equal(t, *secret.Value, *recovered.Value)
}

// TestKeyVault_SDK_CertificateNameAndKeyRules expects a certificate to refuse
// a name a key or secret of its own holds, a non-exportable key to stay out
// of the PFX the secret serves, an import to carry its private key, and a
// merge to take only a certificate over the pending key.
func TestKeyVault_SDK_CertificateNameAndKeyRules(t *testing.T) {
	t.Parallel()
	vault := "kv-sdk-cert-rules"
	createKVViaARM(t, "kv-sdk-cert-rules-rg", vault)
	certs := kvCertificatesClient(t, vault)
	secrets := kvSecretsClient(t, vault)

	_, err := secrets.SetSecret(ctx, "taken", azsecrets.SetSecretParameters{Value: to.Ptr("mine")}, nil)
	require.NoError(t, err)
	_, err = certs.CreateCertificate(ctx, "taken", azcertificates.CreateCertificateParameters{CertificatePolicy: selfSignedCertPolicy()}, nil)
	requireKVStatus(t, err, http.StatusConflict, "Conflict")

	sealed := selfSignedCertPolicy()
	sealed.KeyProperties.Exportable = to.Ptr(false)
	_, err = certs.CreateCertificate(ctx, "sealed", azcertificates.CreateCertificateParameters{CertificatePolicy: sealed}, nil)
	require.NoError(t, err)
	sealedSecret, err := secrets.GetSecret(ctx, "sealed", "", nil)
	require.NoError(t, err)
	pfx, err := base64.StdEncoding.DecodeString(*sealedSecret.Value)
	require.NoError(t, err)
	_, _, _, err = pkcs12.DecodeChain(pfx, "")
	require.Error(t, err, "a non-exportable key is not part of the PFX")
	trusted, err := pkcs12.DecodeTrustStore(pfx, "")
	require.NoError(t, err)
	require.Len(t, trusted, 1)

	_, err = certs.ImportCertificate(ctx, "no-key", azcertificates.ImportCertificateParameters{
		Base64EncodedCertificate: to.Ptr(*sealedSecret.Value),
	}, nil)
	requireKVStatus(t, err, http.StatusBadRequest, "BadParameter")
	imported, err := certs.ImportCertificate(ctx, "imported", azcertificates.ImportCertificateParameters{
		Base64EncodedCertificate: to.Ptr(testCertificatePFX(t, "imported.contoso.test")),
	}, nil)
	require.NoError(t, err)
	importedSecret, err := secrets.GetSecret(ctx, "imported", "", nil)
	require.NoError(t, err)
	importedPFX, err := base64.StdEncoding.DecodeString(*importedSecret.Value)
	require.NoError(t, err)
	importedKey, importedLeaf, _, err := pkcs12.DecodeChain(importedPFX, "")
	require.NoError(t, err, "the imported key travels in the secret")
	assert.Equal(t, imported.CER, importedLeaf.Raw)
	assert.True(t, importedKey.(*rsa.PrivateKey).PublicKey.Equal(importedLeaf.PublicKey))

	pending, err := certs.CreateCertificate(ctx, "csr", azcertificates.CreateCertificateParameters{CertificatePolicy: unknownIssuerCertPolicy()}, nil)
	require.NoError(t, err)
	assert.Equal(t, "inProgress", *pending.Status)
	_, err = certs.MergeCertificate(ctx, "csr", azcertificates.MergeCertificateParameters{
		X509Certificates: [][]byte{selfSignedDER(t)},
	}, nil)
	requireKVStatus(t, err, http.StatusBadRequest, "BadParameter")
	merged, err := certs.MergeCertificate(ctx, "csr", azcertificates.MergeCertificateParameters{
		X509Certificates: [][]byte{signCertificateRequest(t, pending.CSR)},
	}, nil)
	require.NoError(t, err)
	op, err := certs.GetCertificateOperation(ctx, "csr", nil)
	require.NoError(t, err)
	assert.Equal(t, "completed", *op.Status)
	assert.Equal(t, string(*merged.ID), *op.Target)
	mergedSecret, err := secrets.GetSecret(ctx, "csr", "", nil)
	require.NoError(t, err)
	assert.True(t, strings.HasSuffix(string(*mergedSecret.ID), merged.ID.Version()))
}

func selfSignedDER(t *testing.T) []byte {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(7),
		Subject:      pkix.Name{CommonName: "stranger"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	return der
}
