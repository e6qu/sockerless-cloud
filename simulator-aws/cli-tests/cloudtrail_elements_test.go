package aws_cli_test

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// cliCloudTrailRecordWith returns the CloudTrailEvent record of the named event
// whose requestParameters hold member with value.
func cliCloudTrailRecordWith(t *testing.T, eventName, member, value string) map[string]any {
	t.Helper()
	var records []string
	out := runCLI(t, awsCLI("cloudtrail", "lookup-events",
		"--lookup-attributes", "AttributeKey=EventName,AttributeValue="+eventName,
		"--query", "Events[].CloudTrailEvent", "--output", "json"))
	if err := json.Unmarshal([]byte(out), &records); err != nil {
		t.Fatalf("lookup-events %s: %v: %s", eventName, err, out)
	}
	for _, raw := range records {
		var record map[string]any
		if err := json.Unmarshal([]byte(raw), &record); err != nil {
			t.Fatalf("CloudTrailEvent: %v: %s", err, raw)
		}
		if params, _ := record["requestParameters"].(map[string]any); params[member] == value {
			return record
		}
	}
	t.Fatalf("no %s event whose requestParameters.%s is %q", eventName, member, value)
	return nil
}

// TestCloudTrailRecordsRequestParametersCLI expects the record of an aws CLI
// call to carry its request members in lower camel case with the sensitive
// parameter value withheld, and a failed call to record null
// responseElements.
func TestCloudTrailRecordsRequestParametersCLI(t *testing.T) {
	t.Parallel()
	const parameter = "/cli-ct-elements/db-password"
	runCLI(t, awsCLI("ssm", "put-parameter", "--name", parameter, "--value", "hunter2", "--type", "String"))
	t.Cleanup(func() { _ = awsCLI("ssm", "delete-parameter", "--name", parameter).Run() })
	put := cliCloudTrailRecordWith(t, "PutParameter", "name", parameter)
	params := put["requestParameters"].(map[string]any)
	if params["value"] != "****" || params["type"] != "String" {
		t.Fatalf("PutParameter requestParameters: got %v, want the value withheld and type String", params)
	}
	if elements, _ := put["responseElements"].(map[string]any); elements["version"] != float64(1) {
		t.Fatalf("PutParameter responseElements: got %v, want version 1", put["responseElements"])
	}
	runCLI(t, awsCLI("ssm", "get-parameter", "--name", parameter))
	read := cliCloudTrailRecordWith(t, "GetParameter", "name", parameter)
	if elements, present := read["responseElements"]; !present || elements != nil {
		t.Fatalf("GetParameter responseElements: got %v (present %v), want null for a read-only call", elements, present)
	}

	const trail = "cli-ct-elements-missing-trail"
	runCLIExpectError(t, awsCLI("cloudtrail", "update-trail", "--name", trail, "--is-multi-region-trail"))
	failed := cliCloudTrailRecordWith(t, "UpdateTrail", "name", trail)
	if failed["errorCode"] != "TrailNotFoundException" || failed["requestParameters"].(map[string]any)["isMultiRegionTrail"] != true {
		t.Fatalf("UpdateTrail record: got %v", failed)
	}
	if elements, present := failed["responseElements"]; !present || elements != nil {
		t.Fatalf("UpdateTrail responseElements: got %v (present %v), want null", elements, present)
	}
}

// TestCloudTrailRecordsCreateAccountCLI expects the record of `aws
// organizations create-account` to withhold the account's name and email and
// to write the request time as organizations-cloudtrail shows it.
func TestCloudTrailRecordsCreateAccountCLI(t *testing.T) {
	t.Parallel()
	requestID := strings.TrimSpace(runCLI(t, awsCLI("organizations", "create-account", "--account-name", "cli-ct-elements",
		"--email", "cli-ct-elements@sim.invalid", "--query", "CreateAccountStatus.Id", "--output", "text")))
	account := strings.TrimSpace(runCLI(t, awsCLI("organizations", "describe-create-account-status",
		"--create-account-request-id", requestID, "--query", "CreateAccountStatus.AccountId", "--output", "text")))
	t.Cleanup(func() {
		runCLIIgnore(awsCLI("organizations", "remove-account-from-organization", "--account-id", account))
	})

	var records []string
	parseJSON(t, runCLI(t, awsCLI("cloudtrail", "lookup-events",
		"--lookup-attributes", "AttributeKey=EventName,AttributeValue=CreateAccount",
		"--query", "Events[].CloudTrailEvent", "--output", "json")), &records)
	for _, raw := range records {
		var record struct {
			RequestParameters map[string]any `json:"requestParameters"`
			ResponseElements  struct {
				CreateAccountStatus map[string]any `json:"createAccountStatus"`
			} `json:"responseElements"`
		}
		parseJSON(t, raw, &record)
		status := record.ResponseElements.CreateAccountStatus
		if status["id"] != requestID {
			continue
		}
		if record.RequestParameters["accountName"] != "****" || record.RequestParameters["email"] != "****" || status["accountName"] != "****" {
			t.Fatalf("CreateAccount record: got %v and %v, want the account name and email withheld", record.RequestParameters, status)
		}
		requested, _ := status["requestedTimestamp"].(string)
		if !regexp.MustCompile(`^[A-Z][a-z]{2} \d{1,2}, \d{4} \d{1,2}:\d{2}:\d{2} [AP]M$`).MatchString(requested) {
			t.Fatalf("requestedTimestamp: got %q, want the form Sep 16, 2020 9:20:50 PM", requested)
		}
		return
	}
	t.Fatalf("no CreateAccount event for %s", requestID)
}

