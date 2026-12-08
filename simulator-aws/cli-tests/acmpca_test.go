package aws_cli_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// privateCACLIActivateRoot creates a root CA, signs its CSR with the root
// template and imports the result, which leaves the CA ACTIVE.
func privateCACLIActivateRoot(t *testing.T, name string) string {
	t.Helper()
	config := `{"KeyAlgorithm":"RSA_2048","SigningAlgorithm":"SHA256WITHRSA","Subject":{"CommonName":"` + name + `","Organization":"Sockerless"}}`
	created := runCLI(t, awsCLI("acm-pca", "create-certificate-authority",
		"--certificate-authority-configuration", config,
		"--certificate-authority-type", "ROOT",
		"--idempotency-token", name,
		"--tags", "Key=environment,Value=cli",
		"--output", "json"))
	var authority struct {
		CertificateAuthorityARN string `json:"CertificateAuthorityArn"`
	}
	parseJSON(t, created, &authority)
	require.NotEmpty(t, authority.CertificateAuthorityARN)
	t.Cleanup(func() {
		_, _ = awsCLI("acm-pca", "update-certificate-authority",
			"--certificate-authority-arn", authority.CertificateAuthorityARN, "--status", "DISABLED").CombinedOutput()
		_, _ = awsCLI("acm-pca", "delete-certificate-authority",
			"--certificate-authority-arn", authority.CertificateAuthorityARN,
			"--permanent-deletion-time-in-days", "7").CombinedOutput()
	})

	csrOutput := runCLI(t, awsCLI("acm-pca", "get-certificate-authority-csr",
		"--certificate-authority-arn", authority.CertificateAuthorityARN, "--output", "json"))
	var csr struct {
		CSR string `json:"Csr"`
	}
	parseJSON(t, csrOutput, &csr)
	csrPath := filepath.Join(t.TempDir(), "root.csr")
	require.NoError(t, os.WriteFile(csrPath, []byte(csr.CSR), 0o600))

	issued := runCLI(t, awsCLI("acm-pca", "issue-certificate",
		"--certificate-authority-arn", authority.CertificateAuthorityARN,
		"--csr", "fileb://"+csrPath,
		"--signing-algorithm", "SHA256WITHRSA",
		"--template-arn", "arn:aws:acm-pca:::template/RootCACertificate/V1",
		"--validity", "Value=10,Type=YEARS",
		"--idempotency-token", name+"-cert",
		"--output", "json"))
	var certificate struct {
		CertificateARN string `json:"CertificateArn"`
	}
	parseJSON(t, issued, &certificate)
	require.NotEmpty(t, certificate.CertificateARN)

	material := runCLI(t, awsCLI("acm-pca", "get-certificate",
		"--certificate-authority-arn", authority.CertificateAuthorityARN,
		"--certificate-arn", certificate.CertificateARN, "--output", "json"))
	var root struct {
		Certificate string `json:"Certificate"`
	}
	parseJSON(t, material, &root)
	certificatePath := filepath.Join(t.TempDir(), "root.pem")
	require.NoError(t, os.WriteFile(certificatePath, []byte(root.Certificate), 0o600))
	runCLI(t, awsCLI("acm-pca", "import-certificate-authority-certificate",
		"--certificate-authority-arn", authority.CertificateAuthorityARN,
		"--certificate", "fileb://"+certificatePath))
	return authority.CertificateAuthorityARN
}

func TestPrivateCACLI_RootAuthorityLifecycle(t *testing.T) {
	t.Parallel()
	arn := privateCACLIActivateRoot(t, "cli-private-root")

	described := runCLI(t, awsCLI("acm-pca", "describe-certificate-authority",
		"--certificate-authority-arn", arn, "--output", "json"))
	assert.Contains(t, described, `"Status": "ACTIVE"`)
	assert.Contains(t, runCLI(t, awsCLI("acm-pca", "list-certificate-authorities", "--output", "json")),
		arn)
	assert.Contains(t, runCLI(t, awsCLI("acm-pca", "get-certificate-authority-certificate",
		"--certificate-authority-arn", arn, "--output", "json")), "BEGIN CERTIFICATE")
	assert.Contains(t, runCLI(t, awsCLI("acm-pca", "list-tags",
		"--certificate-authority-arn", arn, "--output", "json")), "environment")

	runCLI(t, awsCLI("acm-pca", "create-permission",
		"--certificate-authority-arn", arn,
		"--principal", "acm.amazonaws.com", "--source-account", "000000000000",
		"--actions", "IssueCertificate", "GetCertificate", "ListPermissions"))
	assert.Contains(t, runCLI(t, awsCLI("acm-pca", "list-permissions",
		"--certificate-authority-arn", arn, "--output", "json")), "acm.amazonaws.com")
	runCLI(t, awsCLI("acm-pca", "delete-permission",
		"--certificate-authority-arn", arn,
		"--principal", "acm.amazonaws.com", "--source-account", "000000000000"))
}

