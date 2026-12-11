package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// On a successful object create or remove, S3 sends the event to every target
// of the bucket's NotificationConfiguration (Amazon SQS queue, Amazon SNS topic,
// AWS Lambda function) whose Event list matches. Each delivery is authorized
// against the target's resource-based policy as s3.amazonaws.com from the bucket
// ARN; a target that does not admit S3 is dropped silently, as in AWS.

// s3NotificationConfiguration is the NotificationConfiguration document S3
// stores under `?notification`, with the wire element names aws-sdk-go-v2
// emits.
type s3NotificationConfiguration struct {
	XMLName               xml.Name                  `xml:"NotificationConfiguration"`
	QueueConfigurations   []s3QueueNotification     `xml:"QueueConfiguration"`
	TopicConfigurations   []s3TopicNotification     `xml:"TopicConfiguration"`
	LambdaConfigurations  []s3LambdaNotification    `xml:"CloudFunctionConfiguration"`
	LambdaConfigurations2 []s3LambdaNotificationAlt `xml:"LambdaFunctionConfiguration"`
	EventBridge           *struct{}                 `xml:"EventBridgeConfiguration"`
}

type s3QueueNotification struct {
	ID     string                `xml:"Id"`
	Queue  string                `xml:"Queue"`
	Events []string              `xml:"Event"`
	Filter *s3NotificationFilter `xml:"Filter"`
}

type s3TopicNotification struct {
	ID     string                `xml:"Id"`
	Topic  string                `xml:"Topic"`
	Events []string              `xml:"Event"`
	Filter *s3NotificationFilter `xml:"Filter"`
}

// s3LambdaNotification is the canonical S3 wire shape
// (CloudFunctionConfiguration / CloudFunction).
type s3LambdaNotification struct {
	ID            string                `xml:"Id"`
	CloudFunction string                `xml:"CloudFunction"`
	Events        []string              `xml:"Event"`
	Filter        *s3NotificationFilter `xml:"Filter"`
}

// s3LambdaNotificationAlt accepts the LambdaFunctionConfiguration/LambdaFunctionArn spelling of the same target.
type s3LambdaNotificationAlt struct {
	ID            string                `xml:"Id"`
	CloudFunction string                `xml:"LambdaFunctionArn"`
	Events        []string              `xml:"Event"`
	Filter        *s3NotificationFilter `xml:"Filter"`
}

// s3NotificationFilter selects the object keys a destination hears about by
// the prefix and suffix its FilterRules name.
type s3NotificationFilter struct {
	Rules []struct {
		Name  string `xml:"Name"`
		Value string `xml:"Value"`
	} `xml:"S3Key>FilterRule"`
}

func (f *s3NotificationFilter) admits(key string) bool {
	if f == nil {
		return true
	}
	for _, rule := range f.Rules {
		switch {
		case strings.EqualFold(rule.Name, "prefix") && !strings.HasPrefix(key, rule.Value):
			return false
		case strings.EqualFold(rule.Name, "suffix") && !strings.HasSuffix(key, rule.Value):
			return false
		}
	}
	return true
}

// s3NotificationConfigurationElements are the destination configurations a
// NotificationConfiguration holds, each of which carries an Id.
var s3NotificationConfigurationElements = map[string]bool{
	"QueueConfiguration": true, "TopicConfiguration": true,
	"CloudFunctionConfiguration": true, "LambdaFunctionConfiguration": true,
}

// s3AssignNotificationIDs gives every destination configuration that names
// no Id one, as Amazon S3 assigns, and leaves the rest of the document as
// written.
func s3AssignNotificationIDs(body []byte) ([]byte, error) {
	type insertion struct {
		at int64
		id string
	}
	var inserts []insertion
	dec := xml.NewDecoder(bytes.NewReader(body))
	depth, start, hasID := 0, int64(0), false
	for {
		tok, err := dec.RawToken()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			switch {
			case depth == 2 && s3NotificationConfigurationElements[t.Name.Local]:
				start, hasID = dec.InputOffset(), false
			case depth == 3 && t.Name.Local == "Id":
				hasID = true
			}
		case xml.EndElement:
			if depth == 2 && s3NotificationConfigurationElements[t.Name.Local] && !hasID && dec.InputOffset() != start {
				inserts = append(inserts, insertion{at: start, id: base64.StdEncoding.EncodeToString([]byte(sim.NewUUID()))})
			}
			depth--
		}
	}
	out := make([]byte, 0, len(body)+len(inserts)*72)
	last := int64(0)
	for _, in := range inserts {
		out = append(out, body[last:in.at]...)
		out = append(out, "<Id>"+in.id+"</Id>"...)
		last = in.at
	}
	return append(out, body[last:]...), nil
}