// TestCloudTrailRecordsQueryParametersCLI expects the records of `aws iam
// create-user` and `aws iam add-user-to-group` that cloudtrail-log-file-examples
// shows.
func TestCloudTrailRecordsQueryParametersCLI(t *testing.T) {
	t.Parallel()
	const user, group = "cli-ct-query-user", "cli-ct-query-group"
	runCLI(t, awsCLI("iam", "create-user", "--user-name", user))
	t.Cleanup(func() { runCLIIgnore(awsCLI("iam", "delete-user", "--user-name", user)) })
	runCLI(t, awsCLI("iam", "create-group", "--group-name", group))
	t.Cleanup(func() { runCLIIgnore(awsCLI("iam", "delete-group", "--group-name", group)) })
	runCLI(t, awsCLI("iam", "add-user-to-group", "--group-name", group, "--user-name", user))
	t.Cleanup(func() {
		runCLIIgnore(awsCLI("iam", "remove-user-from-group", "--group-name", group, "--user-name", user))
	})

	created := cliCloudTrailRecordWith(t, "CreateUser", "userName", user)
	response, _ := created["responseElements"].(map[string]any)
	got, _ := response["user"].(map[string]any)
	if got["userName"] != user || got["path"] != "/" {
		t.Fatalf("CreateUser responseElements: got %v, want the created user", created["responseElements"])
	}
	createDate, _ := got["createDate"].(string)
	if !regexp.MustCompile(`^[A-Z][a-z]{2} \d{1,2}, \d{4} \d{1,2}:\d{2}:\d{2} [AP]M$`).MatchString(createDate) {
		t.Fatalf("createDate: got %q, want the form Jul 19, 2023 9:25:09 PM", createDate)
	}

	added := cliCloudTrailRecordWith(t, "AddUserToGroup", "userName", user)
	if params := added["requestParameters"].(map[string]any); params["groupName"] != group {
		t.Fatalf("AddUserToGroup requestParameters: got %v", params)
	}
	if elements, present := added["responseElements"]; !present || elements != nil {
		t.Fatalf("AddUserToGroup responseElements: got %v (present %v), want null", elements, present)
	}
}

// TestCloudTrailRecordsRESTParametersCLI expects the records of `aws efs
// tag-resource` and `aws lambda create-function` and `delete-function` to carry
// their path and body members in lower camel case under the event names
// efs-logging-using-cloudtrail and lambda-logging-using-cloudtrail give, with
// CreateFunction's Environment left out.
func TestCloudTrailRecordsRESTParametersCLI(t *testing.T) {
	t.Parallel()
	fileSystem := strings.TrimSpace(runCLI(t, awsCLI("efs", "create-file-system", "--creation-token", "cli-ct-rest-fs",
		"--query", "FileSystemId", "--output", "text")))
	t.Cleanup(func() { runCLIIgnore(awsCLI("efs", "delete-file-system", "--file-system-id", fileSystem)) })
	runCLI(t, awsCLI("efs", "tag-resource", "--resource-id", fileSystem, "--tags", "Key=team,Value=storage"))
	tagged := cliCloudTrailRecordWith(t, "TagResource", "resourceId", fileSystem)
	tags, _ := tagged["requestParameters"].(map[string]any)["tags"].([]any)
	if len(tags) != 1 || tags[0].(map[string]any)["key"] != "team" || tags[0].(map[string]any)["value"] != "storage" {
		t.Fatalf("TagResource requestParameters: got %v", tagged["requestParameters"])
	}

	const function = "cli-ct-rest-fn"
	runCLI(t, awsCLI("lambda", "create-function", "--function-name", function,
		"--role", cliServiceRole(t, "lambda.amazonaws.com"), "--package-type", "Image",
		"--code", "ImageUri=123456789012.dkr.ecr.us-east-1.amazonaws.com/x:latest",
		"--environment", "Variables={STAGE=test}"))
	runCLI(t, awsCLI("lambda", "delete-function", "--function-name", function))
	created := cliCloudTrailRecordWith(t, "CreateFunction20150331", "functionName", function)
	params := created["requestParameters"].(map[string]any)
	if _, present := params["environment"]; present {
		t.Fatalf("CreateFunction requestParameters carry environment: %v", params)
	}
	if code, _ := params["code"].(map[string]any); code["imageUri"] != "123456789012.dkr.ecr.us-east-1.amazonaws.com/x:latest" {
		t.Fatalf("CreateFunction requestParameters.code: got %v", params["code"])
	}
	deleted := cliCloudTrailRecordWith(t, "DeleteFunction20150331", "functionName", function)
	if elements, present := deleted["responseElements"]; !present || elements != nil {
		t.Fatalf("DeleteFunction responseElements: got %v (present %v), want null", elements, present)
	}
}

