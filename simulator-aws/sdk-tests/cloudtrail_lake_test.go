package aws_sdk_test

import (
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/cloudtrail"
	cttypes "github.com/aws/aws-sdk-go-v2/service/cloudtrail/types"
	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCloudTrail_EventDataStoreLifecycleSDK(t *testing.T) {
	t.Parallel()
	ct := cloudTrailClient()
	name := uniquename.New("ct-eds-lifecycle")

	created, err := ct.CreateEventDataStore(ctx, &cloudtrail.CreateEventDataStoreInput{
		Name:            aws.String(name),
		RetentionPeriod: aws.Int32(90),
	})
	require.NoError(t, err)
	arn := aws.ToString(created.EventDataStoreArn)
	require.NotEmpty(t, arn)
	assert.Equal(t, name, aws.ToString(created.Name))
	assert.Equal(t, cttypes.EventDataStoreStatusEnabled, created.Status)
	t.Cleanup(func() {
		_, _ = ct.DeleteEventDataStore(ctx, &cloudtrail.DeleteEventDataStoreInput{EventDataStore: aws.String(arn)})
	})

	got, err := ct.GetEventDataStore(ctx, &cloudtrail.GetEventDataStoreInput{EventDataStore: aws.String(arn)})
	require.NoError(t, err)
	assert.Equal(t, arn, aws.ToString(got.EventDataStoreArn))
	assert.Equal(t, int32(90), aws.ToInt32(got.RetentionPeriod))

	list, err := ct.ListEventDataStores(ctx, &cloudtrail.ListEventDataStoresInput{})
	require.NoError(t, err)
	found := false
	for _, eds := range list.EventDataStores {
		if aws.ToString(eds.EventDataStoreArn) == arn {
			found = true
		}
	}
	assert.True(t, found, "ListEventDataStores must include the new store")

	upd, err := ct.UpdateEventDataStore(ctx, &cloudtrail.UpdateEventDataStoreInput{
		EventDataStore:  aws.String(arn),
		RetentionPeriod: aws.Int32(120),
	})
	require.NoError(t, err)
	assert.Equal(t, int32(120), aws.ToInt32(upd.RetentionPeriod))

	_, err = ct.StopEventDataStoreIngestion(ctx, &cloudtrail.StopEventDataStoreIngestionInput{EventDataStore: aws.String(arn)})
	require.NoError(t, err)
	got, err = ct.GetEventDataStore(ctx, &cloudtrail.GetEventDataStoreInput{EventDataStore: aws.String(arn)})
	require.NoError(t, err)
	assert.Equal(t, cttypes.EventDataStoreStatusStoppedIngestion, got.Status)

	_, err = ct.StartEventDataStoreIngestion(ctx, &cloudtrail.StartEventDataStoreIngestionInput{EventDataStore: aws.String(arn)})
	require.NoError(t, err)
	got, err = ct.GetEventDataStore(ctx, &cloudtrail.GetEventDataStoreInput{EventDataStore: aws.String(arn)})
	require.NoError(t, err)
	assert.Equal(t, cttypes.EventDataStoreStatusEnabled, got.Status)

	fed, err := ct.EnableFederation(ctx, &cloudtrail.EnableFederationInput{
		EventDataStore:    aws.String(arn),
		FederationRoleArn: aws.String("arn:aws:iam::123456789012:role/ct-federation"),
	})
	require.NoError(t, err)
	assert.Equal(t, cttypes.FederationStatusEnabled, fed.FederationStatus)
	got, err = ct.GetEventDataStore(ctx, &cloudtrail.GetEventDataStoreInput{EventDataStore: aws.String(arn)})
	require.NoError(t, err)
	assert.Equal(t, cttypes.FederationStatusEnabled, got.FederationStatus)

	disabled, err := ct.DisableFederation(ctx, &cloudtrail.DisableFederationInput{EventDataStore: aws.String(arn)})
	require.NoError(t, err)
	assert.Equal(t, cttypes.FederationStatusDisabled, disabled.FederationStatus)

	// Delete moves the store to PENDING_DELETION; Restore makes it ENABLED again.
	_, err = ct.DeleteEventDataStore(ctx, &cloudtrail.DeleteEventDataStoreInput{EventDataStore: aws.String(arn)})
	require.NoError(t, err)
	got, err = ct.GetEventDataStore(ctx, &cloudtrail.GetEventDataStoreInput{EventDataStore: aws.String(arn)})
	require.NoError(t, err)
	assert.Equal(t, cttypes.EventDataStoreStatusPendingDeletion, got.Status)

	restored, err := ct.RestoreEventDataStore(ctx, &cloudtrail.RestoreEventDataStoreInput{EventDataStore: aws.String(arn)})
	require.NoError(t, err)
	assert.Equal(t, cttypes.EventDataStoreStatusEnabled, restored.Status)
}

// TestCloudTrail_LakeQuerySDK queries the events an event data store ingested,
// and covers GenerateQuery and SearchSampleQueries.
func TestCloudTrail_LakeQuerySDK(t *testing.T) {
	t.Parallel()
	edsName := uniquename.New("lake-query-eds")
	ct := cloudTrailClient()
	created, err := ct.CreateEventDataStore(ctx, &cloudtrail.CreateEventDataStoreInput{
		Name:                         aws.String(edsName),
		RetentionPeriod:              aws.Int32(7),
		TerminationProtectionEnabled: aws.Bool(false),
	})
	require.NoError(t, err)
	eds := aws.ToString(created.EventDataStoreArn)
	t.Cleanup(func() {
		_, _ = ct.DeleteEventDataStore(ctx, &cloudtrail.DeleteEventDataStoreInput{EventDataStore: aws.String(eds)})
	})

	// FROM names the store by the ID portion of its ARN.
	edsID := eds[strings.LastIndex(eds, "/")+1:]

	// A dedicated access key tells this test's calls apart from the parallel
	// suite's in the shared store.
	iamc := iamClient()
	user := uniquename.New("lake-query")
	_, err = iamc.CreateUser(ctx, &iam.CreateUserInput{UserName: aws.String(user)})
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = iamc.DeleteUser(ctx, &iam.DeleteUserInput{UserName: aws.String(user)}) })
	_, err = iamc.PutUserPolicy(ctx, &iam.PutUserPolicyInput{
		UserName:       aws.String(user),
		PolicyName:     aws.String("describe"),
		PolicyDocument: aws.String(`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"ec2:Describe*","Resource":"*"}]}`),
	})
	require.NoError(t, err)
	key, err := iamc.CreateAccessKey(ctx, &iam.CreateAccessKeyInput{UserName: aws.String(user)})
	require.NoError(t, err)
	keyID := aws.ToString(key.AccessKey.AccessKeyId)
	cfg := sdkConfig()
	cfg.Credentials = credentials.NewStaticCredentialsProvider(keyID, aws.ToString(key.AccessKey.SecretAccessKey), "")
	scoped := ec2.NewFromConfig(cfg, func(o *ec2.Options) { o.BaseEndpoint = aws.String(baseURL) })

	// A store holds the events recorded after its creation.
	for range 2 {
		_, err = scoped.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{})
		require.NoError(t, err)
	}
	_, err = scoped.DescribeSubnets(ctx, &ec2.DescribeSubnetsInput{})
	require.NoError(t, err)
	byKey := " userIdentity.accessKeyId = '" + keyID + "'"

	runQuery := func(statement string) [][]map[string]string {
		t.Helper()
		started, err := ct.StartQuery(ctx, &cloudtrail.StartQueryInput{QueryStatement: aws.String(statement)})
		require.NoError(t, err)
		res, err := ct.GetQueryResults(ctx, &cloudtrail.GetQueryResultsInput{QueryId: started.QueryId})
		require.NoError(t, err)
		return res.QueryResultRows
	}
	counts := runQuery("SELECT eventName, COUNT(*) AS calls FROM " + edsID +
		" WHERE" + byKey + " AND eventSource = 'ec2.amazonaws.com' AND eventName IN ('DescribeVpcs', 'DescribeSubnets')" +
		" GROUP BY eventName ORDER BY calls DESC, eventName")
	assert.Equal(t, [][]map[string]string{
		{{"eventName": "DescribeVpcs"}, {"calls": "2"}},
		{{"eventName": "DescribeSubnets"}, {"calls": "1"}},
	}, counts)
	like := runQuery("SELECT DISTINCT eventName FROM " + edsID + " WHERE" + byKey + " AND eventName LIKE 'Describe%' AND NOT eventName = 'DescribeVpcs' LIMIT 5")
	assert.Equal(t, [][]map[string]string{{{"eventName": "DescribeSubnets"}}}, like)

	_, err = ct.StartQuery(ctx, &cloudtrail.StartQueryInput{QueryStatement: aws.String("DELETE FROM " + edsID)})
	var invalid *cttypes.InvalidQueryStatementException
	require.ErrorAs(t, err, &invalid, "only SELECT statements are allowed")

	started, err := ct.StartQuery(ctx, &cloudtrail.StartQueryInput{
		QueryStatement: aws.String("SELECT eventName, eventSource FROM " + edsID + " WHERE eventName = 'DescribeVpcs'"),
	})
	require.NoError(t, err)
	qid := aws.ToString(started.QueryId)
	require.NotEmpty(t, qid)

	desc, err := ct.DescribeQuery(ctx, &cloudtrail.DescribeQueryInput{QueryId: aws.String(qid)})
	require.NoError(t, err)
	assert.Equal(t, cttypes.QueryStatusFinished, desc.QueryStatus)
	require.NotNil(t, desc.QueryStatistics)

	res, err := ct.GetQueryResults(ctx, &cloudtrail.GetQueryResultsInput{QueryId: aws.String(qid)})
	require.NoError(t, err)
	assert.Equal(t, cttypes.QueryStatusFinished, res.QueryStatus)
	require.NotEmpty(t, res.QueryResultRows, "the store must hold the DescribeVpcs call made after it was created")

	_, err = ct.StartQuery(ctx, &cloudtrail.StartQueryInput{
		QueryStatement: aws.String("SELECT eventName FROM 00000000-0000-4000-8000-000000000000"),
	})
	var notFound *cttypes.EventDataStoreNotFoundException
	require.ErrorAs(t, err, &notFound)

	queries, err := ct.ListQueries(ctx, &cloudtrail.ListQueriesInput{EventDataStore: aws.String(eds)})
	require.NoError(t, err)
	listed := false
	for _, q := range queries.Queries {
		if aws.ToString(q.QueryId) == qid {
			listed = true
		}
	}
	assert.True(t, listed, "ListQueries must include the started query")

	cancelled, err := ct.CancelQuery(ctx, &cloudtrail.CancelQueryInput{QueryId: aws.String(qid)})
	require.NoError(t, err)
	assert.Equal(t, cttypes.QueryStatusCancelled, cancelled.QueryStatus)

	gen, err := ct.GenerateQuery(ctx, &cloudtrail.GenerateQueryInput{
		EventDataStores: []string{eds},
		Prompt:          aws.String("list recent events"),
	})
	require.NoError(t, err)
	assert.NotEmpty(t, aws.ToString(gen.QueryStatement))

	sample, err := ct.SearchSampleQueries(ctx, &cloudtrail.SearchSampleQueriesInput{
		SearchPhrase: aws.String("CreateBucket"),
	})
	require.NoError(t, err)
	assert.NotEmpty(t, sample.SearchResults)
}

