# STATUS

The state of the sockerless-cloud repository. `PLAN.md` holds the roadmap,
`BUGS.md` the open bugs and `WHAT_WE_DID.md` the decisions behind the code.

## Persistence

- Google Cloud Logging migrated legacy rows after loading the Cloud Resource
  Manager hierarchy, so retained entries reached the configured ancestor sinks.
- Persistent CloudWatch metrics stored new samples in individually indexed rows.
  Existing series remained readable alongside the new samples.
- Each simulator leased its stored public addresses again before it served,
  so an allocation after a restart never handed out a held address.

## Layout

- **Three installable simulators.** `simulator-aws/`, `simulator-gcp/` and
  `simulator-azure/` are root Go modules
  (`github.com/e6qu/sockerless-cloud/simulator-<cloud>`) with no `replace`
  directives, so `go install …@<release-commit>` works. Each is one binary on
  one `sim.Server` mux (default ports 4566, 4567 and 4568; Google Cloud's gRPC
  door on 4569). A `-tags console` build embeds the console built from `ui/`;
  a plain build serves the bundle `SIM_CONSOLE_DIR` names, or none.
- **Support modules.** `sim/` is the cloud-neutral framework; `ui-auth/` is
  the consoles' OpenID Connect layer and the `GET /monitoring/observation`
  endpoint; `testutil/` holds test-only helpers (`simready`, `heldports`,
  `baseimage`, `scratchimage`, `uniquename`, `httpsgateway`, `registrytrust`,
  `samlidp`, `githttp`, `tfplugincache`), which the nine suites share instead of copying. The
  simulators pin `sim` and `ui-auth` by pseudo-version and resolve them
  locally through the root `go.work`.
- **Test modules.** `simulator-<cloud>/{sdk,cli,terraform}-tests` are separate
  Go modules with relative `replace` directives, never installed. Each
  suite's `TestMain` builds its simulator, starts it and waits for its
  `Listening on` banner.
- **Consoles.** `ui/` (Bun and Turborepo) builds `ui/packages/simulator-*`
  and `core`. A console reads only real cloud APIs and federates operator
  credentials through its cloud's own federation primitive.
- **Doc tests.** `testutil/doctest` runs a document's shell blocks as written,
  in one session, with long-running blocks alongside; an HTML comment before
  each block says how to run it, and `TestEveryShellBlockIsAnnotated` holds
  every Markdown file to that. CI's `docs (…)` jobs run the tutorial's three
  parts, the README's install and quick start, and the contributing
  tutorial.
- **Docs.** `README.md` is the front door; `docs/` holds the rest:
  - `tutorial.md`, one stack on all three simulators with Terraform, whose
    configurations live beside the Terraform tests that apply them;
  - `tutorial-contributing.md`, one change from specification to pull request;
  - `configuration.md`, `iam.md` and `instance-metadata.md` for users;
  - `architecture.md`, `specifications.md`, `maintaining.md` and
    `MAKEFILE_STANDARD.md` for maintainers;
  - `so-you-want-to-build-a-cloud.md`, what a cloud is made of and how the
    project compares with LocalStack and Floci.

  Each simulator's README covers its services, its clients' configuration and
  its workloads.
- **Specifications.** `specs/cloud-api/{aws,gcp,azure}` vendors the Smithy
  models, Discovery documents, Swagger documents, the AWS Service Reference
  and dated documentation pages, each row of a `SOURCES.md` pinned and
  traceable, beside what a service follows from outside its cloud: the OCSF
  schemas and Amazon Security Lake mappings CloudWatch Logs' `parseToOCSF`
  writes, and the CLDR 39 data and JDK 17 sources its `dateTimeConverter`
  formats with; `specs/SIM_SURFACE_TABLES/` holds the per-operation tables.
  The CI workflow checks and captures specification drift per provider, and
  the daily refresh re-vendors each drifted row through the fetcher its
  origin names (`scripts/refresh-drifted-specs.sh`): AWS SDK models, the
  Service Reference, user-guide pages on GitHub and on docs.aws.amazon.com,
  the CloudWatch captures, the transformer sources, Kudu sources, and single
  source files through `scripts/fetch-github-source.sh`. The refresh acts
  on the list of drifted rows and pins the daily check writes beside its
  captures, skipping a row the branch it lands on has already moved, rather
  than sampling every upstream a second time. A refused GitHub answer is an
  upstream the check could not read, never drift.
- **No built artifacts in git.** The console `dist/` directories are
  ignored; the network sidecar, the node agent and Amazon RDS's
  `AWSAuthenticationPlugin` are built on the container engine from embedded
  sources by `sim.EnsureEngineBuild`.

## The framework

`sim` owns startup (`sim.Main` with a `sim.Program`), the server and its
middleware chain, configuration from `SIM_*` variables, durable state on
SQLite (`Store`, `PrefixStore`, cached stores, generations and
`GenerationIndex`), the container-engine layer, the OCI Distribution data
plane with its upstream image ingest, diagnostics (`/debug/inflight`, `/debug/stores`) and runtime
wire-shape validation. A cloud's error shapes, protocol routers, sandbox
profiles, console coordinates, request rewrites and registry behaviour live in
that cloud's module and reach `sim` through hooks. Within the AWS simulator,
`aws_arn.go` parses the ARNs the services read: `parseAWSARN` and the
resource helpers on it replaced the per-service marker slicing, and
`aws_partition.go` builds them in the partition the SDKs resolve the
configured Region to. `aws_tags.go`
merges and removes tags for every service's tag shape, in a stable order,
and `ec2_tag_stores.go` lets the EC2 tag operations reach every resource
kind that carries tags.

Shared mechanisms, one package each:

