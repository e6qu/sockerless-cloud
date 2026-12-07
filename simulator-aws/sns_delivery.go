package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/delivery"
	"github.com/e6qu/sockerless-cloud/sim/eventbus"
)

// snsMessage is one message published to a topic.
type snsMessage struct {
	TopicARN    string
	MessageID   string
	Subject     string
	Message     string
	Attributes  map[string]SQSMessageAttribute
	PublishedAt time.Time
}

// snsSubscriberDelivery is one message Amazon SNS owes one subscription. Body
// is what the endpoint receives; DeadLetterBody is what the subscription's
// dead-letter queue receives when the delivery fails.
type snsSubscriberDelivery struct {
	Protocol        string
	SubscriptionARN string
	Endpoint        string
	TopicARN        string
	MessageType     string
	MessageID       string
	MessageMD5      string
	Subject         string `json:",omitempty"`
	Raw             bool
	Body            []byte
	Attributes      map[string]SQSMessageAttribute `json:",omitempty"`
	DeadLetterBody  string                         `json:",omitempty"`
	Policy          snsRetryPolicy
}

// snsManagedEndpointRetryPolicy is the delivery policy Amazon SNS applies to
// the AWS managed endpoints — Amazon SQS, AWS Lambda and Amazon Data
// Firehose: 3 immediate retries, 2 one second apart, 10 backing off
// exponentially from 1 to 20 seconds and 100,000 twenty seconds apart.
var snsManagedEndpointRetryPolicy = snsRetryPolicy{
	MinDelayTarget: 1, MaxDelayTarget: 20, NumRetries: 100015,
	NumNoDelayRetries: 3, NumMinDelayRetries: 2, NumMaxDelayRetries: 100000, BackoffFunction: "exponential",
}

// snsCustomerEndpointRetryPolicy is the delivery policy Amazon SNS applies to
// email over SMTP: 2 retries ten seconds apart, 10 backing off exponentially
// from 10 to 600 seconds and 38 six hundred seconds apart.
var snsCustomerEndpointRetryPolicy = snsRetryPolicy{
	MinDelayTarget: 10, MaxDelayTarget: 600, NumRetries: 50,
	NumMinDelayRetries: 2, NumMaxDelayRetries: 38, BackoffFunction: "exponential",
}

var snsTopicBus *eventbus.Bus[snsMessage, SNSSubscription, snsSubscriberDelivery]

func registerSNSDeliveries(srv *sim.Server) {
	store := sim.MakeStore[delivery.Item[snsSubscriberDelivery]](srv.DB(), "sns_deliveries")
	if err := snsMigrateHTTPDeliveries(srv.DB(), store); err != nil {
		panic(err)
	}
	snsTopicBus = eventbus.New(srv, eventbus.Config[snsMessage, SNSSubscription, snsSubscriberDelivery]{
		Subscriptions: func(topicARN string) []SNSSubscription {
			return snsSubscriptions.Filter(func(sub SNSSubscription) bool { return sub.TopicARN == topicARN && sub.Confirmed })
		},
		Admits:    snsAdmits,
		Transform: snsPrepareDelivery,
		Delivery: &eventbus.Delivery[snsSubscriberDelivery]{
			Name:  "Amazon SNS deliveries",
			Store: store,
			Policy: func(d snsSubscriberDelivery) delivery.Policy {
				return delivery.Policy{MaxAttempts: d.Policy.NumRetries + 1, Backoff: d.Policy.delay}
			},
			Attempt: snsAttemptDelivery,
			Inline: func(d snsSubscriberDelivery) bool {
				switch d.Protocol {
				case "sqs", "lambda", "firehose":
					return true
				}
				return false
			},
			Settled:    snsSettleDelivery,
			DeadLetter: snsDeadLetterDelivery,
		},
	})
	snsTopicBus.Resume()
}

// snsMigrateHTTPDeliveries moves the pending HTTP/S deliveries an earlier
// build kept in a table of their own into the deliveries of every protocol.
func snsMigrateHTTPDeliveries(db *sql.DB, store sim.Store[delivery.Item[snsSubscriberDelivery]]) error {
	return sim.Migrate(db, "sns_http_deliveries/sns_deliveries", func() error {
		legacy, rows, err := sim.LegacyRows[delivery.Item[snsSubscriberDelivery]](db, "sns_http_deliveries")
		if err != nil {
			return err
		}
		for _, row := range rows {
			item := row.Item
			item.Payload.Protocol = "http"
			if strings.HasPrefix(strings.ToLower(item.Payload.Endpoint), "https:") {
				item.Payload.Protocol = "https"
			}
			item.Payload.DeadLetterBody = string(item.Payload.Body)
			store.Put(row.ID, item)
			legacy.Delete(row.ID)
		}
		return nil
	})
}