// s3EventMatches reports whether a configured event filter (e.g.
// "s3:ObjectCreated:*" or "s3:ObjectCreated:Put") matches the concrete event
// name that occurred (e.g. "s3:ObjectCreated:Put"). A trailing "*" on the
// configured event matches any specifier within the same category; otherwise
// the match is exact.
func s3EventMatches(configured, occurred string) bool {
	if configured == occurred {
		return true
	}
	if strings.HasSuffix(configured, ":*") {
		prefix := strings.TrimSuffix(configured, "*")
		return strings.HasPrefix(occurred, prefix)
	}
	return false
}

const s3OverlappingNotificationMessage = "Configuration is ambiguously defined. Cannot have overlapping suffixes in two rules if the prefixes are overlapping for the same event type."

// s3NotificationRule is one destination configuration's event types and key
// filter.
type s3NotificationRule struct {
	events         []string
	prefix, suffix string
}

func (cfg s3NotificationConfiguration) rules() []s3NotificationRule {
	var rules []s3NotificationRule
	add := func(events []string, filter *s3NotificationFilter) {
		rule := s3NotificationRule{events: events}
		if filter != nil {
			for _, f := range filter.Rules {
				switch {
				case strings.EqualFold(f.Name, "prefix"):
					rule.prefix = f.Value
				case strings.EqualFold(f.Name, "suffix"):
					rule.suffix = f.Value
				}
			}
		}
		rules = append(rules, rule)
	}
	for _, qc := range cfg.QueueConfigurations {
		add(qc.Events, qc.Filter)
	}
	for _, tc := range cfg.TopicConfigurations {
		add(tc.Events, tc.Filter)
	}
	for _, lc := range cfg.lambdaTargets() {
		add(lc.Events, lc.Filter)
	}
	return rules
}

// s3NotificationRulesOverlap reports whether two configurations of cfg can
// both hear one event about one key, which notification-how-to-filtering
// forbids: their event types overlap, and a key can begin with both
// prefixes and end with both suffixes. A missing prefix or suffix overlaps
// every other.
func s3NotificationRulesOverlap(cfg s3NotificationConfiguration) bool {
	rules := cfg.rules()
	for i := range rules {
		for j := i + 1; j < len(rules); j++ {
			a, b := rules[i], rules[j]
			if s3EventListsOverlap(a.events, b.events) &&
				(strings.HasPrefix(a.prefix, b.prefix) || strings.HasPrefix(b.prefix, a.prefix)) &&
				(strings.HasSuffix(a.suffix, b.suffix) || strings.HasSuffix(b.suffix, a.suffix)) {
				return true
			}
		}
	}
	return false
}

func s3EventListsOverlap(a, b []string) bool {
	for _, x := range a {
		for _, y := range b {
			if s3EventMatches(x, y) || s3EventMatches(y, x) {
				return true
			}
		}
	}
	return false
}

func s3EventListMatches(configured []string, occurred string) bool {
	for _, c := range configured {
		if s3EventMatches(c, occurred) {
			return true
		}
	}
	return false
}

// s3EventVersion is the one eventVersion every event type carries since
// version 2.4 (s3-notification-content-structure).
const s3EventVersion = "2.7"

// s3Requester is the request behind an event, as the record's userIdentity,
// requestParameters and responseElements name it.
type s3Requester struct {
	PrincipalID string
	// Requester is the caller's account, or the AWS service principal that
	// made the request, as an Amazon EventBridge event names it.
	Requester string
	SourceIP  string
	RequestID string
	HostID    string
	// Lifecycle marks S3 Lifecycle acting on the bucket's configuration, whose
	// deletes Amazon S3 reports as LifecycleExpiration events.
	Lifecycle bool
}