func TestCloudTrail_DashboardLifecycleSDK(t *testing.T) {
	t.Parallel()
	ct := cloudTrailClient()
	const name = "ct-dashboard"

	created, err := ct.CreateDashboard(ctx, &cloudtrail.CreateDashboardInput{
		Name: aws.String(name),
		Widgets: []cttypes.RequestWidget{{
			QueryStatement: aws.String("SELECT eventName FROM $EDS_ID LIMIT 10"),
			ViewProperties: map[string]string{"type": "table"},
		}},
	})
	require.NoError(t, err)
	arn := aws.ToString(created.DashboardArn)
	require.NotEmpty(t, arn)
	assert.Equal(t, name, aws.ToString(created.Name))
	t.Cleanup(func() {
		_, _ = ct.DeleteDashboard(ctx, &cloudtrail.DeleteDashboardInput{DashboardId: aws.String(name)})
	})

	upd, err := ct.UpdateDashboard(ctx, &cloudtrail.UpdateDashboardInput{
		DashboardId: aws.String(arn),
		Widgets: []cttypes.RequestWidget{{
			QueryStatement: aws.String("SELECT eventSource FROM $EDS_ID LIMIT 5"),
			ViewProperties: map[string]string{"type": "table"},
		}},
	})
	require.NoError(t, err)
	assert.Equal(t, arn, aws.ToString(upd.DashboardArn))

	got, err := ct.GetDashboard(ctx, &cloudtrail.GetDashboardInput{DashboardId: aws.String(arn)})
	require.NoError(t, err)
	assert.Equal(t, arn, aws.ToString(got.DashboardArn))

	dashboards, err := ct.ListDashboards(ctx, &cloudtrail.ListDashboardsInput{})
	require.NoError(t, err)
	listed := false
	for _, d := range dashboards.Dashboards {
		if aws.ToString(d.DashboardArn) == arn {
			listed = true
		}
	}
	assert.True(t, listed, "ListDashboards must include the new dashboard")

	refresh, err := ct.StartDashboardRefresh(ctx, &cloudtrail.StartDashboardRefreshInput{
		DashboardId: aws.String(arn),
	})
	require.NoError(t, err)
	assert.NotEmpty(t, aws.ToString(refresh.RefreshId))

	_, err = ct.DeleteDashboard(ctx, &cloudtrail.DeleteDashboardInput{DashboardId: aws.String(name)})
	require.NoError(t, err)
}

