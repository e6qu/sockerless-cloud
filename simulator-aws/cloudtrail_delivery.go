package main

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// cloudTrailTrailSettings are the members CreateTrail and UpdateTrail take
// beyond the trail's name, bucket and prefix. A nil member leaves the
// trail's setting as it is.
type cloudTrailTrailSettings struct {
	SnsTopicName               *string
	IncludeGlobalServiceEvents *bool
	IsMultiRegionTrail         *bool
	EnableLogFileValidation    *bool
	CloudWatchLogsLogGroupArn  *string
	CloudWatchLogsRoleArn      *string
	KmsKeyId                   *string
	IsOrganizationTrail        *bool
	RecursiveLogging           *bool
}

// apply writes the settings onto trail, resolving KmsKeyId to the key's
// ARN as GetTrail reports it. An empty KmsKeyId turns SSE-KMS off.
func (s cloudTrailTrailSettings) apply(trail *CloudTrailTrail) (code, message string, status int) {
	if s.KmsKeyId != nil {
		trail.KmsKeyId = ""
		if *s.KmsKeyId != "" {
			keyID, ok := resolveKMSKey(*s.KmsKeyId)
			if !ok {
				return "KmsKeyNotFoundException", fmt.Sprintf("KMS key %s does not exist", *s.KmsKeyId), http.StatusBadRequest
			}
			trail.KmsKeyId = kmsKeyArn(keyID)
		}
	}
	set := func(dst *string, src *string) {
		if src != nil {
			*dst = *src
		}
	}
	flag := func(dst *bool, src *bool) {
		if src != nil {
			*dst = *src
		}
	}
	if s.SnsTopicName != nil && *s.SnsTopicName != "" && !strings.HasPrefix(*s.SnsTopicName, "arn:") &&
		!cloudTrailTopicNamePattern.MatchString(*s.SnsTopicName) {
		return "InvalidSnsTopicNameException", "SNS topic name " + *s.SnsTopicName + " is not valid", http.StatusBadRequest
	}
	set(&trail.SnsTopicName, s.SnsTopicName)
	set(&trail.CloudWatchLogsLogGroupArn, s.CloudWatchLogsLogGroupArn)
	set(&trail.CloudWatchLogsRoleArn, s.CloudWatchLogsRoleArn)
	flag(&trail.IncludeGlobalServiceEvents, s.IncludeGlobalServiceEvents)
	flag(&trail.IsMultiRegionTrail, s.IsMultiRegionTrail)
	flag(&trail.LogFileValidationEnabled, s.EnableLogFileValidation)
	flag(&trail.IsOrganizationTrail, s.IsOrganizationTrail)
	if s.RecursiveLogging != nil {
		trail.RecursiveLoggingDisabled = !*s.RecursiveLogging
	}
	// cloudtrail-update-trail: a multi-Region trail must include global service
	// events.
	if trail.IsMultiRegionTrail && !trail.IncludeGlobalServiceEvents {
		return "InvalidParameterCombinationException", "Multi-Region trail must include global service events.", http.StatusBadRequest
	}
	return "", "", 0
}

// cloudtrail-concepts names AWS Identity and Access Management and Amazon
// CloudFront global services whose events record in US East (N. Virginia).
var cloudTrailGlobalServiceSources = map[string]bool{
	"iam.amazonaws.com":        true,
	"cloudfront.amazonaws.com": true,
}

const cloudTrailGlobalServiceRegion = "us-east-1"

func cloudTrailEventRegion(event CloudTrailEvent) string {
	if cloudTrailGlobalServiceSources[event.EventSource] {
		return cloudTrailGlobalServiceRegion
	}
	return awsRegion()
}

// cloudTrailTrailReceives reports whether trail logs event: a global service
// event reaches only a trail that includes global service events and is
// either multi-Region or homed in the Region the event records in.
func cloudTrailTrailReceives(trail CloudTrailTrail, event CloudTrailEvent) bool {
	if !cloudTrailGlobalServiceSources[event.EventSource] {
		return true
	}
	return trail.IncludeGlobalServiceEvents &&
		(trail.IsMultiRegionTrail || trail.HomeRegion == cloudTrailEventRegion(event))
}