| Area | Packages |
|---|---|
| Placement and machines | `placement` (container and microVM backends behind one interface, chosen by `SIM_PLACEMENT`), `nodeagent` (the Firecracker agent and its guest init), `machine` (VM lifecycle), `vminstance` (image catalogs, cloud-init over user data, an empty `/run` per boot), `workload` (container groups and builds), `replicas` (replica sets, the container probe runner and the crash-loop back-off), `revisions`, `fileshare` (NFSv4 shares to guests), `procimage`, `workloadhost` |
| Networks | `sim.EnsureCloudNetwork` with `ipam` and `netrules`, `sidecar` (resolver, metadata, NAT egress, credential forwarder), `dnsserver`, `lbplane` (load-balancer data plane, the host-routed front end `HostRouter` with its forward `Serve`, and HTTP, TCP and gRPC health probes) |
| Messaging and events | `signals` (keyed change signals; `sim.Announcing` stores announce their writes), `msgq` (leased queues and the long-poll `Waiter`), `streamlog` (partitioned logs), `eventbus` (fan-out with a filter hook, batching, input transformation, archive and replay), `delivery` (persisted push delivery with retries and dead letters), `cron` |
| Runs and functions | `jobrun` (executions of N tasks with parallelism, retries, timeouts, cancellation and restart recovery), `funcrt` (execution-environment pools, concurrency limits, provisioned environments and event-source pollers) |
| Storage and data | `blobstore`, `sparse`, `kvstore`, `listq` (offset, key and multi-column pages, filters, ordering), `logstore`, `dbengine` with `pgwire` and `mysqlwire` |
| Identity and keys | `simjwt`, `oidcfed`, `simkms`, `simca` (certificate authorities, issued and self-signed certificates), registry authentication (`ociauth.go`) |
| Plumbing | `bg` (counted background work), `deadline` (persisted due times settled on one re-armed timer), `idem` (idempotency tokens: a retried request replays, a mismatched one is refused), `secretver` (secret versions and the labels that name them), `metricstat` (one period's raw values and statistic sets, and the percentile, trimmed, winsorized and rank statistics over them), `audit` (the request body, status and response body of an audited call, and the middleware that captures the calls a resolver claims), `lro` (long-running operations: run, finish once, await, recover after a restart), `archive`, `Server.Call` (in-process calls through the whole request chain), `Wildcard` (the one `*` pattern matcher) |

## Services on the shared libraries

- **`msgq`**: Amazon SQS, Pub/Sub subscriptions, Azure Service Bus entities,
  Azure Queue Storage and Cloud Tasks queues. Its `Waiter` serves SQS
  `ReceiveMessage`, Pub/Sub `Pull`, `StreamingPull`, push and the dead-letter
  sweep, the Service Bus REST receive and AMQP session accept, and Cloud Tasks
  dispatch; Service Bus deduplicates through `Dedup.Admit` as SQS does.
  Dead-letter routing, Service Bus sessions and SQS message moves stay with
  each cloud.
- **`signals`**: every wait for a store change. No simulator keeps a
  hand-rolled channel map, and the tickers over the simulators' own stores
  are gone: Step Functions task tokens and `GetActivityTask`, synchronous
  Lambda durable invocations, Firestore `Listen`, the metadata server's
  `wait_for_change`, and operation and ARM asynchronous-operation waits all
  wake on the write. The Kudu log stream keeps the 1.5-second cadence of
  Kudu's own Linux file watcher, because the site's container writes those
  files.
- **`eventbus`**: Amazon EventBridge rules, scheduled rules, persisted
  archives and background replays; Amazon SNS, every protocol through one dispatcher with the
  per-protocol retry policy and the subscription's dead-letter queue; Azure
  Event Grid subscriptions; Pub/Sub topic fan-out and Eventarc Cloud Audit
  Logs triggers, both into queues that own their retries.
- **`cron` and `delivery`**: Cloud Scheduler on unix-cron and English-like schedules, EventBridge Scheduler,
  CloudWatch Logs scheduled queries, Container Apps scheduled jobs and the polling interval of event-driven ones; Cloud Tasks HTTP tasks go out through
  `delivery.Post`, keeping their attempts in the queue; CloudWatch Logs
  subscription filters and the account-level subscription filter policy
  forward matching events to Amazon Kinesis Data Streams, Amazon Data
  Firehose, AWS Lambda and destinations through it.
- **`gateway`, `velocity` and `jsonpath`**: Amazon API Gateway's REST APIs
  serve their `execute-api` stages on the `gateway` route table and
  pipeline, with Velocity mapping templates and JSONPath selections; every
  integration type, the IAM, Lambda and Amazon Cognito authorizers, resource
  policies, gateway responses, usage plan keys, quotas, throttles and
  metering, stage method throttles, request body validation, the stage cache cluster, payload content handling and stage access logs, execution logs and metrics run there, and TestInvokeMethod and TestInvokeAuthorizer run the
  same pipeline over the API as currently defined. The REST API control
  plane answered bad input, refused patches and missing identifiers with
  the codes and messages LocalStack's recordings of the service hold,
  validating input before any lookup (BUG-4187 lists what no recording
  fixes), and named its resources with the IDs' recorded lengths. A
  stage's export carried its documentation version and injected each
  part's OpenAPI-compliant attributes into the entity it documents, an
  entity without a part of its own inheriting from the most specific
  general one (BUG-4116 lists what no page fixes). A stage passed every
  request a tracing header, sampled it by AWS X-Ray's sampling rules when
  active tracing was on, honoured an upstream sampling decision either way,
  and recorded the sampled request's `AWS::ApiGateway::Stage` segment with
  its integration subsegment into the AWS X-Ray slice, which served
  sampling rules, groups, tags, `PutTraceSegments`, `BatchGetTraces` and
  `GetTraceSummaries` with filter expressions. AWS Lambda carried the
  caller's tracing header to the runtime, honoured its decision, sampled an
  undecided invocation at one a second and 5% beyond under `Active`
  tracing, and recorded the `AWS::Lambda` and `AWS::Lambda::Function`
  segments as the execution role, which needed `xray:PutTraceSegments`
  (BUG-4193, BUG-4194 and BUG-4196 list what remains). Google Cloud API Gateway
  serves each gateway at its `<gateway>-<hash>.<region code>.gateway.dev`
  host on the same table, with Google's `{name=**}` templates and slashes
  kept as sent: it routes by the API config's OpenAPI 2.0 or 3.0 paths,
  answers ESPv2's 404 and 405 replies, verifies JWTs against the
  provider's JWKS, refuses API keys, and calls the `x-google-backend`
  address with its path translation, deadline and an ID token for the
  config's service account, reaching Cloud Run and Cloud Run functions
  inside Google's network. Azure API Management served each service's
  `gatewayUrl` (`<service>.azure-api.<host>`) on the same table: it matched
  an API by path and protocol and an operation by URL template, checked the
  subscription key at product, API and all-access scope, and ran the global,
  product, API and operation policies' `inbound`, `backend`, `outbound` and
  `on-error` sections with `<base/>`, named values and C# policy
  expressions; fourteen policies ran and the rest were refused at save
  (BUG-4148). Amazon API Gateway's HTTP APIs served their stages on the
  same table: an explicit stage or `$default`, exact routes over greedy
  `{proxy+}` ones over the `$default` route, each stage frozen at its
  deployment and redeployed on every change when `autoDeploy` was on;
  HTTP proxy and Lambda proxy integrations in payload formats 1.0 and 2.0,
  the first-class Amazon EventBridge, Amazon SQS, Amazon Kinesis and AWS
  Step Functions subtypes and the AWS AppConfig one, request and response
  parameter mapping, CORS,
  route throttles and the account's throttle (shared with REST APIs), JWT,
  Lambda and IAM authorization, access logs to CloudWatch Logs that only a
  user with the log delivery permissions turned on, and
  `AWS/ApiGateway` metrics, and OpenAPI 3.0 import and export that build
  and write back routes, integrations, authorizers and CORS. Custom domain
  names served both kinds of API on their own hosts: routing rules in
  priority order on header globs and base paths, then the API mapping with
  the longest matching path, the empty mapping catching the rest, the
  matched path stripped, wildcard names, and a stage taken from the path
  when a base path mapping names none (BUG-4156 lists the details no page
  fixes). Private integrations reached their targets through VPC links: a
  VPC link V2 provisioned a network interface in each of its subnets
  through API Gateway's service-linked role before turning `AVAILABLE`, and
  deleted them with the link; an HTTP API reached an Elastic Load Balancing
  listener or an AWS Cloud Map service's healthy instances with the stage
  in its path, and a REST API reached the load balancer a VPC link V2's
  `integrationTarget` names, or a VPC link V1's Network Load Balancer, with
  the integration URI's host as `Host`. A listener of any protocol saw a
  VPC link V2's request arrive from one of the link's interfaces, and an
  HTTPS backend's ACM certificate passed the verification API Gateway makes
  against the authorities it trusts (BUG-4157, BUG-4158 and BUG-4192 list
  what remains). WebSocket APIs served their stages on the `execute-api` host
  and through custom domain names' API mappings:
  `$connect` authorized the opening handshake by IAM or a REQUEST Lambda
  authorizer and its integration accepted or refused it, each text message
  ran the route its route selection expression picked, or `$default`, a
  route with a `$default` route response answered, AWS_PROXY, HTTP_PROXY,
  HTTP, MOCK and AWS integrations ran with their mapping templates and
  integration responses, `@connections` posted to, described and closed a
  connection, `$disconnect` reported the close, and API Gateway closed a
  connection idle for 10 minutes, open for 2 hours, or sent a binary frame
  or a frame or message over its limits; a WebSocket stage wrote each
  event's access log line and published its connection, message and error
  metrics; `$connect` took a usage plan's API key, a route validated its
  messages against its models, an integration converted payloads by its
  `contentHandlingStrategy` and reached a VPC link V1's Network Load
  Balancer, and an integration with caller credentials called as the
  caller that signed the opening handshake (BUG-4159 and BUG-4160 list what
  remains). Private REST APIs answered only through interface VPC
  endpoints for execute-api, on the endpoint's Regional and zonal DNS names
  with an `x-apigw-api-id` header and on the Route 53 alias of an
  associated endpoint, under the endpoint's policy and a resource policy
  that read `aws:SourceVpce` and `aws:SourceVpc`; such an API deployed only
  with a resource policy, a resource policy change took effect at the next
  deployment, its default endpoint refused every caller, and
  endpoints reported their state in the case the service sends it, and
  interface endpoints reported the Regional, zonal and private DNS names
  PrivateLink documents, a multi-label service's labels reversed. Each execute-api endpoint stood a node at each of
  its network interfaces, so a workload in the VPC reached a private API on
  the default name its private DNS answered, by `Host`, with
  `aws:VpcSourceIp` in the policies, and reached private custom domain
  names through domain name access associations under the domain's policy
  and `execute-api:viaDomainArn`, and `resourceOwner` `OTHER_ACCOUNTS`
  listed only domain names and access associations other accounts owned. A
  node admitted only what its network
  interface's security groups admitted, and a group change reached it
  before the call that made it returned. A node served HTTPS on port 443
  alone, presenting by server name a certificate AWS Certificate
  Manager's managed authority signed for execute-api's names or the
  certificate of a private custom domain name the endpoint had an access
  association with, under the TLS versions and cipher suites the name's
  security policy lists and with HTTP/1.1 alone offered, and an
  association, domain or private API change reached it before the call
  returned. An endpoint's names and the Route 53 alias of an associated
  private API resolved to the endpoint's private addresses, through alias
  records the simulator's resolver answered, and only a node answered
  there. Every workload trusted the managed authority through its image's
  own trust stores, which `sim.ComposeWorkloadTrust` added it to: the
  system bundles, the certifi, botocore and pip bundles of each Python
  installation and of the workload's own binds, and Java's `cacerts` in
  its JKS or PKCS #12 format, bound read-only into a container or seeded
  into a Firecracker guest's root filesystem, and Node.js through
  `NODE_EXTRA_CA_CERTS`; so a caller in the VPC verified the node as it
  verifies AWS. A VPC with an IPv6 block stood on a dual-stack engine
  network, recreated with its workloads reattached when the block came or
  went; an interface endpoint's IP address type, DNS options and subnet
  configurations addressed its network interfaces from their subnets' IPv4
  and IPv6 ranges, its nodes listened and filtered at both, and its names
  answered A, AAAA or both as its DNS record IP type said. An Amazon ECS
  task whose principal had `dualStackIPv6` on and whose subnet assigned IPv6
  took its interface's IPv6 address, and every other workload stood with
  IPv6 off (BUG-4162, BUG-4183, BUG-4185, BUG-4197 to BUG-4202 list what
  remains). AWS AppConfig
  served applications, environments, configuration profiles over the hosted
  store, Amazon S3 objects and Parameter Store parameters, hosted versions,
  JSON Schema and AWS Lambda validators, the predefined and custom
  deployment strategies, deployments that grow linearly or exponentially,
  bake, roll back when a monitor's CloudWatch alarm fires and revert on
  request, deletion protection, tags, and both the `appconfigdata` sessions
  (with feature flags reduced to their values) and the legacy
  `GetConfiguration`, which refused a feature flag profile. Extensions and
  extension associations ran their actions at each action point: an AWS
  Lambda function's reply transformed or refused a hosted version or a
  deployment and rolled a deployment back at a tick, and Amazon SQS,
  Amazon SNS and Amazon EventBridge received the deployment events, through
  the AWS authored notification extensions too. Experiments stayed
  unserved (BUG-4154).
- **`lbplane`**: `HostRouter` fronts Cloud Run services and instances, Cloud
  Run functions, Google Cloud API Gateway's gateways, Azure API Management's gateways, Container Apps ingress, App Service sites and slots, AWS
  Lambda function URLs and Amazon API Gateway's `execute-api` hosts. Those and Amplify Hosting compute, Elastic Load
  Balancing, Application Gateway, Azure Load Balancer and the Google Cloud
  load balancers forward through `Serve`. Route 53 health checks probe
  through `ProbeHTTP` and `ProbeTCP`.
- **`replicas`**: Cloud Run startup, readiness and liveness probes and Container Apps
  startup, readiness and liveness probes run on `Probes`; Container Apps revisions and
  Cloud Run services and worker pools restart under `CrashLoopBackoff`.
- **`jobrun`**: Cloud Run jobs run one container group per task attempt with
  `CLOUD_RUN_TASK_INDEX`, `CLOUD_RUN_TASK_COUNT` and `CLOUD_RUN_TASK_ATTEMPT`,
  honouring parallelism, `maxRetries` and the per-attempt timeout; Container
  Apps jobs run their replicas under parallelism, `replicaCompletionCount`,
  `replicaRetryLimit` and `replicaTimeout`. Both resume after a restart.
  Amazon ECS `RunTask` and AWS Batch keep their own schedulers.
- **`funcrt`**: AWS Lambda reuses execution environments, resets one in
  place after a crash or a timeout, scales out, is throttled by reserved
  concurrency and the account's unreserved concurrency, keeps provisioned
  environments warm, splitting a weighted alias's between its two versions
  by weight, and polls Amazon SQS, Amazon Kinesis Data Streams and
  Amazon DynamoDB Streams event sources, enhanced fan-out consumers
  included, and sends asynchronous invocation records to Amazon SQS, Amazon
  SNS, AWS Lambda, Amazon EventBridge and, on failure, Amazon S3
  destinations. Azure Functions keeps
  its App Service site instance and Cloud Run functions stay Cloud Run
  services on `replicas`.
- **`simkms`**: AWS KMS, Cloud KMS and Azure Key Vault generate, encode,
  sign with, verify, encrypt under and agree keys through it: RSA, EC on
  P-256, P-384, P-521, secp256k1 and SM2, Ed25519, ML-DSA and SLH-DSA. AWS
  KMS binds an encryption context into symmetric ciphertext and serves
  RSAES-OAEP and SM2PKE encryption; Cloud KMS signs low-S on secp256k1;
  Key Vault keys on every JsonWebKeyCurveName sign with ES256, ES384, ES512
  and ES256K, and its oct-HSM keys run AES-GCM, AES-CBC, AES Key Wrap
  (RFC 3394, which `simkms` serves beside RFC 5649) and HMAC.
- **`deadline`**: Azure Key Vault purges a deleted vault, Managed HSM, key,
  secret or certificate at its `scheduledPurgeDate`, which follows the
  vault's `softDeleteRetentionInDays`; AWS KMS deletes a key at its
  `DeletionDate` with its aliases, grants and material, and refuses the
  operations `kms-key-state.md.gz` lists for a key pending deletion; AWS
  Secrets Manager deletes a secret when its recovery window ends; Cloud
  Storage removes a soft-deleted object at its `hardDeleteTime`; Cloud KMS
  destroys a version at its `destroyTime`; Azure Storage deletes a
  soft-deleted blob, snapshot, blob version, container or file share when the
  retention period in force at its deletion ends, and reports the days left,
  and a deleted storage account takes its linked private endpoints with it;
  the Recycle Bin deletes a retained Amazon EBS snapshot, volume or AMI when
  the longest matching rule's retention period ends, and ends a rule's unlock
  delay; Azure Storage runs each lifecycle management policy daily, tiering
  and deleting blobs, previous versions and snapshots whose conditions have
  passed, with last access time tracked on reads and writes; an archived blob
  refuses reads and modification and comes back online when its rehydration,
  by Set Blob Tier or by a copy, reaches its priority's bound. Amazon ECR
  runs each repository's lifecycle policy daily, expiring and archiving the
  images its rules mark in priority order, and its preview evaluates the
  same rules; an archived image refuses pulls until a restore or a push
  brings it back, and a pull records `lastRecordedPullTime`. Its
  repositories hold immutable tags, with their exclusion filters, against
  `PutImage` and registry pushes.
- **`lro`**: Google Cloud's long-running, Compute Engine and Cloud SQL
  operations and Azure Resource Manager's asynchronous operations end once, wake their
  waiters, and settle after a restart as each cloud does: Azure fails an
  operation its process lost, Google Cloud resumes from the resource.
- **`simca`**: AWS Certificate Manager and its ACME endpoint, AWS Private CA,
  Amazon RDS, Amazon SNS, API Gateway client certificates, Cloud SQL, IAM
  service account keys, Azure Key Vault, the Azure attested document and the
  cache and database engines issue every certificate through it.
- **`fieldmask` and `mergepatch`**: every Google Cloud update method reads its
  `updateMask` through `fieldmask`, in snake_case or lowerCamelCase and with
  nested paths; Azure Container Apps applies PATCH bodies as RFC 7396 merge
  patches.
- **`buildrun`**: Cloud Build runs its steps under `waitFor`, as many at
  once as the graph allows, with step timeouts, `allowFailure` and
  `allowExitCodes`, `script`, named volumes, `options.env` and the
  substitution rules (MUST_MATCH and ALLOW_LOOSE, dynamic substitutions with
  bash expansions, automapped substitutions), refuses an invalid build before
  it queues, pushes `images` and reports their digests in `results` with a
  `failureInfo` on failure; ACR Tasks run their `when` graph on it and report
  each output image's digest.

## What the simulators serve

- **AWS**: every vendored Smithy model is implemented or exempt in full.
  Requests are SigV4-verified and authorized by an IAM gate that derives each
  operation's resources from the Service Reference's ARN formats, resolves
  its declared condition keys or classifies them with a reason
  (`testdata/iam_condition_key_gaps.tsv`), and authorizes tag-on-create as the
  service's tagging action; Query, JSON, REST and Smithy RPC v2 CBOR routes
  all pass it. AWS STS sessions are held to their role's or user's
  permissions boundary, their session policies, the role's
  `MaxSessionDuration` and a verified MFA code. IAM hosts every account of the
  organization: member accounts carry their own principals and root users,
  reached through `OrganizationAccountAccessRole`, the management account's
  root user signs with `root`/`root`, and service control
  policies govern their principals. AWS Organizations holds each operation
  to the callers its model names, removed accounts run standalone, closed
  accounts pass through `PENDING_CLOSURE` with a `CloseAccountResult`
  CloudTrail service event, and invitations and the migration to all features run through handshakes
  their parties answer.
  Member accounts hold `AWSServiceRoleForOrganizations`, which IAM keeps in
  use while the organization has all features, so a deletion task for it
  fails, and the migration to all features asks a created account that
  deleted it to recreate it.
  AWS CloudTrail keeps an event history and trails per account, a member
  account's trail delivers its events to a bucket another account owns, an
  organization trail delivers every account's events and digests under the
  organization's prefix, and
  an invitation's AcceptHandshake reaches both the invited and the management
  account.
  AWS Secrets Manager runs a rotation through the function's steps as
  `secretsmanager.amazonaws.com` and records its `RotationStarted`,
  `RotationSucceeded` or `RotationFailed` CloudTrail service events.
  Amazon CloudWatch serves every statistic its definitions page names, over
  `Values` with `Counts` and statistic sets on every protocol, stores each
  datum at its `StorageResolution`, aggregates it by age as long-term storage
  does, and rounds a query's start as the model
  documents. CloudWatch's
  and Amazon SQS's refusals reach the SDKs as their modeled exceptions,
  carrying the query code in `X-Amzn-Query-Error`.
  Amazon CloudWatch evaluates every metric math function, `SERVICE_QUOTA`
  and `DB_PERF_INSIGHTS` included, Metrics Insights queries without resource
  tags, single-metric and metric math anomaly detectors, and the metric
  widget's views and annotations; `GetMetricData` pages by `MaxDatapoints`
  and expands dynamic labels. Its alarms evaluate "M out of N" over
  `DatapointsToAlarm` and `TreatMissingData` as the alarm evaluation pages
  document. CloudWatch publishes `AWS/Usage` metrics:
  `CallCount` for the services the "AWS API usage metrics" table lists, and
  `ResourceCount` for Amazon EC2 and AWS Fargate vCPUs, Amazon ECR
  repositories and images, and Amazon Data Firehose streams. Service Quotas
  serves the quotas the vendored General Reference pages publish with a code;
  an increase request is approved and applied, and AWS Lambda's concurrency,
  Amazon RDS's DB instances and Amazon VPC's security group checks read the
  applied value. Amazon RDS Performance Insights samples each enabled DB
  instance's real engine every second, stamped with the engine's own clock,
  and its counters every minute.
  Ingestion paths hold their documented payload limits: Amazon CloudWatch
  Logs `PutLogEvents` batches, Amazon Kinesis Data Streams records, Amazon
  Data Firehose records and batches, and AWS Lambda invocation requests and
  responses. Amazon Data Firehose accepts a record it cannot deliver yet and
  retries the Amazon S3 delivery until the record is 24 hours old, naming
  each object as the developer guide gives it, one delivery per stream at a
  time outside the record lock. A CloudWatch metric stream sends each
  metric's data point once its minute has closed, and never again. CloudWatch Logs data protection, field index and metric
  extraction policies take effect at ingestion; ingested events carry the
  data source their log group's tags name, and an AWS service writing to a
  log group as its own principal is held to the CloudWatch Logs resource
  policies. DynamoDB point-in-time recovery keeps each table's item history
  for its recovery period: tables restore to a time in the window, export
  full or incrementally to Amazon S3 in DynamoDB JSON or Amazon Ion, and
  import from Amazon S3 in DynamoDB JSON, Amazon Ion or CSV, each job running
  the caller's own Amazon S3 calls. Amazon S3 encrypts every write as its
  request, the bucket's default encryption or SSE-S3 says, and wraps SSE-KMS
  data keys through AWS KMS as the caller, and every read Amazon S3 serves,
  UploadPartCopy and SelectObjectContent among them, decrypts them as the
  caller. Once a bucket unblocks SSE-C, a write under a customer-provided key
  keeps only a salted HMAC of it, and reads, copies and multipart parts open
  the object only with that key; AWS Lambda reads a deployment package from Amazon S3 once, through
  GetObject, keeping its own copy in COPY mode and the resolved object
  version in REFERENCE mode, and GetAccountSettings counts each function
  version's and layer version's copy against the 300 GB of Lambda-managed
  storage, refusing with `CodeStorageExceededException` a write that would
  pass it; VM Import/Export reads each disk image through GetObject as its
  service role, which it assumes with the external ID `vmimport`; Aurora's
  restore from Amazon S3 lists the backup prefix through ListObjectsV2 and
  reads each file through GetObject as the ingestion role; AWS Amplify
  reads an `s3://` deployment source the same way as `amplify.amazonaws.com`,
  presenting the percent-encoded branch ARN as `aws:SourceArn`; AWS Glue
  reads a job's script through GetObject
  as the job's role when the run starts; Amazon Data Firehose delivers
  through PutObject as its role, AWS Private CA writes CRLs and audit
  reports through it as `acm-pca.amazonaws.com`, and CloudWatch Logs writes
  data protection findings through it as `delivery.logs.amazonaws.com` and
  scheduled query results as the destination's role, and Amazon ElastiCache
  exports snapshots and reads seed files through PutObject and GetObject as
  its snapshot service;
  Amazon S3 checksums uploads, parts, annotations and copies with all ten
  algorithms of the integrity page, MD5, SHA-512 and the xxHash family
  among them, under the page's multipart rules. An object keeps its system
  metadata, CopyObject follows its metadata and
  tagging directives and copy-source conditions, checksums the copy and
  carries the source version's annotations unless told to exclude them,
  object annotations hang off one object version under the naming, size,
  count and Object Lock rules of the user guide, Object Lock serves variable
  retention through event holds, and Amazon S3 Batch Operations runs each
  job's tasks, AWS Lambda invocations, copies, retention settings, access
  control lists, restores, encryption updates, computed checksums and Batch
  Replication with their settings included, its manifest read and report
  write as the job's role. Amazon S3 replication replicates each new version
  a rule of the bucket's replication configuration selects, its delete
  markers, annotations and ACL changes to the destination as the replication role,
  under the source's version id, reporting PENDING, COMPLETED, FAILED and
  REPLICA, bringing later tag, ACL, annotation and Object Lock changes to the
  replicas and, under replica modification sync on both rules, a replica's
  changes back to its source, and a rule with S3 Replication metrics on publishes
  `s3:Replication:OperationFailedReplication` with the failure reason and
  `ReplicationLatency`, `BytesPendingReplication`,
  `OperationsPendingReplication` and `OperationsFailedReplication` to Amazon
  CloudWatch. A new bucket starts at Object Ownership `BucketOwnerEnforced`
  with Block Public Access on; ACL headers on object writes store the
  object's ACL, and Block Public Access refuses public ACLs and policies.
  S3 Control serves the account's Block Public Access, which every bucket and
  access point of the account meets, and access points keep their own
  settings. A read of a missing key answers 403 to a caller not allowed
  `s3:ListBucket`. Event notifications honour each configuration's prefix and suffix filter, name it
  in `configurationId` (Amazon S3 assigns an Id to one that names none), and
  fire for PutObject, CopyObject, CompleteMultipartUpload, deletes, tagging,
  ACL changes, retention, annotations, multipart parts and aborts, and
  restores; each record carries eventVersion 2.7 and names the caller's
  unique ID and address and the `x-amz-request-id` and `x-amz-id-2` Amazon S3
  answered the request with. PutBucketNotificationConfiguration refuses two
  configurations a key can satisfy both of for one event type. With
  `EventBridgeConfiguration` on, every event type s3-ev-mapping-troubleshooting
  maps reaches the default event bus under its detail type, with the detail
  s3-ev-events prints.
  S3 Lifecycle acts on a bucket's lifecycle configuration when it is written
  and at every midnight UTC after: each enabled rule's prefix, tag and
  object-size filter selects objects, expirations delete them (or leave a
  delete marker in a versioned bucket) and remove expired object delete
  markers, transitions move them down the storage-class waterfall to the
  coldest class due (past 128 KB unless a size filter or
  `varies_by_storage_class` says otherwise), noncurrent actions count from the
  successor version and honour `NewerNoncurrentVersions` and Object Lock, and
  incomplete multipart uploads abort. Each action notifies
  `LifecycleExpiration:*` or `LifecycleTransition` and, with EventBridge on,
  `Object Deleted` or `Object Storage Class Changed`. PutObject, GetObject
  and HeadObject name the expiration due and its rule in `x-amz-expiration`.
  AWS CloudTrail trails keep every CreateTrail and UpdateTrail
  setting and deliver their log files through PutObject as
  `cloudtrail.amazonaws.com`, under the bucket policy and, with a KMS key,
  under its key policy, publish a notification of each log file to the
  trail's Amazon SNS topic as `cloudtrail.amazonaws.com` and write each event
  into the trail's CloudWatch Logs log group as the trail's role, and
  CreateTrail and UpdateTrail refuse a bucket, key, topic or role that would
  refuse that delivery. A global service event (AWS Identity and Access
  Management, Amazon CloudFront) records in us-east-1 and reaches only a trail
  that includes global service events and is multi-Region or homed there, and
  a multi-Region trail must include them. With log file integrity validation
  on, a trail hashes each log file it delivers and every hour writes a digest
  file signed SHA256withRSA under the Region's key, chained to the digest
  before it; StopLogging logs its own call and then delivers the chain's
  final digest, which covers that call, ListPublicKeys
  returns the Region's keys and `aws cloudtrail validate-logs` validates the
  chain. UpdateObjectEncryption re-keys the version it addresses to a full
  SSE-KMS key ARN of the bucket owner's account and leaves a version under
  Object Lock as it is. AWS CodeBuild uploads artifacts SSE-KMS under
  the build's `encryptionKey` unless an artifact sets `encryptionDisabled`.
  AWS KMS authorizes a key only as its key policy allows the caller or
  enables IAM policies, runs the policy lockout safety check on CreateKey and
  PutKeyPolicy, and gives each AWS managed key the policy that lets the
  account use it only through its service.
- **Google Cloud**: every method spelling across the 35 vendored Discovery
  documents, Cloud Tasks, Cloud Scheduler and Cloud Quotas among them, reaches a route that
  serves it or answers a declared 501; the gRPC door, Cloud Tasks
  included, serves all but three methods, each named in the simulator's
  README. Every gRPC service is crossed against its REST door.
  One IAM gate decides every authenticated REST and gRPC call from the
  method's sourced permission and the policies on the resource and its
  ancestors; the bootstrap account is an Owner through an organization-level
  `roles/owner` binding.
- **Azure**: 2,669 of 2,687 Swagger operations across 123 documents are
  served; the eighteen others answer a declared 501.
- **Coverage ratchets** hold a served floor and every document's declared
  total, refuse phantom coverage (a served method must reach a route naming
  its literal path segments), and require every unserved operation to answer
  its declared 501. The daily specification refresh pushes onto the open pull
  request; a served count that falls must be shown to be a withdrawal.

## Execution

- Every workload runs on a placement backend: a container on the engine by
  default, or a Firecracker guest on a node agent for the services
  `SIM_PLACEMENT` names. `SIM_RUNTIME=process` is API-only; any other mode
  refuses to start when no engine answers. The simulator process holds no
  host privilege, and a workload container holds no capability.
- Amazon EC2, Compute Engine and Azure virtual machine instances boot from
  each cloud's image catalog through `sim/machine`, run the image's cloud-init
  over their user data, stop and start on their own root disk, capture images
  and serve their console. An Amazon EC2 instance boots UEFI or Legacy BIOS
  as its AMI's boot mode and its instance type decide, and carries a NitroTPM
  and a UEFI variable store where they allow one. EC2 Fleet, Spot Fleet, Spot
  Instance requests and Scheduled Instances launch their instances through
  RunInstances, and a root volume replacement reboots the instance onto a
  new root disk from its launch state, an AMI or a captured snapshot. Fast snapshot
  restore stages the snapshot's data before it reports enabled, and volumes
  restored with its credits report `fastRestored`. Compute services — Amazon ECS, AWS Lambda, AWS
  Batch, AWS CodeBuild, AWS Glue, Amplify Hosting, Cloud Run services, jobs,
  worker pools and functions, Cloud Build, Container Apps apps and jobs,
  Container Instances, App Service and Azure Functions — run their workloads
  as real containers or guests, stream output to the cloud's log service, and
  honour the cloud's own timeouts and stop grace. AWS CodeBuild uploads the
  artifacts a buildspec declares to Amazon S3 as the project's service role.
- A VPC, Compute Engine subnetwork or Azure virtual network prefix is an
  engine network over its own range; workloads on no cloud network join the
  platform network. Each network carries a sidecar at the address its cloud
  reserves for the resolver, serving DNS and the metadata endpoints under a
  minted token; workloads find metadata through the variables their SDKs
  honour. Each cloud's metadata service answers its own workloads and nothing
  else. NAT gateways, Cloud NAT and Azure NAT Gateway are egress sidecars.
  Security groups, firewall rules and network security groups apply on
  load-balancer flows and at a guest's tap.
- Managed engines run real servers: Amazon RDS and Aurora, Cloud SQL and Azure
  Database for PostgreSQL on PostgreSQL, MySQL and MariaDB; Memorystore for
  Redis, Amazon ElastiCache and Azure Cache for Redis on Valkey, Redis and
  Memcached; with snapshots, backups, replicas and
  failover on the engines' own mechanisms (Cloud SQL has no read replicas).
  Cloud SQL instance actions, certificates, export, import and `executeSql`
  act on the engine. ElastiCache snapshots, restores and online migrations,
  and Azure Cache for Redis import and export, move the engine's data;
  ElastiCache users, AUTH token rotation, upgrades and Auto Discovery act on
  the engine.
- With `SIM_PERSIST`, a stopping simulator leaves its containers, node agent
  and guests running and the next process adopts them by label; without it,
  the detached reaper and the startup sweep collect a run's containers,
  networks and volumes. A simulator exits when `SOCKERLESS_PARENT_PID` is
  gone.
- Every credential is verified: SigV4, Google Cloud and Microsoft Entra
  bearers against the simulator's signing keys, Azure Storage Shared Key and
  shared access signatures, Cosmos DB keys, and each registry's tokens.

## Consoles

- **AWS** (Cloudscape) follows the AWS Management Console: Console Home, the
  Services menu, unified search (Alt+S), the Region selector filled from
  `DescribeRegions`, per-service side navigation, PropertyFilter tables with
  remembered preferences, typed delete confirmations, and full-page creates
  for S3 buckets, EC2 key pairs, IAM roles and policies.
- **Google Cloud** follows console.cloud.google.com: the project picker,
  product search ("/"), the navigation menu with pinned products, the real
  console's URLs under `/ui/` with `?project=`, filter-bar tables, full-page
  creates with Equivalent code, and operations waited on through each API's
  own wait.
- **Azure** follows the Azure portal: its top bar with Notifications,
  Settings, Help + support and the account card, browse and resource blades,
  and create wizards.
- **Browser suites** (Playwright, one per console) sign their operator in the
  way a deployment does: simulator-azure's Microsoft Entra ID is the OpenID
  Connect issuer, federated into AWS through `AssumeRoleWithWebIdentity` and
  into Google Cloud through Workforce Identity Federation, which each suite's
  `e2e/global-setup.ts` provisions through the real APIs. They drive create,
  list, describe and delete flows through the UI and run axe-core on every
  page: 123 tests for AWS, 116 for Google Cloud.
- **Harness requirements.** On Linux Playwright launches
  `ui/packages/core/e2e/isolated-chromium.sh`, which runs Chromium in a
  network namespace of its own under `unshare --user --map-root-user pasta`,
  forwarding the suite's loopback ports. The host needs `pasta` (the `passt`
  package; `scripts/install-passt.sh` installs the pinned Ubuntu build),
  unprivileged user namespaces (on Ubuntu 24.04,
  `kernel.apparmor_restrict_unprivileged_userns=0`) and a `/dev/net/tun` the
  user can open. `PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH` names the Chromium to
  run; without it the suite runs the full Chromium build Playwright
  installed. On macOS Chromium launches directly. Playwright stops the
  backend with SIGTERM, so `start-backend.sh` removes its build and the
  simulators' workloads.

