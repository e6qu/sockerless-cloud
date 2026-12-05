package azure_sdk_test

import (
	"testing"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/security/keyvault/azsecrets"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestKeyVault_State_FullVersionChain locks the versioning
// invariant: PUT appends a new version per call; ListSecretProperties
// returns the canonical paged SecretListResult with one item per
// version (NOT a single SecretBundle envelope); a version-specific
// GET reads the exact bytes that PUT wrote.
//
// Pre-fix the sim stored one row per name (PUT overwrote); ListVersions
// returned the wrong envelope shape; SDK paged iterators returned zero
// items.
func TestKeyVault_State_FullVersionChain(t *testing.T) {
	t.Parallel()
	rg := "kv-state-versions-rg"
	vault := uniquename.Alnum("kvversions")
	createKVViaARM(t, rg, vault)

	c, err := azsecrets.NewClient(kvVaultURL(vault), &clientCredential{},
		&azsecrets.ClientOptions{
			ClientOptions:                        kvClientOptions(),
			DisableChallengeResourceVerification: true,
		})
	require.NoError(t, err)

	// PUT 3 versions. Each call should append, not overwrite.
	values := []string{"v1", "v2", "v3"}
	versionIDs := make([]string, 0, len(values))
	for _, v := range values {
		out, err := c.SetSecret(ctx, "chain", azsecrets.SetSecretParameters{Value: stringPtr(v)}, nil)
		require.NoError(t, err)
		require.NotNil(t, out.ID)
		versionIDs = append(versionIDs, out.ID.Version())
	}

	// Versions must be distinct UUIDs.
	require.Len(t, versionIDs, 3)
	assert.NotEqual(t, versionIDs[0], versionIDs[1])
	assert.NotEqual(t, versionIDs[1], versionIDs[2])

	// Latest GET returns the last-written value.
	latest, err := c.GetSecret(ctx, "chain", "", nil)
	require.NoError(t, err)
	require.NotNil(t, latest.Value)
	assert.Equal(t, "v3", *latest.Value, "GET without version must return latest")

	// Version-specific GET returns the exact bytes.
	for i, version := range versionIDs {
		got, err := c.GetSecret(ctx, "chain", version, nil)
		require.NoError(t, err, "version-specific GET must succeed for %s", version)
		require.NotNil(t, got.Value)
		assert.Equal(t, values[i], *got.Value,
			"version %s must return original PUT value %q", version, values[i])
	}

	// Paged iterator over versions returns all 3 (load-bearing test:
	// uses NewListSecretPropertiesVersionsPager, not auto-unwrap).
	pager := c.NewListSecretPropertiesVersionsPager("chain", nil)
	var seen []string
	for pager.More() {
		page, err := pager.NextPage(ctx)
		require.NoError(t, err, "paged iterator must succeed (regression guard)")
		for _, item := range page.Value {
			require.NotNil(t, item.ID)
			seen = append(seen, item.ID.Version())
		}
	}
	assert.ElementsMatch(t, versionIDs, seen,
		"paged List must surface all PUT versions")
}

// TestKeyVault_State_VersionListOrder locks the ordering
// invariant: ListSecretPropertiesVersions must return versions oldest-first
// (creation order), not ordered by the random version UUID. In the sim,
// SetSecret calls in rapid succession share an identical second-precision
// Created timestamp, so ordering must come from preserved creation order
// (a stable sort over the append-ordered version slice), giving deterministic
// oldest-first results.
func TestKeyVault_State_VersionListOrder(t *testing.T) {
	t.Parallel()
	rg := "kv-state-order-rg"
	vault := uniquename.Alnum("kvorder")
	createKVViaARM(t, rg, vault)

	c, err := azsecrets.NewClient(kvVaultURL(vault), &clientCredential{},
		&azsecrets.ClientOptions{
			ClientOptions:                        kvClientOptions(),
			DisableChallengeResourceVerification: true,
		})
	require.NoError(t, err)

	// Write three versions in sequence; record the order they were created.
	values := []string{"first", "second", "third"}
	var created []string
	for _, val := range values {
		resp, setErr := c.SetSecret(ctx, "ordered-secret",
			azsecrets.SetSecretParameters{Value: stringPtr(val)}, nil)
		require.NoError(t, setErr)
		created = append(created, resp.ID.Version())
	}

	// List versions — must come back in creation order (oldest first),
	// independent of the random UUID lexicographic order.
	pager := c.NewListSecretPropertiesVersionsPager("ordered-secret", nil)
	var listed []string
	for pager.More() {
		page, pageErr := pager.NextPage(ctx)
		require.NoError(t, pageErr)
		for _, item := range page.Value {
			require.NotNil(t, item.ID)
			listed = append(listed, item.ID.Version())
		}
	}
	require.Len(t, listed, 3)
	assert.Equal(t, created, listed,
		"ListSecretPropertiesVersions must return versions in creation order (oldest first)")

	// GetSecret (no version) must return the most recently written value.
	got, err := c.GetSecret(ctx, "ordered-secret", "", nil)
	require.NoError(t, err)
	require.NotNil(t, got.Value)
	assert.Equal(t, "third", *got.Value,
		"GetSecret must return the most recently written version")
}

// TestKeyVault_State_SoftDeleteRoundTrip locks the soft-
// delete state machine: active → deleted → recovered → deleted →
// purged. Each transition must be observable via the SDK's canonical
// methods (DeleteSecret / GetDeletedSecret / RecoverDeletedSecret /
// PurgeDeletedSecret) and the response shape must include the
// RecoveryId / ScheduledPurgeDate fields the state-machine-completeness
// skill mandates.
func TestKeyVault_State_SoftDeleteRoundTrip(t *testing.T) {
	t.Parallel()
	rg := "kv-state-softdel-rg"
	vault := uniquename.Alnum("kvsoftdel")
	createKVViaARM(t, rg, vault)

	c, err := azsecrets.NewClient(kvVaultURL(vault), &clientCredential{},
		&azsecrets.ClientOptions{
			ClientOptions:                        kvClientOptions(),
			DisableChallengeResourceVerification: true,
		})
	require.NoError(t, err)

	// active.
	_, err = c.SetSecret(ctx, "doomed", azsecrets.SetSecretParameters{Value: stringPtr("alive")}, nil)
	require.NoError(t, err)

	// active → deleted. DeleteSecret returns DeletedSecretBundle with
	// RecoveryId + ScheduledPurgeDate set.
	delResp, err := c.DeleteSecret(ctx, "doomed", nil)
	require.NoError(t, err)
	require.NotNil(t, delResp.RecoveryID, "RecoveryID must be set on soft-delete")
	require.NotNil(t, delResp.ScheduledPurgeDate, "ScheduledPurgeDate must be set")

	// GET via /secrets/{name} now 404s.
	_, err = c.GetSecret(ctx, "doomed", "", nil)
	require.Error(t, err, "GetSecret on soft-deleted secret must 404")

	// GET via /deletedsecrets/{name} reads the deleted bundle.
	delGot, err := c.GetDeletedSecret(ctx, "doomed", nil)
	require.NoError(t, err)
	require.NotNil(t, delGot.RecoveryID)
	assert.Equal(t, "alive", *delGot.Value,
		"DeletedSecret retains the latest version's value while in soft-delete")

	// deleted → active.
	recResp, err := c.RecoverDeletedSecret(ctx, "doomed", nil)
	require.NoError(t, err)
	require.NotNil(t, recResp.Value)
	assert.Equal(t, "alive", *recResp.Value)

	// GET via /secrets/{name} succeeds again.
	got, err := c.GetSecret(ctx, "doomed", "", nil)
	require.NoError(t, err)
	require.NotNil(t, got.Value)
	assert.Equal(t, "alive", *got.Value)

	// Delete again then PURGE (final transition; row removed).
	_, err = c.DeleteSecret(ctx, "doomed", nil)
	require.NoError(t, err)
	_, err = c.PurgeDeletedSecret(ctx, "doomed", nil)
	require.NoError(t, err)

	// GET via /deletedsecrets/{name} now 404s — purged.
	_, err = c.GetDeletedSecret(ctx, "doomed", nil)
	require.Error(t, err, "GetDeletedSecret after Purge must 404")
}

// A deleted secret's ScheduledPurgeDate falls the vault's
// softDeleteRetentionInDays after its DeletedDate.
func TestKeyVault_State_ScheduledPurgeDateHonoursVaultRetention(t *testing.T) {
	t.Parallel()
	rg := "kv-state-retention-rg"
	vault := uniquename.Alnum("kvretention")
	createKVViaARMWith(t, rg, vault, map[string]any{"softDeleteRetentionInDays": 7})

	c, err := azsecrets.NewClient(kvVaultURL(vault), &clientCredential{},
		&azsecrets.ClientOptions{
			ClientOptions:                        kvClientOptions(),
			DisableChallengeResourceVerification: true,
		})
	require.NoError(t, err)
	_, err = c.SetSecret(ctx, "short-lived", azsecrets.SetSecretParameters{Value: stringPtr("v")}, nil)
	require.NoError(t, err)

	del, err := c.DeleteSecret(ctx, "short-lived", nil)
	require.NoError(t, err)
	require.NotNil(t, del.DeletedDate)
	require.NotNil(t, del.ScheduledPurgeDate)
	assert.Equal(t, del.DeletedDate.AddDate(0, 0, 7), *del.ScheduledPurgeDate)

	got, err := c.GetDeletedSecret(ctx, "short-lived", nil)
	require.NoError(t, err)
	require.NotNil(t, got.ScheduledPurgeDate)
	assert.WithinDuration(t, time.Now().AddDate(0, 0, 7), *got.ScheduledPurgeDate, time.Minute)
}
