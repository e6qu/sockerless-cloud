package aws_sdk_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/amplify"
	"github.com/aws/aws-sdk-go-v2/service/apigatewayv2"
	apigwv2types "github.com/aws/aws-sdk-go-v2/service/apigatewayv2/types"
	"github.com/aws/aws-sdk-go-v2/service/appconfig"
	appconfigtypes "github.com/aws/aws-sdk-go-v2/service/appconfig/types"
	"github.com/aws/aws-sdk-go-v2/service/appconfigdata"
	appconfigdatatypes "github.com/aws/aws-sdk-go-v2/service/appconfigdata/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatch"
	cwtypes "github.com/aws/aws-sdk-go-v2/service/cloudwatch/types"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func appconfigClient() *appconfig.Client {
	return appconfig.NewFromConfig(sdkConfig(), func(o *appconfig.Options) { o.BaseEndpoint = aws.String(baseURL) })
}

func appconfigDataClient() *appconfigdata.Client {
	return appconfigdata.NewFromConfig(sdkConfig(), func(o *appconfigdata.Options) { o.BaseEndpoint = aws.String(baseURL) })
}

// appconfigImmediate is a strategy whose deployments complete when they start.
func appconfigImmediate(t *testing.T, ctx context.Context, c *appconfig.Client) string {
	t.Helper()
	out, err := c.CreateDeploymentStrategy(ctx, &appconfig.CreateDeploymentStrategyInput{
		Name: aws.String("immediate"), DeploymentDurationInMinutes: aws.Int32(0), FinalBakeTimeInMinutes: 0,
		GrowthFactor: aws.Float32(100), GrowthType: appconfigtypes.GrowthTypeLinear,
	})
	require.NoError(t, err)
	return aws.ToString(out.Id)
}

func appconfigPoll(t *testing.T, ctx context.Context, data *appconfigdata.Client, token *string) (*appconfigdata.GetLatestConfigurationOutput, *string) {
	t.Helper()
	out, err := data.GetLatestConfiguration(ctx, &appconfigdata.GetLatestConfigurationInput{ConfigurationToken: token})
	require.NoError(t, err)
	return out, out.NextPollConfigurationToken
}