// snsAdmits applies the subscription's filter policy, publishing the metric
// that names why a message was filtered out.
func snsAdmits(sub SNSSubscription, m snsMessage) bool {
	matched, metric := snsFilterOutcome(sub, m.Message, m.Attributes)
	if !matched {
		topic := snsTopicNameFromARN(m.TopicARN)
		snsPutTopicMetric(topic, metric, 1, "Count")
		if metric != "NumberOfNotificationsFilteredOut" {
			snsPutTopicMetric(topic, "NumberOfNotificationsFilteredOut", 1, "Count")
		}
	}
	return matched
}

// snsPrepareDelivery renders a message as the subscription's protocol
// receives it, under the delivery policy Amazon SNS applies to the protocol.
func snsPrepareDelivery(sub SNSSubscription, messages []snsMessage) (snsSubscriberDelivery, bool) {
	m := messages[0]
	raw := strings.EqualFold(sub.Attributes["RawMessageDelivery"], "true")
	envelope := snsNotificationEnvelope(m.TopicARN, m.MessageID, m.Subject, m.Message, m.Attributes)
	d := snsSubscriberDelivery{
		Protocol:        strings.ToLower(sub.Protocol),
		SubscriptionARN: sub.ARN,
		Endpoint:        sub.Endpoint,
		TopicARN:        m.TopicARN,
		MessageType:     "Notification",
		MessageID:       m.MessageID,
		MessageMD5:      snsMessageMD5(m.Message),
		Raw:             raw,
		Body:            []byte(envelope),
		DeadLetterBody:  envelope,
		Policy:          snsManagedEndpointRetryPolicy,
	}
	if raw {
		d.Body, d.DeadLetterBody = []byte(m.Message), m.Message
	}
	switch d.Protocol {
	case "sqs":
		if raw {
			d.Attributes = m.Attributes
		}
	case "firehose":
	case "lambda":
		d.Body = snsLambdaEventPayload(sub.ARN, m)
	case "http", "https":
		d.Policy = snsEffectiveHTTPRetryPolicy(sub)
		if !raw {
			body, err := json.Marshal(snsHTTPNotificationEnvelope(sub, m))
			if err != nil {
				cwEvalLogger.Error().Err(err).Str("endpoint", sub.Endpoint).Msg("Amazon SNS HTTP envelope does not encode")
				return d, false
			}
			d.Body, d.DeadLetterBody = body, string(body)
		}
	case "email", "email-json":
		d.Policy = snsCustomerEndpointRetryPolicy
		d.Subject = m.Subject
		if d.Subject == "" {
			d.Subject = "AWS Notification Message"
		}
		d.Body = []byte(m.Message)
		if d.Protocol == "email-json" {
			body, err := json.Marshal(snsNotificationEmailEnvelope(sub, m.MessageID, m.Subject, m.Message, m.Attributes))
			if err != nil {
				return d, false
			}
			d.Body = body
		}
	default:
		cwEvalLogger.Info().Str("topicARN", m.TopicARN).Str("msgID", m.MessageID).Str("protocol", sub.Protocol).
			Str("endpoint", sub.Endpoint).Msg("SNS fanout skipping unsupported subscription protocol")
		return d, false
	}
	return d, true
}

func snsAttemptDelivery(ctx context.Context, item *delivery.Item[snsSubscriberDelivery]) delivery.Outcome {
	d := item.Payload
	if d.MessageType == "Notification" {
		if _, ok := snsSubscriptions.Get(d.SubscriptionARN); !ok {
			return delivery.Permanent(fmt.Errorf("subscription %s no longer exists", d.SubscriptionARN))
		}
	}
	switch d.Protocol {
	case "sqs":
		return snsAttemptSQS(ctx, d)
	case "lambda":
		return snsAttemptLambda(ctx, d)
	case "firehose":
		return snsAttemptFirehose(ctx, item)
	case "email", "email-json":
		return snsAttemptEmail(d)
	}
	return snsAttemptHTTP(ctx, d)
}

// snsRefused is a client-side error Amazon SNS does not retry, with the
// providerResponse it records for it.
func snsRefused(status int, requestIDField, code, message string) delivery.Outcome {
	outcome := delivery.Permanent(errors.New(code + ": " + message)).WithStatus(status)
	outcome.Response = []byte(snsProviderError(requestIDField, code, message))
	return outcome
}

func snsAccepted(status int, response map[string]string) delivery.Outcome {
	outcome := delivery.Delivered().WithStatus(status)
	outcome.Response, _ = json.Marshal(response)
	return outcome
}

