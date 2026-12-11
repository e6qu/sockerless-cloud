package main

import (
	"encoding/xml"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
	"github.com/e6qu/sockerless-cloud/sim/deadline"
)

// Amazon S3 Lifecycle. Every action falls due at midnight UTC: a Days count
// rounds the object's age up to the next midnight and a Date is a midnight
// (s3-intro-lifecycle-rules). A bucket's configuration therefore runs when it
// is written, which acts on whatever a past Date or an old object already
// made eligible, and again at every midnight UTC after.

type s3LifecycleConfiguration struct {
	XMLName xml.Name          `xml:"LifecycleConfiguration"`
	Rules   []s3LifecycleRule `xml:"Rule"`
}

type s3LifecycleRule struct {
	ID     string             `xml:"ID"`
	Status string             `xml:"Status"`
	Prefix *string            `xml:"Prefix"`
	Filter *s3LifecycleFilter `xml:"Filter"`

	Expiration *struct {
		Date                      string `xml:"Date"`
		Days                      *int   `xml:"Days"`
		ExpiredObjectDeleteMarker bool   `xml:"ExpiredObjectDeleteMarker"`
	} `xml:"Expiration"`
	Transitions []struct {
		Date         string `xml:"Date"`
		Days         *int   `xml:"Days"`
		StorageClass string `xml:"StorageClass"`
	} `xml:"Transition"`
	NoncurrentVersionTransitions []struct {
		NoncurrentDays          int    `xml:"NoncurrentDays"`
		NewerNoncurrentVersions int    `xml:"NewerNoncurrentVersions"`
		StorageClass            string `xml:"StorageClass"`
	} `xml:"NoncurrentVersionTransition"`
	NoncurrentVersionExpiration *struct {
		NoncurrentDays          int `xml:"NoncurrentDays"`
		NewerNoncurrentVersions int `xml:"NewerNoncurrentVersions"`
	} `xml:"NoncurrentVersionExpiration"`
	AbortIncompleteMultipartUpload *struct {
		DaysAfterInitiation int `xml:"DaysAfterInitiation"`
	} `xml:"AbortIncompleteMultipartUpload"`
}

type s3LifecycleTag struct {
	Key   string `xml:"Key"`
	Value string `xml:"Value"`
}

type s3LifecycleFilter struct {
	Prefix                *string         `xml:"Prefix"`
	Tag                   *s3LifecycleTag `xml:"Tag"`
	ObjectSizeGreaterThan *int64          `xml:"ObjectSizeGreaterThan"`
	ObjectSizeLessThan    *int64          `xml:"ObjectSizeLessThan"`
	And                   *struct {
		Prefix                *string          `xml:"Prefix"`
		Tags                  []s3LifecycleTag `xml:"Tag"`
		ObjectSizeGreaterThan *int64           `xml:"ObjectSizeGreaterThan"`
		ObjectSizeLessThan    *int64           `xml:"ObjectSizeLessThan"`
	} `xml:"And"`
}

// s3LifecycleScope is what a rule's filter selects.
type s3LifecycleScope struct {
	prefix        string
	tags          []s3LifecycleTag
	greater, less *int64
}

func (rule s3LifecycleRule) scope() s3LifecycleScope {
	var s s3LifecycleScope
	if rule.Prefix != nil {
		s.prefix = *rule.Prefix
	}
	f := rule.Filter
	if f == nil {
		return s
	}
	if f.Prefix != nil {
		s.prefix = *f.Prefix
	}
	if f.Tag != nil {
		s.tags = []s3LifecycleTag{*f.Tag}
	}
	s.greater, s.less = f.ObjectSizeGreaterThan, f.ObjectSizeLessThan
	if a := f.And; a != nil {
		if a.Prefix != nil {
			s.prefix = *a.Prefix
		}
		s.tags = a.Tags
		s.greater, s.less = a.ObjectSizeGreaterThan, a.ObjectSizeLessThan
	}
	return s
}

// admits reports whether the scope selects an object: its key begins with the
// prefix, it carries every tag with the value given, and its size lies strictly
// between the bounds.
func (s s3LifecycleScope) admits(key string, tags map[string]string, size int64) bool {
	if !strings.HasPrefix(key, s.prefix) {
		return false
	}
	for _, tag := range s.tags {
		if value, ok := tags[tag.Key]; !ok || value != tag.Value {
			return false
		}
	}
	if s.greater != nil && size <= *s.greater {
		return false
	}
	if s.less != nil && size >= *s.less {
		return false
	}
	return true
}

func (s s3LifecycleScope) sized() bool { return s.greater != nil || s.less != nil }

