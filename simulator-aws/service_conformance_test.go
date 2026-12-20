package main

import (
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/e6qu/sockerless-cloud/sim"
)

// s3ImplementedOps enumerates the S3 operations the simulator implements. S3
// composes its operation at request time from method, path and query subresource
// (s3BucketOperationName, s3ObjectOperationName), so drive those over the method
// × subresource matrix.
func s3ImplementedOps() map[string]bool {
	// Three operations are not compositions of the method × subresource matrix
	// below, so they are named here: ListBuckets and ListDirectoryBuckets are
	// both GET on the service root and are told apart by the host the client
	// reached (the S3 endpoint or s3express-control.<region>), and
	// WriteGetObjectResponse is mounted at its own path for an Object Lambda
	// function to call back on.
	ops := map[string]bool{
		"ListBuckets":            true,
		"ListDirectoryBuckets":   true,
		"WriteGetObjectResponse": true,
	}
	bucketReq := func(method, rawquery string) string {
		r := httptest.NewRequest(method, "/bucket?"+rawquery, nil)
		return s3BucketOperationName(r, nil)
	}
	objReq := func(method, rawquery string, hdr map[string]string) string {
		r := httptest.NewRequest(method, "/bucket/key?"+rawquery, nil)
		for k, v := range hdr {
			r.Header.Set(k, v)
		}
		return s3ObjectOperationName(r, nil)
	}
	add := func(op string) {
		if op != "" {
			ops[op] = true
		}
	}

	bucketSubresources := []string{
		"acl", "cors", "lifecycle", "policy", "versioning", "website", "logging",
		"requestPayment", "accelerate", "replication", "encryption", "tagging",
		"notification", "publicAccessBlock", "object-lock", "ownershipControls",
		"intelligent-tiering", "inventory", "analytics", "metrics",
		"uploads", "versions", "location", "policyStatus", "delete",
		"metadataConfiguration", "metadataTable", "metadataInventoryTable",
		"metadataJournalTable", "metadataAnnotationTable", "abac",
		"session",
	}
	for _, m := range []string{"GET", "PUT", "DELETE", "HEAD", "POST"} {
		add(bucketReq(m, ""))
		for _, sr := range bucketSubresources {
			add(bucketReq(m, sr+"="))
			add(bucketReq(m, sr+"=&id=x"))
		}
	}
	// ListObjectsV2 is the same GET-bucket request with list-type=2 (a bare GET
	// resolves to the V1 ListObjects).
	add(bucketReq("GET", "list-type=2"))
	objQueries := []string{
		"", "tagging=", "uploads=", "uploadId=x", "uploadId=x&partNumber=1",
		"acl=", "retention=", "legal-hold=", "attributes=", "torrent=", "restore=", "select=",
		"renameObject=", "encryption=",
		// ?annotation resolves to the single-annotation ops when annotationName
		// names one, and to ListObjectAnnotations when it does not.
		"annotation=", "annotation=&annotationName=a",
	}
	for _, m := range []string{"GET", "PUT", "DELETE", "HEAD", "POST"} {
		for _, q := range objQueries {
			add(objReq(m, q, nil))
		}
	}
	add(objReq("PUT", "", map[string]string{"x-amz-copy-source": "/src/key"}))
	// UploadPartCopy is an UploadPart request (uploadId+partNumber) carrying an
	// x-amz-copy-source header.
	add(objReq("PUT", "uploadId=x&partNumber=1", map[string]string{"x-amz-copy-source": "/src/key"}))

	// The simulator composes some names with a "Bucket" infix the S3 API omits
	// (GetBucketPublicAccessBlock for GetPublicAccessBlock) and names a few
	// subresources more verbosely; expose the API's names so coverage is not
	// undercounted.
	for op := range ops {
		if alias := strings.Replace(op, "BucketPublicAccessBlock", "PublicAccessBlock", 1); alias != op {
			ops[alias] = true
		}
	}
	if ops["DeleteBucketLifecycleConfiguration"] {
		ops["DeleteBucketLifecycle"] = true
	}
	return ops
}

// Service API conformance measures how completely a service implements its AWS
// operation surface: load the vendored Smithy model, compute which operations
// the routers register, and report coverage. TestServiceConformance_Ratchet
// locks each service's unimplemented set; the list is the live non-conformity
// report.

