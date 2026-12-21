# DO NEXT

## Next

- **Serve the operations the re-vendored AWS models added.** Amazon
  CloudWatch's metric data query definitions landed with the re-vendor; the
  rest wait on their rows: Amazon EC2 (BUG-4166), IAM and AWS STS workload
  identity (BUG-4167), Amazon RDS cluster and data groups (BUG-4168), AWS
  Certificate Manager and AWS Private CA (BUG-4169), AWS Lambda durable
  executions and layers (BUG-4170), Kinesis Data Streams queues
  (BUG-4171), Route 53 (BUG-4172), AWS WAF events (BUG-4173), DynamoDB bulk
  operations (BUG-4174), Secrets Manager cross-account replicas (BUG-4175),
  the S3 default storage class (BUG-4176), the five smaller ones of
  BUG-4177, Amazon Cognito (BUG-3889) and AWS Glue (BUG-3996).
- **Replace the remaining synthetic behaviour.** Audit each row that reports
  work the simulator did not do against the code first (some claims are
  stale), then do the work: the EC2 operations BUG-3783 lists, the Google
  Cloud ones BUG-3787 lists, the echoing control-plane state of BUG-3779,
  the S3 Metadata tables of BUG-4074 and the settings BUG-4076, BUG-4077 and
  BUG-4079 store without acting on.
- **M6 of `PLAN.md`: the rest of the API gateway runner.** `sim/gateway`
  serves Amazon API Gateway's REST and HTTP APIs, Google Cloud API
  Gateway's gateways and Azure API Management's `gatewayUrl`, and REST
  stages trace into AWS X-Ray. Carry the trace through AWS Lambda
  (BUG-4195) next, then Google Cloud API Gateway's
  API keys, quotas, CORS and gRPC configs (BUG-4142), API Management's
  other policies (BUG-4148), the interface endpoint transport and IPv6
  BUG-4181 and BUG-4182 list, and the WebSocket API
  features BUG-4160 lists; `sim/netpath` follows. AWS AppConfig's
  experiments and remaining configuration sources are BUG-4154.

- Scaleway deployed the Google Cloud Logging fix from v3.9.2 and verified its
  existing rows. Qualify the indexed CloudWatch metric writes with retained
  SQLite data under sustained NAT and signed API traffic before pinning the
  next AWS simulator image.

- **Elastic Load Balancing's recalled messages, the Gateway Load Balancer's
  unsourced details, and IPv6 in VPCs** (BUG-3554): source the refusals'
  messages and the data plane's details; on an engine with IPv6, give
  dualstack VPCs IPv6 networks, workloads IPv6 addresses and routes, and carry
  inner IPv6 through the Gateway Load Balancer.
- **Google Cloud methods without a sourced permission** (BUG-3769): the 380
  Owner-only methods whose reference pages state no usable permission take
  theirs from the other tables those services publish.
- **The fidelity gaps the comment pass surfaced** (BUG-3779, 3780, 3782 to 3784, 3786 to 3789 and 3791), service
  by service, each with its SDK, CLI and Terraform tests.

- **M1 of `PLAN.md`: the App token**
  (BUG-3465). Releases v3.9.0 to v3.9.3 passed
  `scripts/verify-release-complete.sh` with all 30 assets and three
  multi-architecture indexes. The owner creates a
  GitHub App with contents, pull-requests and workflows permissions, stores
  its ID and private key as Actions secrets, and release-please runs with its
  installation token.
- **The "build your own cloud" write-up.** Turn
  `docs/so-you-want-to-build-a-cloud.md` into a presentation. Keep its gap list
  in step with `PLAN.md` M3 and its LocalStack and Floci tables dated and
  sourced. Change a tutorial step only together with the test that runs it.
- **CloudWatch Logs follow-ups.** Capture the transformer choices no source
  fixes (BUG-3936); have the AWS services that log to CloudWatch Logs deliver
  their records, classified under their data sources (BUG-3983); capture the
  anomaly detection, metric math, widget, Contributor Insights, scheduled
  query, import and data protection findings details no source states
  (BUG-3951, BUG-3952, BUG-3982), the `AlarmRule` refusals and tag
  propagation details no public record shows (BUG-3909, BUG-3544), and vendor
  the two GitHub-quoted metric math refusals BUG-3951 cites; serve
  Observability Admin's telemetry enrichment and AWS Resource Explorer's
  index so Metrics Insights `tag.` filters and groups work (BUG-3990).