func TestAppConfig_HostedConfigurationLifecycle(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c := appconfigClient()
	data := appconfigDataClient()

	app, err := c.CreateApplication(ctx, &appconfig.CreateApplicationInput{Name: aws.String("orders"), Description: aws.String("orders service"),
		Tags: map[string]string{"team": "payments"}})
	require.NoError(t, err)
	appID := app.Id
	assert.Regexp(t, `^[a-z0-9]{7}$`, aws.ToString(appID))
	got, err := c.GetApplication(ctx, &appconfig.GetApplicationInput{ApplicationId: appID})
	require.NoError(t, err)
	assert.Equal(t, "orders", aws.ToString(got.Name))
	upd, err := c.UpdateApplication(ctx, &appconfig.UpdateApplicationInput{ApplicationId: appID, Description: aws.String("orders v2")})
	require.NoError(t, err)
	assert.Equal(t, "orders v2", aws.ToString(upd.Description))
	apps, err := c.ListApplications(ctx, &appconfig.ListApplicationsInput{})
	require.NoError(t, err)
	assert.True(t, containsAppConfigApp(apps.Items, aws.ToString(appID)))

	appARN := "arn:aws:appconfig:us-east-1:" + appconfigAccountID(t) + ":application/" + aws.ToString(appID)
	_, err = c.TagResource(ctx, &appconfig.TagResourceInput{ResourceArn: aws.String(appARN), Tags: map[string]string{"stage": "prod"}})
	require.NoError(t, err)
	tags, err := c.ListTagsForResource(ctx, &appconfig.ListTagsForResourceInput{ResourceArn: aws.String(appARN)})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"team": "payments", "stage": "prod"}, tags.Tags)
	_, err = c.UntagResource(ctx, &appconfig.UntagResourceInput{ResourceArn: aws.String(appARN), TagKeys: []string{"team"}})
	require.NoError(t, err)
	tags, err = c.ListTagsForResource(ctx, &appconfig.ListTagsForResourceInput{ResourceArn: aws.String(appARN)})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"stage": "prod"}, tags.Tags)

	env, err := c.CreateEnvironment(ctx, &appconfig.CreateEnvironmentInput{ApplicationId: appID, Name: aws.String("Beta")})
	require.NoError(t, err)
	assert.Equal(t, appconfigtypes.EnvironmentStateReadyForDeployment, env.State)
	_, err = c.UpdateEnvironment(ctx, &appconfig.UpdateEnvironmentInput{ApplicationId: appID, EnvironmentId: env.Id, Description: aws.String("beta fleet")})
	require.NoError(t, err)
	envs, err := c.ListEnvironments(ctx, &appconfig.ListEnvironmentsInput{ApplicationId: appID})
	require.NoError(t, err)
	require.Len(t, envs.Items, 1)
	assert.Equal(t, "beta fleet", aws.ToString(envs.Items[0].Description))

	schema := `{"$schema":"http://json-schema.org/draft-04/schema#","type":"object","properties":{"limit":{"type":"integer","minimum":1}},"required":["limit"]}`
	profile, err := c.CreateConfigurationProfile(ctx, &appconfig.CreateConfigurationProfileInput{
		ApplicationId: appID, Name: aws.String("limits"), LocationUri: aws.String("hosted"),
		Validators: []appconfigtypes.Validator{{Type: appconfigtypes.ValidatorTypeJsonSchema, Content: aws.String(schema)}},
	})
	require.NoError(t, err)
	assert.Equal(t, "AWS.Freeform", aws.ToString(profile.Type))
	_, err = c.UpdateConfigurationProfile(ctx, &appconfig.UpdateConfigurationProfileInput{ApplicationId: appID,
		ConfigurationProfileId: profile.Id, Description: aws.String("rate limits")})
	require.NoError(t, err)
	gotProfile, err := c.GetConfigurationProfile(ctx, &appconfig.GetConfigurationProfileInput{ApplicationId: appID, ConfigurationProfileId: profile.Id})
	require.NoError(t, err)
	assert.Equal(t, "rate limits", aws.ToString(gotProfile.Description))
	profiles, err := c.ListConfigurationProfiles(ctx, &appconfig.ListConfigurationProfilesInput{ApplicationId: appID})
	require.NoError(t, err)
	require.Len(t, profiles.Items, 1)
	assert.Equal(t, []appconfigtypes.ValidatorType{appconfigtypes.ValidatorTypeJsonSchema}, profiles.Items[0].ValidatorTypes)

	v1, err := c.CreateHostedConfigurationVersion(ctx, &appconfig.CreateHostedConfigurationVersionInput{
		ApplicationId: appID, ConfigurationProfileId: profile.Id, Content: []byte(`{"limit":10}`),
		ContentType: aws.String("application/json"), VersionLabel: aws.String("v1.0"),
	})
	require.NoError(t, err)
	assert.Equal(t, int32(1), v1.VersionNumber)
	assert.Equal(t, `{"limit":10}`, string(v1.Content))
	_, err = c.CreateHostedConfigurationVersion(ctx, &appconfig.CreateHostedConfigurationVersionInput{
		ApplicationId: appID, ConfigurationProfileId: profile.Id, Content: []byte(`{"limit":0}`),
		ContentType: aws.String("application/json"), LatestVersionNumber: aws.Int32(7),
	})
	var conflict *appconfigtypes.ConflictException
	require.ErrorAs(t, err, &conflict)
	bad, err := c.CreateHostedConfigurationVersion(ctx, &appconfig.CreateHostedConfigurationVersionInput{
		ApplicationId: appID, ConfigurationProfileId: profile.Id, Content: []byte(`{"limit":0}`),
		ContentType: aws.String("application/json"), LatestVersionNumber: aws.Int32(1),
	})
	require.NoError(t, err)
	assert.Equal(t, int32(2), bad.VersionNumber)
	gotVersion, err := c.GetHostedConfigurationVersion(ctx, &appconfig.GetHostedConfigurationVersionInput{ApplicationId: appID,
		ConfigurationProfileId: profile.Id, VersionNumber: aws.Int32(1)})
	require.NoError(t, err)
	assert.Equal(t, "v1.0", aws.ToString(gotVersion.VersionLabel))
	versions, err := c.ListHostedConfigurationVersions(ctx, &appconfig.ListHostedConfigurationVersionsInput{ApplicationId: appID, ConfigurationProfileId: profile.Id})
	require.NoError(t, err)
	require.Len(t, versions.Items, 2)
	assert.Equal(t, int32(2), versions.Items[0].VersionNumber)

	_, err = c.ValidateConfiguration(ctx, &appconfig.ValidateConfigurationInput{ApplicationId: appID, ConfigurationProfileId: profile.Id, ConfigurationVersion: aws.String("1")})
	require.NoError(t, err)
	_, err = c.ValidateConfiguration(ctx, &appconfig.ValidateConfigurationInput{ApplicationId: appID, ConfigurationProfileId: profile.Id, ConfigurationVersion: aws.String("2")})
	var invalid *appconfigtypes.BadRequestException
	require.ErrorAs(t, err, &invalid)
	assert.Equal(t, appconfigtypes.BadRequestReasonInvalidConfiguration, invalid.Reason)
	details, ok := invalid.Details.(*appconfigtypes.BadRequestDetailsMemberInvalidConfiguration)
	require.True(t, ok)
	require.NotEmpty(t, details.Value)
	assert.Equal(t, "/limit", aws.ToString(details.Value[0].Location))

	strategyID := appconfigImmediate(t, ctx, c)
	_, err = c.UpdateDeploymentStrategy(ctx, &appconfig.UpdateDeploymentStrategyInput{DeploymentStrategyId: aws.String(strategyID), Description: aws.String("no rollout")})
	require.NoError(t, err)
	strategy, err := c.GetDeploymentStrategy(ctx, &appconfig.GetDeploymentStrategyInput{DeploymentStrategyId: aws.String(strategyID)})
	require.NoError(t, err)
	assert.Equal(t, "no rollout", aws.ToString(strategy.Description))
	predefined, err := c.GetDeploymentStrategy(ctx, &appconfig.GetDeploymentStrategyInput{DeploymentStrategyId: aws.String("AppConfig.Canary10Percent20Minutes")})
	require.NoError(t, err)
	assert.Equal(t, appconfigtypes.GrowthTypeExponential, predefined.GrowthType)
	strategies, err := c.ListDeploymentStrategies(ctx, &appconfig.ListDeploymentStrategiesInput{})
	require.NoError(t, err)
	assert.GreaterOrEqual(t, len(strategies.Items), 5)

	_, err = c.StartDeployment(ctx, &appconfig.StartDeploymentInput{ApplicationId: appID, EnvironmentId: env.Id,
		DeploymentStrategyId: aws.String(strategyID), ConfigurationProfileId: profile.Id, ConfigurationVersion: aws.String("2")})
	require.ErrorAs(t, err, &invalid)

	dep, err := c.StartDeployment(ctx, &appconfig.StartDeploymentInput{ApplicationId: appID, EnvironmentId: env.Id,
		DeploymentStrategyId: aws.String(strategyID), ConfigurationProfileId: profile.Id, ConfigurationVersion: aws.String("v1.0"),
		Tags: map[string]string{"change": "1"}})
	require.NoError(t, err)
	assert.Equal(t, int32(1), dep.DeploymentNumber)
	assert.Equal(t, "1", aws.ToString(dep.ConfigurationVersion))
	assert.Equal(t, appconfigtypes.DeploymentStateComplete, dep.State)
	gotDep, err := c.GetDeployment(ctx, &appconfig.GetDeploymentInput{ApplicationId: appID, EnvironmentId: env.Id, DeploymentNumber: aws.Int32(1)})
	require.NoError(t, err)
	assert.Equal(t, float32(100), aws.ToFloat32(gotDep.PercentageComplete))
	var descriptions []string
	for _, e := range gotDep.EventLog {
		descriptions = append(descriptions, aws.ToString(e.Description))
	}
	assert.Equal(t, []string{"Deployment completed", "Deployment bake time started", "Configuration available to 100.00% of clients", "Deployment started"}, descriptions)
	assert.Equal(t, appconfigtypes.DeploymentEventTypeDeploymentCompleted, gotDep.EventLog[0].EventType)
	assert.Equal(t, appconfigtypes.DeploymentEventTypeBakeTimeStarted, gotDep.EventLog[1].EventType)
	deps, err := c.ListDeployments(ctx, &appconfig.ListDeploymentsInput{ApplicationId: appID, EnvironmentId: env.Id})
	require.NoError(t, err)
	require.Len(t, deps.Items, 1)

	session, err := data.StartConfigurationSession(ctx, &appconfigdata.StartConfigurationSessionInput{
		ApplicationIdentifier: aws.String("orders"), EnvironmentIdentifier: aws.String("Beta"), ConfigurationProfileIdentifier: profile.Id,
	})
	require.NoError(t, err)
	first, next := appconfigPoll(t, ctx, data, session.InitialConfigurationToken)
	assert.Equal(t, `{"limit":10}`, string(first.Configuration))
	assert.Equal(t, "application/json", aws.ToString(first.ContentType))
	assert.Equal(t, "v1.0", aws.ToString(first.VersionLabel))
	assert.Equal(t, int32(60), first.NextPollIntervalInSeconds)
	second, _ := appconfigPoll(t, ctx, data, next)
	assert.Empty(t, second.Configuration)
	_, err = data.GetLatestConfiguration(ctx, &appconfigdata.GetLatestConfigurationInput{ConfigurationToken: session.InitialConfigurationToken})
	var expired *appconfigdatatypes.BadRequestException
	require.ErrorAs(t, err, &expired)

	legacy, err := c.GetConfiguration(ctx, &appconfig.GetConfigurationInput{Application: appID, Environment: env.Id, Configuration: aws.String("limits"), ClientId: aws.String("host-1")})
	require.NoError(t, err)
	assert.Equal(t, `{"limit":10}`, string(legacy.Content))
	assert.Equal(t, "1", aws.ToString(legacy.ConfigurationVersion))

	_, err = c.UpdateAccountSettings(ctx, &appconfig.UpdateAccountSettingsInput{DeletionProtection: &appconfigtypes.DeletionProtectionSettings{Enabled: aws.Bool(true), ProtectionPeriodInMinutes: aws.Int32(15)}})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = c.UpdateAccountSettings(ctx, &appconfig.UpdateAccountSettingsInput{DeletionProtection: &appconfigtypes.DeletionProtectionSettings{Enabled: aws.Bool(false), ProtectionPeriodInMinutes: aws.Int32(60)}})
	})
	settings, err := c.GetAccountSettings(ctx, &appconfig.GetAccountSettingsInput{})
	require.NoError(t, err)
	assert.Equal(t, int32(15), aws.ToInt32(settings.DeletionProtection.ProtectionPeriodInMinutes))
	_, err = c.DeleteEnvironment(ctx, &appconfig.DeleteEnvironmentInput{ApplicationId: appID, EnvironmentId: env.Id, DeletionProtectionCheck: appconfigtypes.DeletionProtectionCheckApply})
	var protected *appconfigtypes.BadRequestException
	require.ErrorAs(t, err, &protected)
	assert.Contains(t, aws.ToString(protected.Message), "Environment Beta is actively being used")

	_, err = c.DeleteHostedConfigurationVersion(ctx, &appconfig.DeleteHostedConfigurationVersionInput{ApplicationId: appID, ConfigurationProfileId: profile.Id, VersionNumber: aws.Int32(2)})
	require.NoError(t, err)
	_, err = c.DeleteEnvironment(ctx, &appconfig.DeleteEnvironmentInput{ApplicationId: appID, EnvironmentId: env.Id, DeletionProtectionCheck: appconfigtypes.DeletionProtectionCheckBypass})
	require.NoError(t, err)
	_, err = c.DeleteConfigurationProfile(ctx, &appconfig.DeleteConfigurationProfileInput{ApplicationId: appID, ConfigurationProfileId: profile.Id, DeletionProtectionCheck: appconfigtypes.DeletionProtectionCheckBypass})
	require.NoError(t, err)
	_, err = c.DeleteDeploymentStrategy(ctx, &appconfig.DeleteDeploymentStrategyInput{DeploymentStrategyId: aws.String(strategyID)})
	require.NoError(t, err)
	_, err = c.DeleteApplication(ctx, &appconfig.DeleteApplicationInput{ApplicationId: appID})
	require.NoError(t, err)
	_, err = c.GetApplication(ctx, &appconfig.GetApplicationInput{ApplicationId: appID})
	var missing *appconfigtypes.ResourceNotFoundException
	require.ErrorAs(t, err, &missing)
}

