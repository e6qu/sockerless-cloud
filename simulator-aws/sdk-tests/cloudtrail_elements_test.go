package aws_sdk_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/cloudfront"
	cftypes "github.com/aws/aws-sdk-go-v2/service/cloudfront/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	cttypes "github.com/aws/aws-sdk-go-v2/service/cloudtrail/types"
	"github.com/aws/aws-sdk-go-v2/service/cloudwatchlogs"
	"github.com/aws/aws-sdk-go-v2/service/efs"
	efstypes "github.com/aws/aws-sdk-go-v2/service/efs/types"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/lambda"
	lambdatypes "github.com/aws/aws-sdk-go-v2/service/lambda/types"
	"github.com/aws/aws-sdk-go-v2/service/organizations"
	"github.com/aws/aws-sdk-go-v2/service/route53"
	r53types "github.com/aws/aws-sdk-go-v2/service/route53/types"
	"github.com/aws/aws-sdk-go-v2/service/ssm"
	ssmtypes "github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ctRecordWith returns the CloudTrailEvent record of the named event whose
// requestParameters hold member with value.
func ctRecordWith(t *testing.T, ct *cloudtrail.Client, eventName, member, value string) map[string]any {
	t.Helper()
	for _, e := range ctLookup(t, ct, cttypes.LookupAttributeKeyEventName, eventName) {
		var record map[string]any
		require.NoError(t, json.Unmarshal([]byte(aws.ToString(e.CloudTrailEvent)), &record))
		if params, _ := record["requestParameters"].(map[string]any); params[member] == value {
			return record
		}
	}
	t.Fatalf("no %s event whose requestParameters.%s is %q", eventName, member, value)
	return nil
}

// TestCloudTrailRecordsRequestParametersSDK expects an awsJson call's record
// to carry its members under lower camel case names, as the examples of
// cloudtrail-log-file-examples spell them: the sensitive parameter value
// withheld, a tag map's keys as sent, and a failed call's responseElements
// null.
func TestCloudTrailRecordsRequestParametersSDK(t *testing.T) {
	t.Parallel()
	ct := cloudTrailClient()

	const parameter = "/ct-elements/db-password"
	sm := ssmClient()
	_, err := sm.PutParameter(ctx, &ssm.PutParameterInput{Name: aws.String(parameter), Value: aws.String("hunter2"),
		Type: ssmtypes.ParameterTypeString, Description: aws.String("database password")})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = sm.DeleteParameter(ctx, &ssm.DeleteParameterInput{Name: aws.String(parameter)}) })
	put := ctRecordWith(t, ct, "PutParameter", "name", parameter)
	assert.Equal(t, map[string]any{"name": parameter, "value": "****", "type": "String", "description": "database password"},
		put["requestParameters"], "the model marks a parameter's value sensitive")
	assert.Equal(t, map[string]any{"version": float64(1), "tier": "Standard"}, put["responseElements"])
	_, err = sm.GetParameter(ctx, &ssm.GetParameterInput{Name: aws.String(parameter)})
	require.NoError(t, err)
	read := ctRecordWith(t, ct, "GetParameter", "name", parameter)
	assert.Contains(t, read, "responseElements")
	assert.Nil(t, read["responseElements"], "a read-only call records null responseElements")

	const group = "/ct-elements/app"
	logs := cwLogsClient()
	_, err = logs.CreateLogGroup(ctx, &cloudwatchlogs.CreateLogGroupInput{LogGroupName: aws.String(group),
		Tags: map[string]string{"Cost-Center": "42"}})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = logs.DeleteLogGroup(ctx, &cloudwatchlogs.DeleteLogGroupInput{LogGroupName: aws.String(group)})
	})
	created := ctRecordWith(t, ct, "CreateLogGroup", "logGroupName", group)
	assert.Equal(t, map[string]any{"Cost-Center": "42"}, created["requestParameters"].(map[string]any)["tags"],
		"a map's keys are data, not member names")
	assert.Contains(t, created, "responseElements")
	assert.Nil(t, created["responseElements"], "CreateLogGroup answers no members")

	const trail = "ct-elements-missing-trail"
	_, err = ct.UpdateTrail(ctx, &cloudtrail.UpdateTrailInput{Name: aws.String(trail), IsMultiRegionTrail: aws.Bool(true)})
	require.Error(t, err)
	failed := ctRecordWith(t, ct, "UpdateTrail", "name", trail)
	assert.Equal(t, "TrailNotFoundException", failed["errorCode"])
	assert.Equal(t, map[string]any{"name": trail, "isMultiRegionTrail": true}, failed["requestParameters"])
	assert.Contains(t, failed, "responseElements")
	assert.Nil(t, failed["responseElements"], "a failed call answers no elements")
}