// serviceConformanceCatalog maps a service's Smithy shape name to the
// operations the simulator does not implement. It covers the awsJson and
// awsQuery services, whose operations the routers expose; REST services compose
// their operation at request time and have their own harness (S3:
// s3ImplementedOps and TestServiceConformance_S3Ratchet).
var serviceConformanceCatalog = map[string][]string{
	// CloudWatch monitoring: all operations implemented.
	"GraniteServiceVersion20100801": {},
	// Organizations: every operation but the passcode resend.
	"AWSOrganizationsV20161128": {"ResendOneTimePasscode"},
	// AWS Budgets: budgets, notifications, subscribers and the budget-action
	// family; not the spend reports.
	"AWSBudgetServiceGateway": {"DescribeBudgetSpend", "DescribeBudgetSpendForPrincipal"},
	// Service Quotas and Amazon RDS Performance Insights: all operations
	// implemented.
	"ServiceQuotasV20190624":       {},
	"PerformanceInsightsv20180227": {},
	// SSM: every operation but default host management.
	"AmazonSSM": {"DeregisterDefaultHostManagementConfiguration", "RegisterDefaultHostManagementConfiguration"},
	// Step Functions / Secrets Manager / Application Auto Scaling: all
	// operations implemented (conformance-complete).
	"AWSStepFunctions": {},
	// AWS Certificate Manager and AWS Private CA: every operation but member
	// certificates, inventory, replicas and associations.
	"CertificateManager": {
		"DeleteMemberCertificate", "DeleteMemberCertificateAuthority", "GetInventoryConfiguration",
		"GetInventoryInsights", "ListInventoryFindings", "ListInventoryRelatedResources", "ListInventoryUsages",
		"PutInventoryConfiguration", "RenewMemberCertificate", "RestoreMemberCertificateAuthority",
		"RevokeMemberCertificate", "RevokeMemberIssuedCertificate", "SearchInventory",
		"UpdateMemberCertificateAuthority", "UpdateMemberCertificateOptions",
	},
	"ACMPrivateCA": {
		"BatchCreateCertificateAuthorityReplica", "CreateCertificateAuthorityAssociation",
		"CreateCertificateAuthorityReplica", "DeleteCertificateAuthorityAssociation",
		"ListCertificateAuthorityAssociations", "ListCertificateAuthorityReplicas",
	},
	"Firehose_20150804": {},
	// Secrets Manager: every operation but cross-account replicas and policy
	// listing.
	"secretsmanager":          {"AssociateCrossAccountReplica", "DisassociateCrossAccountReplica", "ListResourcePolicies"},
	"AnyScaleFrontendService": {},
	// Kinesis: every operation but queues; SubscribeToShard
	// streams over vnd.amazon.eventstream.
	"Kinesis_20131202": {
		"AcknowledgeDeadLetterQueueRecords", "AcknowledgeQueueRecords", "CreateQueue", "DeleteQueue", "DescribeQueue",
		"ListQueues", "ReceiveDeadLetterQueueRecords", "ReceiveQueueRecords", "RestoreDeadLetterQueueRecords",
		"UpdateDeadLetterQueueRecordsVisibility", "UpdateQueue", "UpdateQueueRecordsVisibility",
	},
	// KMS: all operations implemented (real Go-stdlib crypto for Sign/Verify/MAC/
	// data-key-pairs/ECDH; custom key stores; grants; multi-region keys).
	"TrentService": {},
	// ELBv2: all operations implemented.
	"ElasticLoadBalancing_v10": {},
	"AmazonSQS":                {},
	// SNS / EventBridge / DynamoDB: all operations implemented.
	"AmazonSimpleNotificationService": {},
	"AWSEvents":                       {},
	// Amazon DynamoDB: every operation, vector search included, but bulk
	// operations.
	"DynamoDB_20120810": {"CancelBulkOperation", "DescribeBulkOperation", "ListBulkOperations", "StartBulkPutItems"},
	// ECS: all operations implemented.
	"AmazonEC2ContainerServiceV20141113": {},
}