// s3RequesterOf names the caller by its IAM unique ID and repeats the
// x-amz-request-id and x-amz-id-2 Amazon S3 answered the request with. An AWS
// service calling in process is named as CloudTrail names it.
func s3RequesterOf(r *http.Request) *s3Requester {
	q := &s3Requester{PrincipalID: "anonymous", Requester: "anonymous", SourceIP: iamSourceIP(r), RequestID: sim.RequestID(r.Context()), HostID: s3HostID(r)}
	if _, id, ok := stsCallerIdentity(r); ok {
		q.PrincipalID, q.Requester = id, iamRequestAccount(r)
	}
	if service := cloudTrailInvokedBy(r); service != "" {
		q.SourceIP, q.Requester = service, service
	}
	return q
}

func (q *s3Requester) stamp(record map[string]any) {
	if q == nil {
		return
	}
	record["userIdentity"] = map[string]any{"principalId": q.PrincipalID}
	record["requestParameters"] = map[string]any{"sourceIPAddress": q.SourceIP}
	record["responseElements"] = map[string]any{"x-amz-request-id": q.RequestID, "x-amz-id-2": q.HostID}
}

// s3EventKey is the key as a record carries it: URL-encoded, a space as "+",
// with each "/" left as it is.
func s3EventKey(key string) string {
	return strings.ReplaceAll(url.QueryEscape(key), "%2F", "/")
}

// s3EventNotificationRecord builds an S3 event-notification record
// (Records[].s3) for the object and event ("ObjectCreated:Put").
func s3EventNotificationRecord(bucket, key, eventName, etag string, size int64, versionID string) map[string]any {
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	object := map[string]any{
		"key":  s3EventKey(key),
		"size": size,
		"eTag": strings.Trim(etag, `"`),
	}
	// Only the events of PUT and DELETE requests, and the deletes S3 Lifecycle
	// makes, carry a sequencer.
	if strings.HasPrefix(eventName, "ObjectCreated:") || strings.HasPrefix(eventName, "ObjectRemoved:") ||
		strings.HasPrefix(eventName, "LifecycleExpiration:") {
		object["sequencer"] = fmt.Sprintf("%016X", time.Now().UnixNano())
	}
	// The object's versionId is in the event when the bucket is versioned.
	if versionID != "" && s3VersioningStatus(bucket) != "" {
		object["versionId"] = versionID
	}
	return map[string]any{
		"eventVersion": s3EventVersion,
		"eventSource":  "aws:s3",
		"awsRegion":    awsRegion(),
		"eventTime":    now,
		"eventName":    eventName,
		"s3": map[string]any{
			"s3SchemaVersion": "1.0",
			"bucket": map[string]any{
				"name": bucket,
				"arn":  s3BucketARN(bucket),
				"ownerIdentity": map[string]any{
					"principalId": awsAccountID(),
				},
			},
			"object": object,
		},
	}
}

// s3RecordObject is the s3.object member of a record s3EventNotificationRecord
// built.
func s3RecordObject(record map[string]any) map[string]any {
	entity, _ := record["s3"].(map[string]any)
	object, _ := entity["object"].(map[string]any)
	return object
}

// s3FireObjectNotifications dispatches the bucket's stored NotificationConfiguration
// for one object event. eventName is the concrete S3 event name without the
// "s3:" prefix (e.g. "ObjectCreated:Put", "ObjectRemoved:Delete").
func s3FireObjectNotifications(q *s3Requester, bucket, key, eventName, etag string, size int64, versionID string) {
	if q != nil && q.Lifecycle {
		eventName = strings.Replace(eventName, "ObjectRemoved:", "LifecycleExpiration:", 1)
	}
	s3Publish(q, bucket, key, eventName, s3EventNotificationRecord(bucket, key, eventName, etag, size, versionID), "")
}

