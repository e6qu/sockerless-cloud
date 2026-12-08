package main

import (
	"encoding/xml"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestS3AssignNotificationIDsKeepsTheDocument(t *testing.T) {
	body := []byte(`<NotificationConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/">` +
		`<QueueConfiguration><Queue>arn:aws:sqs:us-east-1:123456789012:q</Queue><Event>s3:ObjectCreated:*</Event>` +
		`<Filter><S3Key><FilterRule><Name>prefix</Name><Value>logs/</Value></FilterRule></S3Key></Filter></QueueConfiguration>` +
		`<TopicConfiguration><Id>named</Id><Topic>arn:aws:sns:us-east-1:123456789012:t</Topic><Event>s3:ObjectRemoved:*</Event></TopicConfiguration>` +
		`<EventBridgeConfiguration></EventBridgeConfiguration></NotificationConfiguration>`)
	out, err := s3AssignNotificationIDs(body)
	require.NoError(t, err)
	var cfg s3NotificationConfiguration
	require.NoError(t, xml.Unmarshal(out, &cfg))
	require.Len(t, cfg.QueueConfigurations, 1)
	assert.NotEmpty(t, cfg.QueueConfigurations[0].ID)
	assert.True(t, cfg.QueueConfigurations[0].Filter.admits("logs/a"))
	assert.False(t, cfg.QueueConfigurations[0].Filter.admits("other/a"))
	assert.Equal(t, "named", cfg.TopicConfigurations[0].ID)
	assert.Contains(t, string(out), "<EventBridgeConfiguration></EventBridgeConfiguration>")

	again, err := s3AssignNotificationIDs(out)
	require.NoError(t, err)
	assert.Equal(t, string(out), string(again), "a configuration that names every Id stays as written")
}

func TestS3NotificationFilterMatchesPrefixAndSuffix(t *testing.T) {
	var f s3NotificationFilter
	require.NoError(t, xml.Unmarshal([]byte(`<Filter><S3Key><FilterRule><Name>Prefix</Name><Value>images/</Value></FilterRule>`+
		`<FilterRule><Name>suffix</Name><Value>.jpg</Value></FilterRule></S3Key></Filter>`), &f))
	assert.True(t, f.admits("images/a.jpg"))
	assert.False(t, f.admits("images/a.png"))
	assert.False(t, f.admits("docs/a.jpg"))
	var none *s3NotificationFilter
	assert.True(t, none.admits("anything"))
}