// cloudtrail-sns-notifications: 1 to 256 ASCII letters, digits, underscores
// or hyphens.
var cloudTrailTopicNamePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,256}$`)

// cloudTrailTopicARN is the ARN of the topic SnsTopicName names, by name or by
// ARN.
func cloudTrailTopicARN(trail CloudTrailTrail) string {
	if trail.SnsTopicName == "" || strings.HasPrefix(trail.SnsTopicName, "arn:") {
		return trail.SnsTopicName
	}
	return snsTopicARN(trail.SnsTopicName)
}

// cloudTrailLogStream is the stream an account's events go to:
// <account>_CloudTrail_<region>, as cloudtrail-cloudwatch-logs-naming names
// it, for the trail's own account, and a stream under the
// <organization>_ prefix cloudtrail-organization-trail-prepare's role policy
// grants for a member account's events of an organization trail.
func cloudTrailLogStream(trail CloudTrailTrail, account string) string {
	stream := account + "_CloudTrail_" + awsRegion()
	if account != trail.account() {
		stream = awsOrgID() + "_" + stream
	}
	return stream
}

// cloudTrailLogGroupName reads the group's name out of the trail's log group
// ARN, arn:aws:logs:<region>:<account>:log-group:<name>:*, in its account.
func cloudTrailLogGroupName(trail CloudTrailTrail) (string, bool) {
	groupARN := trail.CloudWatchLogsLogGroupArn
	_, rest, ok := strings.Cut(groupARN, ":log-group:")
	group, parsed := awsARNOfService(groupARN, "logs")
	if !ok || !parsed || group.Region != awsRegion() || group.AccountID != trail.account() {
		return "", false
	}
	name := strings.TrimSuffix(rest, ":*")
	return name, name != "" && !strings.Contains(name, ":")
}

// cloudTrailLogsProblem refuses a CloudWatch Logs delivery CloudTrail could
// not make: a log group without a role or a role without a log group, a log
// group that does not exist, and a role CloudTrail cannot assume or that does
// not allow the role policy cloudtrail-cloudwatch-logs-role-policy gives.
func cloudTrailLogsProblem(trail CloudTrailTrail) (code, message string, status int) {
	if trail.CloudWatchLogsLogGroupArn == "" && trail.CloudWatchLogsRoleArn == "" {
		return "", "", 0
	}
	if trail.CloudWatchLogsRoleArn == "" {
		return "InvalidCloudWatchLogsRoleArnException", "You must specify a role ARN for the CloudWatch Logs log group.", http.StatusBadRequest
	}
	group, ok := cloudTrailLogGroupName(trail)
	if !ok {
		return "InvalidCloudWatchLogsLogGroupArnException", "CloudWatch Logs log group ARN " + trail.CloudWatchLogsLogGroupArn + " is not valid.", http.StatusBadRequest
	}
	if _, exists := cwLogGroups.Get(group); !exists {
		return "InvalidCloudWatchLogsLogGroupArnException", "CloudWatch Logs log group " + group + " does not exist.", http.StatusBadRequest
	}
	stream := strings.TrimSuffix(trail.CloudWatchLogsLogGroupArn, ":*") + ":log-stream:" + cloudTrailLogStream(trail, trail.account())
	if err := iamValidateServiceRole(trail.CloudWatchLogsRoleArn, "cloudtrail.amazonaws.com",
		map[string]string{"logs:CreateLogStream": stream, "logs:PutLogEvents": stream}); err != nil {
		return "InvalidCloudWatchLogsRoleArnException", "Access denied. Verify in IAM that the role has adequate permissions: " + err.Error(), http.StatusBadRequest
	}
	return "", "", 0
}

// cloudTrailDeliveryProblem refuses a trail CloudTrail could not deliver to:
// a bucket that is not there, a bucket policy that does not let
// cloudtrail.amazonaws.com read the bucket's ACL and write the trail's log
// files with bucket-owner-full-control (cloudtrail-s3-bucket-policy), and a
// KMS key whose policy does not let it generate data keys for the trail
// (cloudtrail-kms-key-policy).
func cloudTrailDeliveryProblem(trail CloudTrailTrail) (code, message string, status int) {
	if _, ok := s3Buckets_.Get(trail.S3BucketName); !ok {
		return "S3BucketDoesNotExistException", "S3 bucket " + trail.S3BucketName + " does not exist", http.StatusNotFound
	}
	src := iamServiceSource{Service: "cloudtrail.amazonaws.com", SourceArn: trail.ARN, SourceAccount: trail.account()}
	docs := iamResourcePolicyDocsForARN(s3BucketARN(trail.S3BucketName))
	ctx := iamServiceInitiatedConditionContext(src)
	ctx["s3:x-amz-acl"] = []string{"bucket-owner-full-control"}
	readsACL, _ := iamEvalDecisionForPrincipal(docs, "s3:GetBucketAcl", s3BucketARN(trail.S3BucketName), "service:"+src.Service, ctx)
	writes, _ := iamEvalDecisionForPrincipal(docs, "s3:PutObject",
		awsARNOf("s3", "", "", trail.S3BucketName+"/"+cloudTrailLogPrefix(trail, trail.account())+"x"), "service:"+src.Service, ctx)
	if readsACL != "allowed" || writes != "allowed" {
		return "InsufficientS3BucketPolicyException", "Incorrect S3 bucket policy is detected for bucket: " + trail.S3BucketName, http.StatusForbidden
	}
	if topic := cloudTrailTopicARN(trail); topic != "" {
		_, exists := snsTopics.Get(topic[strings.LastIndex(topic, ":")+1:])
		if !exists || !iamEvalServiceInitiated(iamResourcePolicyDocsForARN(topic), "sns:Publish", topic, src) {
			return "InsufficientSnsTopicPolicyException", "SNS Topic does not exist or the topic policy is incorrect!", http.StatusForbidden
		}
	}
	if code, message, status := cloudTrailLogsProblem(trail); code != "" {
		return code, message, status
	}
	if trail.KmsKeyId == "" {
		return "", "", 0
	}
	key, ok := kmsKeys.Get(trail.KmsKeyId[strings.LastIndex(trail.KmsKeyId, "/")+1:])
	if !ok {
		return "KmsKeyNotFoundException", "KMS key " + trail.KmsKeyId + " does not exist", http.StatusBadRequest
	}
	policy := key.PolicyJSON
	if policy == "" {
		policy = kmsDefaultKeyPolicyJSON()
	}
	doc, err := parseIAMPolicy(policy)
	if err != nil {
		return "InsufficientEncryptionPolicyException", "Insufficient permissions to access S3 bucket " + trail.S3BucketName + " or KMS key " + trail.KmsKeyId + ".", http.StatusBadRequest
	}
	keyCtx := iamServiceInitiatedConditionContext(src)
	keyCtx["kms:EncryptionContext:aws:cloudtrail:arn"] = []string{trail.ARN}
	if decision, _ := iamEvalDecisionForPrincipal([]iamPolicyDoc{doc}, "kms:GenerateDataKey", trail.KmsKeyId, "service:"+src.Service, keyCtx); decision != "allowed" {
		return "InsufficientEncryptionPolicyException", "Insufficient permissions to access S3 bucket " + trail.S3BucketName + " or KMS key " + trail.KmsKeyId + ".", http.StatusBadRequest
	}
	return "", "", 0
}

// cloudTrailLogPrefix is the key prefix the trail's files for account's
// events go under: the trail's prefix, then AWSLogs/<account>/, or for an
// organization trail AWSLogs/<organization>/<account>/, as
// cloudtrail-creating-trail-organization lays its bucket out.
func cloudTrailLogPrefix(trail CloudTrailTrail, account string) string {
	prefix := strings.Trim(trail.S3KeyPrefix, "/")
	if prefix != "" {
		prefix += "/"
	}
	prefix += "AWSLogs/"
	if trail.IsOrganizationTrail {
		prefix += awsOrgID() + "/"
	}
	return prefix + account + "/"
}

// cloudTrailObjectKey names a log file as cloudtrail-log-file-examples does:
// <account>_CloudTrail_<region>_<YYYYMMDDTHHmmZ>_<16 characters>.json.gz,
// under CloudTrail/<region>/<YYYY>/<MM>/<DD>/ for the delivery time.
func cloudTrailObjectKey(trail CloudTrailTrail, account string, at time.Time) string {
	unique := make([]byte, 12)
	_, _ = rand.Read(unique)
	tag := strings.NewReplacer("+", "0", "/", "1").Replace(base64.StdEncoding.EncodeToString(unique))
	return fmt.Sprintf("%sCloudTrail/%s/%04d/%02d/%02d/%s_CloudTrail_%s_%s_%s.json.gz",
		cloudTrailLogPrefix(trail, account), awsRegion(), at.Year(), at.Month(), at.Day(),
		account, awsRegion(), at.Format("20060102T1504Z"), tag)
}

// cloudTrailObjectHeader carries what CloudTrail writes each log file and
// digest file with: the bucket-owner-full-control ACL, so the bucket policy
// decides, and SSE-KMS under the trail's key with the trail's ARN in the
// encryption context, so the key policy decides.
func cloudTrailObjectHeader(trail CloudTrailTrail) (http.Header, error) {
	header := http.Header{}
	header.Set("Content-Type", "application/json")
	header.Set("X-Amz-Acl", "bucket-owner-full-control")
	if trail.KmsKeyId != "" {
		encryptionContext, err := json.Marshal(map[string]string{"aws:cloudtrail:arn": trail.ARN})
		if err != nil {
			return nil, err
		}
		header.Set(s3SSEHeader, "aws:kms")
		header.Set(s3SSEKMSKeyHeader, trail.KmsKeyId)
		header.Set(s3SSEContextHeader, base64.StdEncoding.EncodeToString(encryptionContext))
	}
	return header, nil
}

// cloudTrailDeliverTo writes a log file holding event into the trail's
// bucket through PutObject as cloudtrail.amazonaws.com on the trail's behalf.
// It returns the file's key and its uncompressed content.
func cloudTrailDeliverTo(trail CloudTrailTrail, event CloudTrailEvent) (string, []byte, error) {
	raw, body, err := cloudTrailLogBody(event)
	if err != nil {
		return "", nil, err
	}
	header, err := cloudTrailObjectHeader(trail)
	if err != nil {
		return "", nil, err
	}
	key := cloudTrailObjectKey(trail, event.account(), time.Now().UTC())
	status, _, response, err := awsCall(context.Background(),
		awsActor{Service: "cloudtrail.amazonaws.com", Source: trail.ARN}, "s3",
		http.MethodPut, "/"+trail.S3BucketName+"/"+(&url.URL{Path: key}).EscapedPath(), header, body)
	if err != nil {
		return "", nil, fmt.Errorf("write s3://%s/%s: %w", trail.S3BucketName, key, err)
	}
	if status >= http.StatusBadRequest {
		code, message := awsXMLError(response)
		return "", nil, fmt.Errorf("write s3://%s/%s: %s: %s", trail.S3BucketName, key, code, message)
	}
	return key, raw, nil
}

// cloudTrailNotify publishes the notification cloudtrail-sns-notifications
// shows to the trail's topic as cloudtrail.amazonaws.com, so the topic policy
// decides.
func cloudTrailNotify(trail CloudTrailTrail, key string) error {
	message, err := json.Marshal(map[string]any{"s3Bucket": trail.S3BucketName, "s3ObjectKey": []string{key}})
	if err != nil {
		return err
	}
	status, header, response, err := awsCallQuery(context.Background(),
		awsActor{Service: "cloudtrail.amazonaws.com", Source: trail.ARN}, "sns", "Publish", "2010-03-31",
		url.Values{"TopicArn": {cloudTrailTopicARN(trail)}, "Message": {string(message)}})
	return cloudTrailCallError(status, header, response, err)
}

// cloudTrailSendToLogs writes the event into the trail's log group as the
// trail's CloudWatch Logs role, in the stream cloudtrail-cloudwatch-logs-naming
// names, created on first delivery.
func cloudTrailSendToLogs(trail CloudTrailTrail, event CloudTrailEvent) error {
	group, ok := cloudTrailLogGroupName(trail)
	if !ok {
		return fmt.Errorf("CloudWatch Logs log group ARN %s is not valid", trail.CloudWatchLogsLogGroupArn)
	}
	actor := awsActor{Service: "cloudtrail.amazonaws.com", Source: trail.ARN, Role: trail.CloudWatchLogsRoleArn}
	stream := cloudTrailLogStream(trail, event.account())
	// CreateLogStream is an action CloudTrail logs: creating the stream only
	// when it is missing keeps the event of its creation from creating it again.
	if _, exists := cwLogStreams.Get(cwEventsKey(group, stream)); !exists {
		status, header, response, err := awsCallJSON(context.Background(), actor, "logs", "Logs_20140328.CreateLogStream",
			"application/x-amz-json-1.1", map[string]any{"logGroupName": group, "logStreamName": stream})
		if code, _ := awsJSONError(header, response); code != "ResourceAlreadyExistsException" {
			if err := cloudTrailCallError(status, header, response, err); err != nil {
				return err
			}
		}
	}
	at, err := time.Parse(time.RFC3339, event.EventTime)
	if err != nil {
		return err
	}
	status, header, response, err := awsCallJSON(context.Background(), actor, "logs", "Logs_20140328.PutLogEvents",
		"application/x-amz-json-1.1", map[string]any{"logGroupName": group, "logStreamName": stream,
			"logEvents": []map[string]any{{"timestamp": at.UnixMilli(), "message": cloudTrailEventRecordJSON(event)}}})
	return cloudTrailCallError(status, header, response, err)
}

func cloudTrailCallError(status int, header http.Header, response []byte, err error) error {
	if err != nil {
		return err
	}
	if status >= http.StatusBadRequest {
		code, message := awsJSONError(header, response)
		if code == "" {
			code, message = awsXMLError(response)
		}
		return fmt.Errorf("%s: %s", code, message)
	}
	return nil
}
