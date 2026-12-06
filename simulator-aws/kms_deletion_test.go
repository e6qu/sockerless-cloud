package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/bg"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
	"github.com/stretchr/testify/require"
)

func resetKMSDeletionStores(t *testing.T) {
	t.Helper()
	bg.Await()
	kmsKeys = sim.MakeStore[KMSKey](nil, "kms_keys")
	kmsAliases = sim.MakeStore[string](nil, "kms_aliases")
	kmsAliasNames = sim.MakeStore[string](nil, "kms_alias_names")
	kmsGrants = sim.MakeStore[KMSGrant](nil, "kms_grants")
	kmsImportTokens = sim.MakeStore[kmsImportParams](nil, "kms_import_tokens")
	kmsKeyMaterial = sim.MakeStore[[]byte](nil, "kms_key_material")
	kmsAsymmetricKeyMaterial = sim.MakeStore[KMSKeyMaterial](nil, "kms_asymmetric_key_material")
	iamResourcePolicies = sim.MakeStore[IAMResourcePolicy](nil, "iam_resource_policies")
	kmsDeletions = deadline.New(sim.MakeStore[deadline.Entry](nil, "kms_key_deletions"), kmsSettleKeyDeletion)
}

func callJSONHandler(t *testing.T, handler http.HandlerFunc, body string) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	handler(rec, httptest.NewRequest(http.MethodPost, "/", strings.NewReader(body)))
	var out map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out), rec.Body.String())
	return rec.Code, out
}

func putKMSTestKey(keyId string) {
	kmsKeys.Put(keyId, KMSKey{KeyId: keyId, Arn: kmsKeyArn(keyId), KeyState: "Enabled",
		KeyUsage: "ENCRYPT_DECRYPT", Spec: "SYMMETRIC_DEFAULT", KeyManager: "CUSTOMER", Origin: "AWS_KMS"})
	kmsKeyMaterial.Put(keyId, make([]byte, 32))
	iamPutResourcePolicy(kmsKeyPolicyArn(keyId), kmsDefaultKeyPolicyJSON())
}

// ScheduleKeyDeletion keeps the key PendingDeletion until its DeletionDate, and
// then AWS KMS deletes it with its key material and the aliases that refer to it.
func TestKMSKeyIsDeletedWhenItsWaitingPeriodEnds(t *testing.T) {
	resetKMSDeletionStores(t)
	putKMSTestKey("doomed")
	putKMSTestKey("kept")
	kmsAliases.Put("alias/doomed", "doomed")
	kmsAliasNames.Put("alias/doomed", "alias/doomed")
	kmsGrants.Put("g1", KMSGrant{GrantId: "g1", KeyId: "doomed"})

	requested := time.Now()
	code, resp := callJSONHandler(t, handleKMSScheduleKeyDeletion, `{"KeyId":"doomed","PendingWindowInDays":7}`)
	require.Equal(t, http.StatusOK, code, resp)
	require.Equal(t, "PendingDeletion", resp["KeyState"])
	require.Equal(t, kmsKeyArn("doomed"), resp["KeyId"])
	require.EqualValues(t, 7, resp["PendingWindowInDays"])
	deletionDate := time.Unix(int64(resp["DeletionDate"].(float64)), 0)
	require.WithinDuration(t, requested.AddDate(0, 0, 7), deletionDate, 2*time.Second)

	key, _ := kmsKeys.Get("doomed")
	require.Equal(t, resp["DeletionDate"], kmsKeyMetadata(key)["DeletionDate"])
	code, resp = callJSONHandler(t, handleKMSEnableKey, `{"KeyId":"doomed"}`)
	require.Equal(t, http.StatusBadRequest, code)
	require.Contains(t, resp["__type"], "KMSInvalidStateException")
	require.NotNil(t, kmsKeyStateError("doomed", key), "a key pending deletion serves no cryptographic operation")

	kmsDeletions.Settle(deletionDate.Add(-time.Second))
	_, ok := kmsKeys.Get("doomed")
	require.True(t, ok, "the key outlives its waiting period by no less than its full length")

	kmsDeletions.Settle(deletionDate)
	_, ok = kmsKeys.Get("doomed")
	require.False(t, ok, "the key is deleted once its waiting period ends")
	_, ok = kmsAliases.Get("alias/doomed")
	require.False(t, ok, "its aliases go with it")
	_, ok = kmsGrants.Get("g1")
	require.False(t, ok)
	_, ok = kmsKeyMaterial.Get("doomed")
	require.False(t, ok)
	_, ok = kmsKeys.Get("kept")
	require.True(t, ok)
}