// s3Publish stamps record with the request behind it and sends it to the
// bucket's notification destinations and, when the bucket turns it on, to
// Amazon EventBridge. storageClass is the object's, which a restore's
// EventBridge event names.
func s3Publish(q *s3Requester, bucket, key, eventName string, record map[string]any, storageClass string) {
	q.stamp(record)
	s3DispatchNotification(bucket, key, eventName, record)
	s3SendToEventBridge(q, bucket, eventName, record, storageClass)
}

// s3NotifyVersion sends eventName for one object version, with the event
// data s3-notification-content-structure gives a restore's completion and a
// retention change.
func s3NotifyVersion(q *s3Requester, bucket, key, eventName string, obj S3Object) {
	record := s3EventNotificationRecord(bucket, key, eventName, obj.ETag, obj.Size, s3VersionLabel(obj.VersionID))
	switch eventName {
	case "ObjectRestore:Completed":
		storageClass := obj.StorageClass
		if storageClass == "" {
			storageClass = "STANDARD"
		}
		restore := map[string]any{"lifecycleRestoreStorageClass": storageClass}
		if expiry, err := time.Parse(time.RFC3339, obj.RestoreExpiryDate); err == nil {
			restore["lifecycleRestorationExpiryTime"] = expiry.UTC().Format("2006-01-02T15:04:05.000Z")
		}
		record["glacierEventData"] = map[string]any{"restoreEventData": restore}
	case "ObjectRetention:Put":
		retention := map[string]any{"mode": obj.RetentionMode}
		if obj.RetainUntilDate != "" {
			retention["retainUntilDate"] = obj.RetainUntilDate
		}
		if obj.EventHold != "" {
			retention["eventHold"] = obj.EventHold
		}
		switch duration := obj.EventHoldDuration; {
		case duration.Days > 0:
			retention["eventHoldDuration"] = map[string]int{"days": duration.Days}
		case duration.Years > 0:
			retention["eventHoldDuration"] = map[string]int{"years": duration.Years}
		}
		record["objectRetentionEventData"] = retention
	}
	s3Publish(q, bucket, key, eventName, record, obj.StorageClass)
}

// s3NotifyAnnotation sends an ObjectAnnotation event with the objectAnnotation
// member s3-notification-content-structure names: the annotation's name, and
// for a put its size and ETag.
func s3NotifyAnnotation(q *s3Requester, bucket, key, eventName string, obj S3Object, annotation map[string]any) {
	record := s3EventNotificationRecord(bucket, key, eventName, obj.ETag, obj.Size, s3VersionLabel(obj.VersionID))
	record["objectAnnotation"] = annotation
	s3Publish(q, bucket, key, eventName, record, obj.StorageClass)
}

// s3NotifyPart sends a MultipartUpload event with the
// multipartUploadEventData block notification-how-to-event-types-and-destinations
// names.
func s3NotifyPart(q *s3Requester, upload S3MultipartUpload, eventName string, partNumber int, partSize int64, partETag string) {
	record := s3EventNotificationRecord(upload.Bucket, upload.Key, eventName, "", 0, "")
	data := map[string]any{"uploadId": upload.UploadID}
	if partNumber > 0 {
		data["partNumber"] = partNumber
		data["partSize"] = partSize
		data["partETag"] = strings.Trim(partETag, `"`)
	}
	record["multipartUploadEventData"] = data
	s3Publish(q, upload.Bucket, upload.Key, eventName, record, "")
}

