package main

import (
	"net/http"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
	"github.com/stretchr/testify/require"
)

func resetSMDeletionStores(t *testing.T) {
	t.Helper()
	bg.Await()
	smSecrets = sim.MakeStore[SMSecret](nil, "sm_secrets")
	iamResourcePolicies = sim.MakeStore[IAMResourcePolicy](nil, "iam_resource_policies")
	smDeletions = deadline.New(sim.MakeStore[deadline.Entry](nil, "sm_secret_deletions"), smSettleDeletion)
	smRotations = deadline.New(sim.MakeStore[deadline.Entry](nil, "sm_secret_rotations"), smSettleScheduledRotation)
}

func putSMTestSecret(name string) {
	smSecrets.Put(smStoreKey(awsRegion(), name), SMSecret{Name: name, ARN: smArnForRegion(name, awsRegion())})
}

// A secret deleted with a recovery window survives until DeletionDate, and
// Secrets Manager deletes it then.
func TestSMSecretIsDeletedWhenItsRecoveryWindowEnds(t *testing.T) {
	resetSMDeletionStores(t)
	putSMTestSecret("doomed")
	requested := time.Now()
	code, resp := callJSONHandler(t, handleSMDeleteSecret, `{"SecretId":"doomed","RecoveryWindowInDays":7}`)
	require.Equal(t, http.StatusOK, code, resp)
	deletionDate := time.Unix(int64(resp["DeletionDate"].(float64)), 0)
	require.WithinDuration(t, requested.AddDate(0, 0, 7), deletionDate, 2*time.Second)

	smDeletions.Settle(deletionDate.Add(-time.Second))
	secret, ok := smSecrets.Get("doomed")
	require.True(t, ok)
	require.NotZero(t, secret.DeletedDate)

	smDeletions.Settle(deletionDate)
	_, ok = smSecrets.Get("doomed")
	require.False(t, ok, "the secret is deleted when its recovery window ends")
}

func TestSMRestoredSecretOutlivesItsWindow(t *testing.T) {
	resetSMDeletionStores(t)
	putSMTestSecret("spared")
	code, _ := callJSONHandler(t, handleSMDeleteSecret, `{"SecretId":"spared"}`)
	require.Equal(t, http.StatusOK, code)
	due, ok := smDeletions.Due("spared")
	require.True(t, ok)
	require.WithinDuration(t, time.Now().AddDate(0, 0, 30), due, 2*time.Second, "the recovery window defaults to 30 days")

	code, _ = callJSONHandler(t, handleSMRestoreSecret, `{"SecretId":"spared"}`)
	require.Equal(t, http.StatusOK, code)
	smDeletions.Settle(due.AddDate(1, 0, 0))
	secret, ok := smSecrets.Get("spared")
	require.True(t, ok)
	require.Zero(t, secret.DeletedDate)
}

func TestSMDeleteSecretRefusesAnInvalidRecoveryWindow(t *testing.T) {
	resetSMDeletionStores(t)
	putSMTestSecret("s")
	for _, body := range []string{
		`{"SecretId":"s","RecoveryWindowInDays":6}`,
		`{"SecretId":"s","RecoveryWindowInDays":31}`,
		`{"SecretId":"s","RecoveryWindowInDays":7,"ForceDeleteWithoutRecovery":true}`,
	} {
		code, resp := callJSONHandler(t, handleSMDeleteSecret, body)
		require.Equal(t, http.StatusBadRequest, code, body)
		require.Contains(t, resp["__type"], "InvalidParameterException", body)
	}
	secret, ok := smSecrets.Get("s")
	require.True(t, ok)
	require.Zero(t, secret.DeletedDate)
}