// legacyQueryRegistrars maps a Smithy service shape to the entry point that
// mounts its query actions. The query router's unversioned bucket (Register
// rather than RegisterVersioned) holds the actions of services whose names are
// globally unique (Amazon EC2, IAM, AWS STS, Amazon CloudWatch's query surface)
// and carries no service identity, so run each entry point against a fresh
// router and attribute what it mounts. An action nobody claims is credited to no
// service.
var legacyQueryRegistrars = map[string]func(r *AWSQueryRouter, srv *sim.Server){
	"AmazonEC2":                        registerEC2,
	"AWSIdentityManagementV20100508":   registerIAM,
	"AWSSecurityTokenServiceV20110615": registerSTS,
	// Amazon CloudWatch's query surface is split across several registrars;
	// together they are the service's unversioned-bucket registration.
	"GraniteServiceVersion20100801": func(r *AWSQueryRouter, _ *sim.Server) {
		registerCloudWatchMetricsQuery(r)
		registerCloudWatchAlarmsQuery(r)
		registerCloudWatchAlarmOpsQuery(r)
		registerCloudWatchMetricStreamsQuery(r)
		registerCloudWatchAnomalyInsightQuery(r)
		registerCloudWatchMiscQuery(r)
		registerCloudWatchMetricQueryDefinitionsQuery(r)
		registerCloudWatchDashboardsQuery(r)
	},
}

// legacyQueryOwnership measures who owns each action in the query router's
// unversioned bucket. It returns action → owning service shape for every action
// exactly one registrar mounts; `unattributed` lists the bucket's actions no
// registrar in legacyQueryRegistrars claims, and `ambiguous` lists actions more
// than one registrar mounts (the last registration wins at runtime, so the sim
// cannot serve both — neither service is credited).
func legacyQueryOwnership(t *testing.T, srv *sim.Server, bucket []string) (owner map[string]string, unattributed, ambiguous []string) {
	t.Helper()
	owner = map[string]string{}
	claimedBy := map[string][]string{}
	for shape, register := range legacyQueryRegistrars {
		probe := NewAWSQueryRouter()
		register(probe, srv)
		for _, action := range probe.VersionedActions()[""] {
			claimedBy[action] = append(claimedBy[action], shape)
		}
	}
	contested := map[string]bool{}
	for action, shapes := range claimedBy {
		if len(shapes) > 1 {
			sort.Strings(shapes)
			contested[action] = true
			ambiguous = append(ambiguous, action+" ("+strings.Join(shapes, ", ")+")")
			continue
		}
		owner[action] = shapes[0]
	}
	for _, action := range bucket {
		if _, ok := owner[action]; !ok && !contested[action] {
			unattributed = append(unattributed, action)
		}
	}
	sort.Strings(unattributed)
	sort.Strings(ambiguous)
	return owner, unattributed, ambiguous
}

// conformanceRouters is the measured registration surface the conformance gate
// reads: the awsJson targets, the query router's (version → actions) table, and
// the measured ownership of the query router's unversioned bucket.
type conformanceRouters struct {
	jsonTargets  []string
	versioned    map[string][]string
	legacyOwners map[string]string
}

// conformanceRegistrations builds the simulator and measures its registration
// surface, with the unversioned query bucket's ownership.
func conformanceRegistrations(t *testing.T) conformanceRouters {
	t.Helper()
	srv, jsonRouter, queryRouter := buildConformanceSimulator(t)
	versioned := queryRouter.VersionedActions()
	owners, _, _ := legacyQueryOwnership(t, srv, versioned[""])
	return conformanceRouters{
		jsonTargets:  jsonRouter.Targets(),
		versioned:    versioned,
		legacyOwners: owners,
	}
}

// TestServiceConformance_LegacyQueryAttribution requires every action in the
// unversioned query bucket to be attributable to exactly one service, so a new
// service mounting there unlisted fails rather than going uncredited or credited
// to everyone.
func TestServiceConformance_LegacyQueryAttribution(t *testing.T) {
	srv, _, queryRouter := buildConformanceSimulator(t)
	_, unattributed, ambiguous := legacyQueryOwnership(t, srv, queryRouter.VersionedActions()[""])
	if len(unattributed) > 0 {
		t.Errorf("%d unversioned query action(s) belong to no registrar in legacyQueryRegistrars — add the owning service's registration entry point: %v",
			len(unattributed), unattributed)
	}
	if len(ambiguous) > 0 {
		t.Errorf("%d unversioned query action(s) are mounted by more than one service — one handler shadows the other at runtime; give the collision-prone action a RegisterVersioned registration: %v",
			len(ambiguous), ambiguous)
	}
}