// TestCloudTrailRecordsCreateAccountSDK expects the CreateAccount record
// organizations-cloudtrail shows: the account's name and email withheld in
// both the parameters and the response, and the request time written
// "Sep 16, 2020 9:20:50 PM".
func TestCloudTrailRecordsCreateAccountSDK(t *testing.T) {
	t.Parallel()
	ct := cloudTrailClient()
	org := orgClient()
	name := uniquename.New("ct-elements")
	created, err := org.CreateAccount(ctx, &organizations.CreateAccountInput{AccountName: aws.String(name), Email: aws.String(name + "@sim.invalid")})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = org.RemoveAccountFromOrganization(ctx, &organizations.RemoveAccountFromOrganizationInput{AccountId: created.CreateAccountStatus.AccountId})
	})
	requestID := aws.ToString(created.CreateAccountStatus.Id)

	var record map[string]any
	for _, e := range ctLookup(t, ct, cttypes.LookupAttributeKeyEventName, "CreateAccount") {
		var candidate map[string]any
		require.NoError(t, json.Unmarshal([]byte(aws.ToString(e.CloudTrailEvent)), &candidate))
		response, _ := candidate["responseElements"].(map[string]any)
		if status, _ := response["createAccountStatus"].(map[string]any); status["id"] == requestID {
			record = candidate
		}
	}
	require.NotNil(t, record, "no CreateAccount event for %s", requestID)
	params := record["requestParameters"].(map[string]any)
	assert.Equal(t, "****", params["accountName"])
	assert.Equal(t, "****", params["email"])
	status := record["responseElements"].(map[string]any)["createAccountStatus"].(map[string]any)
	assert.Equal(t, "****", status["accountName"])
	assert.Regexp(t, `^[A-Z][a-z]{2} \d{1,2}, \d{4} \d{1,2}:\d{2}:\d{2} [AP]M$`, status["requestedTimestamp"])
}

// TestCloudTrailRecordsQueryParametersSDK expects the records of IAM's
// awsQuery calls that cloudtrail-log-file-examples shows: CreateUser's
// userName parameter and the created user as its response, its createDate
// written "Jul 19, 2023 9:25:09 PM", and AddUserToGroup's two names with null
// responseElements.
func TestCloudTrailRecordsQueryParametersSDK(t *testing.T) {
	t.Parallel()
	ct := cloudTrailClient()
	identities := iamClient()
	user, group := uniquename.New("ct-query-user"), uniquename.New("ct-query-group")
	created, err := identities.CreateUser(ctx, &iam.CreateUserInput{UserName: aws.String(user)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = identities.DeleteUser(ctx, &iam.DeleteUserInput{UserName: aws.String(user)}) })
	_, err = identities.CreateGroup(ctx, &iam.CreateGroupInput{GroupName: aws.String(group)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = identities.DeleteGroup(ctx, &iam.DeleteGroupInput{GroupName: aws.String(group)}) })
	_, err = identities.AddUserToGroup(ctx, &iam.AddUserToGroupInput{GroupName: aws.String(group), UserName: aws.String(user)})
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = identities.RemoveUserFromGroup(ctx, &iam.RemoveUserFromGroupInput{GroupName: aws.String(group), UserName: aws.String(user)})
	})

	createUser := ctRecordWith(t, ct, "CreateUser", "userName", user)
	assert.Equal(t, map[string]any{"userName": user}, createUser["requestParameters"])
	got := createUser["responseElements"].(map[string]any)["user"].(map[string]any)
	assert.Equal(t, user, got["userName"])
	assert.Equal(t, aws.ToString(created.User.Arn), got["arn"])
	assert.Equal(t, aws.ToString(created.User.UserId), got["userId"])
	assert.Equal(t, "/", got["path"])
	assert.Equal(t, created.User.CreateDate.UTC().Format("Jan 2, 2006 3:04:05 PM"), got["createDate"])

	added := ctRecordWith(t, ct, "AddUserToGroup", "userName", user)
	assert.Equal(t, map[string]any{"groupName": group, "userName": user}, added["requestParameters"])
	assert.Contains(t, added, "responseElements")
	assert.Nil(t, added["responseElements"], "AddUserToGroup answers no result")
}