// s3LifecycleMidnight is when an action counted in days from t comes due: t
// plus the days, rounded up to the next midnight UTC.
func s3LifecycleMidnight(t time.Time, days int) time.Time {
	due := t.UTC().AddDate(0, 0, days)
	midnight := due.Truncate(24 * time.Hour)
	if midnight.Before(due) {
		midnight = midnight.Add(24 * time.Hour)
	}
	return midnight
}

// s3LifecycleDue reports whether an action set by Date or by Days counted from
// since has come due at at.
func s3LifecycleDue(date string, days *int, since, at time.Time) bool {
	if date != "" {
		d, err := time.Parse(time.RFC3339, date)
		return err == nil && !d.After(at)
	}
	return days != nil && !s3LifecycleMidnight(since, *days).After(at)
}

// s3StorageClassRank orders the storage classes down the waterfall
// s3-lifecycle-transition-general-considerations draws; a lifecycle
// transition only moves an object down it.
var s3StorageClassRank = map[string]int{
	"STANDARD":            0,
	"STANDARD_IA":         1,
	"INTELLIGENT_TIERING": 2,
	"ONEZONE_IA":          3,
	"GLACIER_IR":          4,
	"GLACIER":             5,
	"DEEP_ARCHIVE":        6,
}

func s3LifecycleTransitionAllowed(from, to string) bool {
	if from == "" {
		from = "STANDARD"
	}
	fromRank, ok := s3StorageClassRank[from]
	if !ok {
		return false
	}
	toRank, ok := s3StorageClassRank[to]
	if !ok || toRank <= fromRank {
		return false
	}
	// S3 One Zone-IA moves only to the two Glacier archive classes.
	return from != "ONEZONE_IA" || to != "GLACIER_IR"
}

// s3LifecycleSmallObjectBytes is the 128 KB below which an object does not
// transition unless the rule's filter bounds the object size.
const s3LifecycleSmallObjectBytes = 128 * 1024

// s3LifecycleTransitionSized applies the configuration's default minimum
// transition size: all_storage_classes_128K keeps every small object in
// place, varies_by_storage_class lets one move only to the Glacier Flexible
// Retrieval and Deep Archive classes.
func s3LifecycleTransitionSized(defaultMinimum string, scope s3LifecycleScope, size int64, to string) bool {
	if scope.sized() || size >= s3LifecycleSmallObjectBytes {
		return true
	}
	return defaultMinimum == "varies_by_storage_class" && (to == "GLACIER" || to == "DEEP_ARCHIVE")
}

var s3LifecycleRuns *deadline.Queue

func registerS3Lifecycle(srv *sim.Server) {
	s3LifecycleRuns = deadline.New(sim.MakeStore[deadline.Entry](srv.DB(), "s3_lifecycle_runs"), s3LifecycleRun)
	s3LifecycleRuns.Start()
}

// s3LifecycleConfigured runs a written configuration at once, or stops the
// runs of a deleted one.
func s3LifecycleConfigured(bucket string, written bool) {
	if !written {
		s3LifecycleRuns.Cancel(bucket)
		return
	}
	s3LifecycleRuns.Schedule(bucket, time.Now())
}

func s3StoredLifecycle(bucket string) (s3LifecycleConfiguration, string, bool) {
	var cfg s3LifecycleConfiguration
	body, _, headers, ok := getStoredBucketSubresource(bucket, "lifecycle")
	if !ok || xml.Unmarshal(body, &cfg) != nil {
		return cfg, "", false
	}
	minimum := headers["x-amz-transition-default-minimum-object-size"]
	if minimum == "" {
		minimum = s3LifecycleTransitionDefaultMinimumObjectSize
	}
	return cfg, minimum, true
}

// s3LifecycleRun applies the bucket's configuration as of at and arms the next
// midnight's run.
func s3LifecycleRun(bucket string, at time.Time) {
	if _, ok := s3Buckets_.Get(bucket); !ok {
		return
	}
	cfg, minimum, ok := s3StoredLifecycle(bucket)
	if !ok {
		return
	}
	var rules []s3LifecycleRule
	for _, rule := range cfg.Rules {
		if rule.Status == "Enabled" {
			rules = append(rules, rule)
		}
	}
	if len(rules) > 0 {
		s3LifecycleApply(bucket, rules, minimum, at)
	}
	s3LifecycleRuns.Schedule(bucket, at.UTC().Truncate(24*time.Hour).Add(24*time.Hour))
}

func s3LifecycleRequester() *s3Requester {
	return &s3Requester{
		PrincipalID: "s3.amazonaws.com", Requester: "s3.amazonaws.com", SourceIP: "s3.amazonaws.com",
		RequestID: sim.NewUUID(), HostID: s3NewHostID(), Lifecycle: true,
	}
}