// TestServiceConformance_LegacyQueryShadowing guards the wire consequence of
// the unversioned bucket: AWSQueryRouter.ServeHTTP falls back to it when the
// request's Version has no handler for the action, so an operation a
// query-protocol service does NOT register for its own API version, but which
// another service owns in the unversioned bucket, is answered by that other
// service's handler. The caller then gets a well-formed response from the wrong
// service instead of the InvalidAction its unimplemented operation should
// produce — and the gap looks implemented. Every such operation must get the
// owning service's own RegisterVersioned registration.
func TestServiceConformance_LegacyQueryShadowing(t *testing.T) {
	models := loadSmithyModels(t)
	routers := conformanceRegistrations(t)
	for _, m := range models {
		if m.Version == "" || len(routers.versioned[m.Version]) == 0 {
			continue
		}
		own := map[string]bool{}
		for _, a := range routers.versioned[m.Version] {
			own[a] = true
		}
		var shadowed []string
		for op := range m.Ops {
			if own[op] {
				continue
			}
			if owner, ok := routers.legacyOwners[op]; ok && owner != m.ShapeName {
				shadowed = append(shadowed, op+" (would be served by "+owner+")")
			}
		}
		sort.Strings(shadowed)
		if len(shadowed) > 0 {
			t.Errorf("%s (Version=%s): %d operation(s) fall through to another service's unversioned handler — register them with RegisterVersioned(%q, …): %v",
				m.ShapeName, m.Version, len(shadowed), m.Version, shadowed)
		}
	}
}

// serviceRegisteredOps returns the set of operations the sim registers for the
// given Smithy model, across the awsJson (X-Amz-Target) and awsQuery routers.
func serviceRegisteredOps(m *smithyService, r conformanceRouters) map[string]bool {
	out := map[string]bool{}
	for _, target := range r.jsonTargets {
		i := strings.LastIndex(target, ".")
		if i < 0 {
			continue
		}
		prefix, op := target[:i], target[i+1:]
		// The target prefix is the service shape name, either bare (what the Go
		// SDK sends) or namespace-qualified (what botocore sends for services
		// whose legacy targetPrefix is the java-style name,
		// com.amazonaws.cloudtrail.v20131101.CloudTrail_20131101). Both forms
		// identify exactly one service, which is what makes awsJson targets
		// self-attributing; a looser match would credit one service's target to
		// another whose shape name merely resembles it.
		// TestJSONTargetsExistInSmithyModels holds every registered target to
		// this same resolution.
		if prefix == m.ShapeName || (strings.Contains(prefix, ".") && prefix[strings.LastIndex(prefix, ".")+1:] == m.ShapeName) {
			out[op] = true
		}
	}
	// The versioned bucket is keyed by the service's own API version, so it is
	// self-attributing. The empty-string key is the unversioned bucket, not a
	// service's version — never read it here.
	if m.Version != "" {
		for _, a := range r.versioned[m.Version] {
			out[a] = true
		}
	}
	// The unversioned bucket is attributed by measured ownership: an action
	// counts for this service only if this service's registrar mounted it.
	for action, owner := range r.legacyOwners {
		if owner == m.ShapeName {
			out[action] = true
		}
	}
	return out
}

// serviceCoverage computes a model's operation coverage: the ops registered and
// the ops still missing (model ∖ registered), sorted.
func serviceCoverage(m *smithyService, r conformanceRouters) (registered, missing []string) {
	reg := serviceRegisteredOps(m, r)
	for op := range m.Ops {
		if reg[op] {
			registered = append(registered, op)
		} else {
			missing = append(missing, op)
		}
	}
	sort.Strings(registered)
	sort.Strings(missing)
	return registered, missing
}

// restConformanceSources maps a REST service's Smithy shape to its CloudTrail
// event source, so the gate reads restRegisteredOps (populated at registration
// by cloudTrailRecordedREST) for its operation coverage — the REST analogue of
// reading the awsJson/awsQuery routers.
var restConformanceSources = map[string]string{
	"Cloudfront2020_05_31":         "cloudfront.amazonaws.com", // Amazon CloudFront
	"ApiGatewayV2":                 "apigateway.amazonaws.com", // Amazon API Gateway v2
	"AWSGirApiService":             "lambda.amazonaws.com",     // AWS Lambda
	"AWSBatchV20160810":            "batch.amazonaws.com",      // AWS Batch
	"BackplaneControlService":      "apigateway.amazonaws.com", // Amazon API Gateway
	"Amplify":                      "amplify.amazonaws.com",
	"AWSChronosService":            "scheduler.amazonaws.com",         // EventBridge Scheduler
	"AWSDnsV20130401":              "route53.amazonaws.com",           // Amazon Route 53
	"MagnolioAPIService_v20150201": "elasticfilesystem.amazonaws.com", // Amazon EFS
	"AmazonRecycleBin":             "rbin.amazonaws.com",              // Recycle Bin
}