## Running the suites in a sandbox

- **gcloud**: unset `CLOUDSDK_PROXY_TYPE`, `CLOUDSDK_PROXY_ADDRESS`,
  `CLOUDSDK_PROXY_PORT` and `CLOUDSDK_AUTH_ACCESS_TOKEN` before the Google
  Cloud CLI and Terraform suites: an agent environment that points gcloud at
  its own proxy sends the suite's local calls to a relay that refuses them
  with 405, and a `no_proxy` naming `127.0.0.1` makes gcloud's regional hosts
  bypass the proxy the harness routes them through.
- **Azure**: `*.localhost` must resolve to loopback. A resolver that sends
  those names upstream breaks the Azure Terraform suites and the registry
  pushes of the Azure Container Registry Tasks tests (BUG-3228, BUG-3333).
- **Firewall and NAT data planes**: on some sandbox hosts (one ran its
  engine with `bridge-nf-call-iptables=1`) the Compute Engine firewall and
  Cloud NAT tests and the Amazon EC2 security-group and NAT gateway tests
  fail on every run (BUG-3652).
- **Disk**: the suites build simulators, images and Terraform provider
  caches, and a full disk fails them with ENOSPC in places that look
  unrelated. A simulator killed without its reaper leaves its networks
  behind; the next run reclaims a dead run's range, removing the dead run's
  own containers on it first.