// TestCloudTrailRecordsRESTParametersSDK expects a restJson1 call's record to
// carry its members, from the path, the query string and the body alike,
// under lower camel case names, as efs-logging-using-cloudtrail and
// lambda-logging-using-cloudtrail show: the file system's id from the
// TagResource path beside its tags, and Lambda's versioned event names with
// CreateFunction's Environment left out.
func TestCloudTrailRecordsRESTParametersSDK(t *testing.T) {
	t.Parallel()
	ct := cloudTrailClient()
	files := efsClient()
	token := uniquename.New("ct-rest-fs")
	fs, err := files.CreateFileSystem(ctx, &efs.CreateFileSystemInput{CreationToken: aws.String(token)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = files.DeleteFileSystem(ctx, &efs.DeleteFileSystemInput{FileSystemId: fs.FileSystemId}) })
	_, err = files.TagResource(ctx, &efs.TagResourceInput{
		ResourceId: fs.FileSystemId, Tags: []efstypes.Tag{{Key: aws.String("team"), Value: aws.String("storage")}},
	})
	require.NoError(t, err)

	created := ctRecordWith(t, ct, "CreateFileSystem", "creationToken", token)
	assert.Equal(t, aws.ToString(fs.FileSystemId), created["responseElements"].(map[string]any)["fileSystemId"])
	assert.Equal(t, fs.CreationTime.UTC().Format("Jan 2, 2006 3:04:05 PM"), created["responseElements"].(map[string]any)["creationTime"])
	tagged := ctRecordWith(t, ct, "TagResource", "resourceId", aws.ToString(fs.FileSystemId))
	assert.Equal(t, []any{map[string]any{"key": "team", "value": "storage"}}, tagged["requestParameters"].(map[string]any)["tags"])

	functions := lambdaClient()
	name := uniquename.New("ct-rest-fn")
	fn, err := functions.CreateFunction(ctx, &lambda.CreateFunctionInput{
		FunctionName: aws.String(name),
		Role:         aws.String(serviceRole(t, "lambda.amazonaws.com")),
		PackageType:  lambdatypes.PackageTypeImage,
		Code:         &lambdatypes.FunctionCode{ImageUri: aws.String("123456789012.dkr.ecr.us-east-1.amazonaws.com/x:latest")},
		Environment:  &lambdatypes.Environment{Variables: map[string]string{"STAGE": "test"}},
	})
	require.NoError(t, err)
	_, err = functions.TagResource(ctx, &lambda.TagResourceInput{Resource: fn.FunctionArn, Tags: map[string]string{"Team": "compute"}})
	require.NoError(t, err)
	_, err = functions.DeleteFunction(ctx, &lambda.DeleteFunctionInput{FunctionName: aws.String(name)})
	require.NoError(t, err)

	create := ctRecordWith(t, ct, "CreateFunction20150331", "functionName", name)
	params := create["requestParameters"].(map[string]any)
	assert.NotContains(t, params, "environment")
	assert.Equal(t, map[string]any{"imageUri": "123456789012.dkr.ecr.us-east-1.amazonaws.com/x:latest"}, params["code"])
	assert.Equal(t, aws.ToString(fn.FunctionArn), create["responseElements"].(map[string]any)["functionArn"])
	tag := ctRecordWith(t, ct, "TagResource20170331v2", "resource", aws.ToString(fn.FunctionArn))
	assert.Equal(t, map[string]any{"Team": "compute"}, tag["requestParameters"].(map[string]any)["tags"])
	deleted := ctRecordWith(t, ct, "DeleteFunction20150331", "functionName", name)
	assert.Equal(t, map[string]any{"functionName": name}, deleted["requestParameters"])
	assert.Nil(t, deleted["responseElements"])
}