// serviceImplementedCount returns how many of a model's operations the sim
// implements — from restRegisteredOps for a REST service, else from the routers.
func serviceImplementedCount(m *smithyService, r conformanceRouters) int {
	if src, ok := restConformanceSources[m.ShapeName]; ok {
		n := 0
		for op := range m.Ops {
			if restRegisteredOps[src][op] {
				n++
			}
		}
		return n
	}
	registered, _ := serviceCoverage(m, r)
	return len(registered)
}

// serviceCoverageFloor locks the implemented-operation count for services
// tracked by coverage rather than an exact missing list: the awsQuery and
// ec2Query giants and the REST services measured via restRegisteredOps. The
// count must equal the floor: a drop is a regression, and implementing more
// raises the floor. A count includes only operations the service itself
// registers.
var serviceCoverageFloor = map[string]int{
	"AmazonEC2":                            808, // ec2Query
	"AWSBudgetServiceGateway":              26,  // AWS Budgets (awsJson1.1)
	"AWSSecurityTokenServiceV20110615":     11,  // STS (awsQuery, unversioned)
	"AWSIdentityManagementV20100508":       180, // IAM (awsQuery, unversioned)
	"AmazonEC2ContainerRegistry_V20150921": 58,  // ECR
	"AmazonElastiCacheV9":                  77,
	"AmazonRDSv19":                         168,
	"AutoScaling_2011_01_01":               66,
	"AWSGlue":                              304, // Smithy withdrew PutAssetType and DeleteAssetType; the signed routes still serve both.
	"AWSWAF_20190729":                      59,
	"CloudTrail_20131101":                  60,
	"CodeBuild_20161006":                   59,
	"Logs_20140328":                        118, // CloudWatch Logs
	"Route53AutoNaming_v20170314":          30,  // Cloud Map / ServiceDiscovery
	"AWSDnsV20130401":                      71,  // Route 53 (REST)
	"MagnolioAPIService_v20150201":         31,  // EFS (REST)
	// restJson1 services measured via the REST registry.
	"AWSGirApiService":                  85,  // AWS Lambda
	"AWSBatchV20160810":                 48,  // AWS Batch
	"BackplaneControlService":           124, // Amazon API Gateway
	"Amplify":                           37,
	"AWSChronosService":                 12,  // EventBridge Scheduler
	"ApiGatewayV2":                      103, // Amazon API Gateway v2
	"Cloudfront2020_05_31":              167, // Amazon CloudFront (restXml)
	"DynamoDB_20120810":                 58,  // Amazon DynamoDB (awsJson1.0, vector search included)
	"AWSCognitoIdentityProviderService": 30,  // Amazon Cognito user pools
	"AmazonRecycleBin":                  10,  // Recycle Bin
}

// TestServiceConformance_CoverageFloor locks the implemented-op count for the
// coverage-tracked services (see serviceCoverageFloor).
func TestServiceConformance_CoverageFloor(t *testing.T) {
	models := loadSmithyModels(t)
	routers := conformanceRegistrations(t)
	for shape, floor := range serviceCoverageFloor {
		m := serviceModel(t, models, shape)
		impl := serviceImplementedCount(m, routers)
		if impl != floor {
			t.Errorf("%s: coverage %d/%d != floor %d — update serviceCoverageFloor (a drop is a regression; more is a ratchet-up).", shape, impl, len(m.Ops), floor)
		}
	}
}

func serviceModel(t *testing.T, models []*smithyService, shapeName string) *smithyService {
	t.Helper()
	for _, m := range models {
		if m.ShapeName == shapeName {
			return m
		}
	}
	t.Fatalf("no vendored Smithy model with service shape %q (run scripts/fetch-aws-spec.sh)", shapeName)
	return nil
}

// TestServiceConformance_Coverage reports, for each catalogued service, how many
// of its real operations the sim implements — a measured number, logged.
func TestServiceConformance_Coverage(t *testing.T) {
	models := loadSmithyModels(t)
	routers := conformanceRegistrations(t)

	reported := map[string]bool{}
	for shape := range serviceConformanceCatalog {
		m := serviceModel(t, models, shape)
		registered, missing := serviceCoverage(m, routers)
		t.Logf("%s: %d/%d operations implemented; missing (%d): %v",
			shape, len(registered), len(m.Ops), len(missing), missing)
		reported[shape] = true
	}
	for shape := range serviceCoverageFloor {
		if reported[shape] {
			continue
		}
		m := serviceModel(t, models, shape)
		if _, ok := restConformanceSources[shape]; ok {
			var missing []string
			for op := range m.Ops {
				if !restRegisteredOps[restConformanceSources[shape]][op] {
					missing = append(missing, op)
				}
			}
			sort.Strings(missing)
			t.Logf("%s: %d/%d operations implemented; missing (%d): %v",
				shape, len(m.Ops)-len(missing), len(m.Ops), len(missing), missing)
			continue
		}
		registered, missing := serviceCoverage(m, routers)
		t.Logf("%s: %d/%d operations implemented; missing (%d): %v",
			shape, len(registered), len(m.Ops), len(missing), missing)
	}
}