## Gates

Every gate has been shown to fail on a planted violation of its own shape, and
a gate whose scan set can go empty exits non-zero.

- **Pre-commit** (`.pre-commit-config.yaml`): `check-simulator-tests.sh`
  (a registered operation needs SDK, CLI and Terraform tests or a
  `tests-exempt.txt` entry), `check-test-network-ranges.go`,
  `check-parallel-tests.go` (every top-level suite test is parallel or listed
  in `serial-tests.txt` with its reason), `check-fake-tests.sh`,
  `check-no-tool-absent-skips.sh`, `check-store-scans.sh`,
  `check-readonly-locks.sh`, `check-lock-pairing.sh`,
  `check-locked-helpers.sh`, `check-casefold-slice.sh`,
  `check-repo-config-sane.sh`, `scan-mux-overlap.sh`, the generated surface
  tables, the shard-coverage checks, `simulators-deadcode.sh`,
  `simulators-dupl.sh` (zero clone groups at 100 tokens),
  `simulators-knip.sh`, `gofmt`, `golangci-lint`, `shellcheck`,
  `terraform fmt`, workflow timeouts and concurrency, and the
  required-status-check manifest, which a pre-push hook also compares against
  `main`'s live branch protection.
- **CI build gates**: `check-support-module-pins.sh` (each pin carries the
  working tree's content), `check-installable-build.sh` (each simulator
  builds with `GOWORK=off`), `check-latest-deps.sh` (Go modules, Terraform
  providers, Actions, tools, npm packages and digest-pinned images at their
  newest release past a 24-hour quarantine, with bounded retries and per-run
  reuse of verified Terraform metadata), `simulators-jscpd.sh`, the
  pre-commit set again, and the spec-violation allowlists, which only shrink.
