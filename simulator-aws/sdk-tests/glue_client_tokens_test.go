package aws_sdk_test

import (
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/glue"
	gluetypes "github.com/aws/aws-sdk-go-v2/service/glue/types"
	"github.com/aws/smithy-go"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGlue_ClientTokenReplaysTheFirstAnswer(t *testing.T) {
	t.Parallel()
	client := glueClient()
	glossary, err := client.CreateGlossary(ctx, &glue.CreateGlossaryInput{Name: aws.String(uniquename.New("tokens"))})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = client.DeleteGlossary(ctx, &glue.DeleteGlossaryInput{Identifier: glossary.Id}) })

	term := &glue.CreateGlossaryTermInput{
		GlossaryIdentifier: glossary.Id,
		Name:               aws.String("Gross Margin"),
		ClientToken:        aws.String(uniquename.New("term-token")),
	}
	first, err := client.CreateGlossaryTerm(ctx, term)
	require.NoError(t, err)
	retry, err := client.CreateGlossaryTerm(ctx, term)
	require.NoError(t, err, "a retry under the same ClientToken must not fail as a duplicate")
	assert.Equal(t, aws.ToString(first.Id), aws.ToString(retry.Id))

	changed := *term
	changed.Name = aws.String("Net Margin")
	_, err = client.CreateGlossaryTerm(ctx, &changed)
	var apiErr smithy.APIError
	require.True(t, errors.As(err, &apiErr), "reusing a ClientToken with other parameters was accepted: %v", err)
	assert.Equal(t, "IdempotentParameterMismatchException", apiErr.ErrorCode())

	rename := &glue.UpdateGlossaryInput{
		Identifier:  glossary.Id,
		Description: aws.String("first"),
		ClientToken: aws.String(uniquename.New("update-token")),
	}
	_, err = client.UpdateGlossary(ctx, rename)
	require.NoError(t, err)
	_, err = client.UpdateGlossary(ctx, &glue.UpdateGlossaryInput{Identifier: glossary.Id, Description: aws.String("second")})
	require.NoError(t, err)
	replayed, err := client.UpdateGlossary(ctx, rename)
	require.NoError(t, err)
	assert.Equal(t, "first", aws.ToString(replayed.Description), "a retry answers the first answer")
	got, err := client.GetGlossary(ctx, &glue.GetGlossaryInput{Identifier: glossary.Id})
	require.NoError(t, err)
	assert.Equal(t, "second", aws.ToString(got.Description), "a retry does not run the update again")
}

func TestGlue_ClientTokenStartsOneEvaluationRun(t *testing.T) {
	t.Parallel()
	c := glueClient()
	rulesetName := uniquename.New("token-ruleset")
	database, table := uniquename.New("token-db"), uniquename.New("token-tbl")
	ruleset := &glue.CreateDataQualityRulesetInput{
		Name:        aws.String(rulesetName),
		Ruleset:     aws.String(`Rules = [ RowCount > 0 ]`),
		TargetTable: &gluetypes.DataQualityTargetTable{DatabaseName: aws.String(database), TableName: aws.String(table)},
		ClientToken: aws.String(uniquename.New("ruleset-token")),
	}
	_, err := c.CreateDataQualityRuleset(ctx, ruleset)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.DeleteDataQualityRuleset(ctx, &glue.DeleteDataQualityRulesetInput{Name: aws.String(rulesetName)})
	})
	_, err = c.CreateDataQualityRuleset(ctx, ruleset)
	require.NoError(t, err, "a retried create must not fail as AlreadyExistsException")

	start := &glue.StartDataQualityRulesetEvaluationRunInput{
		DataSource: &gluetypes.DataSource{
			GlueTable: &gluetypes.GlueTable{DatabaseName: aws.String(database), TableName: aws.String(table)},
		},
		Role:         aws.String(serviceRole(t, "glue.amazonaws.com")),
		RulesetNames: []string{rulesetName},
		ClientToken:  aws.String(uniquename.New("run-token")),
	}
	first, err := c.StartDataQualityRulesetEvaluationRun(ctx, start)
	require.NoError(t, err)
	retry, err := c.StartDataQualityRulesetEvaluationRun(ctx, start)
	require.NoError(t, err)
	assert.Equal(t, aws.ToString(first.RunId), aws.ToString(retry.RunId), "a retry under the same ClientToken starts no second run")
}