func TestKMSCancelledDeletionNeverSettles(t *testing.T) {
	resetKMSDeletionStores(t)
	putKMSTestKey("spared")
	code, _ := callJSONHandler(t, handleKMSScheduleKeyDeletion, `{"KeyId":"spared"}`)
	require.Equal(t, http.StatusOK, code)
	due, ok := kmsDeletions.Due("spared")
	require.True(t, ok)
	require.WithinDuration(t, time.Now().AddDate(0, 0, 30), due, 2*time.Second, "the waiting period defaults to 30 days")

	code, resp := callJSONHandler(t, handleKMSCancelKeyDeletion, `{"KeyId":"spared"}`)
	require.Equal(t, http.StatusOK, code, resp)
	key, _ := kmsKeys.Get("spared")
	require.Equal(t, "Disabled", key.KeyState)
	require.NotContains(t, kmsKeyMetadata(key), "DeletionDate")

	kmsDeletions.Settle(due.AddDate(1, 0, 0))
	_, ok = kmsKeys.Get("spared")
	require.True(t, ok)
	code, resp = callJSONHandler(t, handleKMSCancelKeyDeletion, `{"KeyId":"spared"}`)
	require.Equal(t, http.StatusBadRequest, code)
	require.Contains(t, resp["__type"], "KMSInvalidStateException")
}

func TestKMSScheduleKeyDeletionHoldsTheWindowToSevenThroughThirtyDays(t *testing.T) {
	resetKMSDeletionStores(t)
	putKMSTestKey("k")
	for _, days := range []string{"6", "31"} {
		code, resp := callJSONHandler(t, handleKMSScheduleKeyDeletion, `{"KeyId":"k","PendingWindowInDays":`+days+`}`)
		require.Equal(t, http.StatusBadRequest, code)
		require.Contains(t, resp["__type"], "ValidationException")
	}
	key, _ := kmsKeys.Get("k")
	require.Equal(t, "Enabled", key.KeyState)
}

// A multi-Region primary with replicas waits in PendingReplicaDeletion, with no
// DeletionDate, until its last replica is deleted.
func TestKMSPrimaryWithReplicasWaitsForThem(t *testing.T) {
	resetKMSDeletionStores(t)
	kmsKeys.Put("mrk-1", KMSKey{KeyId: "mrk-1", Arn: kmsKeyArn("mrk-1"), KeyState: "Enabled",
		KeyUsage: "ENCRYPT_DECRYPT", Spec: "SYMMETRIC_DEFAULT", MultiRegion: true, Replicas: []string{"eu-west-1"}})
	code, resp := callJSONHandler(t, handleKMSScheduleKeyDeletion, `{"KeyId":"mrk-1","PendingWindowInDays":10}`)
	require.Equal(t, http.StatusOK, code, resp)
	require.Equal(t, "PendingReplicaDeletion", resp["KeyState"])
	require.NotContains(t, resp, "DeletionDate")
	key, _ := kmsKeys.Get("mrk-1")
	md := kmsKeyMetadata(key)
	require.EqualValues(t, 10, md["PendingDeletionWindowInDays"])
	require.NotContains(t, md, "DeletionDate")
	_, scheduled := kmsDeletions.Due("mrk-1")
	require.False(t, scheduled)
}
