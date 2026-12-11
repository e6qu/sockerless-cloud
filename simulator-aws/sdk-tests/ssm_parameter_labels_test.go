package aws_sdk_test

import (
	"fmt"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ssmPutVersions writes values as successive versions of a new parameter.
func ssmPutVersions(t *testing.T, c *ssm.Client, name string, values ...string) {
	t.Helper()
	t.Cleanup(func() { _, _ = c.DeleteParameter(ctx, &ssm.DeleteParameterInput{Name: aws.String(name)}) })
	for i, v := range values {
		_, err := c.PutParameter(ctx, &ssm.PutParameterInput{
			Name: aws.String(name), Type: ssmtypes.ParameterTypeString, Value: aws.String(v), Overwrite: aws.Bool(i > 0),
		})
		require.NoError(t, err)
	}
}

func ssmVersionLabels(t *testing.T, c *ssm.Client, name string) map[int64][]string {
	t.Helper()
	labels := map[int64][]string{}
	pages := ssm.NewGetParameterHistoryPaginator(c, &ssm.GetParameterHistoryInput{Name: aws.String(name)})
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		require.NoError(t, err)
		for _, p := range page.Parameters {
			labels[p.Version] = p.Labels
		}
	}
	return labels
}

// TestSSMParameter_LabelSelectors expects a label to name one version, move
// when attached to another, and select that version in GetParameter,
// GetParameters and GetParametersByPath, as a version number does.
func TestSSMParameter_LabelSelectors(t *testing.T) {
	t.Parallel()
	c := ssmClient()
	path := "/" + uniquename.New("sdk-labels")
	name := path + "/endpoint"
	ssmPutVersions(t, c, name, "june", "july", "august")

	labeled, err := c.LabelParameterVersion(ctx, &ssm.LabelParameterVersionInput{
		Name: aws.String(name), ParameterVersion: aws.Int64(1),
		Labels: []string{"Production", "1st", "awsDefault", "SSM-label", "has space"},
	})
	require.NoError(t, err)
	assert.Equal(t, int64(1), labeled.ParameterVersion)
	assert.ElementsMatch(t, []string{"1st", "awsDefault", "SSM-label", "has space"}, labeled.InvalidLabels)
	assert.Equal(t, []string{"Production"}, ssmVersionLabels(t, c, name)[1])

	selected, err := c.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(name + ":Production")})
	require.NoError(t, err)
	assert.Equal(t, "june", aws.ToString(selected.Parameter.Value))
	assert.Equal(t, int64(1), selected.Parameter.Version)
	assert.Equal(t, ":Production", aws.ToString(selected.Parameter.Selector))
	assert.Equal(t, name, aws.ToString(selected.Parameter.Name))

	byVersion, err := c.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(name + ":2")})
	require.NoError(t, err)
	assert.Equal(t, "july", aws.ToString(byVersion.Parameter.Value))
	assert.Equal(t, ":2", aws.ToString(byVersion.Parameter.Selector))

	_, err = c.LabelParameterVersion(ctx, &ssm.LabelParameterVersionInput{
		Name: aws.String(name), ParameterVersion: aws.Int64(2), Labels: []string{"Production"},
	})
	require.NoError(t, err)
	labels := ssmVersionLabels(t, c, name)
	assert.Empty(t, labels[1], "attaching the label to version 2 took it from version 1")
	assert.Equal(t, []string{"Production"}, labels[2])
	selected, err = c.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(name + ":Production")})
	require.NoError(t, err)
	assert.Equal(t, "july", aws.ToString(selected.Parameter.Value))

	_, err = c.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(name + ":9")})
	assert.Equal(t, "ParameterVersionNotFound", smErrorCode(t, err))
	_, err = c.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(name + ":Staging")})
	assert.Equal(t, "ParameterNotFound", smErrorCode(t, err))

	several, err := c.GetParameters(ctx, &ssm.GetParametersInput{
		Names: []string{name + ":Production", name + ":Staging", name},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{name + ":Staging"}, several.InvalidParameters)
	values := map[string]string{}
	for _, p := range several.Parameters {
		values[aws.ToString(p.Selector)] = aws.ToString(p.Value)
	}
	assert.Equal(t, map[string]string{":Production": "july", "": "august"}, values)

	byPath, err := c.GetParametersByPath(ctx, &ssm.GetParametersByPathInput{
		Path: aws.String(path),
		ParameterFilters: []ssmtypes.ParameterStringFilter{
			{Key: aws.String("Label"), Option: aws.String("Equals"), Values: []string{"Production"}},
		},
	})
	require.NoError(t, err)
	require.Len(t, byPath.Parameters, 1)
	assert.Equal(t, "july", aws.ToString(byPath.Parameters[0].Value))
	assert.Equal(t, int64(2), byPath.Parameters[0].Version)

	_, err = c.GetParametersByPath(ctx, &ssm.GetParametersByPathInput{
		Path: aws.String(path),
		ParameterFilters: []ssmtypes.ParameterStringFilter{
			{Key: aws.String("Label"), Option: aws.String("BeginsWith"), Values: []string{"Prod"}},
		},
	})
	assert.Equal(t, "InvalidFilterOption", smErrorCode(t, err))
	_, err = c.GetParametersByPath(ctx, &ssm.GetParametersByPathInput{
		Path:             aws.String(path),
		ParameterFilters: []ssmtypes.ParameterStringFilter{{Key: aws.String("Tier"), Values: []string{"Standard"}}},
	})
	assert.Equal(t, "InvalidFilterKey", smErrorCode(t, err))
}