func TestCloudTrail_ImportLifecycleSDK(t *testing.T) {
	t.Parallel()
	ct := cloudTrailClient()
	const eds = "arn:aws:cloudtrail:us-east-1:123456789012:eventdatastore/import-eds"

	started, err := ct.StartImport(ctx, &cloudtrail.StartImportInput{
		Destinations: []string{eds},
		ImportSource: &cttypes.ImportSource{
			S3: &cttypes.S3ImportSource{
				S3BucketAccessRoleArn: aws.String("arn:aws:iam::123456789012:role/ct-import"),
				S3BucketRegion:        aws.String("us-east-1"),
				S3LocationUri:         aws.String("s3://ct-import-bucket/AWSLogs/"),
			},
		},
		StartEventTime: aws.Time(time.Now().Add(-24 * time.Hour)),
		EndEventTime:   aws.Time(time.Now()),
	})
	require.NoError(t, err)
	importID := aws.ToString(started.ImportId)
	require.NotEmpty(t, importID)

	got, err := ct.GetImport(ctx, &cloudtrail.GetImportInput{ImportId: aws.String(importID)})
	require.NoError(t, err)
	assert.Equal(t, importID, aws.ToString(got.ImportId))
	require.NotNil(t, got.ImportStatistics)

	imports, err := ct.ListImports(ctx, &cloudtrail.ListImportsInput{})
	require.NoError(t, err)
	listed := false
	for _, imp := range imports.Imports {
		if aws.ToString(imp.ImportId) == importID {
			listed = true
		}
	}
	assert.True(t, listed, "ListImports must include the started import")

	failures, err := ct.ListImportFailures(ctx, &cloudtrail.ListImportFailuresInput{ImportId: aws.String(importID)})
	require.NoError(t, err)
	assert.Empty(t, failures.Failures)

	stopped, err := ct.StopImport(ctx, &cloudtrail.StopImportInput{ImportId: aws.String(importID)})
	require.NoError(t, err)
	assert.Equal(t, cttypes.ImportStatusStopped, stopped.ImportStatus)
}

