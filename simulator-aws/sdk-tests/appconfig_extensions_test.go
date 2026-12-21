package aws_sdk_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/appconfig"
	appconfigtypes "github.com/aws/aws-sdk-go-v2/service/appconfig/types"
	"github.com/aws/aws-sdk-go-v2/service/appconfigdata"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// appconfigExtensionCallback receives each payload AWS AppConfig hands the
// extension's Lambda function and answers it with the reply the test gives.
type appconfigExtensionCallback struct {
	url      string
	payloads chan map[string]any
	replies  chan string
}

func newAppConfigExtensionCallback(t *testing.T) *appconfigExtensionCallback {
	t.Helper()
	ln, err := net.Listen("tcp", "0.0.0.0:0")
	require.NoError(t, err)
	c := &appconfigExtensionCallback{payloads: make(chan map[string]any), replies: make(chan string)}
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		if err := json.Unmarshal(body, &payload); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		select {
		case c.payloads <- payload:
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write([]byte(<-c.replies))
	})}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() { _ = server.Close() })
	c.url = fmt.Sprintf("http://host.docker.internal:%d/invoke", ln.Addr().(*net.TCPAddr).Port)
	return c
}

// answer waits for the function's next payload, checks its Type, and
// answers it with reply.
func (c *appconfigExtensionCallback) answer(t *testing.T, kind, reply string) map[string]any {
	t.Helper()
	select {
	case payload := <-c.payloads:
		require.Equal(t, kind, payload["Type"])
		c.replies <- reply
		return payload
	case <-time.After(2 * time.Minute):
		t.Fatalf("AWS AppConfig did not invoke the extension at %s", kind)
		return nil
	}
}

// receiveTypes long-polls the queue until it holds n messages and returns
// each message's Type.
func receiveTypes(t *testing.T, ctx context.Context, queueURL string, n int) []string {
	t.Helper()
	q := sqsClient()
	var kinds []string
	for len(kinds) < n {
		out, err := q.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{QueueUrl: aws.String(queueURL), WaitTimeSeconds: 20, MaxNumberOfMessages: 10})
		require.NoError(t, err)
		require.NotEmpty(t, out.Messages, "the queue received %v of %d messages", kinds, n)
		for _, m := range out.Messages {
			var body struct{ Type string }
			require.NoError(t, json.Unmarshal([]byte(aws.ToString(m.Body)), &body))
			kinds = append(kinds, body.Type)
			_, err := q.DeleteMessage(ctx, &sqs.DeleteMessageInput{QueueUrl: aws.String(queueURL), ReceiptHandle: m.ReceiptHandle})
			require.NoError(t, err)
		}
	}
	return kinds
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