- **Core-service gaps.** Azure Managed Disks as block devices (BUG-3931),
  Cloud Monitoring (BUG-3522) and Filestore; the managed caches' remaining
  gaps (BUG-3835, BUG-3840 and BUG-3845).
- **M4: the remaining cleanups.** Placement for the sites BUG-3609 names.
- **Gaps the copy-paste cleanup surfaced.** AWS Glue crawler targets other than Amazon S3,
  the remaining built-in classifiers and custom classifiers (BUG-4096), CloudWatch PromQL alarms and evaluation intervals (BUG-4101), CloudFront public key
  validation and the remaining distribution references (BUG-4097), API Gateway's Postman export and documentation propagation (BUG-4116) and the model delete message, domain owner filters and usage quota periods (BUG-4117),
  Compute Engine's default and minimum CPU platform details (BUG-4118), Reachability
  Analyzer's remaining components (BUG-4120), EC2 IPAM's Amazon-owned IPv6 blocks and BYOIP deprovision refusals
  (BUG-4119), requester-managed network interface refusals (BUG-4121), AWS Glue's batched event IDs (BUG-4110) and
  CloudTrail's parameters for ec2Query, Amazon S3 and the REST services without vendored record examples (BUG-4093).
- **After M3's libraries** — every PLAN M3 item has landed; the
  CloudWatch metric details BUG-4053 lists; the AWS Secrets Manager rotation details still open
  (BUG-4047); the versioned-secret refusals no page fixes (BUG-4045); Key
  Vault certificate details no page fixes (BUG-4050); Parameter Store's KMS permission
  checks and the refusals no page fixes (BUG-4048); and the client-token
  details no vendored source fixes (BUG-4044).
  Back Cloud Build's `/workspace` with an engine volume and give the steps
  the engine's socket (BUG-3343), and capture the Cloud Build facts
  BUG-4040 lists, and the Amazon ECR lifecycle, archive and tag immutability
  details BUG-4041 lists. Capture the immutable storage
  refusals BUG-4016, the lifecycle management facts BUG-4018 and the archive
  tier facts BUG-4020 list, and the S3 Lifecycle refusals and event samples
  BUG-4089 lists, a replicating rule's S3 Replication metrics (BUG-4090), and
  the public access refusals BUG-4091 and the SSE-C refusals BUG-4092 list.
  Capture whether CloudTrail redelivers a failed digest (BUG-4077) and a
  live digest's key details (BUG-4078).
- **Key services.** Serve `CKM_AES_KEY_WRAP_PAD` and capture the symmetric key refusals (BUG-3999),
  the `aws-cn` partition for SM2 (BUG-3997), real multi-Region KMS replicas
  (BUG-4001); capture the refusals BUG-3998 and BUG-4009 list.
- **Azure.** Close the Azure service gaps the M2 work left in view: Event
  Grid's Azure Functions, Event Hubs and Hybrid Connections destinations
  (BUG-3535), the Functions host's other stacks (BUG-3237), Azure Compute
  Gallery applications and sharing (BUG-3932), and Azure Container Registry
  cache rules' credential sets and creation refusals (BUG-4043).
- **CI cost**: fold the simulator shards back from the parallel suites'
  measured durations (BUG-3437) and stop repeating builds and image loads
  per job (BUG-3151, BUG-3575, BUG-3515); watch the browser jobs, which
  build a second simulator as the identity provider (BUG-3669).

## Standing work

- **Serve what a re-vendor adds.** The daily specification refresh pushes onto
  the open pull request; serve or declare every moved total, and show a
  falling served count to be a withdrawal, naming in the floor comment which
  methods moved and why. A measured Google number counts method spellings —
  most methods appear twice, as an expanded `flatPath` and a `{+name}`
  template.
- **Keep the negative control.** Watch a new or moved gate fail once on a
  planted violation of its own shape; a gate whose scan set can go empty exits
  non-zero.