// s3DispatchNotification sends record to every destination of the bucket's
// NotificationConfiguration whose Event list matches eventName and whose
// filter admits key, naming the destination's configuration in the record's
// configurationId.
func s3DispatchNotification(bucket, key, eventName string, record map[string]any) {
	cfg, ok := s3StoredNotification(bucket)
	if !ok {
		return
	}

	qualified := "s3:" + eventName
	src := s3NotificationSource(bucket)
	entity, ok := record["s3"].(map[string]any)
	if !ok {
		panic("s3 event record without its s3 entity")
	}
	message := func(configurationID string) string {
		entity["configurationId"] = configurationID
		b, err := json.Marshal(map[string]any{"Records": []any{record}})
		if err != nil {
			panic(err)
		}
		return string(b)
	}

	for _, qc := range cfg.QueueConfigurations {
		if qc.Queue == "" || !s3EventListMatches(qc.Events, qualified) || !qc.Filter.admits(key) {
			continue
		}
		if !iamAuthorizeServiceDelivery(qc.Queue, "sqs:SendMessage", src) {
			continue
		}
		sqsEnqueueByARN(qc.Queue, message(qc.ID))
	}

	for _, tc := range cfg.TopicConfigurations {
		if tc.Topic == "" || !s3EventListMatches(tc.Events, qualified) || !tc.Filter.admits(key) {
			continue
		}
		if !iamAuthorizeServiceDelivery(tc.Topic, "sns:Publish", src) {
			continue
		}
		s3PublishToTopic(tc.Topic, message(tc.ID))
	}

	for _, lc := range cfg.lambdaTargets() {
		if lc.CloudFunction == "" || !s3EventListMatches(lc.Events, qualified) || !lc.Filter.admits(key) {
			continue
		}
		if !iamAuthorizeServiceDelivery(lc.CloudFunction, "lambda:InvokeFunction", src) {
			continue
		}
		s3InvokeLambda(lc.CloudFunction, []byte(message(lc.ID)))
	}
}

func s3StoredNotification(bucket string) (s3NotificationConfiguration, bool) {
	var cfg s3NotificationConfiguration
	body, _, _, ok := getStoredBucketSubresource(bucket, "notification")
	if !ok {
		return cfg, false
	}
	if err := xml.Unmarshal(body, &cfg); err != nil {
		return cfg, false
	}
	return cfg, true
}

// s3PublishToTopic fans an S3 event out to the topic's subscribers in-process,
// as SNS Publish does. The caller has authorized sns:Publish.
func s3PublishToTopic(topicARN, message string) {
	msgID := fmt.Sprintf("%016x", time.Now().UnixNano())
	snsFanout(topicARN, msgID, "Amazon S3 Notification", message, nil)
}

// s3InvokeLambda invokes the function asynchronously with the S3 event, as
// Amazon S3 does, so the function's retries and destinations apply. The caller
// has already authorized lambda:InvokeFunction against the function policy.
func s3InvokeLambda(functionARN string, payload []byte) {
	fn, qualifier, ok := lambdaResolveInvocationTarget(functionARN, "")
	if !ok {
		return
	}
	lambdaInvokeAsynchronously(fn, payload, qualifier)
}

type s3DestinationRejection struct {
	ARN    string
	Reason string
}

func s3LambdaFunctionName(functionARN string) string {
	parts := strings.Split(functionARN, ":")
	if len(parts) >= 7 && parts[5] == "function" {
		return parts[6]
	}
	return parts[len(parts)-1]
}

func s3NotificationSource(bucket string) iamServiceSource {
	return iamServiceSource{
		Service:       "s3.amazonaws.com",
		SourceArn:     s3BucketARN(bucket),
		SourceAccount: awsAccountID(),
	}
}

func (cfg s3NotificationConfiguration) lambdaTargets() []s3LambdaNotification {
	targets := make([]s3LambdaNotification, 0, len(cfg.LambdaConfigurations)+len(cfg.LambdaConfigurations2))
	targets = append(targets, cfg.LambdaConfigurations...)
	for _, lc := range cfg.LambdaConfigurations2 {
		targets = append(targets, s3LambdaNotification(lc))
	}
	return targets
}

