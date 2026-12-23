# PLAN

The simulators serve their declared surfaces: every vendored AWS model is
implemented or exempt, and every Google Cloud Discovery method and Azure
Swagger operation reaches a route that serves it or answers a declared 501
naming what is missing. The roadmap below deepens what those routes do —
compute, eventing and queueing services that behave alike across the three
clouds because they share one mechanism — and keeps the releases flowing.
`STATUS.md` is the snapshot, `DO_NEXT.md` the next steps, `WHAT_WE_DID.md` the
decisions behind the code and `BUGS.md` the open bugs.

## Principles that guide the work

- **No host privilege.** The simulator process holds no capability, device,
  privileged port or `nftables` rule, and starts no helper that holds one on
  its behalf; a workload container holds no capability. The container engine
  is the only privileged thing it talks to, as an ordinary client. What needs
  more runs in a node agent the operator chose to deploy.
- **Execution modes.** *Embedded*: one binary per cloud against a Docker or
  Podman engine; every workload, managed engine and network sidecar is a
  container. *Embedded with node agents*: the same, plus node agents —
  containers granted `/dev/kvm` — that boot Firecracker guests for the
  services configured onto them. *Distributed*: control plane and agents on
  separate hosts (milestone M5). `SIM_RUNTIME=process` places no workload.
- **Placement is the simulator's configuration, never the cloud's API.** One
  backend interface in `sim/placement` with a container and a microVM
  implementation; `SIM_PLACEMENT` picks per service, refined by a cloud's own
  attribute (an Amazon ECS launch type). Every workload path goes through it.
- **Networks without privilege.** A VPC, Compute Engine subnetwork or Azure
  virtual network prefix is an engine network over its own range; the cloud's
  resolver and metadata addresses are a sidecar at the address the cloud
  reserves inside the range; NAT is an egress sidecar. Security groups and
  firewalls are enforced on mediated flows and at a guest's tap; the
  container-to-container gap stays recorded.
- **A library holds mechanism, not wire shapes.** A shared package under
  `sim/` states its contract in its package documentation, proves it in unit
  tests without a simulator, and reaches each cloud through hooks; each cloud
  keeps its wire shapes, error envelopes, names and state vocabulary. Each
  consumer keeps its SDK, CLI and Terraform tests, which prove an extraction
  changed no wire behaviour.
- **Services reach each other through their APIs.** `sim.Server.Call` serves
  an in-process request through the whole chain a client's request takes, as
  the service principal `sim.Caller` names or a session of the role the
  service acts as. Every library that delivers to a target takes a hook that
  makes such a call.

## Landed

Stages 1–4 of the execution model (privileged tier removed, unprivileged
networks and sidecars, the placement interface with the container backend and
VM instances as containers, node agents with the microVM backend) and the
first libraries of the service work: the in-process service seams,
`sim/machine`, `sim/workload` groups, `sim/replicas` and `sim/revisions`.

**M2 — stage 5 library extractions.** Five mechanisms that two or three
clouds had each implemented moved into `sim`, with every consumer driven
through them and the consumers' SDK, CLI and Terraform suites showing no wire
change:

1. **`sim/msgq` completed.** One long-poll `Waiter` and one deduplication
   path (`Dedup.Admit`) under Amazon SQS, Pub/Sub and Azure Service Bus;
   Cloud Tasks v2 served on `msgq`, dispatching HTTP tasks through
   `sim/delivery`, with SDK, gcloud and Terraform tests. Dead-letter routing,
   Service Bus sessions and SQS message moves stayed with each cloud. Closed
   BUG-3605.
2. **One host-routed front end.** `lbplane.HostRouter` and `lbplane.Serve`
   under Cloud Run, Cloud Run functions, Container Apps ingress, App Service
   and AWS Lambda function URLs; the three `frontend_forward.go` copies went.
   The container probe runner and the crash-loop back-off moved into
   `sim/replicas` beside it (M3 item 4). API Gateway's execute-api gained a
   front end to register on. BUG-3242 stayed
   open: the probe still runs from the simulator, not inside the instance's
   network namespace.
