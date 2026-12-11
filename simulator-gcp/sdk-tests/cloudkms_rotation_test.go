package gcp_sdk_test

import (
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
	"time"

	"cloud.google.com/go/kms/apiv1/kmspb"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/cloudkms/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// kmsAwaitPrimary polls the key's primary: Cloud KMS offers no wait on an
// automatic rotation.
func kmsAwaitPrimary(t *testing.T, svc *cloudkms.Service, keyName, wantVersion string) *cloudkms.CryptoKey {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		key, err := svc.Projects.Locations.KeyRings.CryptoKeys.Get(keyName).Do()
		require.NoError(t, err)
		if key.Primary != nil && key.Primary.Name == keyName+"/cryptoKeyVersions/"+wantVersion {
			return key
		}
		if time.Now().After(deadline) {
			t.Fatalf("CryptoKey %s never made version %s primary: %+v", keyName, wantVersion, key.Primary)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func TestCloudKMSAutomaticRotationSDK(t *testing.T) {
	t.Parallel()
	svc := kmsService(t)
	_, ringName := kmsNewRing(t, svc, "sdk-ring-rotation")
	keys := svc.Projects.Locations.KeyRings.CryptoKeys

	next := time.Now().UTC().Add(2 * time.Second).Truncate(time.Second)
	keyName := ringName + "/cryptoKeys/rotating"
	created, err := keys.Create(ringName, &cloudkms.CryptoKey{
		Purpose:          "ENCRYPT_DECRYPT",
		RotationPeriod:   "86400s",
		NextRotationTime: next.Format(time.RFC3339),
	}).CryptoKeyId("rotating").Do()
	require.NoError(t, err)
	require.Equal(t, keyName+"/cryptoKeyVersions/1", created.Primary.Name)

	plaintext := []byte("sealed under the first version")
	sealed, err := keys.Encrypt(keyName, &cloudkms.EncryptRequest{Plaintext: base64.StdEncoding.EncodeToString(plaintext)}).Do()
	require.NoError(t, err)

	rotated := kmsAwaitPrimary(t, svc, keyName, "2")
	require.Equal(t, "86400s", rotated.RotationPeriod)
	advanced, err := time.Parse(time.RFC3339, rotated.NextRotationTime)
	require.NoError(t, err)
	require.True(t, advanced.Equal(next.Add(24*time.Hour)), "nextRotationTime advances by rotationPeriod: %s", rotated.NextRotationTime)

	resealed, err := keys.Encrypt(keyName, &cloudkms.EncryptRequest{Plaintext: base64.StdEncoding.EncodeToString(plaintext)}).Do()
	require.NoError(t, err)
	require.Equal(t, keyName+"/cryptoKeyVersions/2", resealed.Name)
	for _, ciphertext := range []string{sealed.Ciphertext, resealed.Ciphertext} {
		opened, err := keys.Decrypt(keyName, &cloudkms.DecryptRequest{Ciphertext: ciphertext}).Do()
		require.NoError(t, err)
		got, err := base64.StdEncoding.DecodeString(opened.Plaintext)
		require.NoError(t, err)
		require.Equal(t, plaintext, got)
	}

	// A manual rotation leaves nextRotationTime where it was.
	manual, err := keys.CryptoKeyVersions.Create(keyName, &cloudkms.CryptoKeyVersion{}).Do()
	require.NoError(t, err)
	require.Equal(t, keyName+"/cryptoKeyVersions/3", manual.Name)
	_, err = keys.UpdatePrimaryVersion(keyName, &cloudkms.UpdateCryptoKeyPrimaryVersionRequest{CryptoKeyVersionId: "3"}).Do()
	require.NoError(t, err)
	got, err := keys.Get(keyName).Do()
	require.NoError(t, err)
	require.Equal(t, rotated.NextRotationTime, got.NextRotationTime)
}

func TestCloudKMSRotationScheduleRefusalsSDK(t *testing.T) {
	t.Parallel()
	svc := kmsService(t)
	_, ringName := kmsNewRing(t, svc, "sdk-ring-rotation-refusals")
	keys := svc.Projects.Locations.KeyRings.CryptoKeys
	next := time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339)

	_, err := keys.Create(ringName, &cloudkms.CryptoKey{
		Purpose: "ENCRYPT_DECRYPT", RotationPeriod: "3600s", NextRotationTime: next,
	}).CryptoKeyId("too-short").Do()
	requireKMSErrorCode(t, err, http.StatusBadRequest)

	_, err = keys.Create(ringName, &cloudkms.CryptoKey{
		Purpose: "ENCRYPT_DECRYPT", RotationPeriod: "86400s",
	}).CryptoKeyId("no-next-time").Do()
	requireKMSErrorCode(t, err, http.StatusBadRequest)

	_, err = keys.Create(ringName, &cloudkms.CryptoKey{
		Purpose:          "ASYMMETRIC_SIGN",
		VersionTemplate:  &cloudkms.CryptoKeyVersionTemplate{Algorithm: "EC_SIGN_P256_SHA256"},
		NextRotationTime: next,
	}).CryptoKeyId("signing").Do()
	requireKMSErrorCode(t, err, http.StatusBadRequest)

	_, err = keys.Create(ringName, &cloudkms.CryptoKey{Purpose: "ENCRYPT_DECRYPT"}).CryptoKeyId("unscheduled").Do()
	require.NoError(t, err)
	_, err = keys.Patch(ringName+"/cryptoKeys/unscheduled", &cloudkms.CryptoKey{
		RotationPeriod: "86400s",
	}).UpdateMask("rotationPeriod").Do()
	requireKMSErrorCode(t, err, http.StatusBadRequest)
}

func TestCloudKMSImportOnlyKeySDK(t *testing.T) {
	t.Parallel()
	svc := kmsService(t)
	_, ringName := kmsNewRing(t, svc, "sdk-ring-import-only")
	keys := svc.Projects.Locations.KeyRings.CryptoKeys
	template := &cloudkms.CryptoKeyVersionTemplate{Algorithm: "AES_256_GCM"}

	_, err := keys.Create(ringName, &cloudkms.CryptoKey{
		Purpose: "RAW_ENCRYPT_DECRYPT", ImportOnly: true, VersionTemplate: template,
	}).CryptoKeyId("generated-first").Do()
	requireKMSErrorCode(t, err, http.StatusBadRequest)

	keyName := ringName + "/cryptoKeys/imports-only"
	created, err := keys.Create(ringName, &cloudkms.CryptoKey{
		Purpose: "RAW_ENCRYPT_DECRYPT", ImportOnly: true, VersionTemplate: template,
	}).CryptoKeyId("imports-only").SkipInitialVersionCreation(true).Do()
	require.NoError(t, err)
	require.True(t, created.ImportOnly)

	_, err = keys.CryptoKeyVersions.Create(keyName, &cloudkms.CryptoKeyVersion{}).Do()
	requireKMSErrorCode(t, err, http.StatusBadRequest)

	_, err = keys.Patch(keyName, &cloudkms.CryptoKey{ImportOnly: false}).UpdateMask("importOnly").Do()
	requireKMSErrorCode(t, err, http.StatusBadRequest)

	job, err := svc.Projects.Locations.KeyRings.ImportJobs.Create(ringName, &cloudkms.ImportJob{
		ImportMethod: "RSA_OAEP_3072_SHA256", ProtectionLevel: "SOFTWARE",
	}).ImportJobId("import-only-job").Do()
	require.NoError(t, err)
	imported, err := keys.CryptoKeyVersions.Import(keyName, &cloudkms.ImportCryptoKeyVersionRequest{
		Algorithm:  "AES_256_GCM",
		ImportJob:  job.Name,
		WrappedKey: base64.StdEncoding.EncodeToString(kmsWrapForImportJob(t, job.PublicKey.Pem, kmsRandomBytes(t, 32))),
	}).Do()
	require.NoError(t, err)
	require.Equal(t, keyName+"/cryptoKeyVersions/1", imported.Name)

	got, err := keys.Get(keyName).Do()
	require.NoError(t, err)
	require.True(t, got.ImportOnly)
}

func TestCloudKMS_GRPC_ImportOnlyKeyAndRotationSchedule(t *testing.T) {
	t.Parallel()
	c := newKMSGRPCClient(t)
	ringName := kmsKeyRingForTest(t, c, "grpc-import-only")

	_, err := c.CreateCryptoKey(ctx, &kmspb.CreateCryptoKeyRequest{
		Parent:      ringName,
		CryptoKeyId: "generated-first",
		CryptoKey:   &kmspb.CryptoKey{Purpose: kmspb.CryptoKey_ENCRYPT_DECRYPT, ImportOnly: true},
	})
	require.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)

	key, err := c.CreateCryptoKey(ctx, &kmspb.CreateCryptoKeyRequest{
		Parent:                     ringName,
		CryptoKeyId:                "imports-only",
		SkipInitialVersionCreation: true,
		CryptoKey:                  &kmspb.CryptoKey{Purpose: kmspb.CryptoKey_ENCRYPT_DECRYPT, ImportOnly: true},
	})
	require.NoError(t, err)
	require.True(t, key.GetImportOnly())

	_, err = c.CreateCryptoKeyVersion(ctx, &kmspb.CreateCryptoKeyVersionRequest{Parent: key.GetName()})
	require.Equal(t, codes.FailedPrecondition, status.Code(err), "%v", err)

	_, err = c.UpdateCryptoKey(ctx, &kmspb.UpdateCryptoKeyRequest{
		CryptoKey: &kmspb.CryptoKey{
			Name:             key.GetName(),
			RotationSchedule: &kmspb.CryptoKey_RotationPeriod{RotationPeriod: durationpb.New(24 * time.Hour)},
			NextRotationTime: timestamppb.New(time.Now().Add(time.Hour)),
		},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"rotation_period", "next_rotation_time"}},
	})
	require.Equal(t, codes.InvalidArgument, status.Code(err), "%v", err)

	scheduled, err := c.CreateCryptoKey(ctx, &kmspb.CreateCryptoKeyRequest{
		Parent:      ringName,
		CryptoKeyId: "scheduled",
		CryptoKey: &kmspb.CryptoKey{
			Purpose:          kmspb.CryptoKey_ENCRYPT_DECRYPT,
			RotationSchedule: &kmspb.CryptoKey_RotationPeriod{RotationPeriod: durationpb.New(30 * 24 * time.Hour)},
			NextRotationTime: timestamppb.New(time.Now().Add(time.Hour)),
		},
	})
	require.NoError(t, err)
	require.Equal(t, int64(30*24*3600), scheduled.GetRotationPeriod().GetSeconds())
	require.True(t, strings.HasSuffix(scheduled.GetPrimary().GetName(), "/cryptoKeyVersions/1"))
}
