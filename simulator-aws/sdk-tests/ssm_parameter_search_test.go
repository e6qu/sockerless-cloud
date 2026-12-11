package aws_sdk_test

import (
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func ssmPut(t *testing.T, c *ssm.Client, input *ssm.PutParameterInput) {
	t.Helper()
	_, err := c.PutParameter(ctx, input)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = c.DeleteParameter(ctx, &ssm.DeleteParameterInput{Name: input.Name}) })
}

func ssmDescribedNames(t *testing.T, c *ssm.Client, input *ssm.DescribeParametersInput) []string {
	t.Helper()
	var names []string
	pages := ssm.NewDescribeParametersPaginator(c, input)
	for pages.HasMorePages() {
		page, err := pages.NextPage(ctx)
		require.NoError(t, err)
		for _, p := range page.Parameters {
			names = append(names, aws.ToString(p.Name))
		}
	}
	return names
}

func ssmFilter(key, option string, values ...string) ssmtypes.ParameterStringFilter {
	f := ssmtypes.ParameterStringFilter{Key: aws.String(key), Values: values}
	if option != "" {
		f.Option = aws.String(option)
	}
	return f
}

// TestSSMParameter_DescribeParametersFilters expects DescribeParameters to
// evaluate each ParameterFilters key with its options, and the deprecated
// Filters by equality.
func TestSSMParameter_DescribeParametersFilters(t *testing.T) {
	t.Parallel()
	c := ssmClient()
	root := "/" + uniquename.New("sdk-search")
	db, nested, other := root+"/app/db", root+"/app/nested/key", root+"/other"
	ssmPut(t, c, &ssm.PutParameterInput{Name: aws.String(db), Type: ssmtypes.ParameterTypeString, Value: aws.String("db"),
		Tags: []ssmtypes.Tag{{Key: aws.String("env"), Value: aws.String("prod")}}})
	ssmPut(t, c, &ssm.PutParameterInput{Name: aws.String(nested), Type: ssmtypes.ParameterTypeSecureString, Value: aws.String("secret")})
	ssmPut(t, c, &ssm.PutParameterInput{Name: aws.String(other), Type: ssmtypes.ParameterTypeStringList, Value: aws.String("a,b"),
		Tier: ssmtypes.ParameterTierAdvanced})
	under := ssmFilter("Path", "Recursive", root)

	for name, tc := range map[string]struct {
		filters []ssmtypes.ParameterStringFilter
		want    []string
	}{
		"one level":       {[]ssmtypes.ParameterStringFilter{ssmFilter("Path", "", root+"/app")}, []string{db}},
		"recursive":       {[]ssmtypes.ParameterStringFilter{ssmFilter("Path", "Recursive", root+"/app")}, []string{db, nested}},
		"name contains":   {[]ssmtypes.ParameterStringFilter{under, ssmFilter("Name", "Contains", "nested")}, []string{nested}},
		"name begins":     {[]ssmtypes.ParameterStringFilter{ssmFilter("Name", "BeginsWith", root+"/app")}, []string{db, nested}},
		"name equals":     {[]ssmtypes.ParameterStringFilter{ssmFilter("Name", "", other)}, []string{other}},
		"type":            {[]ssmtypes.ParameterStringFilter{under, ssmFilter("Type", "", "SecureString")}, []string{nested}},
		"default key":     {[]ssmtypes.ParameterStringFilter{under, ssmFilter("KeyId", "", "alias/aws/ssm")}, []string{nested}},
		"tier":            {[]ssmtypes.ParameterStringFilter{under, ssmFilter("Tier", "", "Advanced")}, []string{other}},
		"tag":             {[]ssmtypes.ParameterStringFilter{under, ssmFilter("tag:env", "", "prod")}, []string{db}},
		"tag begins with": {[]ssmtypes.ParameterStringFilter{under, ssmFilter("tag:env", "BeginsWith", "pr")}, []string{db}},
		"data type":       {[]ssmtypes.ParameterStringFilter{under, ssmFilter("DataType", "", "text")}, []string{db, nested, other}},
	} {
		assert.ElementsMatch(t, tc.want, ssmDescribedNames(t, c, &ssm.DescribeParametersInput{ParameterFilters: tc.filters}), name)
	}

	legacy := ssmDescribedNames(t, c, &ssm.DescribeParametersInput{Filters: []ssmtypes.ParametersFilter{
		{Key: ssmtypes.ParametersFilterKeyName, Values: []string{db, other}},
		{Key: ssmtypes.ParametersFilterKeyType, Values: []string{"String"}},
	}})
	assert.Equal(t, []string{db}, legacy)

	described, err := c.DescribeParameters(ctx, &ssm.DescribeParametersInput{
		ParameterFilters: []ssmtypes.ParameterStringFilter{ssmFilter("Name", "", nested)},
	})
	require.NoError(t, err)
	require.Len(t, described.Parameters, 1)
	assert.True(t, strings.HasSuffix(aws.ToString(described.Parameters[0].ARN), ":parameter"+nested))
	assert.Equal(t, "alias/aws/ssm", aws.ToString(described.Parameters[0].KeyId))
	assert.NotNil(t, described.Parameters[0].Policies)

	_, err = c.DescribeParameters(ctx, &ssm.DescribeParametersInput{
		ParameterFilters: []ssmtypes.ParameterStringFilter{ssmFilter("Label", "", "Production")},
	})
	assert.Equal(t, "InvalidFilterKey", smErrorCode(t, err))
	_, err = c.DescribeParameters(ctx, &ssm.DescribeParametersInput{
		ParameterFilters: []ssmtypes.ParameterStringFilter{ssmFilter("Name", "Recursive", root)},
	})
	assert.Equal(t, "InvalidFilterOption", smErrorCode(t, err))
}

