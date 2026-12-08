package aws_sdk_test

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/acmpca"
	pcatypes "github.com/aws/aws-sdk-go-v2/service/acmpca/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// privateCAAllowBucketWrites gives the bucket the policy AWS Private CA needs
// to write into it on behalf of the CA: Put permission for the service
// principal acm-pca.amazonaws.com, scoped to the CA by aws:SourceArn.
func privateCAAllowBucketWrites(t *testing.T, bucket, caArn string) {
	t.Helper()
	_, err := s3Client().PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{Bucket: aws.String(bucket), Policy: aws.String(`{
		"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"acm-pca.amazonaws.com"},
		"Action":["s3:PutObject","s3:PutObjectAcl","s3:GetBucketAcl","s3:GetBucketLocation"],
		"Resource":["arn:aws:s3:::` + bucket + `","arn:aws:s3:::` + bucket + `/*"],
		"Condition":{"StringEquals":{"aws:SourceArn":"` + caArn + `"}}}]}`)})
	require.NoError(t, err)
}

// Configuring a CRL writes AWS Private CA's permission test object and the
// first, empty CRL to crl/<CA-ID>.crl in the bucket, the URI every
// certificate the CA issues names as its CRL Distribution Point; each
// revocation publishes it again. Every publication counts CRLGenerated; a
// bucket the CRL cannot be written to, missing or without a policy that lets
// AWS Private CA write, counts MisconfiguredCRLBucket while the configuration
// and the revocation stand.
func TestPrivateCA_CRLPublicationIsCountedInCloudWatch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, bucket, metric string
		createBucket, policy bool
	}{
		{"published", "sdk-private-ca-crl-published", "CRLGenerated", true, true},
		{"unauthorized", "sdk-private-ca-crl-no-policy", "MisconfiguredCRLBucket", true, false},
		{"misconfigured", "sdk-private-ca-crl-missing-bucket", "MisconfiguredCRLBucket", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := acmpcaClient()
			if tc.createBucket {
				_, err := s3Client().CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(tc.bucket)})
				require.NoError(t, err)
			}
			arn := activateRootPrivateCA(t, "sdk-crl-"+tc.name)
			if tc.policy {
				privateCAAllowBucketWrites(t, tc.bucket, arn)
			}
			start := time.Now().UTC().Add(-time.Minute)
			_, err := client.UpdateCertificateAuthority(ctx, &acmpca.UpdateCertificateAuthorityInput{
				CertificateAuthorityArn: aws.String(arn),
				RevocationConfiguration: &pcatypes.RevocationConfiguration{CrlConfiguration: &pcatypes.CrlConfiguration{
					Enabled: aws.Bool(true), S3BucketName: aws.String(tc.bucket), ExpirationInDays: aws.Int32(7),
					S3ObjectAcl: pcatypes.S3ObjectAclBucketOwnerFullControl,
				}},
			})
			require.NoError(t, err)
			crlKey := "crl/" + arn[strings.LastIndex(arn, "/")+1:] + ".crl"
			readCRL := func() *x509.RevocationList {
				object, err := s3Client().GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(tc.bucket), Key: aws.String(crlKey)})
				require.NoError(t, err)
				der, err := io.ReadAll(object.Body)
				require.NoError(t, object.Body.Close())
				require.NoError(t, err)
				crl, err := x509.ParseRevocationList(der)
				require.NoError(t, err)
				return crl
			}
			if tc.policy {
				_, err = s3Client().HeadObject(ctx, &s3.HeadObjectInput{
					Bucket: aws.String(tc.bucket), Key: aws.String("acm-pca-permission-test-key-private"),
				})
				require.NoError(t, err, "AWS Private CA tests its write permission when the CRL is configured")
				assert.Empty(t, readCRL().RevokedCertificateEntries, "the first CRL lists no revocation")
			}

			key, err := rsa.GenerateKey(rand.Reader, 2048)
			require.NoError(t, err)
			csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
				Subject: pkix.Name{CommonName: "crl-" + tc.name + ".private.example.com"},
			}, key)
			require.NoError(t, err)
			issued, err := client.IssueCertificate(ctx, &acmpca.IssueCertificateInput{
				CertificateAuthorityArn: aws.String(arn),
				Csr:                     pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: csrDER}),
				SigningAlgorithm:        pcatypes.SigningAlgorithmSha256withrsa,
				Validity:                &pcatypes.Validity{Type: pcatypes.ValidityPeriodTypeDays, Value: aws.Int64(30)},
			})
			require.NoError(t, err)
			material, err := client.GetCertificate(ctx, &acmpca.GetCertificateInput{
				CertificateAuthorityArn: aws.String(arn), CertificateArn: issued.CertificateArn,
			})
			require.NoError(t, err)
			leaf := parseCertificatePEM(t, aws.ToString(material.Certificate))
			assert.Equal(t, []string{"http://" + tc.bucket + ".s3.us-east-1.amazonaws.com/" + crlKey}, leaf.CRLDistributionPoints)

			_, err = client.RevokeCertificate(ctx, &acmpca.RevokeCertificateInput{
				CertificateAuthorityArn: aws.String(arn),
				CertificateSerial:       aws.String(leaf.SerialNumber.Text(16)),
				RevocationReason:        pcatypes.RevocationReasonKeyCompromise,
			})
			require.NoError(t, err, "a CRL the bucket cannot take does not fail the revocation")

			if tc.policy {
				crl := readCRL()
				require.Len(t, crl.RevokedCertificateEntries, 1)
				assert.Equal(t, 0, crl.RevokedCertificateEntries[0].SerialNumber.Cmp(leaf.SerialNumber))
			}

			stats, err := cloudwatchClient().GetMetricStatistics(ctx, &cloudwatch.GetMetricStatisticsInput{
				Namespace:  aws.String("AWS/ACMPrivateCA"),
				MetricName: aws.String(tc.metric),
				Dimensions: []cwtypes.Dimension{{Name: aws.String("PrivateCAArn"), Value: aws.String(arn)}},
				StartTime:  aws.Time(start),
				EndTime:    aws.Time(time.Now().UTC().Add(time.Minute)),
				Period:     aws.Int32(300),
				Statistics: []cwtypes.Statistic{cwtypes.StatisticSum},
			})
			require.NoError(t, err)
			var sum float64
			for _, point := range stats.Datapoints {
				sum += aws.ToFloat64(point.Sum)
			}
			assert.Equal(t, float64(2), sum, "one %s datapoint for the configuration and one for the revocation", tc.metric)
		})
	}
}