// s3ConformanceMissing is S3's ratchet: the modelled operations the simulator
// does not serve: every operation the vendored S3 model declares, S3 Object
// Lambda and S3 Express One Zone included, but the bucket default storage class
// and part reads. TestServiceConformance_S3Ratchet locks it.
var s3ConformanceMissing = []string{"GetBucketDefaultStorageClass", "GetPart", "PutBucketDefaultStorageClass"}

// TestServiceConformance_S3Ratchet locks S3's REST operation-coverage gap set,
// measured by driving the request→operation-name composition over the method ×
// subresource matrix (s3ImplementedOps).
func TestServiceConformance_S3Ratchet(t *testing.T) {
	models := loadSmithyModels(t)
	m := serviceModel(t, models, "AmazonS3")
	impl := s3ImplementedOps()
	want := map[string]bool{}
	for _, op := range s3ConformanceMissing {
		want[op] = true
	}
	var newlyMissing, nowImplemented []string
	for op := range m.Ops {
		if !impl[op] && !want[op] {
			newlyMissing = append(newlyMissing, op)
		}
	}
	for op := range want {
		if impl[op] {
			nowImplemented = append(nowImplemented, op)
		}
	}
	sort.Strings(newlyMissing)
	sort.Strings(nowImplemented)
	if len(newlyMissing) > 0 {
		t.Errorf("AmazonS3: %d op(s) missing that the ratchet doesn't list — classify in s3ConformanceMissing: %v", len(newlyMissing), newlyMissing)
	}
	if len(nowImplemented) > 0 {
		t.Errorf("AmazonS3: %d op(s) now implemented — remove from s3ConformanceMissing: %v", len(nowImplemented), nowImplemented)
	}
}

// TestServiceConformance_S3Coverage reports S3's REST operation coverage.
func TestServiceConformance_S3Coverage(t *testing.T) {
	models := loadSmithyModels(t)
	m := serviceModel(t, models, "AmazonS3")
	impl := s3ImplementedOps()
	var missing []string
	for op := range m.Ops {
		if !impl[op] {
			missing = append(missing, op)
		}
	}
	sort.Strings(missing)
	// Report unserved operations as the decisions s3ConformanceMissing records, not as a backlog.
	t.Logf("AmazonS3: %d/%d operations implemented; %d not served by decision (see s3ConformanceMissing): %v",
		len(m.Ops)-len(missing), len(m.Ops), len(missing), missing)
}

// TestServiceConformance_Ratchet locks each catalogued service's unimplemented
// operations: implementing one means removing it here, and a model update that
// adds one fails until it is classified.
func TestServiceConformance_Ratchet(t *testing.T) {
	models := loadSmithyModels(t)
	routers := conformanceRegistrations(t)

	for shape, want := range serviceConformanceCatalog {
		m := serviceModel(t, models, shape)
		_, missing := serviceCoverage(m, routers)
		wantSet := map[string]bool{}
		for _, op := range want {
			wantSet[op] = true
		}
		gotSet := map[string]bool{}
		for _, op := range missing {
			gotSet[op] = true
		}
		var newlyMissing, nowImplemented []string
		for op := range gotSet {
			if !wantSet[op] {
				newlyMissing = append(newlyMissing, op)
			}
		}
		for op := range wantSet {
			if !gotSet[op] {
				nowImplemented = append(nowImplemented, op)
			}
		}
		sort.Strings(newlyMissing)
		sort.Strings(nowImplemented)
		if len(newlyMissing) > 0 {
			t.Errorf("%s: %d operation(s) missing that the ratchet doesn't list — classify them in serviceConformanceCatalog: %v", shape, len(newlyMissing), newlyMissing)
		}
		if len(nowImplemented) > 0 {
			t.Errorf("%s: %d operation(s) are now implemented — remove them from serviceConformanceCatalog so the gap count drops: %v", shape, len(nowImplemented), nowImplemented)
		}
	}
}