// TestAppConfig_Extensions defines a custom extension whose Lambda function
// transforms hosted configurations and deployed content and steers
// deployments, associates it and the AWS authored Amazon SQS notification
// extension, and follows the invocations through hosted versions, two
// deployments and the queue.
func TestAppConfig_Extensions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	c := appconfigClient()
	callback := newAppConfigExtensionCallback(t)

	name := uniquename.New("appconfig-ext")
	lc := lambdaClient()
	fn, err := lc.CreateFunction(ctx, &lambda.CreateFunctionInput{
		FunctionName: aws.String(name), Role: aws.String(lambdaRole(t)),
		PackageType: lambdatypes.PackageTypeImage, Code: &lambdatypes.FunctionCode{ImageUri: aws.String(lambdaHandlerImageName)},
		Architectures: nativeLambdaArchitectures(), Timeout: aws.Int32(60),
		Environment: &lambdatypes.Environment{Variables: map[string]string{"INVOCATION_CALLBACK_URL": callback.url}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = lc.DeleteFunction(ctx, &lambda.DeleteFunctionInput{FunctionName: fn.FunctionName}) })
	role := createServiceRole(t, uniquename.New("appconfig"), "appconfig.amazonaws.com", "lambda:InvokeFunction", "lambda:InvokeAsync")

	identity, err := stsClient().GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	require.NoError(t, err)
	queue, err := sqsClient().CreateQueue(ctx, &sqs.CreateQueueInput{QueueName: aws.String(name)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = sqsClient().DeleteQueue(ctx, &sqs.DeleteQueueInput{QueueUrl: queue.QueueUrl}) })
	queueARN := "arn:aws:sqs:us-east-1:" + aws.ToString(identity.Account) + ":" + name
	_, err = sqsClient().SetQueueAttributes(ctx, &sqs.SetQueueAttributesInput{QueueUrl: queue.QueueUrl, Attributes: map[string]string{
		"Policy": `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"appconfig.amazonaws.com"},` +
			`"Action":"sqs:SendMessage","Resource":"` + queueARN + `","Condition":{"StringEquals":{"aws:SourceAccount":"` + aws.ToString(identity.Account) + `"}}}]}`,
	}})
	require.NoError(t, err)

	lambdaAction := func(n string) []appconfigtypes.Action {
		return []appconfigtypes.Action{{Name: aws.String(n), Uri: fn.FunctionArn, RoleArn: aws.String(role)}}
	}
	ext, err := c.CreateExtension(ctx, &appconfig.CreateExtensionInput{
		Name: aws.String(name),
		Actions: map[string][]appconfigtypes.Action{
			"PRE_CREATE_HOSTED_CONFIGURATION_VERSION": lambdaAction("scrub"),
			"PRE_START_DEPLOYMENT":                    lambdaAction("stamp"),
			"AT_DEPLOYMENT_TICK":                      lambdaAction("guard"),
			"ON_DEPLOYMENT_COMPLETE":                  {{Name: aws.String("notify"), Uri: aws.String(queueARN)}},
		},
		Parameters: map[string]appconfigtypes.Parameter{"OWNER": {Required: true}, "TICKET": {Dynamic: true}},
	})
	require.NoError(t, err)
	assert.Equal(t, int32(1), ext.VersionNumber)
	assert.Equal(t, "arn:aws:appconfig:us-east-1:"+aws.ToString(identity.Account)+":extension/"+aws.ToString(ext.Id)+"/1", aws.ToString(ext.Arn))
	t.Cleanup(func() {
		_, _ = c.DeleteExtension(ctx, &appconfig.DeleteExtensionInput{ExtensionIdentifier: ext.Id, VersionNumber: aws.Int32(2)})
		_, _ = c.DeleteExtension(ctx, &appconfig.DeleteExtensionInput{ExtensionIdentifier: ext.Id})
	})

	_, err = c.CreateExtension(ctx, &appconfig.CreateExtensionInput{Name: aws.String(name), Actions: map[string][]appconfigtypes.Action{"ON_DEPLOYMENT_START": lambdaAction("x")}})
	var conflict *appconfigtypes.ConflictException
	require.ErrorAs(t, err, &conflict, "a second extension takes no name already in use")
	_, err = c.CreateExtension(ctx, &appconfig.CreateExtensionInput{Name: aws.String(name + "-bad"),
		Actions: map[string][]appconfigtypes.Action{"ON_DEPLOYMENT_START": lambdaAction("x")}, Parameters: map[string]appconfigtypes.Parameter{"P": {Required: true, Dynamic: true}}})
	var badRequest *appconfigtypes.BadRequestException
	require.ErrorAs(t, err, &badRequest, "a dynamic parameter cannot be required")
	v2, err := c.CreateExtension(ctx, &appconfig.CreateExtensionInput{Name: aws.String(name), LatestVersionNumber: aws.Int32(1),
		Actions: map[string][]appconfigtypes.Action{"ON_DEPLOYMENT_START": lambdaAction("v2")}})
	require.NoError(t, err)
	assert.Equal(t, aws.ToString(ext.Id), aws.ToString(v2.Id), "a new version keeps the extension's ID")
	assert.Equal(t, int32(2), v2.VersionNumber)
	got, err := c.GetExtension(ctx, &appconfig.GetExtensionInput{ExtensionIdentifier: aws.String(name), VersionNumber: aws.Int32(1)})
	require.NoError(t, err)
	assert.Contains(t, got.Actions, "PRE_START_DEPLOYMENT", "GetExtension reads a version by the extension's name")

	listed, err := c.ListExtensions(ctx, &appconfig.ListExtensionsInput{})
	require.NoError(t, err)
	ids := map[string]string{}
	for _, e := range listed.Items {
		ids[aws.ToString(e.Id)] = aws.ToString(e.Arn)
	}
	assert.Equal(t, "arn:aws:appconfig:us-east-1::extension/AWS.AppConfig.DeploymentNotificationsToSqs/1", ids["AWS.AppConfig.DeploymentNotificationsToSqs"])
	assert.Contains(t, ids, aws.ToString(ext.Id))

	app, err := c.CreateApplication(ctx, &appconfig.CreateApplicationInput{Name: aws.String(name)})
	require.NoError(t, err)
	env, err := c.CreateEnvironment(ctx, &appconfig.CreateEnvironmentInput{ApplicationId: app.Id, Name: aws.String("live")})
	require.NoError(t, err)
	profile, err := c.CreateConfigurationProfile(ctx, &appconfig.CreateConfigurationProfileInput{ApplicationId: app.Id, Name: aws.String("settings"), LocationUri: aws.String("hosted")})
	require.NoError(t, err)
	appARN := "arn:aws:appconfig:us-east-1:" + aws.ToString(identity.Account) + ":application/" + aws.ToString(app.Id)
	envARN := appARN + "/environment/" + aws.ToString(env.Id)

	_, err = c.CreateExtensionAssociation(ctx, &appconfig.CreateExtensionAssociationInput{ExtensionIdentifier: ext.Id, ExtensionVersionNumber: aws.Int32(1), ResourceIdentifier: aws.String(appARN)})
	require.ErrorAs(t, err, &badRequest, "an association gives every required parameter")
	_, err = c.CreateExtensionAssociation(ctx, &appconfig.CreateExtensionAssociationInput{ExtensionIdentifier: ext.Id, ResourceIdentifier: aws.String(appARN + "x"),
		Parameters: map[string]string{"OWNER": "web"}})
	var notFound *appconfigtypes.ResourceNotFoundException
	require.ErrorAs(t, err, &notFound, "an association names an existing resource")
	assoc, err := c.CreateExtensionAssociation(ctx, &appconfig.CreateExtensionAssociationInput{ExtensionIdentifier: ext.Arn,
		ResourceIdentifier: aws.String(appARN), Parameters: map[string]string{"OWNER": "web"}})
	require.NoError(t, err)
	assert.Equal(t, int32(1), assoc.ExtensionVersionNumber, "an extension's ARN names its version")
	assert.Equal(t, aws.ToString(ext.Arn), aws.ToString(assoc.ExtensionArn))
	notifications, err := c.CreateExtensionAssociation(ctx, &appconfig.CreateExtensionAssociationInput{
		ExtensionIdentifier: aws.String("AWS.AppConfig.DeploymentNotificationsToSqs"), ResourceIdentifier: aws.String(envARN),
		Parameters: map[string]string{"queueArn": queueARN}})
	require.NoError(t, err)
	associations, err := c.ListExtensionAssociations(ctx, &appconfig.ListExtensionAssociationsInput{ResourceIdentifier: aws.String(envARN)})
	require.NoError(t, err)
	require.Len(t, associations.Items, 1)
	assert.Equal(t, aws.ToString(notifications.Id), aws.ToString(associations.Items[0].Id))

	created := make(chan error, 1)
	var version *appconfig.CreateHostedConfigurationVersionOutput
	go func() {
		var err error
		version, err = c.CreateHostedConfigurationVersion(ctx, &appconfig.CreateHostedConfigurationVersionInput{
			ApplicationId: app.Id, ConfigurationProfileId: profile.Id, Content: []byte("hello"), ContentType: aws.String("text/plain")})
		created <- err
	}()
	pre := callback.answer(t, "PreCreateHostedConfigurationVersion", `{"Content":"`+b64("hello!")+`"}`)
	require.NoError(t, <-created)
	assert.Equal(t, b64("hello"), pre["Content"])
	assert.Equal(t, "1", pre["ContentVersion"])
	assert.Equal(t, map[string]any{"OWNER": "web"}, pre["Parameters"])
	assert.Equal(t, "hello!", string(version.Content), "the action's content replaces the version's")

	go func() {
		_, err := c.CreateHostedConfigurationVersion(ctx, &appconfig.CreateHostedConfigurationVersionInput{
			ApplicationId: app.Id, ConfigurationProfileId: profile.Id, Content: []byte("secret"), ContentType: aws.String("text/plain")})
		created <- err
	}()
	pre = callback.answer(t, "PreCreateHostedConfigurationVersion", `{"Error":"BadRequestError","Message":"no secrets"}`)
	assert.Equal(t, b64("hello!"), pre["PreviousContent"].(map[string]any)["Content"])
	err = <-created
	require.ErrorAs(t, err, &badRequest, "an action's error refuses the version")
	assert.Contains(t, err.Error(), "no secrets")

	immediate := appconfigImmediate(t, ctx, c)
	started := make(chan *appconfig.StartDeploymentOutput, 1)
	go func() {
		out, err := c.StartDeployment(ctx, &appconfig.StartDeploymentInput{ApplicationId: app.Id, EnvironmentId: env.Id,
			ConfigurationProfileId: profile.Id, ConfigurationVersion: aws.String("1"), DeploymentStrategyId: aws.String(immediate),
			DynamicExtensionParameters: map[string]string{name + "#TICKET": "CHG-1"}})
		assert.NoError(t, err)
		started <- out
	}()
	pre = callback.answer(t, "PreStartDeployment", `{"Content":"`+b64("deployed")+`"}`)
	assert.Equal(t, map[string]any{"OWNER": "web", "TICKET": "CHG-1"}, pre["Parameters"], "a dynamic parameter reaches the action")
	assert.Equal(t, "live", pre["Environment"].(map[string]any)["Name"])
	first := <-started
	require.NotNil(t, first)
	require.Len(t, first.AppliedExtensions, 2)
	tick := callback.answer(t, "AtDeploymentTick", `{"Directive":"CONTINUE"}`)
	assert.Equal(t, "100.0", tick["PercentageComplete"])
	assert.ElementsMatch(t, []string{"OnDeploymentStart", "OnDeploymentComplete", "OnDeploymentComplete"}, receiveTypes(t, ctx, aws.ToString(queue.QueueUrl), 3))

	data := appconfigDataClient()
	session, err := data.StartConfigurationSession(ctx, &appconfigdata.StartConfigurationSessionInput{ApplicationIdentifier: app.Id,
		EnvironmentIdentifier: env.Id, ConfigurationProfileIdentifier: profile.Id})
	require.NoError(t, err)
	latest, _ := appconfigPoll(t, ctx, data, session.InitialConfigurationToken)
	assert.Equal(t, "deployed", string(latest.Configuration), "clients receive the content the PRE_START_DEPLOYMENT action returned")

	baking, err := c.CreateDeploymentStrategy(ctx, &appconfig.CreateDeploymentStrategyInput{Name: aws.String(name + "-bake"),
		DeploymentDurationInMinutes: aws.Int32(0), FinalBakeTimeInMinutes: 10, GrowthFactor: aws.Float32(100), GrowthType: appconfigtypes.GrowthTypeLinear})
	require.NoError(t, err)
	go func() {
		out, err := c.StartDeployment(ctx, &appconfig.StartDeploymentInput{ApplicationId: app.Id, EnvironmentId: env.Id,
			ConfigurationProfileId: profile.Id, ConfigurationVersion: aws.String("1"), DeploymentStrategyId: baking.Id})
		assert.NoError(t, err)
		started <- out
	}()
	callback.answer(t, "PreStartDeployment", `{}`)
	second := <-started
	require.NotNil(t, second)
	callback.answer(t, "AtDeploymentTick", `{"Directive":"ROLL_BACK","Description":"error budget spent"}`)
	assert.ElementsMatch(t, []string{"OnDeploymentStart", "OnDeploymentRolledBack"}, receiveTypes(t, ctx, aws.ToString(queue.QueueUrl), 2))
	rolled, err := c.GetDeployment(ctx, &appconfig.GetDeploymentInput{ApplicationId: app.Id, EnvironmentId: env.Id, DeploymentNumber: aws.Int32(second.DeploymentNumber)})
	require.NoError(t, err)
	assert.Equal(t, appconfigtypes.DeploymentStateRolledBack, rolled.State, "an AT_DEPLOYMENT_TICK action's ROLL_BACK rolls the deployment back")
	var rollback *appconfigtypes.DeploymentEvent
	for i, e := range rolled.EventLog {
		if e.EventType == appconfigtypes.DeploymentEventTypeRollbackStarted {
			rollback = &rolled.EventLog[i]
		}
	}
	require.NotNil(t, rollback)
	assert.Equal(t, "error budget spent", aws.ToString(rollback.Description))

	_, err = c.UpdateExtensionAssociation(ctx, &appconfig.UpdateExtensionAssociationInput{ExtensionAssociationId: assoc.Id, Parameters: map[string]string{"OWNER": "ops"}})
	require.NoError(t, err)
	gotAssoc, err := c.GetExtensionAssociation(ctx, &appconfig.GetExtensionAssociationInput{ExtensionAssociationId: assoc.Id})
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"OWNER": "ops"}, gotAssoc.Parameters)
	for _, id := range []*string{assoc.Id, notifications.Id} {
		_, err = c.DeleteExtensionAssociation(ctx, &appconfig.DeleteExtensionAssociationInput{ExtensionAssociationId: id})
		require.NoError(t, err)
	}
	_, err = c.GetExtensionAssociation(ctx, &appconfig.GetExtensionAssociationInput{ExtensionAssociationId: assoc.Id})
	require.ErrorAs(t, err, &notFound)
}