func appconfigAccountID(t *testing.T) string {
	t.Helper()
	out, err := sts.NewFromConfig(sdkConfig(), func(o *sts.Options) { o.BaseEndpoint = aws.String(baseURL) }).
		GetCallerIdentity(context.Background(), &sts.GetCallerIdentityInput{})
	require.NoError(t, err)
	return aws.ToString(out.Account)
}

func containsAppConfigApp(items []appconfigtypes.Application, id string) bool {
	for _, a := range items {
		if aws.ToString(a.Id) == id {
			return true
		}
	}
	return false
}

func TestAppConfig_AlarmRollsBackAndRevert(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c := appconfigClient()
	data := appconfigDataClient()
	cw := cloudwatch.NewFromConfig(sdkConfig(), func(o *cloudwatch.Options) { o.BaseEndpoint = aws.String(baseURL) })

	alarmName := "appconfig-rollback-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	_, err := cw.PutMetricAlarm(ctx, &cloudwatch.PutMetricAlarmInput{
		AlarmName: aws.String(alarmName), Namespace: aws.String("Orders"), MetricName: aws.String("Errors"),
		Statistic: cwtypes.StatisticSum, Period: aws.Int32(60), EvaluationPeriods: aws.Int32(1), Threshold: aws.Float64(1),
		ComparisonOperator: cwtypes.ComparisonOperatorGreaterThanOrEqualToThreshold,
	})
	require.NoError(t, err)
	alarms, err := cw.DescribeAlarms(ctx, &cloudwatch.DescribeAlarmsInput{AlarmNames: []string{alarmName}})
	require.NoError(t, err)
	alarmARN := alarms.MetricAlarms[0].AlarmArn

	app, err := c.CreateApplication(ctx, &appconfig.CreateApplicationInput{Name: aws.String("checkout")})
	require.NoError(t, err)
	monitored, err := c.CreateEnvironment(ctx, &appconfig.CreateEnvironmentInput{ApplicationId: app.Id, Name: aws.String("prod"),
		Monitors: []appconfigtypes.Monitor{{AlarmArn: alarmARN}}})
	require.NoError(t, err)
	param := "/checkout/config-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	ssmc := ssmClient()
	_, err = ssmc.PutParameter(ctx, &ssm.PutParameterInput{Name: aws.String(param), Value: aws.String("mode=a"), Type: ssmtypes.ParameterTypeString})
	require.NoError(t, err)
	_, err = ssmc.PutParameter(ctx, &ssm.PutParameterInput{Name: aws.String(param), Value: aws.String("mode=b"), Type: ssmtypes.ParameterTypeString, Overwrite: aws.Bool(true)})
	require.NoError(t, err)
	profile, err := c.CreateConfigurationProfile(ctx, &appconfig.CreateConfigurationProfileInput{ApplicationId: app.Id, Name: aws.String("mode"),
		LocationUri: aws.String("ssm-parameter://" + param), RetrievalRoleArn: aws.String("arn:aws:iam::" + appconfigAccountID(t) + ":role/appconfig-retrieval")})
	require.NoError(t, err)
	strategyID := appconfigImmediate(t, ctx, c)

	first, err := c.StartDeployment(ctx, &appconfig.StartDeploymentInput{ApplicationId: app.Id, EnvironmentId: monitored.Id,
		DeploymentStrategyId: aws.String(strategyID), ConfigurationProfileId: profile.Id, ConfigurationVersion: aws.String("1")})
	require.NoError(t, err)
	assert.Equal(t, appconfigtypes.DeploymentStateComplete, first.State)
	baking, err := c.StartDeployment(ctx, &appconfig.StartDeploymentInput{ApplicationId: app.Id, EnvironmentId: monitored.Id,
		DeploymentStrategyId: aws.String("AppConfig.AllAtOnce"), ConfigurationProfileId: profile.Id, ConfigurationVersion: aws.String("2"),
		LatestDeploymentNumber: aws.Int32(1)})
	require.NoError(t, err)
	assert.Equal(t, appconfigtypes.DeploymentStateBaking, baking.State)
	envNow, err := c.GetEnvironment(ctx, &appconfig.GetEnvironmentInput{ApplicationId: app.Id, EnvironmentId: monitored.Id})
	require.NoError(t, err)
	assert.Equal(t, appconfigtypes.EnvironmentStateDeploying, envNow.State)
	_, err = c.StartDeployment(ctx, &appconfig.StartDeploymentInput{ApplicationId: app.Id, EnvironmentId: monitored.Id,
		DeploymentStrategyId: aws.String(strategyID), ConfigurationProfileId: profile.Id, ConfigurationVersion: aws.String("2")})
	var conflict *appconfigtypes.ConflictException
	require.ErrorAs(t, err, &conflict)
	assert.Equal(t, "Environment "+aws.ToString(monitored.Id)+" currently has a state of DEPLOYING. The current deployment must finish before a new deployment can be started.",
		aws.ToString(conflict.Message))

	session, err := data.StartConfigurationSession(ctx, &appconfigdata.StartConfigurationSessionInput{
		ApplicationIdentifier: app.Id, EnvironmentIdentifier: monitored.Id, ConfigurationProfileIdentifier: aws.String("mode"),
		RequiredMinimumPollIntervalInSeconds: aws.Int32(15),
	})
	require.NoError(t, err)
	got, next := appconfigPoll(t, ctx, data, session.InitialConfigurationToken)
	assert.Equal(t, "mode=b", string(got.Configuration))
	assert.Equal(t, int32(15), got.NextPollIntervalInSeconds)
	_, err = data.GetLatestConfiguration(ctx, &appconfigdata.GetLatestConfigurationInput{ConfigurationToken: next})
	var early *appconfigdatatypes.BadRequestException
	require.ErrorAs(t, err, &early)
	params, ok := early.Details.(*appconfigdatatypes.BadRequestDetailsMemberInvalidParameters)
	require.True(t, ok)
	assert.Equal(t, appconfigdatatypes.InvalidParameterProblemPollIntervalNotSatisfied, params.Value["ConfigurationToken"].Problem)

	_, err = cw.SetAlarmState(ctx, &cloudwatch.SetAlarmStateInput{AlarmName: aws.String(alarmName), StateValue: cwtypes.StateValueAlarm, StateReason: aws.String("errors spiked")})
	require.NoError(t, err)
	rolled, err := c.GetDeployment(ctx, &appconfig.GetDeploymentInput{ApplicationId: app.Id, EnvironmentId: monitored.Id, DeploymentNumber: aws.Int32(2)})
	require.NoError(t, err)
	assert.Equal(t, appconfigtypes.DeploymentStateRolledBack, rolled.State)
	assert.Equal(t, appconfigtypes.TriggeredByCloudwatchAlarm, rolled.EventLog[0].TriggeredBy)
	envNow, err = c.GetEnvironment(ctx, &appconfig.GetEnvironmentInput{ApplicationId: app.Id, EnvironmentId: monitored.Id})
	require.NoError(t, err)
	assert.Equal(t, appconfigtypes.EnvironmentStateRolledBack, envNow.State)
	legacy, err := c.GetConfiguration(ctx, &appconfig.GetConfigurationInput{Application: aws.String("checkout"), Environment: aws.String("prod"),
		Configuration: profile.Id, ClientId: aws.String("host-1")})
	require.NoError(t, err)
	assert.Equal(t, "mode=a", string(legacy.Content))

	plain, err := c.CreateEnvironment(ctx, &appconfig.CreateEnvironmentInput{ApplicationId: app.Id, Name: aws.String("staging")})
	require.NoError(t, err)
	for _, version := range []string{"1", "2"} {
		_, err = c.StartDeployment(ctx, &appconfig.StartDeploymentInput{ApplicationId: app.Id, EnvironmentId: plain.Id,
			DeploymentStrategyId: aws.String(strategyID), ConfigurationProfileId: profile.Id, ConfigurationVersion: aws.String(version)})
		require.NoError(t, err)
	}
	_, err = c.StopDeployment(ctx, &appconfig.StopDeploymentInput{ApplicationId: app.Id, EnvironmentId: plain.Id, DeploymentNumber: aws.Int32(2)})
	var refused *appconfigtypes.BadRequestException
	require.ErrorAs(t, err, &refused)
	reverted, err := c.StopDeployment(ctx, &appconfig.StopDeploymentInput{ApplicationId: app.Id, EnvironmentId: plain.Id,
		DeploymentNumber: aws.Int32(2), AllowRevert: aws.Bool(true)})
	require.NoError(t, err)
	assert.Equal(t, appconfigtypes.DeploymentStateReverted, reverted.State)
	legacy, err = c.GetConfiguration(ctx, &appconfig.GetConfigurationInput{Application: app.Id, Environment: plain.Id,
		Configuration: profile.Id, ClientId: aws.String("host-1"), ClientConfigurationVersion: aws.String("1")})
	require.NoError(t, err)
	assert.Empty(t, legacy.Content)
	assert.Equal(t, "1", aws.ToString(legacy.ConfigurationVersion))
}