func s3LifecycleApply(bucket string, rules []s3LifecycleRule, minimum string, at time.Time) {
	keys := map[string]bool{}
	prefix := bucket + "/"
	for _, row := range s3Objects.ListPrefix(prefix) {
		keys[strings.TrimPrefix(row.ID, prefix)] = true
	}
	for _, row := range s3ObjectVersions.ListPrefix(prefix) {
		key, _, _ := strings.Cut(strings.TrimPrefix(row.ID, prefix), "\x00")
		keys[key] = true
	}
	versioned := s3VersioningStatus(bucket) != ""
	for key := range keys {
		s3LifecycleNoncurrent(bucket, key, rules, minimum, at)
		s3LifecycleCurrent(bucket, key, rules, minimum, versioned, at)
	}
	for _, upload := range s3MultipartUploads.List() {
		if upload.Bucket != bucket {
			continue
		}
		for _, rule := range rules {
			abort := rule.AbortIncompleteMultipartUpload
			if abort != nil && strings.HasPrefix(upload.Key, rule.scope().prefix) &&
				!s3LifecycleMidnight(upload.Initiated, abort.DaysAfterInitiation).After(at) {
				s3DeleteUpload(upload.UploadID)
				break
			}
		}
	}
}

// s3LifecycleHeld reports whether a version is one S3 Lifecycle leaves alone:
// one whose replication is pending or failed.
func s3LifecycleHeld(obj S3Object) bool {
	return obj.ReplicationStatus == "PENDING" || obj.ReplicationStatus == "FAILED"
}

// s3LifecycleCurrent acts on the key's current version: the coldest due
// transition, else an expiration, except that an expiration that deletes
// for good outranks a transition. A key whose latest version is a delete
// marker with no other version loses the marker when a rule expires it.
func s3LifecycleCurrent(bucket, key string, rules []s3LifecycleRule, minimum string, versioned bool, at time.Time) {
	storeKey := s3ObjectKey(bucket, key)
	current, ok := s3Objects.Get(storeKey)
	if !ok {
		s3LifecycleExpireMarker(bucket, key, rules, at)
		return
	}
	if s3LifecycleHeld(current) {
		return
	}
	tags, _ := s3ObjectTags.Get(storeKey)
	expire, target := false, ""
	for _, rule := range rules {
		scope := rule.scope()
		if !scope.admits(key, tags, current.Size) {
			continue
		}
		if e := rule.Expiration; e != nil && s3LifecycleDue(e.Date, e.Days, current.LastModified, at) {
			expire = true
		}
		for _, t := range rule.Transitions {
			if s3LifecycleDue(t.Date, t.Days, current.LastModified, at) &&
				s3LifecycleTransitionAllowed(current.StorageClass, t.StorageClass) &&
				s3LifecycleTransitionSized(minimum, scope, current.Size, t.StorageClass) &&
				(target == "" || s3StorageClassRank[t.StorageClass] > s3StorageClassRank[target]) {
				target = t.StorageClass
			}
		}
	}
	switch {
	case expire && (!versioned || target == ""):
		_, _ = s3DeleteObject(s3LifecycleRequester(), bucket, key, "", false)
	case target != "":
		s3LifecycleTransition(bucket, key, current.VersionID, target)
	}
}

func s3LifecycleExpireMarker(bucket, key string, rules []s3LifecycleRule, at time.Time) {
	storeKey := s3ObjectKey(bucket, key)
	defer s3ObjectWriters.Lock(storeKey)()
	versions := s3NoncurrentVersions(storeKey)
	if len(versions) != 1 || !versions[0].DeleteMarker {
		return
	}
	marker := versions[0].Object
	for _, rule := range rules {
		e := rule.Expiration
		if e == nil || !rule.scope().admits(key, nil, 0) {
			continue
		}
		// An Expiration by Days removes a marker as old as the rule's age too.
		if e.ExpiredObjectDeleteMarker || s3LifecycleDue("", e.Days, marker.LastModified, at) {
			_, _ = s3DeleteVersion(s3LifecycleRequester(), bucket, key, s3VersionLabel(marker.VersionID))
			return
		}
	}
}

