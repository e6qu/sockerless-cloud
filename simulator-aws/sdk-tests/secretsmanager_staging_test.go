package aws_sdk_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	types "github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"
	"github.com/aws/smithy-go"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func smStages(t *testing.T, c *secretsmanager.Client, name string) map[string][]string {
	t.Helper()
	out, err := c.DescribeSecret(ctx, &secretsmanager.DescribeSecretInput{SecretId: aws.String(name)})
	require.NoError(t, err)
	return out.VersionIdsToStages
}

func smErrorCode(t *testing.T, err error) string {
	t.Helper()
	var apiErr smithy.APIError
	require.ErrorAs(t, err, &apiErr)
	return apiErr.ErrorCode()
}

// TestSecretsManager_ClientRequestTokenNamesTheVersion expects the
// ClientRequestToken to become the version's VersionId, a retry with the same
// token and data to be ignored, and a retry with other data to be refused.
func TestSecretsManager_ClientRequestTokenNamesTheVersion(t *testing.T) {
	t.Parallel()
	c := smClient()
	name := uniquename.New("sm-token")
	first := "11111111-1111-4111-8111-111111111111"

	created, err := c.CreateSecret(ctx, &secretsmanager.CreateSecretInput{
		Name: aws.String(name), SecretString: aws.String("v1"), ClientRequestToken: aws.String(first),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.DeleteSecret(ctx, &secretsmanager.DeleteSecretInput{
			SecretId: aws.String(name), ForceDeleteWithoutRecovery: aws.Bool(true),
		})
	})
	assert.Equal(t, first, aws.ToString(created.VersionId))

	again, err := c.CreateSecret(ctx, &secretsmanager.CreateSecretInput{
		Name: aws.String(name), SecretString: aws.String("v1"), ClientRequestToken: aws.String(first),
	})
	require.NoError(t, err, "a retried CreateSecret with the same token and value is ignored")
	assert.Equal(t, first, aws.ToString(again.VersionId))

	_, err = c.CreateSecret(ctx, &secretsmanager.CreateSecretInput{
		Name: aws.String(name), SecretString: aws.String("other"), ClientRequestToken: aws.String(first),
	})
	assert.Equal(t, "ResourceExistsException", smErrorCode(t, err))

	second := "22222222-2222-4222-8222-222222222222"
	put, err := c.PutSecretValue(ctx, &secretsmanager.PutSecretValueInput{
		SecretId: aws.String(name), SecretString: aws.String("v2"), ClientRequestToken: aws.String(second),
	})
	require.NoError(t, err)
	assert.Equal(t, second, aws.ToString(put.VersionId))
	assert.Equal(t, []string{"AWSCURRENT"}, put.VersionStages)

	retried, err := c.PutSecretValue(ctx, &secretsmanager.PutSecretValueInput{
		SecretId: aws.String(name), SecretString: aws.String("v2"), ClientRequestToken: aws.String(second),
	})
	require.NoError(t, err)
	assert.Equal(t, second, aws.ToString(retried.VersionId))

	_, err = c.PutSecretValue(ctx, &secretsmanager.PutSecretValueInput{
		SecretId: aws.String(name), SecretString: aws.String("changed"), ClientRequestToken: aws.String(second),
	})
	assert.Equal(t, "ResourceExistsException", smErrorCode(t, err))

	_, err = c.UpdateSecret(ctx, &secretsmanager.UpdateSecretInput{
		SecretId: aws.String(name), SecretString: aws.String("v2"), ClientRequestToken: aws.String(first),
	})
	assert.Equal(t, "ResourceExistsException", smErrorCode(t, err),
		"UpdateSecret cannot reuse the token of an existing version")

	versions, err := c.ListSecretVersionIds(ctx, &secretsmanager.ListSecretVersionIdsInput{
		SecretId: aws.String(name), IncludeDeprecated: aws.Bool(true),
	})
	require.NoError(t, err)
	assert.Len(t, versions.Versions, 2, "the retries created no versions")
	assert.Equal(t, map[string][]string{first: {"AWSPREVIOUS"}, second: {"AWSCURRENT"}}, smStages(t, c, name))
}

