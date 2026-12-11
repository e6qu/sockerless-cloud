package main

import "strings"

// awsARN is an Amazon Resource Name split into its six fields,
// arn:partition:service:region:account-id:resource.
type awsARN struct {
	Partition string
	Service   string
	Region    string
	AccountID string
	Resource  string
}

func parseAWSARN(s string) (awsARN, bool) {
	parts := strings.SplitN(s, ":", 6)
	if len(parts) != 6 || parts[0] != "arn" || parts[1] == "" || parts[2] == "" {
		return awsARN{}, false
	}
	return awsARN{Partition: parts[1], Service: parts[2], Region: parts[3], AccountID: parts[4], Resource: parts[5]}, true
}

func (a awsARN) String() string {
	return "arn:" + a.Partition + ":" + a.Service + ":" + a.Region + ":" + a.AccountID + ":" + a.Resource
}

// resourceID returns what follows resourceType in the resource, which an ARN
// writes as resource-type/resource-id or resource-type:resource-id.
func (a awsARN) resourceID(resourceType string) (string, bool) {
	rest, ok := strings.CutPrefix(a.Resource, resourceType)
	if !ok || rest == "" || rest[0] != '/' && rest[0] != ':' {
		return "", false
	}
	return rest[1:], true
}

// awsARNResourceID is resourceID for a value that may not be an ARN at all.
func awsARNResourceID(s, resourceType string) (string, bool) {
	arn, ok := parseAWSARN(s)
	if !ok {
		return "", false
	}
	return arn.resourceID(resourceType)
}

// awsNameOrARN returns the name a parameter that takes a name or an ARN
// carries: an ARN's last resource segment, or the value itself.
func awsNameOrARN(s string) string {
	arn, ok := parseAWSARN(s)
	if !ok {
		return s
	}
	return arn.Resource[strings.LastIndexAny(arn.Resource, "/:")+1:]
}

// awsARNPathName returns the last "/" segment of an ARN's resource, keeping
// any ":" inside it, as in a Batch job-definition/name:revision; a value that
// is not an ARN is a name already.
func awsARNPathName(s string) string {
	arn, ok := parseAWSARN(s)
	if !ok {
		return s
	}
	return arn.Resource[strings.LastIndex(arn.Resource, "/")+1:]
}

// awsARNOfService parses s as an ARN of service in the simulator's partition;
// a service refuses an ARN of another partition.
func awsARNOfService(s, service string) (awsARN, bool) {
	a, ok := parseAWSARN(s)
	return a, ok && a.Partition == awsPartition() && a.Service == service
}

func awsIsARNOf(s, service string) bool {
	_, ok := awsARNOfService(s, service)
	return ok
}

// awsBareARNResource returns the resource of an ARN of service that names
// neither Region nor account: an Amazon S3 bucket or object, or a Step
// Functions service integration.
func awsBareARNResource(s, service string) (string, bool) {
	a, ok := awsARNOfService(s, service)
	if !ok || a.Region != "" || a.AccountID != "" {
		return "", false
	}
	return a.Resource, true
}