// s3LifecycleNoncurrent acts on each noncurrent version once its successor has
// been current for NoncurrentDays and NewerNoncurrentVersions newer
// noncurrent versions exist: an expiration deletes it for good unless Object
// Lock protects it, else the coldest due transition moves it.
func s3LifecycleNoncurrent(bucket, key string, rules []s3LifecycleRule, minimum string, at time.Time) {
	storeKey := s3ObjectKey(bucket, key)
	defer s3ObjectWriters.Lock(storeKey)()
	current, hasCurrent := s3Objects.Get(storeKey)
	versions := s3NoncurrentVersions(storeKey)
	successor := current.LastModified
	start := 0
	if !hasCurrent {
		if len(versions) == 0 {
			return
		}
		successor, start = versions[0].Object.LastModified, 1
	}
	newer := 0
	for _, version := range versions[start:] {
		obj := version.Object
		since := successor
		successor = obj.LastModified
		if version.DeleteMarker {
			continue
		}
		older := newer
		newer++
		if s3LifecycleHeld(obj) {
			continue
		}
		expire, target := false, ""
		for _, rule := range rules {
			scope := rule.scope()
			if !scope.admits(key, version.Tags, obj.Size) {
				continue
			}
			if e := rule.NoncurrentVersionExpiration; e != nil && older >= e.NewerNoncurrentVersions &&
				!s3LifecycleMidnight(since, e.NoncurrentDays).After(at) {
				expire = true
			}
			for _, t := range rule.NoncurrentVersionTransitions {
				if older >= t.NewerNoncurrentVersions && !s3LifecycleMidnight(since, t.NoncurrentDays).After(at) &&
					s3LifecycleTransitionAllowed(obj.StorageClass, t.StorageClass) &&
					s3LifecycleTransitionSized(minimum, scope, obj.Size, t.StorageClass) &&
					(target == "" || s3StorageClassRank[t.StorageClass] > s3StorageClassRank[target]) {
					target = t.StorageClass
				}
			}
		}
		switch {
		case expire && !s3VersionProtected(obj, false, at):
			_, _ = s3DeleteVersion(s3LifecycleRequester(), bucket, key, s3VersionLabel(obj.VersionID))
		case target != "":
			obj.StorageClass = target
			version.Object = obj
			s3ObjectVersions.Put(s3VersionStoreKey(storeKey, obj.VersionID), version)
			s3NotifyTransition(bucket, key, obj)
		}
	}
}

// s3LifecycleTransition moves the key's current version to storageClass, as
// long as it is still the version the run weighed.
func s3LifecycleTransition(bucket, key, versionID, storageClass string) {
	storeKey := s3ObjectKey(bucket, key)
	defer s3ObjectWriters.Lock(storeKey)()
	current, ok := s3Objects.Get(storeKey)
	if !ok || current.VersionID != versionID {
		return
	}
	current.StorageClass = storageClass
	s3Objects.Put(storeKey, current)
	s3NotifyTransition(bucket, key, current)
}

// s3NotifyTransition sends LifecycleTransition, naming the class the object
// moved to.
func s3NotifyTransition(bucket, key string, obj S3Object) {
	const event = "LifecycleTransition"
	record := s3EventNotificationRecord(bucket, key, event, obj.ETag, obj.Size, s3VersionLabel(obj.VersionID))
	record["lifecycleEventData"] = map[string]any{
		"transitionEventData": map[string]any{"destinationStorageClass": obj.StorageClass},
	}
	s3Publish(s3LifecycleRequester(), bucket, key, event, record, obj.StorageClass)
}

// s3SetExpirationHeader names, in x-amz-expiration, when S3 Lifecycle expires
// the current version obj and the enabled rule that does so first.
func s3SetExpirationHeader(w http.ResponseWriter, obj S3Object) {
	bucket, key, ok := strings.Cut(obj.Key, "/")
	if !ok {
		return
	}
	if current, ok := s3Objects.Get(obj.Key); !ok || current.VersionID != obj.VersionID {
		return
	}
	cfg, _, ok := s3StoredLifecycle(bucket)
	if !ok {
		return
	}
	tags, _ := s3ObjectTags.Get(obj.Key)
	var expiry time.Time
	ruleID, found := "", false
	for _, rule := range cfg.Rules {
		e := rule.Expiration
		if rule.Status != "Enabled" || e == nil || !rule.scope().admits(key, tags, obj.Size) {
			continue
		}
		var due time.Time
		switch {
		case e.Date != "":
			d, err := time.Parse(time.RFC3339, e.Date)
			if err != nil {
				continue
			}
			due = d
		case e.Days != nil:
			due = s3LifecycleMidnight(obj.LastModified, *e.Days)
		default:
			continue
		}
		if !found || due.Before(expiry) {
			expiry, ruleID, found = due, rule.ID, true
		}
	}
	if found {
		w.Header().Set("x-amz-expiration", fmt.Sprintf(`expiry-date="%s", rule-id="%s"`,
			expiry.UTC().Format(http.TimeFormat), url.QueryEscape(ruleID)))
	}
}