3. **`sim/eventbus`.** Fan-out under Amazon EventBridge, Amazon SNS (every
   protocol), Azure Event Grid, Pub/Sub topics and Eventarc audit-log
   triggers, each cloud's filter dialect behind the hook; Cloud Scheduler v1
   on `sim/cron` and `sim/delivery`. EventBridge Scheduler stayed on `cron`
   and `delivery` directly, because a schedule addresses one target. Closed
   BUG-3604 and BUG-3605; BUG-3534 and BUG-3535 already named only the target
   types whose services do not exist.
4. **`sim/jobrun`.** Cloud Run jobs and Container Apps jobs run task by task
   on it. Amazon ECS `RunTask` and AWS Batch stayed off it. `RunTask(count)`
   starts independent tasks with no retries, no execution parent and no
   completion policy, so the library adds nothing. AWS Batch returns each
   attempt to RUNNABLE to wait for compute-environment vCPUs and fair share,
   and its array children are independent jobs with their own dependencies,
   so the library's start-the-next-attempt-now loop would change Batch's wire
   states; Batch's `evaluateOnExit` has the shape of the library's `Retry`
   hook. Closed BUG-3600 and BUG-3601; narrowed BUG-3173.
5. **`sim/funcrt`.** AWS Lambda runs on it: execution-environment reuse,
   scale-out, reserved and account concurrency, provisioned concurrency, and
   the event-source pollers for Amazon SQS and Amazon Kinesis. Azure Functions
   and Cloud Run functions stayed off it. The Functions host runs as an App
   Service site instance shared by every request, which dispatches and limits
   invocations inside its container and polls its own triggers, and which
   about fifteen App Service features read; there is no per-invocation
   environment, throttle or reset for a pool to own. Cloud Run functions are
   Cloud Run services, whose instances `sim/replicas` already scales by
   request concurrency, minimum and maximum instances and idle scale-in, and
   whose event triggers are Eventarc on `sim/eventbus`. Closed BUG-3602;
   DynamoDB Streams joined Amazon SQS and Amazon Kinesis as a polled
   source, closing BUG-3603.

The same pull request landed M3 items 1, 2, 3, 4, 5, 7, 9 and 13 and most of M4 (marked
below), and rebuilt the AWS, Google Cloud and Azure consoles on their real
consoles' patterns.

## Milestones

### M1 — Releases flow again

- **Goal.** A merge to `main` that release-please turns into a release produces
  the `vX.Y.Z` tag, the GitHub Release and every artifact the `Release`
  workflow attaches.