- **Tests**: spec conformance in every simulator's unit tests; the race
  detector over every module on every pull request; the nightly fuzz
  workflow over the Go modules.
- **Pull requests**: one open pull request (`check-single-open-pr.sh`, which
  ignores release-please's), rebased on `main`, with a Conventional Commit
  title. A support-module change lands in two pushes: push, pin the pushed
  commit in every requiring module, push again (`AGENTS.md` has the rule).

## Continuous integration

`.github/workflows/ci.yml` runs per-cloud lint and unit tests; the SDK, CLI
and Terraform suites in shards sized by measured cost, each test in exactly
one shard; microVM shards that place a service on Firecracker guests on the
runner's KVM; console vitest, typecheck, build and Playwright (each browser
job installs `pasta` and allows unprivileged user namespaces); race jobs per
module; the node-agent KVM proof; and the quality and build gates. Every job
holds a fifteen-minute ceiling. Each lint shard keeps its own Go and
golangci-lint cache and restores the newest older entry when its exact key
misses. A `warm-base-images` job fetches each base image set once per run
into a cache the other jobs restore, and every suite
takes base images through `testutil/baseimage.Ensure`; Docker's official
images come from `mirror.gcr.io`. The Terraform suites share a provider
plugin cache per cloud and take `testutil/tfplugincache`'s lock for each
`terraform init`. The AWS configurations carry no `endpoints` block; the
harness passes the simulator's address as `AWS_ENDPOINT_URL`. A push to `main` whose tree already passed
on its pull request skips the suites (`scripts/ci-verified-on-pr.sh`).
Separate workflows refresh the vendored specifications daily, check
dependency freshness, publish per-commit container images and prune them.

## Releases

release-please (`release-please-config.json`) turns Conventional Commits on
`main` into one release pull request; merging it creates one `vX.Y.Z` tag and
the GitHub Release, and the `Release` workflow attaches the simulator binaries
with consoles embedded (linux and darwin, amd64 and arm64), the console
bundles and the per-architecture images composed into an unsuffixed OCI index,
then reconciles them (`scripts/verify-release-complete.sh`). Release images
are immortal; the per-commit image stream is pruned. Go consumers pin the
release commit. Every release from v3.9.0 to v3.9.3 passed reconciliation with
all 30 assets and all three multi-architecture image indexes; release-please runs with the Actions token
until the owner installs a GitHub App for it (BUG-3465).
