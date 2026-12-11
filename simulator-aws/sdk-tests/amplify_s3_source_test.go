package aws_sdk_test

import (
	"bytes"
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/amplify"
	amplifytypes "github.com/aws/aws-sdk-go-v2/service/amplify/types"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/require"
)

// TestAmplifyDeploysFromS3AsTheService deploys a branch from an Amazon S3
// prefix and from a .zip object under the bucket policy deploy-with-sdks
// prints, which admits amplify.amazonaws.com for one branch's percent-encoded
// ARN. A branch the policy does not name cannot read the bucket.
func TestAmplifyDeploysFromS3AsTheService(t *testing.T) {
	t.Parallel()
	c := amplifyClient()
	objects := s3Client()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	app, err := c.CreateApp(ctx, &amplify.CreateAppInput{Name: aws.String(uniquename.New("s3-source-app"))})
	require.NoError(t, err)
	appID := aws.ToString(app.App.AppId)
	t.Cleanup(func() { _, _ = c.DeleteApp(context.Background(), &amplify.DeleteAppInput{AppId: aws.String(appID)}) })
	branch, err := c.CreateBranch(ctx, &amplify.CreateBranchInput{AppId: aws.String(appID), BranchName: aws.String("main")})
	require.NoError(t, err)
	_, err = c.CreateBranch(ctx, &amplify.CreateBranchInput{AppId: aws.String(appID), BranchName: aws.String("other")})
	require.NoError(t, err)
	branchARN := aws.ToString(branch.Branch.BranchArn)
	account := strings.Split(branchARN, ":")[4]

	bucket := uniquename.New("amplify-site")
	_, err = objects.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(bucket)})
	require.NoError(t, err)
	_, err = objects.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("site/index.html"),
		Body: bytes.NewReader([]byte("<h1>from a bucket prefix</h1>")), ContentType: aws.String("text/html")})
	require.NoError(t, err)
	_, err = objects.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String("site.zip"),
		Body:        bytes.NewReader(amplifyZipBytes(t, map[string][]byte{"index.html": []byte("<h1>from an archive</h1>")})),
		ContentType: aws.String("application/zip")})
	require.NoError(t, err)
	condition := `{"StringEquals":{"aws:SourceAccount":"` + account + `","aws:SourceArn":"` + url.QueryEscape(branchARN) + `"}}`
	_, err = objects.PutBucketPolicy(ctx, &s3.PutBucketPolicyInput{Bucket: aws.String(bucket), Policy: aws.String(
		`{"Version":"2012-10-17","Statement":[` +
			`{"Effect":"Allow","Principal":{"Service":"amplify.amazonaws.com"},"Action":"s3:ListBucket","Resource":"arn:aws:s3:::` + bucket + `","Condition":` + condition + `},` +
			`{"Effect":"Allow","Principal":{"Service":"amplify.amazonaws.com"},"Action":"s3:GetObject","Resource":"arn:aws:s3:::` + bucket + `/*","Condition":` + condition + `}]}`)})
	require.NoError(t, err)

	prefix, err := c.StartDeployment(ctx, &amplify.StartDeploymentInput{AppId: aws.String(appID), BranchName: aws.String("main"),
		SourceUrl: aws.String("s3://" + bucket + "/site/"), SourceUrlType: amplifytypes.SourceUrlTypeBucketPrefix})
	require.NoError(t, err)
	require.Equal(t, amplifytypes.SourceUrlTypeBucketPrefix, prefix.JobSummary.SourceUrlType)
	require.Equal(t, "s3://"+bucket+"/site/", aws.ToString(prefix.JobSummary.SourceUrl))
	amplifyWaitJobStatus(t, ctx, c, appID, "main", aws.ToString(prefix.JobSummary.JobId), amplifytypes.JobStatusSucceed)
	archive, err := c.StartDeployment(ctx, &amplify.StartDeploymentInput{AppId: aws.String(appID), BranchName: aws.String("main"),
		SourceUrl: aws.String("s3://" + bucket + "/site.zip"), SourceUrlType: amplifytypes.SourceUrlTypeZip})
	require.NoError(t, err)
	amplifyWaitJobStatus(t, ctx, c, appID, "main", aws.ToString(archive.JobSummary.JobId), amplifytypes.JobStatusSucceed)

	for _, source := range []struct {
		url  string
		kind amplifytypes.SourceUrlType
	}{{"s3://" + bucket + "/site/", amplifytypes.SourceUrlTypeBucketPrefix}, {"s3://" + bucket + "/site.zip", amplifytypes.SourceUrlTypeZip}} {
		_, err = c.StartDeployment(ctx, &amplify.StartDeploymentInput{AppId: aws.String(appID), BranchName: aws.String("other"),
			SourceUrl: aws.String(source.url), SourceUrlType: source.kind})
		var badReq *amplifytypes.BadRequestException
		require.ErrorAs(t, err, &badReq, "the bucket policy admits only the main branch")
		require.Contains(t, err.Error(), "AccessDenied")
	}
}