// snsAttemptSQS sends the notification to the subscriber queue through
// Amazon SQS's SendMessage, as sns.amazonaws.com on behalf of the topic, which
// the queue's resource policy must admit.
func snsAttemptSQS(ctx context.Context, d snsSubscriberDelivery) delivery.Outcome {
	input := map[string]any{"QueueUrl": sqsQueueURL(snsTopicNameFromARN(d.Endpoint)), "MessageBody": string(d.Body)}
	if len(d.Attributes) > 0 {
		input["MessageAttributes"] = d.Attributes
	}
	body, err := json.Marshal(input)
	if err != nil {
		return delivery.Permanent(err)
	}
	header := http.Header{"Content-Type": {"application/x-amz-json-1.0"}, "X-Amz-Target": {"AmazonSQS.SendMessage"}}
	return snsManagedEndpointResult(ctx, d.TopicARN, "sqs", "/", header, body, "sqsRequestId", func(answer []byte) map[string]string {
		var sent struct {
			MessageID string `json:"MessageId"`
		}
		if err := json.Unmarshal(answer, &sent); err != nil {
			return nil
		}
		return map[string]string{"sqsMessageId": sent.MessageID}
	})
}

// snsAttemptLambda invokes the function asynchronously with the SNS event
// through AWS Lambda's Invoke, as sns.amazonaws.com on behalf of the topic,
// which the function's resource policy must admit.
func snsAttemptLambda(ctx context.Context, d snsSubscriberDelivery) delivery.Outcome {
	header := http.Header{"X-Amz-Invocation-Type": {"Event"}, "Content-Type": {"application/json"}}
	return snsManagedEndpointResult(ctx, d.TopicARN, "lambda", "/2015-03-31/functions/"+url.PathEscape(d.Endpoint)+"/invocations",
		header, d.Body, "lambdaRequestId", func([]byte) map[string]string { return map[string]string{} })
}

// snsManagedEndpointResult calls an AWS managed endpoint and reads what it
// answered: a refusal Amazon SNS does not retry, or throttling and server
// errors, which the managed-endpoint delivery policy retries
// (sns-message-delivery-retries.md.gz).
func snsManagedEndpointResult(ctx context.Context, topicARN, service, path string, header http.Header, body []byte,
	requestIDField string, accepted func(answer []byte) map[string]string) delivery.Outcome {
	return snsManagedEndpointCall(ctx, awsActor{Service: "sns.amazonaws.com", Source: topicARN}, service, path, header, body, requestIDField, accepted)
}

// snsManagedEndpointCall makes the call as actor; a role the service cannot
// assume refuses it before anything is sent.
func snsManagedEndpointCall(ctx context.Context, actor awsActor, service, path string, header http.Header, body []byte,
	requestIDField string, accepted func(answer []byte) map[string]string) delivery.Outcome {
	response, err := awsCallResponse(ctx, actor, service, http.MethodPost, path, header, body)
	var refused *awsCallError
	if errors.As(err, &refused) {
		return snsRefused(refused.Status, requestIDField, refused.Code, refused.Message)
	}
	if err != nil {
		return delivery.Retryable(err)
	}
	answer := response.Body.Bytes()
	if response.StatusCode < http.StatusBadRequest {
		fields := accepted(answer)
		if fields == nil {
			return delivery.Permanent(fmt.Errorf("the %s answer does not decode: %s", service, answer)).WithStatus(response.StatusCode)
		}
		fields[requestIDField] = response.Header().Get("X-Amzn-Requestid")
		return snsAccepted(response.StatusCode, fields)
	}
	code, message := awsJSONError(response.Header(), answer)
	if response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= http.StatusInternalServerError {
		outcome := delivery.Retryable(errors.New(code + ": " + message)).WithStatus(response.StatusCode)
		outcome.Response = []byte(snsProviderError(requestIDField, code, message))
		return outcome
	}
	return snsRefused(response.StatusCode, requestIDField, code, message)
}

// snsAttemptFirehose puts the notification on the delivery stream through
// Amazon Data Firehose's PutRecord, as the subscription's
// SubscriptionRoleArn. A throttled record moves onto the delivery policy for
// customer managed endpoints (sns-message-delivery-retries.md.gz).
func snsAttemptFirehose(ctx context.Context, item *delivery.Item[snsSubscriberDelivery]) delivery.Outcome {
	d := item.Payload
	sub, _ := snsSubscriptions.Get(d.SubscriptionARN)
	input, err := json.Marshal(map[string]any{
		"DeliveryStreamName": d.Endpoint[strings.LastIndex(d.Endpoint, "/")+1:],
		"Record":             map[string]any{"Data": d.Body},
	})
	if err != nil {
		return delivery.Permanent(err)
	}
	header := http.Header{"Content-Type": {"application/x-amz-json-1.1"}, "X-Amz-Target": {"Firehose_20150804.PutRecord"}}
	actor := awsActor{Service: "sns.amazonaws.com", Source: d.TopicARN, Role: sub.Attributes["SubscriptionRoleArn"]}
	outcome := snsManagedEndpointCall(ctx, actor, "firehose", "/", header, input, "firehoseRequestId", func(answer []byte) map[string]string {
		var put struct {
			RecordID string `json:"RecordId"`
		}
		if err := json.Unmarshal(answer, &put); err != nil {
			return nil
		}
		return map[string]string{"recordId": put.RecordID}
	})
	if outcome.Retry && (outcome.Status == http.StatusTooManyRequests || snsProviderErrorCode(outcome.Response) == "ServiceUnavailableException") {
		item.Payload.Policy = snsCustomerEndpointRetryPolicy
	}
	return outcome
}