// TestCloudTrailRecordsRESTXMLParametersSDK expects an Amazon Route 53 call's
// record to carry its XML body's members as route53-logging-using-cloudtrail
// shows them: the path label beside the body, a wrapped list as an array, TTL
// spelled tTL, a header member in responseElements and the change's
// submittedAt under CloudTrail's time layout.
func TestCloudTrailRecordsRESTXMLParametersSDK(t *testing.T) {
	t.Parallel()
	ct := cloudTrailClient()
	r53 := r53Client()
	domain := uniquename.New("ct-xml") + ".example.com."
	reference := uniquename.New("ct-xml-zone")
	zone, err := r53.CreateHostedZone(ctx, &route53.CreateHostedZoneInput{Name: aws.String(domain), CallerReference: aws.String(reference)})
	require.NoError(t, err)
	zoneID := strings.TrimPrefix(aws.ToString(zone.HostedZone.Id), "/hostedzone/")
	changedSet := &r53types.ResourceRecordSet{
		Name: aws.String("prod." + domain), Type: r53types.RRTypeA, TTL: aws.Int64(300),
		ResourceRecords: []r53types.ResourceRecord{{Value: aws.String("192.0.1.1")}, {Value: aws.String("192.0.1.2")}},
	}
	changed, err := r53.ChangeResourceRecordSets(ctx, &route53.ChangeResourceRecordSetsInput{
		HostedZoneId: aws.String(zoneID),
		ChangeBatch: &r53types.ChangeBatch{Comment: aws.String("Adding subdomains"), Changes: []r53types.Change{{
			Action: r53types.ChangeActionCreate, ResourceRecordSet: changedSet,
		}}},
	})
	require.NoError(t, err)
	_, err = r53.DeleteHostedZone(ctx, &route53.DeleteHostedZoneInput{Id: aws.String(zoneID)})
	require.Error(t, err, "a zone holding records beyond its SOA and NS sets refuses deletion")
	t.Cleanup(func() {
		_, _ = r53.ChangeResourceRecordSets(ctx, &route53.ChangeResourceRecordSetsInput{
			HostedZoneId: aws.String(zoneID),
			ChangeBatch: &r53types.ChangeBatch{Changes: []r53types.Change{{
				Action: r53types.ChangeActionDelete, ResourceRecordSet: changedSet,
			}}},
		})
		_, _ = r53.DeleteHostedZone(ctx, &route53.DeleteHostedZoneInput{Id: aws.String(zoneID)})
	})

	created := ctRecordWith(t, ct, "CreateHostedZone", "callerReference", reference)
	response := created["responseElements"].(map[string]any)
	assert.Equal(t, "https://route53.amazonaws.com/2013-04-01/hostedzone/"+zoneID, response["location"])
	assert.Equal(t, aws.ToString(zone.HostedZone.Id), response["hostedZone"].(map[string]any)["id"])

	record := ctRecordWith(t, ct, "ChangeResourceRecordSets", "hostedZoneId", zoneID)
	assert.Equal(t, map[string]any{
		"comment": "Adding subdomains",
		"changes": []any{map[string]any{
			"action": "CREATE",
			"resourceRecordSet": map[string]any{
				"name": "prod." + domain, "type": "A", "tTL": float64(300),
				"resourceRecords": []any{map[string]any{"value": "192.0.1.1"}, map[string]any{"value": "192.0.1.2"}},
			},
		}},
	}, record["requestParameters"].(map[string]any)["changeBatch"])
	info := record["responseElements"].(map[string]any)["changeInfo"].(map[string]any)
	assert.Equal(t, aws.ToString(changed.ChangeInfo.Id), info["id"])
	assert.Equal(t, changed.ChangeInfo.SubmittedAt.UTC().Format("Jan 2, 2006 3:04:05 PM"), info["submittedAt"])

	refused := ctRecordWith(t, ct, "DeleteHostedZone", "id", zoneID)
	assert.Equal(t, "HostedZoneNotEmpty", refused["errorCode"])
	assert.Nil(t, refused["responseElements"])
}