// TestSecretsManager_PendingVersionAndStageMoves follows the staging labels a
// rotation moves: a version stored under AWSPENDING leaves AWSCURRENT where it
// is, moving AWSCURRENT onto it carries AWSPREVIOUS to the version AWSCURRENT
// left, and a label held by another version moves only when the request names
// that version in RemoveFromVersionId.
func TestSecretsManager_PendingVersionAndStageMoves(t *testing.T) {
	t.Parallel()
	c := smClient()
	name := uniquename.New("sm-pending")
	smCreate(t, c, name, "old")
	current, err := c.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: aws.String(name)})
	require.NoError(t, err)
	oldID := aws.ToString(current.VersionId)

	pending, err := c.PutSecretValue(ctx, &secretsmanager.PutSecretValueInput{
		SecretId: aws.String(name), SecretString: aws.String("new"),
		VersionStages: []string{"AWSPENDING"},
	})
	require.NoError(t, err)
	newID := aws.ToString(pending.VersionId)
	assert.Equal(t, []string{"AWSPENDING"}, pending.VersionStages)

	value, err := c.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: aws.String(name)})
	require.NoError(t, err)
	assert.Equal(t, "old", aws.ToString(value.SecretString), "AWSPENDING leaves AWSCURRENT in place")
	value, err = c.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{
		SecretId: aws.String(name), VersionStage: aws.String("AWSPENDING"),
	})
	require.NoError(t, err)
	assert.Equal(t, "new", aws.ToString(value.SecretString))

	_, err = c.UpdateSecretVersionStage(ctx, &secretsmanager.UpdateSecretVersionStageInput{
		SecretId: aws.String(name), VersionStage: aws.String("AWSCURRENT"), MoveToVersionId: aws.String(newID),
	})
	assert.Equal(t, "InvalidParameterException", smErrorCode(t, err),
		"AWSCURRENT is attached to another version, which RemoveFromVersionId must name")

	_, err = c.UpdateSecretVersionStage(ctx, &secretsmanager.UpdateSecretVersionStageInput{
		SecretId: aws.String(name), VersionStage: aws.String("AWSCURRENT"),
		MoveToVersionId: aws.String(newID), RemoveFromVersionId: aws.String(oldID),
	})
	require.NoError(t, err)
	_, err = c.UpdateSecretVersionStage(ctx, &secretsmanager.UpdateSecretVersionStageInput{
		SecretId: aws.String(name), VersionStage: aws.String("AWSPENDING"), RemoveFromVersionId: aws.String(newID),
	})
	require.NoError(t, err)

	assert.Equal(t, map[string][]string{oldID: {"AWSPREVIOUS"}, newID: {"AWSCURRENT"}}, smStages(t, c, name))
	value, err = c.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: aws.String(name)})
	require.NoError(t, err)
	assert.Equal(t, "new", aws.ToString(value.SecretString))
	assert.Equal(t, newID, aws.ToString(value.VersionId))
}

// TestSecretsManager_SecretWithoutAValueHasNoVersion expects a secret created
// without SecretString or SecretBinary to hold no version until a value is
// put, and its first version to be AWSCURRENT whatever labels the put names.
func TestSecretsManager_SecretWithoutAValueHasNoVersion(t *testing.T) {
	t.Parallel()
	c := smClient()
	name := uniquename.New("sm-empty")
	created, err := c.CreateSecret(ctx, &secretsmanager.CreateSecretInput{Name: aws.String(name)})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.DeleteSecret(ctx, &secretsmanager.DeleteSecretInput{
			SecretId: aws.String(name), ForceDeleteWithoutRecovery: aws.Bool(true),
		})
	})
	assert.Nil(t, created.VersionId)
	assert.Empty(t, smStages(t, c, name))

	_, err = c.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: aws.String(name)})
	var notFound *types.ResourceNotFoundException
	require.ErrorAs(t, err, &notFound)

	put, err := c.PutSecretValue(ctx, &secretsmanager.PutSecretValueInput{
		SecretId: aws.String(name), SecretString: aws.String("first"),
		VersionStages: []string{"AWSPENDING"},
	})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"AWSPENDING", "AWSCURRENT"}, put.VersionStages)
	value, err := c.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: aws.String(name)})
	require.NoError(t, err)
	assert.Equal(t, "first", aws.ToString(value.SecretString))
}