// TestCloudTrailRecordsRESTXMLParametersCLI expects an Amazon Route 53 call
// the AWS CLI sends as XML to be recorded with its path label and body members
// as route53-logging-using-cloudtrail shows them.
func TestCloudTrailRecordsRESTXMLParametersCLI(t *testing.T) {
	t.Parallel()
	const domain = "cli-ct-xml.example.com."
	zone := strings.TrimPrefix(strings.TrimSpace(runCLI(t, awsCLI("route53", "create-hosted-zone", "--name", domain,
		"--caller-reference", "cli-ct-xml-zone", "--query", "HostedZone.Id", "--output", "text"))), "/hostedzone/")
	batch := `{"Comment":"Adding subdomains","Changes":[{"Action":"%s","ResourceRecordSet":{"Name":"prod.` + domain +
		`","Type":"A","TTL":300,"ResourceRecords":[{"Value":"192.0.1.1"}]}}]}`
	t.Cleanup(func() {
		runCLIIgnore(awsCLI("route53", "change-resource-record-sets", "--hosted-zone-id", zone,
			"--change-batch", fmt.Sprintf(batch, "DELETE")))
		runCLIIgnore(awsCLI("route53", "delete-hosted-zone", "--id", zone))
	})
	runCLI(t, awsCLI("route53", "change-resource-record-sets", "--hosted-zone-id", zone,
		"--change-batch", fmt.Sprintf(batch, "CREATE")))

	record := cliCloudTrailRecordWith(t, "ChangeResourceRecordSets", "hostedZoneId", zone)
	changeBatch, _ := record["requestParameters"].(map[string]any)["changeBatch"].(map[string]any)
	changes, _ := changeBatch["changes"].([]any)
	if changeBatch["comment"] != "Adding subdomains" || len(changes) != 1 {
		t.Fatalf("ChangeResourceRecordSets changeBatch: got %v", changeBatch)
	}
	set, _ := changes[0].(map[string]any)["resourceRecordSet"].(map[string]any)
	if set["tTL"] != float64(300) || set["type"] != "A" {
		t.Fatalf("ChangeResourceRecordSets resourceRecordSet: got %v", set)
	}
	info, _ := record["responseElements"].(map[string]any)["changeInfo"].(map[string]any)
	if info["status"] == nil || info["submittedAt"] == nil {
		t.Fatalf("ChangeResourceRecordSets responseElements: got %v", record["responseElements"])
	}
}

// TestCloudTrailRecordsCloudFrontPayloadCLI expects the distribution
// configuration the AWS CLI sends as CreateDistribution's payload to be
// recorded under distributionConfig with its comment hidden, as
// cloudfront-logging-using-cloudtrail shows.
func TestCloudTrailRecordsCloudFrontPayloadCLI(t *testing.T) {
	t.Parallel()
	const reference = "cli-ct-cf-distribution"
	config := `{"CallerReference":"` + reference + `","Comment":"kept out of the trail","Enabled":true,` +
		`"Origins":{"Quantity":1,"Items":[{"Id":"o1","DomainName":"example.com","CustomOriginConfig":{"HTTPPort":80,"HTTPSPort":443,"OriginProtocolPolicy":"http-only"}}]},` +
		`"DefaultCacheBehavior":{"TargetOriginId":"o1","ViewerProtocolPolicy":"allow-all","MinTTL":0,` +
		`"ForwardedValues":{"QueryString":false,"Cookies":{"Forward":"none"}}}}`
	runCLI(t, awsCLI("cloudfront", "create-distribution", "--distribution-config", config))

	var records []string
	out := runCLI(t, awsCLI("cloudtrail", "lookup-events", "--lookup-attributes",
		"AttributeKey=EventName,AttributeValue=CreateDistribution", "--query", "Events[].CloudTrailEvent"))
	if err := json.Unmarshal([]byte(out), &records); err != nil {
		t.Fatalf("lookup-events output: %v", err)
	}
	for _, raw := range records {
		var record map[string]any
		if err := json.Unmarshal([]byte(raw), &record); err != nil {
			t.Fatalf("CloudTrailEvent: %v", err)
		}
		params, _ := record["requestParameters"].(map[string]any)
		sent, _ := params["distributionConfig"].(map[string]any)
		if sent["callerReference"] != reference {
			continue
		}
		if sent["comment"] != "HIDDEN_DUE_TO_SECURITY_REASONS" {
			t.Fatalf("distributionConfig.comment: got %v", sent["comment"])
		}
		answered, _ := record["responseElements"].(map[string]any)
		if answered["eTag"] == nil || answered["location"] == nil {
			t.Fatalf("CreateDistribution responseElements: got %v", answered)
		}
		return
	}
	t.Fatalf("no CreateDistribution event for %s", reference)
}