// TestSSMParameter_PutParameterRules expects PutParameter to hold names, types
// and allowed patterns to its reference, an update to keep the type it does
// not name, and the reads that take an ARN to take one.
func TestSSMParameter_PutParameterRules(t *testing.T) {
	t.Parallel()
	c := ssmClient()
	name := "/" + uniquename.New("sdk-put-rules")
	put := func(input ssm.PutParameterInput) error {
		_, err := c.PutParameter(ctx, &input)
		return err
	}

	for refused, input := range map[string]ssm.PutParameterInput{
		"ParameterPatternMismatchException": {Name: aws.String("/AWS-reserved/" + name), Type: ssmtypes.ParameterTypeString, Value: aws.String("v")},
		"ValidationException":               {Name: aws.String(name + "/has space"), Type: ssmtypes.ParameterTypeString, Value: aws.String("v")},
		"HierarchyLevelLimitExceededException": {Name: aws.String(name + strings.Repeat("/level", 15)),
			Type: ssmtypes.ParameterTypeString, Value: aws.String("v")},
		"UnsupportedParameterType":       {Name: aws.String(name), Type: ssmtypes.ParameterType("Binary"), Value: aws.String("v")},
		"InvalidAllowedPatternException": {Name: aws.String(name), Type: ssmtypes.ParameterTypeString, Value: aws.String("abc"), AllowedPattern: aws.String(`^\d+$`)},
	} {
		assert.Equal(t, refused, smErrorCode(t, put(input)), refused)
	}
	assert.Equal(t, "ValidationException", smErrorCode(t, put(ssm.PutParameterInput{Name: aws.String(name), Value: aws.String("v")})),
		"a create names its type")

	ssmPut(t, c, &ssm.PutParameterInput{Name: aws.String(name), Type: ssmtypes.ParameterTypeSecureString, Value: aws.String("one")})
	require.NoError(t, put(ssm.PutParameterInput{Name: aws.String(name), Value: aws.String("two"), Overwrite: aws.Bool(true)}))
	assert.Equal(t, "HierarchyTypeMismatchException", smErrorCode(t, put(ssm.PutParameterInput{
		Name: aws.String(name), Type: ssmtypes.ParameterTypeString, Value: aws.String("three"), Overwrite: aws.Bool(true),
	})))

	current, err := c.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(name)})
	require.NoError(t, err)
	assert.Equal(t, ssmtypes.ParameterTypeSecureString, current.Parameter.Type, "the update kept the type it did not name")
	assert.Equal(t, int64(2), current.Parameter.Version)

	arn := aws.ToString(current.Parameter.ARN)
	byARN, err := c.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(arn + ":1"), WithDecryption: aws.Bool(true)})
	require.NoError(t, err)
	assert.Equal(t, "one", aws.ToString(byARN.Parameter.Value))
	assert.Equal(t, ":1", aws.ToString(byARN.Parameter.Selector))
	several, err := c.GetParameters(ctx, &ssm.GetParametersInput{Names: []string{arn}, WithDecryption: aws.Bool(true)})
	require.NoError(t, err)
	require.Len(t, several.Parameters, 1)
	assert.Equal(t, "two", aws.ToString(several.Parameters[0].Value))
	history, err := c.GetParameterHistory(ctx, &ssm.GetParameterHistoryInput{Name: aws.String(arn)})
	require.NoError(t, err)
	assert.Len(t, history.Parameters, 2)
}