- **Verify engine-touching changes on the CI engine.** CI runs moby; a
  developer machine may run Podman behind the docker socket, and the two
  interpret volume options, uploads and image stores differently. Prefer a
  mechanism neither engine interprets, and when only CI can confirm a claim,
  say so.
- **IAM derivation fixtures.** Add an `iamCreatesItsOnlyDeclaredType` entry
  when a new create needs one, and creation calls to
  `iamSeedDerivationFixtures`, keyed `<service>:<operation>:<member>`, when a
  new derivation family resolves through state. Never decide the "names no
  resource" class from member names: that widened real grants.
- **Watch the AWS WAF sample sweep on a busy deployment.** Request sampling
  writes `wafv2_sampled_requests` while the sweep deletes from it in 500-row
  transactions, and a busy database ends the sweep early. If the table stops
  shrinking, use smaller batches with a pause between them, not bigger ones.

## Tooling quirks that are not simulator defects

- In an agent sandbox, unset gcloud's proxy variables and make `*.localhost`
  resolve to loopback before running the suites (`STATUS.md`, Running the
  suites in a sandbox). A console browser suite there needs `pasta` and
  unprivileged user namespaces like CI's runner.
- gcloud retries a declared 501 with backoff, so a CLI test that asserts one
  takes about 30 seconds.
- `simulator-{gcp,azure}/sdk-tests/route_coverage_paths_test.go` is a
  wire-path index whose owning test rejects a duplicated line, outside
  pre-commit. Anchored-insertion edits duplicate a line when a later edit
  anchors on one an earlier edit added; run that simulator's SDK suite.
- The Google Cloud Terraform package runs under `-timeout 300s` and takes
  about 163 s with a warm provider cache; a cold cache dies at the deadline
  with a goroutine dump from `runTimed`'s watchdog. Re-run before diagnosing.
- The Azure SDK suite starts Microsoft's Cosmos DB emulator once from
  `TestMain`. Its readiness failure classifies itself: "still starting" means
  host starvation, anything else means the emulator never answered.
- Azure CLI 2.88's `az keyvault update --set tags.<k>=<v>` sends a PUT without
  the changed tags, and `az keyvault show` reports a stale tag set after a
  server-side change. The simulator answers correctly; the Key Vault CLI tests
  avoid both commands.
- **On a Podman host:**
  - Two simulator suites at once starve the engine: the SDK suite fails with
    `Get "http://%2Fvar%2Frun%2Fdocker.sock/_ping": context deadline
    exceeded` while the CLI suite holds it. Run them in sequence.
  - A failure naming `podman.service` ("Stopping 'podman.service', but its
    triggering units are still active") is the Podman machine going down
    mid-run; it looks like a different flake each time.
  - `buildx` can drop with `rpc error: ... EOF` at `exporting to docker image
    format`, failing the Terraform harness before Terraform runs; `podman
    machine stop && podman machine start` clears it, never while another
    suite runs.
  - `docker push` sends a blob in one `PATCH` and finalizes with `PUT`;
    Podman sends it on the `PUT`. Judge `/v2/` upload behaviour on moby.
  - A dangling entry in the container store fails every
    `ContainerList(All: true)` with `container not known`, which presents as
    unrelated AWS Lambda, Step Functions and reaper failures; clear it with
    `docker rm -f <dangling id>`.

## Declined catalog work

- **Google Cloud Billing SKUs** — `services.skus.list` serves an empty listing,
  pinned by a test, because this installation publishes no price sheet.
  Revisit only if a consumer needs the catalog; the Application Gateway WAF
  rule-set catalog shows how to vendor one.

## Externally blocked

- **BUG-2646** — Google has not published the Cloud Run worker-pool scaling
  members in the Discovery document.
- **BUG-2712** — Amazon SNS SMS and mobile push need a carrier and Apple's and
  Google's hosts, which no AWS API provisions.
- **BUG-2977** and **BUG-3046** — each needs a capture from a real cloud
  account: an unmigrated Azure Storage account's `default` migration body, and
  a Cloud Bigtable memory layer's reported size.