- **Cause.** release-please tags the release pull request's merge commit.
  When a merge that changes `.github/workflows` lands between that merge and
  the release run, the commit to tag carries other workflow files than
  main's head, and GitHub refuses the Actions `GITHUB_TOKEN` — a GitHub App
  token without the `workflows` permission, which it cannot be granted — to
  create a ref there. That stranded the 2.4.1 release pull request (#284) on
  `68af5b1`, which main's replaced history no longer contains.
- **Done.** The unreleased 2.4.1 entry left `CHANGELOG.md`, the manifest went
  back to 2.4.0, and `autorelease: pending` left #284. release-please then
  opened #353 and released v3.0.0 from main's own history. v3.0.0 shipped
  its Linux binaries, console bundles and the Google Cloud and Azure images,
  but no darwin binaries (`sim/fileshare` read Linux-only `Stat_t` fields)
  and no AWS images (the AWS Dockerfile's workspace named the removed
  `realexec` module); its tag holds that code, so the release that follows
  these fixes is the first complete 3.x release.
  CI now builds every simulator for the four release platforms —
  `build-gates` the runner's, the `release platform build` jobs the other
  three — and checks each Dockerfile's workspace. Releases v3.9.0 to
  v3.9.3 passed reconciliation with all 30 assets and three
  multi-architecture indexes.
- **Remaining.** Create a GitHub App with contents, pull-requests and
  workflows permissions, install it on the repository, store its ID and
  private key as Actions secrets, and run release-please with its
  installation token, which removes the workflow-file race.
- **Exit.** A release run creates the tag, the GitHub Release, the binaries,
  console bundles and image index, with `scripts/verify-release-complete.sh`
  passing, and release-please runs with the App's token.
- **Closes.** BUG-3465.

### M3 — New shared libraries

Mechanisms the survey of the three simulators found implemented two or more
times outside `sim`, in order of value over effort. Each item names what it
unifies; this pull request carries those it lands, and the rest stay planned.

1. **Keyed change signal and announcing store** — *landed* as `sim/signals`
   and `sim.Announcing`, closing BUG-3608 (high value, low effort).
   The `map[key]chan struct{}` wake-up written about nine times —
   `simulator-aws/store_changes.go` and `sqs_wait.go`, `kinesis_streaming.go`,
   EC2 volume hydrations; `simulator-gcp/operations_wait.go`,
   `pubsub_pull.go`, `metadata_wait.go`; `simulator-azure/servicebus_sessions.go`,
   `arm_lro.go` — as one `sim` primitive beside `Store.Generation`. Every
   one of them and the polling tickers over the simulators' own stores moved
   onto it; the Kudu log stream keeps Kudu's own watcher cadence.
2. **Long-running operation tracker** — *landed* as `sim/lro` (high,
   medium). Running → done with a result or error, work on `sim/bg`, a done
   signal, `Await` bounded by the caller, and restart recovery as a hook
   (Azure fails, Google Cloud resumes). Google Cloud's long-running and
   Compute Engine operations, Cloud SQL's `sql#operation` records and Azure
   Resource Manager's asynchronous operations, the virtual machine
   operations among them, run on it.
3. **Asymmetric cryptography in `sim/simkms`** — *landed* (high, low–medium).
   EC keys on P-256, P-384, P-521, secp256k1 and SM2 with their PKCS #8 and
   SubjectPublicKeyInfo forms; ECDSA in DER or JWS r || s with optional low-S;
   SM2DSA with its distinguishing ID and SM2PKE; RSA PSS, PKCS #1 v1.5 and
   OAEP; Ed25519 and Ed25519ph; ECDH on every curve; ML-DSA and SLH-DSA.
   AWS KMS, Cloud KMS and Azure Key Vault sign, verify, encrypt and agree
   keys through it. Narrowed BUG-3793 and BUG-3810 to the external-μ and
   HashSLH-DSA signers and the KEMs no library backs.
4. **Probe runner and crash-loop back-off in `sim/replicas`** — *landed*
   with M2's front end (medium–high, low). Cloud Run's TCP, HTTP and gRPC
   probes and startup loop (`cloudrun_probes.go`) and Container Apps' await
   and watch loops (`containerapps_probes.go`) over `lbplane.ProbeHTTP`,
   `ProbeTCP` and `ProbeGRPC`; the byte-identical restart back-offs of
   Container Apps replicas and Cloud Run worker pools. BUG-3311 and BUG-3539
   stay open on their own causes: no source confirms the back-off for Cloud
   Run, and a replica's containers share one network-namespace owner.
5. **Time-bounded soft delete** — *landed* as `sim/deadline` for Azure Key
   Vault, AWS KMS pending deletion, AWS Secrets Manager recovery windows,
   Cloud Storage soft delete and Cloud KMS version destruction, closing
   BUG-3606 (medium–high, medium). A persisted queue of due times, one
   `sim/bg` timer armed for the earliest, settles each record when its window
   ends and re-arms from the store after a restart. Azure Blob, container and
   Files soft delete expire on it too, and so do the Recycle Bin's retention
   periods and unlock delays, Azure Storage's daily lifecycle management
   runs and Azure Blob rehydration from the archive tier.
6. **Build runner** — *landed* as `sim/buildrun` for Cloud Build and Azure
   Container Registry Tasks (medium–high, high). `Run` starts each step once
   the steps it depends on succeed, as many at once as the graph allows, and
   cancels the rest with the first failure as the cause; `Push` sends an
   image to its registry and returns the digest the registry stored. Cloud
   Build runs its `waitFor` graph, step timeouts, tolerated failures,
   scripts, volumes and substitutions on it and reports `results.images`;
   ACR Tasks run their `when` graph on it and report each output image's
   digest. AWS CodeBuild runs phases in order inside one container and has
   no step graph to share. BUG-3225, BUG-3343 and BUG-3570 stay open on
   their own causes: the workspace as an engine volume with the engine's
   socket, and CodeBuild's fleets and artifacts.
7. **Simulated certificate authority `sim/simca`** — *landed* (medium,
   low). Serials of the width each cloud uses, signing under an authority
   or self-signed, the authority template, and PEM certificates and PKCS #8
   keys. AWS Certificate Manager and its ACME endpoint, AWS Private CA,
   Amazon RDS, Amazon SNS, API Gateway, Cloud SQL, IAM service account keys,
   Key Vault, the Azure attested document, `sim/cacheengine` (Memorystore for
   Redis, Amazon ElastiCache and Azure Cache for Redis) and `sim/dbengine`
   issue through it.
8. **Registry ingest** — *landed* as `sim.OCIRegistry.IngestEngineImage`
   (medium). Amazon ECR pull-through cache, Artifact Registry remote
   repositories and Azure Container Registry cache rules, with their
   documented wildcard mappings, cache an upstream image through it on a
   manifest miss. The token services stay per cloud: Artifact Registry's token
   is an envelope carrying an IAM access token, Azure Container Registry's a
   JWT minted after a Microsoft Entra exchange, and what the two share — the
   scope grammar, the challenges, the error envelope — already lives in
   `sim/ociauth.go`.
9. **Field masks and merge patch** — *landed* as `sim/fieldmask` and
   `sim/mergepatch` (medium, low). Every Google Cloud `updateMask` reader —
   Cloud Run, Cloud Functions, Cloud Build, Cloud Tasks, Cloud KMS, Cloud
   Quotas, Bigtable, Spanner, Secret Manager, Pub/Sub over REST and gRPC,
   Memorystore for Redis, IAM roles, service accounts and workload identity
   pools, and Resource Manager projects, folders and capabilities — parses
   its mask through one `Parse`, which splits, trims and camel-cases each
   path, and `Has` matches a field or a path beneath it. Azure Container
   Apps applies its PATCH bodies through RFC 7396 `mergepatch.Into`.
10. **Metric statistics** — *landed* as `sim/metricstat` (medium). One
    period's raw values and statistic sets, and every statistic Amazon
    CloudWatch defines over them: CloudWatch's metric reads, alarms, metric
    math, Metrics Insights, metric streams and the readers of its metrics
    (Application Auto Scaling, Service Quotas) aggregate through it, and so
    do Azure Monitor metrics and the Azure Cosmos DB metrics. A base for
    Cloud Monitoring (BUG-3522), Azure metric alerts and the autoscalers that
    read metrics (BUG-3434).
11. **API audit capture** — *landed* as `sim/audit` (medium). One
    `Recorder` keeps the status and, within a bound, the body a handler
    answers; `CaptureBody` keeps the request body and hands the handler an
    identical one; `Middleware` audits the calls a resolver claims. AWS
    CloudTrail's JSON, Query, CBOR and REST recorders, Cloud Audit Logs'
    REST middleware and the Azure Activity Log capture through it. The
    coverage gaps BUG-3119 lists stay per service.
12. **Versioned secrets** — *landed* as `sim/secretver` (medium). A secret's
    versions and the labels that name them: `Attach` takes a label from the
    version that held it, `Holder` and `Find` select, and `Prune` drops the
    oldest unlabeled versions past a count while sparing young ones. AWS
    Secrets Manager runs on it: the `ClientRequestToken` names the version
    and makes a retry idempotent, `VersionStages` stage a version without
    moving `AWSCURRENT`, `AWSPREVIOUS` follows `AWSCURRENT`, and 100 versions
    are kept beside every one younger than a day. Systems Manager
    Parameter Store runs on it: 100 versions, ten labels a version, and
    `name:version` and `name:label` selectors. Secret Manager aliases keep the
    secret's map the wire carries, held to the alias rules. Key Vault secret
    versions carry no labels and no retention, so they stay outside it. `RotateSecret` runs the Lambda rotation
    function's four steps over a version it stages `AWSPENDING`.
13. **Glob matcher** — *landed* as `sim.Wildcard` (low–medium, trivial).
    The wildcard matchers of Elastic Load Balancing rules, the IAM policy
    simulator, Azure RBAC, Eventarc path patterns, AWS event patterns and
    Amazon EC2 filters run on it. AWS Batch `evaluateOnExit`, Amplify remote
    patterns, CodeBuild report globs and Cloud Storage `matchGlob` keep their
    own, because their syntaxes are segment-aware or richer than `*` and `?`.
14. **Idempotency tokens** — *landed* as `sim/idem` (low–medium). A
    `Ledger` records each token's request digest and result per scope,
    serializes requests carrying one token, refuses a mismatched retry and
    lets a windowed token lapse on a `sim/deadline` queue. Amazon EC2
    `RunInstances` (zonal or Regional, as the request names a zone), the
    other Amazon EC2 actions the idempotency page lists, AWS CodeBuild's
    build and batch starts, Amazon DynamoDB imports and exports, Amazon ECS's
    `RunTask` (whose token lapses an hour after its tasks stop, through
    `LapseWhen`), creates and gateways, AWS Glue, and Compute Engine's and
    Memorystore's `requestId` run on it; the details no vendored source
    fixes stay in BUG-4044.
15. **Managed cache engine `sim/cacheengine`** — *landed* (high, medium).
    Memorystore for Redis, Amazon ElastiCache and Azure Cache for Redis run
    on it: snapshots, restores, migrations, import and export move the
    engine's data, and ElastiCache users, token rotation, upgrades and Auto
    Discovery act on the engine. BUG-3835, BUG-3840 and BUG-3845 track what remains.

### M6 — The next shared libraries

Mechanisms the fake-behaviour audit found implemented once per cloud, or not
yet at all, behind surfaces whose answers are canned or absent. Each item
names what it unifies and which open bugs it closes; each consumer keeps its
SDK, CLI and Terraform tests.

1. **API gateway runner `sim/gateway`** (high value, high effort). The
   library landed with its first consumer. `sim/gateway` holds a route table
   that matches a method and a path against `{name}`, `{name+}` and `{*name}`
   templates (a literal over a parameter over a greedy capture, an exact
   method over `ANY`); an invocation pipeline whose authorize, request,
   backend and response stages are hooks over the cloud's own execution
   type; a trace that times each stage; refusals that carry a gateway
   response kind and status; and HTTP backend calls that tell a timeout from
   a failure and strip hop-by-hop headers. `sim/velocity` is an Apache
   Velocity 1.7 engine and `sim/jsonpath` a Goessner JSONPath evaluator over
   ordered objects. Amazon API Gateway's REST APIs serve their `execute-api`
   hosts on it — MOCK, HTTP, HTTP_PROXY, AWS and AWS_PROXY integrations,
   Velocity mapping templates with `$input`, `$util`, `$context` and
   `$stageVariables`, selection patterns, parameter mappings, overrides,
   gateway responses, IAM, Lambda TOKEN and REQUEST and Amazon Cognito
   authorizers, resource policies, API keys with usage plan quotas, throttles
   and metering — and TestInvokeMethod and TestInvokeAuthorizer run the same
   pipeline. Google Cloud API Gateway's gateway hosts serve on it too:
   routing by the API config's OpenAPI paths with Google's path templates,
   ESPv2's local replies, JWT and API key checks, and `x-google-backend`
   calls with path translation, deadlines and the ID token the gateway
   mints. Azure API Management's `gatewayUrl` serves on it as well: APIs
   matched by path and protocol, operations by URL template, subscription
   keys at product, API and all-access scope, and the global, product, API
   and operation policies run section by section with `<base/>`, named
   values and a C# policy expression interpreter. Amazon API Gateway's HTTP
   APIs serve their stages on it too — route priority, deployments and
   automatic deployment, HTTP and Lambda proxy integrations in payload
   formats 1.0 and 2.0, first-class AWS service integrations, parameter
   mapping, CORS, route and account throttles, JWT, Lambda and IAM
   authorizers, access logs, metrics and OpenAPI import and export; the
   AWS AppConfig subtype calls the AWS AppConfig slice. What remains:
   - Azure API Management's other policies and the rest of C# (BUG-4148).
   - Google Cloud API Gateway's API keys, quotas, CORS and gRPC configs
     (BUG-4142).
   - IPv6-only interface endpoints and subnets (BUG-4200; private REST APIs
     reached over HTTPS, over IPv4 or IPv6, only from inside a VPC, under
     each name's security policy, private custom domain names, WebSocket
     APIs, custom domain names and private integrations are served), the
     TLS details crypto/tls cannot serve (BUG-4198), the WebSocket API
     features BUG-4160 lists,
     the AWS X-Ray operations BUG-4193 lists and the rest of AWS Lambda's
     part of a trace (BUG-4196), and the HTTP data plane's forwarding headers
     (BUG-4151).
2. **Network path analysis `sim/netpath`** (high, medium). Amazon EC2
   Reachability Analyzer and Network Insights (`ec2_reachability.go`) match
   security group and network ACL rules with a copy of their own, while
   Azure Network Watcher's IP flow verify, next hop and effective routes run
   on `sim/netrules`. The library holds the mechanism both share, and that
   Google Cloud's Network Management connectivity tests would take:
   longest-prefix route lookup with the cloud's route-type precedence as a
   hook, a hop-by-hop walk over a graph of interfaces, subnets, gateways and
   peerings that refuses loops, rule evaluation through `sim/netrules` with
   stateful return traffic, and an explanation trace whose component names
   each cloud supplies. *Narrows:* BUG-3783 (Network Insights) and BUG-4120.

### M4 — Cleanups

Intra-module work that makes the code smaller and the gates tighter; no wire
behaviour changes. This pull request landed every item marked *landed*; the
rest of placement everywhere and the 100-token measurement stay planned.

- **AWS request decoding and errors** — *landed*. Every JSON body goes
  through `sim.ReadJSON`, and `awsWriteError` writes each protocol's envelope
  in place of the twenty-five per-service writers. Closed BUG-3610.
- **AWS ARN parser** — *landed*. `parseAWSARN` in `aws_arn.go` splits an ARN
  into its six fields, and the services' `*FromARN` parsers read the resource
  through it, `awsARNResourceID`, `awsNameOrARN` and `awsARNPathName` instead
  of slicing at a marker string.
- **AWS tag-set helpers** — *landed*. `awsMergeTags` and `awsRemoveTags` in
  `aws_tags.go` take any service's tag shape through its `tagKey`, and the
  services' merge and removal copies call them; a merge keeps the set's order.
- **ARN builder** — *landed*. `awsARNOf`, `awsRegionalARN` and
  `awsGlobalARN` in `aws_partition.go` build the ARNs the services wrote by
  hand, in the partition the SDKs resolve the Region to from the partitions
  model the AWS SDK tests' SDK carries. `awsARNOfService`, `awsIsARNOf` and
  `awsBareARNResource` in `aws_arn.go` read an ARN only in that partition.
- **Azure resource IDs and ARM CRUD** — *landed*. One ARM resource ID builder
  and one generic ARM CRUD shape for the network and Event Grid resources.
- **Split giant registration closures and files** — *landed*. `registerIAM`,
  `registerCRMv3`, `registerGCS`, `registerCompute`, `registerARSubresources`
  in Google Cloud; `keyvault.go`, `registerAzureFunctions`,
  `registerAzureFiles`, `registerNetwork` in Azure; `ec2.go`, `glue.go`,
  `ecs.go` and `rds.go` in AWS, where no function now runs past 300 lines.
- **Shared test helpers into `testutil`** — *landed*. `testutil/scratchimage`
  builds the suites' workload images, `testutil/uniquename` names their
  resources, `heldports.TCPUDP` holds a DNS port, and `githttp.StartRepo`
  serves a repository the Azure suites push to; the per-suite copies went.
  `runCLI` and `terraformCmd` stay per suite, because each sets its own
  cloud's CLI environment. Closed BUG-3611.
- **Placement everywhere.** Route the workloads that reach the engine
  directly through `placement.Backend`. Amplify Hosting builds and compute,
  AWS Batch and AWS CodeBuild recovery, Elastic Load Balancing's task
  addresses, Memorystore for Redis, Cloud Build, App Service's process
  kills, configuration reads, process tables, statistics and detectors,
  Amazon RDS's engine commands and replication network joins, App Service
  sitecontainers, the interactive sessions of Container Instances exec
  and attach and Amazon ECS Exec, and App Service's process dumps and
  loaded modules moved; Azure Container Registry task steps remain
  (BUG-3609).
- **Waits on events, not clocks** — *landed*. Amazon ECS, Amplify Hosting,
  Memorystore for Redis and the Container Apps group wait on workload events;
  `sim.WaitContainerRemoved` and `sim.RemoveVolumeSettled` wait on the
  engine's removal of the container; the node agent's guest init drains its
  console instead of sleeping before the reset. Amazon RDS replication start
  and an Amplify Hosting or App Service port opening raise no event, so those
  waits poll the engine's own status. Closed BUG-3607; AWS Batch service jobs
  stay BUG-3213.
- **`sim` duplicates in the simulators** — *landed* with M2's front end.
  The AWS store sweeper copy and the hand-rolled Azure Monitor and Cloud
  Logging sweepers run on `kvstore.StartSweeper`; `listq.IntKey` replaced
  `awsIntKey` and `azureIntKey`, and `listq.ColumnPage` replaced
  `gcpColumnPageOf`. `listq.OffsetPage` and `TokenPage` stayed, now used by
  AWS Glue, AWS Budgets and DynamoDB `ExecuteStatement`.
- **Tighten the copy-paste gate stepwise.** `scripts/simulators-dupl.sh`
  holds zero groups at 100 tokens (*landed*): the shared describe, batch-get,
  config-resource, list-page, delete, filter and lookup helpers replaced the
  copies.

### M5 — Distributed

Node agents on other hosts, reached over their API with the token minted for
them, and engine networks that span hosts, so a cloud network's range is
placed on an agent that holds no live network over it. *Closes:* BUG-3482;
lifts the container-backend gaps (BUG-3480, BUG-3481, BUG-3483, BUG-3484,
BUG-3486) for services placed on agents.

## Maintenance

Keep the vendored specifications in sync with upstream and serve what a
re-vendor adds, hold the measured floors, keep dependencies current, and close
the open bugs in `BUGS.md` as their blockers lift.