// TestCloudTrailRecordsCloudFrontPayloadSDK expects an Amazon CloudFront call
// whose XML body is its payload to record that payload under the member's
// name, as cloudfront-logging-using-cloudtrail shows distributionConfig: a
// wrapped list beside its quantity, the comment hidden, and the ETag and
// Location headers in responseElements.
func TestCloudTrailRecordsCloudFrontPayloadSDK(t *testing.T) {
	t.Parallel()
	ct := cloudTrailClient()
	c := cfClient()
	reference := uniquename.New("ct-cf")
	config := &cftypes.DistributionConfig{
		CallerReference: aws.String(reference),
		Comment:         aws.String("kept out of the trail"),
		Enabled:         aws.Bool(true),
		Origins: &cftypes.Origins{Quantity: aws.Int32(1), Items: []cftypes.Origin{{
			Id: aws.String("o1"), DomainName: aws.String("example.com"),
			CustomOriginConfig: &cftypes.CustomOriginConfig{
				HTTPPort: aws.Int32(80), HTTPSPort: aws.Int32(443), OriginProtocolPolicy: cftypes.OriginProtocolPolicyHttpOnly,
			},
		}}},
		DefaultCacheBehavior: &cftypes.DefaultCacheBehavior{
			TargetOriginId: aws.String("o1"), ViewerProtocolPolicy: cftypes.ViewerProtocolPolicyAllowAll,
			ForwardedValues: &cftypes.ForwardedValues{QueryString: aws.Bool(false), Cookies: &cftypes.CookiePreference{Forward: cftypes.ItemSelectionNone}},
			MinTTL:          aws.Int64(0),
		},
	}
	created, err := c.CreateDistribution(ctx, &cloudfront.CreateDistributionInput{DistributionConfig: config})
	require.NoError(t, err)
	id := aws.ToString(created.Distribution.Id)
	config.Comment = aws.String("still kept out")
	_, err = c.UpdateDistribution(ctx, &cloudfront.UpdateDistributionInput{Id: aws.String(id), IfMatch: created.ETag, DistributionConfig: config})
	require.NoError(t, err)

	var create map[string]any
	for _, e := range ctLookup(t, ct, cttypes.LookupAttributeKeyEventName, "CreateDistribution") {
		var record map[string]any
		require.NoError(t, json.Unmarshal([]byte(aws.ToString(e.CloudTrailEvent)), &record))
		params, _ := record["requestParameters"].(map[string]any)
		if sent, _ := params["distributionConfig"].(map[string]any); sent["callerReference"] == reference {
			create = record
		}
	}
	require.NotNil(t, create, "no CreateDistribution event for %s", reference)
	sent := create["requestParameters"].(map[string]any)["distributionConfig"].(map[string]any)
	assert.Equal(t, "HIDDEN_DUE_TO_SECURITY_REASONS", sent["comment"])
	origins := sent["origins"].(map[string]any)
	assert.Equal(t, float64(1), origins["quantity"])
	assert.Equal(t, "o1", origins["items"].([]any)[0].(map[string]any)["id"])
	answered := create["responseElements"].(map[string]any)
	assert.Equal(t, aws.ToString(created.ETag), answered["eTag"])
	assert.Equal(t, aws.ToString(created.Location), answered["location"])
	distribution := answered["distribution"].(map[string]any)
	assert.Equal(t, aws.ToString(created.Distribution.ARN), distribution["aRN"])
	assert.Equal(t, "HIDDEN_DUE_TO_SECURITY_REASONS", distribution["distributionConfig"].(map[string]any)["comment"])

	update := ctRecordWith(t, ct, "UpdateDistribution", "id", id)
	assert.Equal(t, aws.ToString(created.ETag), update["requestParameters"].(map[string]any)["ifMatch"])
	assert.Equal(t, "HIDDEN_DUE_TO_SECURITY_REASONS",
		update["requestParameters"].(map[string]any)["distributionConfig"].(map[string]any)["comment"])
}

// TestCloudTrailRecordsRefusedCallSDK expects a call IAM refuses to be
// recorded under its errorCode with null parameters, as the AccessDenied
// record of lambda-logging-using-cloudtrail shows.
func TestCloudTrailRecordsRefusedCallSDK(t *testing.T) {
	t.Parallel()
	akid, secret := restrictedCredential(t, "ct-refused",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"ssm:GetParameter","Resource":"*"}]}`)
	restricted := ssm.NewFromConfig(keyConfig(akid, secret), func(o *ssm.Options) { o.BaseEndpoint = aws.String(baseURL) })
	_, err := restricted.PutParameter(ctx, &ssm.PutParameterInput{
		Name: aws.String("/" + uniquename.New("ct-refused")), Value: aws.String("v"), Type: ssmtypes.ParameterTypeString,
	})
	require.Error(t, err)

	for _, e := range ctLookup(t, cloudTrailClient(), cttypes.LookupAttributeKeyAccessKeyId, akid) {
		var record map[string]any
		require.NoError(t, json.Unmarshal([]byte(aws.ToString(e.CloudTrailEvent)), &record))
		if record["eventName"] != "PutParameter" {
			continue
		}
		assert.Equal(t, "AccessDeniedException", record["errorCode"])
		assert.Contains(t, record, "requestParameters")
		assert.Nil(t, record["requestParameters"])
		assert.Nil(t, record["responseElements"])
		return
	}
	t.Fatal("no PutParameter event for the refused call")
}