func TestAppConfig_FeatureFlags(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c := appconfigClient()
	data := appconfigDataClient()
	app, err := c.CreateApplication(ctx, &appconfig.CreateApplicationInput{Name: aws.String("storefront")})
	require.NoError(t, err)
	env, err := c.CreateEnvironment(ctx, &appconfig.CreateEnvironmentInput{ApplicationId: app.Id, Name: aws.String("prod")})
	require.NoError(t, err)
	profile, err := c.CreateConfigurationProfile(ctx, &appconfig.CreateConfigurationProfileInput{ApplicationId: app.Id, Name: aws.String("flags"),
		LocationUri: aws.String("hosted"), Type: aws.String("AWS.AppConfig.FeatureFlags")})
	require.NoError(t, err)
	_, err = c.CreateHostedConfigurationVersion(ctx, &appconfig.CreateHostedConfigurationVersionInput{ApplicationId: app.Id, ConfigurationProfileId: profile.Id,
		Content: []byte(`{"flags":{"checkout":{"name":"Checkout"}},"values":{}}`), ContentType: aws.String("application/json")})
	var invalid *appconfigtypes.BadRequestException
	require.ErrorAs(t, err, &invalid)
	assert.Equal(t, appconfigtypes.BadRequestReasonInvalidConfiguration, invalid.Reason)

	flags := `{"version":"1","flags":{"checkout":{"name":"Checkout","attributes":{"limit":{"constraints":{"type":"number"}}}},"banner":{"name":"Banner"}},` +
		`"values":{"checkout":{"enabled":true,"limit":5},"banner":{"enabled":false}}}`
	v, err := c.CreateHostedConfigurationVersion(ctx, &appconfig.CreateHostedConfigurationVersionInput{ApplicationId: app.Id, ConfigurationProfileId: profile.Id,
		Content: []byte(flags), ContentType: aws.String("application/json")})
	require.NoError(t, err)
	strategyID := appconfigImmediate(t, ctx, c)
	_, err = c.StartDeployment(ctx, &appconfig.StartDeploymentInput{ApplicationId: app.Id, EnvironmentId: env.Id, DeploymentStrategyId: aws.String(strategyID),
		ConfigurationProfileId: profile.Id, ConfigurationVersion: aws.String(strconv.Itoa(int(v.VersionNumber)))})
	require.NoError(t, err)
	session, err := data.StartConfigurationSession(ctx, &appconfigdata.StartConfigurationSessionInput{
		ApplicationIdentifier: app.Id, EnvironmentIdentifier: env.Id, ConfigurationProfileIdentifier: profile.Id})
	require.NoError(t, err)
	out, _ := appconfigPoll(t, ctx, data, session.InitialConfigurationToken)
	var evaluated map[string]map[string]any
	require.NoError(t, json.Unmarshal(out.Configuration, &evaluated))
	assert.Equal(t, map[string]map[string]any{"checkout": {"enabled": true, "limit": float64(5)}, "banner": {"enabled": false}}, evaluated)
	_, err = c.GetConfiguration(ctx, &appconfig.GetConfigurationInput{Application: app.Id, Environment: env.Id,
		Configuration: profile.Id, ClientId: aws.String("host-1")})
	require.ErrorAs(t, err, &invalid)

	_, err = data.StartConfigurationSession(ctx, &appconfigdata.StartConfigurationSessionInput{
		ApplicationIdentifier: app.Id, EnvironmentIdentifier: aws.String("nowhere"), ConfigurationProfileIdentifier: profile.Id})
	var notFound *appconfigdatatypes.ResourceNotFoundException
	require.True(t, errors.As(err, &notFound))
	assert.Equal(t, appconfigdatatypes.ResourceTypeEnvironment, notFound.ResourceType)
}