// TestCloudTrail_GovernanceSDK covers PutResourcePolicy, GetResourcePolicy,
// DeleteResourcePolicy, RegisterOrganizationDelegatedAdmin,
// DeregisterOrganizationDelegatedAdmin, PutEventConfiguration,
// GetEventConfiguration, ListPublicKeys, ListInsightsMetricData,
// ListInsightsData and UpdateChannel.
func TestCloudTrail_GovernanceSDK(t *testing.T) {
	t.Parallel()
	channelName := uniquename.New("ct-gov-channel")
	renamedChannel := uniquename.New("ct-gov-channel-renamed")
	ct := cloudTrailClient()

	const channelArn = "arn:aws:cloudtrail:us-east-1:123456789012:channel/gov-channel"
	const policy = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"cloudtrail.amazonaws.com"},"Action":"cloudtrail:GetChannel","Resource":"*"}]}`
	put, err := ct.PutResourcePolicy(ctx, &cloudtrail.PutResourcePolicyInput{
		ResourceArn:    aws.String(channelArn),
		ResourcePolicy: aws.String(policy),
	})
	require.NoError(t, err)
	assert.Equal(t, channelArn, aws.ToString(put.ResourceArn))
	gotPol, err := ct.GetResourcePolicy(ctx, &cloudtrail.GetResourcePolicyInput{ResourceArn: aws.String(channelArn)})
	require.NoError(t, err)
	assert.Equal(t, policy, aws.ToString(gotPol.ResourcePolicy))
	_, err = ct.DeleteResourcePolicy(ctx, &cloudtrail.DeleteResourcePolicyInput{ResourceArn: aws.String(channelArn)})
	require.NoError(t, err)
	_, err = ct.GetResourcePolicy(ctx, &cloudtrail.GetResourcePolicyInput{ResourceArn: aws.String(channelArn)})
	assert.Error(t, err, "GetResourcePolicy after delete must error")

	_, err = ct.RegisterOrganizationDelegatedAdmin(ctx, &cloudtrail.RegisterOrganizationDelegatedAdminInput{
		MemberAccountId: aws.String("210987654321"),
	})
	require.NoError(t, err)
	_, err = ct.DeregisterOrganizationDelegatedAdmin(ctx, &cloudtrail.DeregisterOrganizationDelegatedAdminInput{
		DelegatedAdminAccountId: aws.String("210987654321"),
	})
	require.NoError(t, err)

	edsName := uniquename.New("ct-gov-eds")
	created, err := ct.CreateEventDataStore(ctx, &cloudtrail.CreateEventDataStoreInput{Name: aws.String(edsName)})
	require.NoError(t, err)
	edsArn := aws.ToString(created.EventDataStoreArn)
	t.Cleanup(func() {
		_, _ = ct.DeleteEventDataStore(ctx, &cloudtrail.DeleteEventDataStoreInput{EventDataStore: aws.String(edsArn)})
	})
	putCfg, err := ct.PutEventConfiguration(ctx, &cloudtrail.PutEventConfigurationInput{
		EventDataStore: aws.String(edsArn),
		MaxEventSize:   cttypes.MaxEventSizeLarge,
	})
	require.NoError(t, err)
	assert.Equal(t, cttypes.MaxEventSizeLarge, putCfg.MaxEventSize)
	getCfg, err := ct.GetEventConfiguration(ctx, &cloudtrail.GetEventConfigurationInput{
		EventDataStore: aws.String(edsArn),
	})
	require.NoError(t, err)
	assert.Equal(t, edsArn, aws.ToString(getCfg.EventDataStoreArn))

	keys, err := ct.ListPublicKeys(ctx, &cloudtrail.ListPublicKeysInput{})
	require.NoError(t, err)
	require.NotEmpty(t, keys.PublicKeyList, "with no time range ListPublicKeys returns the Region's current key")
	assert.Len(t, aws.ToString(keys.PublicKeyList[0].Fingerprint), 32)

	_, err = ct.ListInsightsMetricData(ctx, &cloudtrail.ListInsightsMetricDataInput{
		EventName:   aws.String("PutBucketPolicy"),
		EventSource: aws.String("s3.amazonaws.com"),
		InsightType: cttypes.InsightTypeApiCallRateInsight,
	})
	require.NoError(t, err)

	ch, err := ct.CreateChannel(ctx, &cloudtrail.CreateChannelInput{
		Name:   aws.String(channelName),
		Source: aws.String("Custom"),
		Destinations: []cttypes.Destination{{
			Type:     cttypes.DestinationTypeEventDataStore,
			Location: aws.String(edsArn),
		}},
	})
	require.NoError(t, err)
	chArn := aws.ToString(ch.ChannelArn)
	t.Cleanup(func() { _, _ = ct.DeleteChannel(ctx, &cloudtrail.DeleteChannelInput{Channel: aws.String(chArn)}) })
	updCh, err := ct.UpdateChannel(ctx, &cloudtrail.UpdateChannelInput{
		Channel: aws.String(chArn),
		Name:    aws.String(renamedChannel),
	})
	require.NoError(t, err)
	assert.Equal(t, renamedChannel, aws.ToString(updCh.Name))
}