// s3ValidateNotificationDestinations checks, as PutBucketNotificationConfiguration
// does before it stores a configuration, that every destination exists and
// that its resource policy lets Amazon S3 deliver from the bucket.
func s3ValidateNotificationDestinations(bucket string, cfg s3NotificationConfiguration) []s3DestinationRejection {
	src := s3NotificationSource(bucket)
	var rejected []s3DestinationRejection
	for _, qc := range cfg.QueueConfigurations {
		if _, ok := sqsQueueByARN(qc.Queue); !ok {
			rejected = append(rejected, s3DestinationRejection{qc.Queue, "The destination queue does not exist"})
			continue
		}
		if !iamAuthorizeServiceDelivery(qc.Queue, "sqs:SendMessage", src) {
			rejected = append(rejected, s3DestinationRejection{qc.Queue, "Permissions on the destination queue do not allow S3 to publish notifications from this bucket"})
		}
	}
	for _, tc := range cfg.TopicConfigurations {
		if _, ok := snsTopics.Get(snsTopicNameFromARN(tc.Topic)); !ok {
			rejected = append(rejected, s3DestinationRejection{tc.Topic, "The destination topic does not exist"})
			continue
		}
		if !iamAuthorizeServiceDelivery(tc.Topic, "sns:Publish", src) {
			rejected = append(rejected, s3DestinationRejection{tc.Topic, "Permissions on the destination topic do not allow S3 to publish notifications from this bucket"})
		}
	}
	for _, lc := range cfg.lambdaTargets() {
		if _, ok := lambdaFunctions.Get(s3LambdaFunctionName(lc.CloudFunction)); !ok {
			rejected = append(rejected, s3DestinationRejection{lc.CloudFunction, "The destination Lambda function does not exist"})
			continue
		}
		if !iamAuthorizeServiceDelivery(lc.CloudFunction, "lambda:InvokeFunction", src) {
			rejected = append(rejected, s3DestinationRejection{lc.CloudFunction, "Not authorized to invoke function [" + lc.CloudFunction + "]"})
		}
	}
	return rejected
}

// s3DestinationValidationError writes the InvalidArgument error Amazon S3
// returns for a notification configuration it could not validate, naming each
// rejected destination in numbered ArgumentName/ArgumentValue pairs.
func s3DestinationValidationError(w http.ResponseWriter, requestID string, rejected []s3DestinationRejection) {
	var b strings.Builder
	b.WriteString(xml.Header)
	b.WriteString("<Error><Code>InvalidArgument</Code><Message>Unable to validate the following destination configurations</Message>")
	for i, r := range rejected {
		fmt.Fprintf(&b, "<ArgumentName%d>", i+1)
		_ = xml.EscapeText(&b, []byte(r.ARN))
		fmt.Fprintf(&b, "</ArgumentName%d><ArgumentValue%d>", i+1, i+1)
		_ = xml.EscapeText(&b, []byte(r.Reason))
		fmt.Fprintf(&b, "</ArgumentValue%d>", i+1)
	}
	b.WriteString("<RequestId>")
	_ = xml.EscapeText(&b, []byte(requestID))
	b.WriteString("</RequestId></Error>")
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(http.StatusBadRequest)
	_, _ = io.WriteString(w, b.String())
}

// s3SendTestEvents sends the s3:TestEvent message Amazon S3 delivers to each
// queue and topic of a notification configuration it has just validated.
func s3SendTestEvents(bucket, requestID, hostID string, cfg s3NotificationConfiguration) {
	body, err := json.Marshal(map[string]string{
		"Service":   "Amazon S3",
		"Event":     "s3:TestEvent",
		"Time":      time.Now().UTC().Format("2006-01-02T15:04:05.000Z"),
		"Bucket":    bucket,
		"RequestId": requestID,
		"HostId":    hostID,
	})
	if err != nil {
		panic(err)
	}
	for _, qc := range cfg.QueueConfigurations {
		sqsEnqueueByARN(qc.Queue, string(body))
	}
	for _, tc := range cfg.TopicConfigurations {
		s3PublishToTopic(tc.Topic, string(body))
	}
}

type s3HostIDKey struct{}

// s3WithHostID gives the request the x-amz-id-2 Amazon S3 answers it with.
func s3NewHostID() string {
	b := make([]byte, 48)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(b)
}

func s3WithHostID(w http.ResponseWriter, r *http.Request) *http.Request {
	id := s3NewHostID()
	w.Header().Set("x-amz-id-2", id)
	return r.WithContext(context.WithValue(r.Context(), s3HostIDKey{}, id))
}

func s3HostID(r *http.Request) string {
	id, _ := r.Context().Value(s3HostIDKey{}).(string)
	return id
}