// TestSSMParameter_TenLabelsPerVersion expects a version to hold at most ten
// labels, and a request that would pass ten to attach none.
func TestSSMParameter_TenLabelsPerVersion(t *testing.T) {
	t.Parallel()
	c := ssmClient()
	name := "/" + uniquename.New("sdk-label-limit")
	ssmPutVersions(t, c, name, "one")

	ten := make([]string, 10)
	for i := range ten {
		ten[i] = fmt.Sprintf("label-%d", i)
	}
	_, err := c.LabelParameterVersion(ctx, &ssm.LabelParameterVersionInput{Name: aws.String(name), Labels: ten})
	require.NoError(t, err)
	_, err = c.LabelParameterVersion(ctx, &ssm.LabelParameterVersionInput{Name: aws.String(name), Labels: ten[:3]})
	require.NoError(t, err, "labels the version already holds do not count again")

	_, err = c.LabelParameterVersion(ctx, &ssm.LabelParameterVersionInput{Name: aws.String(name), Labels: []string{"eleventh"}})
	assert.Equal(t, "ParameterVersionLabelLimitExceeded", smErrorCode(t, err))
	assert.ElementsMatch(t, ten, ssmVersionLabels(t, c, name)[1])

	removed, err := c.UnlabelParameterVersion(ctx, &ssm.UnlabelParameterVersionInput{
		Name: aws.String(name), ParameterVersion: aws.Int64(1), Labels: []string{"label-0", "never-attached"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"label-0"}, removed.RemovedLabels)
	assert.Equal(t, []string{"never-attached"}, removed.InvalidLabels)
	_, err = c.LabelParameterVersion(ctx, &ssm.LabelParameterVersionInput{Name: aws.String(name), Labels: []string{"eleventh"}})
	require.NoError(t, err, "removing a label makes room for another")
	hist, err := c.GetParameterHistory(ctx, &ssm.GetParameterHistoryInput{Name: aws.String(name)})
	require.NoError(t, err)
	require.Len(t, hist.Parameters, 1)
	assert.Len(t, hist.Parameters[0].Labels, 10)
	assert.Contains(t, hist.Parameters[0].Labels, "eleventh")
}

// TestSSMParameter_HundredVersions expects Parameter Store to keep the newest
// 100 versions, and to refuse a new version while a label holds the oldest.
func TestSSMParameter_HundredVersions(t *testing.T) {
	t.Parallel()
	c := ssmClient()
	name := "/" + uniquename.New("sdk-versions")
	values := make([]string, 100)
	for i := range values {
		values[i] = fmt.Sprintf("value-%d", i+1)
	}
	ssmPutVersions(t, c, name, values...)
	_, err := c.LabelParameterVersion(ctx, &ssm.LabelParameterVersionInput{
		Name: aws.String(name), ParameterVersion: aws.Int64(1), Labels: []string{"Golden"},
	})
	require.NoError(t, err)

	put := &ssm.PutParameterInput{
		Name: aws.String(name), Type: ssmtypes.ParameterTypeString, Value: aws.String("value-101"), Overwrite: aws.Bool(true),
	}
	_, err = c.PutParameter(ctx, put)
	assert.Equal(t, "ParameterMaxVersionLimitExceeded", smErrorCode(t, err))
	current, err := c.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(name)})
	require.NoError(t, err)
	assert.Equal(t, int64(100), current.Parameter.Version, "the refused put wrote no version")

	_, err = c.LabelParameterVersion(ctx, &ssm.LabelParameterVersionInput{
		Name: aws.String(name), ParameterVersion: aws.Int64(50), Labels: []string{"Golden"},
	})
	require.NoError(t, err)
	written, err := c.PutParameter(ctx, put)
	require.NoError(t, err)
	assert.Equal(t, int64(101), written.Version)

	labels := ssmVersionLabels(t, c, name)
	assert.Len(t, labels, 100)
	assert.NotContains(t, labels, int64(1), "the oldest version left the history")
	assert.Equal(t, []string{"Golden"}, labels[50])
	_, err = c.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(name + ":1")})
	assert.Equal(t, "ParameterVersionNotFound", smErrorCode(t, err))
}
