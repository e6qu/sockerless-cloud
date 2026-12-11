package aws_cli_test

import (
	"testing"

	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/stretchr/testify/assert"
)

// TestS3API_NotificationRefusesOverlappingFilters puts two queue
// configurations a key can satisfy both of for one event type, which Amazon
// S3 refuses with InvalidArgument, and then the same two split by prefix,
// which it stores.
func TestS3API_NotificationRefusesOverlappingFilters(t *testing.T) {
	t.Parallel()
	bucket := uniquename.New("cli-overlap")
	runCLI(t, awsCLI("s3api", "create-bucket", "--bucket", bucket))
	queue := func(id, prefix string) string {
		return `{"Id":"` + id + `","QueueArn":"arn:aws:sqs:us-east-1:000000000001:` + id + `","Events":["s3:ObjectCreated:*"],` +
			`"Filter":{"Key":{"FilterRules":[{"Name":"prefix","Value":"` + prefix + `"}]}}}`
	}

	out := runCLIExpectError(t, awsCLI("s3api", "put-bucket-notification-configuration", "--bucket", bucket,
		"--skip-destination-validation", "--notification-configuration",
		`{"QueueConfigurations":[`+queue("images", "images/")+`,`+queue("all-images", "images")+`]}`))
	assert.Contains(t, out, "InvalidArgument")

	runCLI(t, awsCLI("s3api", "put-bucket-notification-configuration", "--bucket", bucket,
		"--skip-destination-validation", "--notification-configuration",
		`{"QueueConfigurations":[`+queue("images", "images/")+`,`+queue("logs", "logs/")+`]}`))
	stored := runCLI(t, awsCLI("s3api", "get-bucket-notification-configuration", "--bucket", bucket))
	assert.Contains(t, stored, `"logs/"`)
	assert.NotContains(t, stored, "all-images")
}