// TestPrivateCACLI_CRLDistributionPoint: a CA with CRL publication names
// crl/<CA-ID>.crl in its bucket as every issued certificate's CRL
// Distribution Point, and revoke-certificate writes the signed CRL there once
// the bucket policy lets acm-pca.amazonaws.com put objects for that CA.
func TestPrivateCACLI_CRLDistributionPoint(t *testing.T) {
	t.Parallel()
	bucket := uniquename.New("cli-pca-crl")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	arn := privateCACLIActivateRoot(t, "cli-private-crl")
	runCLI(t, awsCLI("s3api", "put-bucket-policy", "--bucket", bucket, "--policy", `{
		"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"acm-pca.amazonaws.com"},
		"Action":["s3:PutObject","s3:PutObjectAcl","s3:GetBucketAcl","s3:GetBucketLocation"],
		"Resource":["arn:aws:s3:::`+bucket+`","arn:aws:s3:::`+bucket+`/*"],
		"Condition":{"StringEquals":{"aws:SourceArn":"`+arn+`"}}}]}`))
	runCLI(t, awsCLI("acm-pca", "update-certificate-authority", "--certificate-authority-arn", arn,
		"--revocation-configuration", `{"CrlConfiguration":{"Enabled":true,"S3BucketName":"`+bucket+`","ExpirationInDays":7,"S3ObjectAcl":"BUCKET_OWNER_FULL_CONTROL"}}`))

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: "crl.cli.private.example.com"},
	}, key)
	require.NoError(t, err)
	csrPath := filepath.Join(t.TempDir(), "leaf.csr")
	require.NoError(t, os.WriteFile(csrPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER}), 0o600))
	var issued struct {
		CertificateARN string `json:"CertificateArn"`
	}
	parseJSON(t, runCLI(t, awsCLI("acm-pca", "issue-certificate", "--certificate-authority-arn", arn,
		"--csr", "fileb://"+csrPath, "--signing-algorithm", "SHA256WITHRSA",
		"--validity", "Value=30,Type=DAYS", "--output", "json")), &issued)
	var material struct {
		Certificate string `json:"Certificate"`
	}
	parseJSON(t, runCLI(t, awsCLI("acm-pca", "get-certificate", "--certificate-authority-arn", arn,
		"--certificate-arn", issued.CertificateARN, "--output", "json")), &material)
	block, _ := pem.Decode([]byte(material.Certificate))
	require.NotNil(t, block)
	leaf, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err)
	crlKey := "crl/" + arn[strings.LastIndex(arn, "/")+1:] + ".crl"
	assert.Equal(t, []string{"http://" + bucket + ".s3.us-east-1.amazonaws.com/" + crlKey}, leaf.CRLDistributionPoints)

	runCLI(t, awsCLI("acm-pca", "revoke-certificate", "--certificate-authority-arn", arn,
		"--certificate-serial", leaf.SerialNumber.Text(16), "--revocation-reason", "KEY_COMPROMISE"))
	crlPath := filepath.Join(t.TempDir(), "ca.crl")
	runCLI(t, awsCLI("s3api", "get-object", "--bucket", bucket, "--key", crlKey, crlPath))
	der, err := os.ReadFile(crlPath)
	require.NoError(t, err)
	crl, err := x509.ParseRevocationList(der)
	require.NoError(t, err)
	require.Len(t, crl.RevokedCertificateEntries, 1)
	assert.Equal(t, 0, crl.RevokedCertificateEntries[0].SerialNumber.Cmp(leaf.SerialNumber))
}
