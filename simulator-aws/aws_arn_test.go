package main

import "testing"

func TestParseAWSARN(t *testing.T) {
	t.Parallel()
	arn, ok := parseAWSARN("arn:aws:states:us-east-1:123456789012:execution:machine:run-1")
	if !ok {
		t.Fatal("parseAWSARN refused a Step Functions execution ARN")
	}
	want := awsARN{Partition: "aws", Service: "states", Region: "us-east-1", AccountID: "123456789012", Resource: "execution:machine:run-1"}
	if arn != want {
		t.Fatalf("parseAWSARN = %+v, want %+v", arn, want)
	}
	if got := arn.String(); got != "arn:aws:states:us-east-1:123456789012:execution:machine:run-1" {
		t.Fatalf("String = %q", got)
	}
	for _, s := range []string{"", "my-queue", "arn:aws:sqs", "arn::sqs:us-east-1:1:q", "urn:aws:sqs:us-east-1:1:q"} {
		if _, ok := parseAWSARN(s); ok {
			t.Errorf("parseAWSARN(%q) accepted a value that is not an ARN", s)
		}
	}
}

func TestAWSARNResourceID(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		arn, resourceType, want string
		ok                      bool
	}{
		{"arn:aws:lambda:us-east-1:123456789012:function:fn:live", "function", "fn:live", true},
		{"arn:aws:lambda:us-east-1:123456789012:event-source-mapping:6a7b", "event-source-mapping", "6a7b", true},
		{"arn:aws:cloudfront::123456789012:distribution/E1ABC", "distribution", "E1ABC", true},
		{"arn:aws:iam::123456789012:role/service-role/runner", "role", "service-role/runner", true},
		{"arn:aws:iam::123456789012:role-alias/runner", "role", "", false},
		{"arn:aws:lambda:us-east-1:123456789012:layer:fn", "function", "", false},
		{"fn", "function", "", false},
	} {
		got, ok := awsARNResourceID(c.arn, c.resourceType)
		if got != c.want || ok != c.ok {
			t.Errorf("awsARNResourceID(%q, %q) = %q, %v; want %q, %v", c.arn, c.resourceType, got, ok, c.want, c.ok)
		}
	}
}

func TestAWSARNNames(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ value, nameOrARN, pathName string }{
		{"arn:aws:sqs:us-east-1:123456789012:jobs", "jobs", "jobs"},
		{"arn:aws:iam::123456789012:user/ops/alice", "alice", "alice"},
		{"arn:aws:batch:us-east-1:123456789012:job-definition/render:3", "3", "render:3"},
		{"jobs", "jobs", "jobs"},
	} {
		if got := awsNameOrARN(c.value); got != c.nameOrARN {
			t.Errorf("awsNameOrARN(%q) = %q, want %q", c.value, got, c.nameOrARN)
		}
		if got := awsARNPathName(c.value); got != c.pathName {
			t.Errorf("awsARNPathName(%q) = %q, want %q", c.value, got, c.pathName)
		}
	}
}