// snsProviderErrorCode is the ErrorCode of a recorded providerResponse.
func snsProviderErrorCode(response []byte) string {
	var provider struct {
		ErrorCode string `json:"ErrorCode"`
	}
	if json.Unmarshal(response, &provider) != nil {
		return ""
	}
	return provider.ErrorCode
}

// snsAttemptEmail sends the notification over SMTP. A permanent SMTP reply
// (5xx) refuses it; an unreachable server or a transient reply is retried.
func snsAttemptEmail(d snsSubscriberDelivery) delivery.Outcome {
	sub, _ := snsSubscriptions.Get(d.SubscriptionARN)
	err := snsSendEmail(sub, d.Subject, string(d.Body))
	if err == nil {
		return delivery.Delivered()
	}
	var reply *textproto.Error
	if errors.As(err, &reply) && reply.Code >= 500 {
		return delivery.Permanent(err)
	}
	if _, invalid := snsEmailDomain(d.Endpoint); invalid != nil {
		return delivery.Permanent(err)
	}
	return delivery.Retryable(err)
}

// snsSettleDelivery publishes the topic's delivery metric and status log for
// a notification once its delivery ended.
func snsSettleDelivery(item delivery.Item[snsSubscriberDelivery], reason delivery.Reason) {
	d := item.Payload
	if d.MessageType != "Notification" {
		if reason != delivery.Succeeded {
			cwEvalLogger.Error().Str("endpoint", d.Endpoint).Str("reason", string(reason)).Str("error", item.LastError).
				Msg("Amazon SNS could not deliver a subscription confirmation")
		}
		return
	}
	providerResponse := item.LastResponse
	if providerResponse == "" {
		providerResponse = item.LastError
	}
	snsRecordDelivery(snsDelivery{
		TopicARN: d.TopicARN, MessageID: d.MessageID, MessageMD5: d.MessageMD5, PublishedAt: item.EnqueuedAt,
		Protocol: d.Protocol, Destination: d.Endpoint, Delivered: reason == delivery.Succeeded,
		StatusCode: item.LastStatus, ProviderResponse: providerResponse, Attempts: item.Attempts,
	})
}

// snsDeadLetterDelivery moves a notification Amazon SNS could not deliver to
// the subscription's dead-letter queue, carrying the RequestID, ErrorCode and
// ErrorMessage attributes the service adds.
func snsDeadLetterDelivery(item delivery.Item[snsSubscriberDelivery], reason delivery.Reason) {
	d := item.Payload
	cwEvalLogger.Error().Str("protocol", d.Protocol).Str("endpoint", d.Endpoint).Str("reason", string(reason)).
		Str("error", item.LastError).Int("attempts", item.Attempts).Msg("Amazon SNS delivery failed")
	if d.MessageType != "Notification" {
		return
	}
	sub, ok := snsSubscriptions.Get(d.SubscriptionARN)
	if !ok {
		return
	}
	dlq := snsRedriveTarget(sub)
	if dlq == "" {
		return
	}
	snsDeadLetter(sub, dlq, d.DeadLetterBody, map[string]SQSMessageAttribute{
		"RequestID":    {DataType: "String", StringValue: item.ID},
		"ErrorCode":    {DataType: "String", StringValue: snsDeadLetterErrorCode(d.Protocol, item)},
		"ErrorMessage": {DataType: "String", StringValue: item.LastError},
	})
}

// snsDeadLetterErrorCode names why the last attempt failed: an HTTP/S
// endpoint's status, the error code an AWS managed endpoint answered with, or
// EndpointUnavailable for an endpoint that did not answer.
func snsDeadLetterErrorCode(protocol string, item delivery.Item[snsSubscriberDelivery]) string {
	if protocol != "http" && protocol != "https" {
		if code := snsProviderErrorCode([]byte(item.LastResponse)); code != "" {
			return code
		}
	}
	if item.LastStatus != 0 {
		return strconv.Itoa(item.LastStatus)
	}
	return "EndpointUnavailable"
}