// Amplify, Amazon API Gateway and AWS AppConfig share the /tags/{arn} path on
// their own endpoints.
func TestAppConfig_AmplifyTagsShareThePath(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	amp := amplifyClient()
	created, err := amp.CreateApp(ctx, &amplify.CreateAppInput{Name: aws.String("tagged-app")})
	require.NoError(t, err)
	arn := created.App.AppArn
	_, err = amp.TagResource(ctx, &amplify.TagResourceInput{ResourceArn: arn, Tags: map[string]string{"owner": "web"}})
	require.NoError(t, err)
	tags, err := amp.ListTagsForResource(ctx, &amplify.ListTagsForResourceInput{ResourceArn: arn})
	require.NoError(t, err)
	assert.Equal(t, "web", tags.Tags["owner"])
	_, err = amp.UntagResource(ctx, &amplify.UntagResourceInput{ResourceArn: arn, TagKeys: []string{"owner"}})
	require.NoError(t, err)
	tags, err = amp.ListTagsForResource(ctx, &amplify.ListTagsForResourceInput{ResourceArn: arn})
	require.NoError(t, err)
	assert.NotContains(t, tags.Tags, "owner")
}

// An HTTP API's AppConfig-GetConfiguration integration answers with the
// configuration deployed to the environment it names.
func TestAPIGatewayV2_AppConfigSubtype(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c := appconfigClient()
	app, err := c.CreateApplication(ctx, &appconfig.CreateApplicationInput{Name: aws.String("gateway-config")})
	require.NoError(t, err)
	env, err := c.CreateEnvironment(ctx, &appconfig.CreateEnvironmentInput{ApplicationId: app.Id, Name: aws.String("live")})
	require.NoError(t, err)
	profile, err := c.CreateConfigurationProfile(ctx, &appconfig.CreateConfigurationProfileInput{ApplicationId: app.Id,
		Name: aws.String("routes"), LocationUri: aws.String("hosted")})
	require.NoError(t, err)
	_, err = c.CreateHostedConfigurationVersion(ctx, &appconfig.CreateHostedConfigurationVersionInput{ApplicationId: app.Id,
		ConfigurationProfileId: profile.Id, Content: []byte(`{"mode":"blue"}`), ContentType: aws.String("application/json")})
	require.NoError(t, err)
	_, err = c.StartDeployment(ctx, &appconfig.StartDeploymentInput{ApplicationId: app.Id, EnvironmentId: env.Id,
		DeploymentStrategyId: aws.String(appconfigImmediate(t, ctx, c)), ConfigurationProfileId: profile.Id, ConfigurationVersion: aws.String("1")})
	require.NoError(t, err)

	role := createServiceRole(t, uniquename.New("v2-appconfig"), "apigateway.amazonaws.com", "appconfig:GetConfiguration")
	gw := apigwv2Client()
	apiID := apigwv2HTTPAPI(t, gw, "v2-execute-appconfig", nil)
	integration, err := gw.CreateIntegration(ctx, &apigatewayv2.CreateIntegrationInput{
		ApiId: aws.String(apiID), IntegrationType: apigwv2types.IntegrationTypeAwsProxy, IntegrationSubtype: aws.String("AppConfig-GetConfiguration"),
		PayloadFormatVersion: aws.String("1.0"), CredentialsArn: aws.String(role),
		RequestParameters: map[string]string{"Application": aws.ToString(app.Id), "Environment": "live",
			"Configuration": "routes", "ClientId": "$request.header.client-id"},
	})
	require.NoError(t, err)
	apigwv2Route(t, gw, apiID, "GET /config", aws.ToString(integration.IntegrationId), nil)
	_, err = gw.CreateStage(ctx, &apigatewayv2.CreateStageInput{ApiId: aws.String(apiID), StageName: aws.String("$default"), AutoDeploy: aws.Bool(true)})
	require.NoError(t, err)

	got := apigwInvoke(t, apiID, http.MethodGet, "/config", "", map[string]string{"client-id": "edge-1"})
	require.Equal(t, http.StatusOK, got.status, got.body)
	assert.JSONEq(t, `{"mode":"blue"}`, got.body)
}
