# WHAT WE DID

The decisions behind the shape of this repository and the lessons that stop
them being relearned. `CHANGELOG.md` dates each release, `BUGS.md` holds the
open bugs (resolved ones live in git history), `STATUS.md` is the snapshot and
`PLAN.md` the roadmap.

## A dual-stack VPC holds only the IPv6 addresses its interfaces hold

A VPC with an IPv6 block stands on a dual-stack engine network over its
IPv4 range and its IPv6 blocks. The engine adds no range to a network it
made, so `sim.EnsureCloudNetwork` recreates a network whose resource gained
or lost an IPv6 range and reattaches what was on it at the addresses it
held. A cloud interface holds only the IPv6 addresses assigned to it, so a
container given none turns IPv6 off on its interface through the endpoint
sysctl `net.ipv6.conf.IFNAME.disable_ipv6`, and the engine then releases
the address it assigned; `ContainerConfig.IPv6Address` names the one a
workload holds. Only Docker Engine 29 and later release it before they
advertise the interface's addresses; an older engine fails the container's
start on "failed to advertise addresses", so `sim.EnsureCloudNetwork`
refuses a dual-stack network on any other engine with `ErrDualStackEngine`,
and CI's AWS jobs replace the runner's Docker 28 with the release
`scripts/install-docker-engine.sh` pins. The vendored Amazon ECS model's `SettingName`
enum omits `dualStackIPv6`, the account setting the ECS networking pages
make a condition of a task's IPv6 address, so `ecs.supplement.json` adds it
and the spec check keeps validating `Setting.name`. The Go cache warm job runs for pull
requests too, building only when no entry restores at all, and the
simulator shards wait for it: the cache had evicted main's entry, and the
shard that carries the module unit tests then compiled every AWS SDK cold
and ran past its job limit. The `gcloud components install` step retries
a download the CDN cuts short, five times, as its `curl` does. Amazon EC2 draws interface addresses from a subnet's /64,
past its first four and before its last, as it does for IPv4. An interface
endpoint's IP address type picks the families its interfaces take, its DNS
record IP type the A and AAAA records its names answer, and a subnet
configuration designates the addresses; an endpoint node listens at both
addresses and filters each family in an nftables table of its own, because
the inet family that would hold both needs an IPv6 kernel a node at an IPv4
address alone does not. The data-plane test calls a private API over IPv6
from an Amazon ECS task, so it runs on an engine whose kernel has IPv6, as
CI's does; the control plane, the DNS answers and the Terraform stack run on
any engine. `withRoute53Resolver` swaps in a fresh Amazon API Gateway store
too, since the resolver answers private APIs' alias names.

A workload placed behind a holder, as every routed one is, takes its IPv6
address on the holder, whose namespace it shares. An Amazon EC2 instance takes
the IPv6 addresses `RunInstances` counts or names, or the one its subnet
assigns on creation, and holds the first. A microVM guest holds it as well:
the node agent bridges guests at the layer below addresses, so IPv6 frames
already reach them, and the guest's init adds the address and an IPv6
default route through the network's IPv6 gateway, or turns IPv6 off when
the guest has none. The agent's filter at the guest's tap reads a rule's
family from its source, matches the protocol of a rule without one in both
families, and admits neighbour discovery as it admits ARP.

An AWS Lambda function with `Ipv6AllowedForDualStack` takes an IPv6 address
in each subnet beside the IPv4 one its Hyperplane interface holds there, and
its execution environment holds it; a function without the option, which is
off by default, holds no IPv6. The option needs every subnet the function
joins to be dual stack, as the Lambda guide's IPv6 support section says, and
the subnet counts the addresses a function's interfaces hold as in use.

## Endpoint names answer only inside the VPC

An interface endpoint's DNS names and the Route 53 alias a private API
gains for each associated endpoint resolve to the endpoint's private
addresses: the alias through records the simulator's resolver answers
wherever the query comes from, as the API Gateway guide says it generates
them. Only the endpoint's nodes answer there, so the simulator's own
listener routes those names and the alias only for a request a node
carried, and a caller outside every VPC reaches nothing by them. The SDK,
CLI and Terraform private API tests call from an Amazon ECS task in the
endpoint's VPC: `apigwVPCCaller` runs a task whose shell runs each check
and whose exit code names the first that failed, and the CLI and Terraform
tests run the same through `run-task` and a task definition.

## A runtime's own trust store takes the roots too

The system bundles reach OpenSSL, curl and Go, but not every runtime reads
them. `sim.ComposeWorkloadTrust` composes each store a runtime reads in
place of the system's: certifi's, botocore's and pip's bundles under each
Python installation (botocore reads its own when certifi is absent, as on
AWS Lambda's Python runtime), the certifi and botocore bundles a
workload's own binds vendor, as function code and Lambda layers do, and
the `cacerts` of the Java runtime `JAVA_HOME` or `java` on the `PATH`
names. A keystore keeps its format and every entry byte for byte: a JKS
file takes trusted certificate entries and a fresh digest, and a PKCS #12
file takes a safe of certificate bags carrying the JDK's trusted key usage
attribute, its MAC computed again under the JDK's password. Re-encoding
through a PKCS #12 library renamed every entry after its subject, and
same-subject roots overwrote each other. Node.js reads its compiled-in
roots and the file `NODE_EXTRA_CA_CERTS` names, and AWS Lambda's Node.js
bootstrap sets that only in some partitions, so an image carrying `node`
gets it pointed at the composed system bundle unless the workload or
image sets it. A Firecracker guest takes the same stores seeded into its
root filesystem, and the node agent resolves a seed's path through the
links the image keeps, an absolute target from the guest's root, so no
link leads a write out of the guest's tree. Exporting an image's whole
filesystem to search it took 25 seconds for AWS Lambda's Python image, so
the composition stats the paths each runtime uses instead.

## A name's security policy shapes its handshake

A node carries a TLS policy with each certificate: versions, TLS 1.2 and
earlier cipher suites, and the ALPN protocols. It picks the certificate,
and with it the handshake, per client hello, preferring an exact name to
a wildcard. Simulator AWS maps each security policy to the versions and
suites the vendored Supported security policies page lists. A private
custom domain name takes its own policy; each private API's default and
alias names take the API's; and the endpoint's names take TLS_1_2, the
default for private APIs. ALPN offers only HTTP/1.1, since a private API
answers HTTP/2 as HTTP/1.1. A private API's create, update, import or
delete reaches the nodes before the call answers, as an association or
domain change does.

## A fixture that counts ranges names its block

The Amazon ECS and EC2 Auto Scaling fixtures of the SDK suite counted their
callers' VPC ranges out with `fmt.Sprintf`, the ECS one through
10.225–10.249 and the Auto Scaling one upward from 10.231, and the range
check saw no literal in either. Placing tests already held literals in both
spans, and an ECS task failed to boot on a range a private API test held.
Each fixture now counts out of a block it parses with
`netip.MustParsePrefix`, through `countedRange`, and the check reads that
block as the fixture's own and holds it against every placing test, since
every caller of a function a placing test calls shares what it holds. A
prefix wider than /16 counts only there: elsewhere such a literal is a
rule's source, such as a firewall's 10.0.0.0/8.

## Workloads trust the simulator's authorities through their own bundle

An interface endpoint for execute-api serves HTTPS on 443, and a caller
in the VPC verifies the certificate against the roots its image carries.
No image carries a simulator's roots, so the framework composes each
image's CA bundles once: it creates a container from the image, reads
every bundle path `crypto/x509` knows on Linux through the links the image
holds between them, appends the roots `sim.SetWorkloadRoots` names, and
binds the result read-only over each path in every container it starts.
The image keeps every root it ships, a read-only root filesystem takes the
bind as it takes any other, and a bind the workload asks for over a
bundle's directory wins. Simulator AWS hands over the managed authority
AWS Certificate Manager signs with, the authority that stands for the
Amazon roots every real image trusts, and signs the endpoint's
certificate under it.

Seeding the file through the engine's archive endpoint does not work: the
engine refuses a copy into a read-only root filesystem, which AWS Lambda
and the sidecars run on.

An endpoint node takes its certificates in the state it long-polls the
simulator for, beside its security groups, and stores them before it
programs the groups, so a caller that sees the groups applied also sees
the certificates. An association or domain change waits for the nodes to
hold the new state, so the next request presents the new certificate.

## A replica timeout must outlast the replica on a busy engine

Two Azure Container Apps job tests gave a replica that exits at once a
`replicaTimeout` of one second. The timeout counts from the container's
start, and on a loaded runner the engine reported the exit after the
second had passed, so the execution failed. A test's timeout belongs to the
cloud's own configuration and has to cover the work on the slowest engine
the suite runs on; a test that is not about the timeout gives it room.

## A function's trace segments go to X-Ray as its execution role

`services-xray` says a function with `Active` tracing needs
`xray:PutTraceSegments` on its execution role, so Lambda sent the
`AWS::Lambda` and `AWS::Lambda::Function` segments through
`PutTraceSegments` as that role rather than writing them into the trace
store directly, as API Gateway's stage does: a role without the permission
records no trace, as on AWS. Lambda's sampling is its own fixed rate, not
the account's sampling rules, because the page says a function cannot
configure it, and `PassThrough` records nothing even for a sampled
request. The test function forwards its runtime's trace header on its own
outgoing call, so a test reads the header the runtime received from what
the function sent, as an instrumented function would propagate it.

## An AWS authored extension's ID is not the model's generated form

AWS AppConfig's model gives every `Id` the pattern `^[a-z0-9]{4,7}$`, yet
the AWS CLI's `list-extensions` example records the AWS authored
extensions as `AWS.AppConfig.FeatureFlags` and its siblings. The
appconfig supplement widened the shared `Id` pattern by that form, as it
had for the predefined deployment strategies, instead of allowlisting the
field, so every other ID stays checked.

## A REST stage traced into an AWS X-Ray slice of its own

Tracing a REST stage needed somewhere to send segments, so the simulator
gained an AWS X-Ray slice rather than a trace store private to API
Gateway: the SDK, the CLI and the Terraform provider read the stage's
traces through `BatchGetTraces` and `GetTraceSummaries` as they would from
AWS, and a sampling rule or group made with `aws_xray_sampling_rule` or
`aws_xray_group` governs the stage. The stage samples with the rules as
AWS X-Ray documents them — highest priority first, a reservoir per rule per
second, then the fixed rate — and honours a `Sampled` decision in the
incoming header even with tracing off, because the documentation says an
upstream service's decision wins. The segment's origin is spelled
`AWS::ApiGateway::Stage` while the sampling rule's service type is
`AWS::APIGateway::Stage`; both spellings come from the documentation and
neither is a typo to fix. Filter expressions run on a parser of their own
over the assembled trace, so a group's expression and a summary query
agree on what a trace matches.

## Listings filtered by the owner a request named

GetDomainNames and GetDomainNameAccessAssociations take `resourceOwner`,
which the Smithy model describes as `SELF` for the caller's own resources
and `OTHER_ACCOUNTS` for those other accounts own. Both had answered the
caller's own resources whatever it asked; they filtered by the account each
ARN names, so a public custom domain name, whose ARN names no account,
counted as the caller's. A test that asserts what a listing leaves out
catches an ignored filter where one that asserts only what it contains
cannot.

## A VPC link's connection reached every listener from the link's interface

A Network Load Balancer, a TLS listener and an Application Load Balancer's
HTTPS listener run as sockets on the simulator's host, which cannot bind a
VPC link V2's interface address, so a connection API Gateway dialed to them
arrived from the host. `sim/lbplane`'s proxies and HTTPS server took a
connection an in-process caller dialed with `DialFrom`, at the address the
caller declared, beside what their sockets accepted; API Gateway dialed
every listener that way, so the resolver's flow, the target groups'
admission and `X-Forwarded-For` saw the link's interface. The test that
proved it also showed that API Gateway refused every HTTPS backend
presenting an ACM certificate: `apigateway-supported-certificate-authorities`
lists the Amazon authorities that sign ACM certificates, so API Gateway's
HTTP, HTTP proxy and private integrations trusted the simulator's ACM
certificate authority beside the host's roots. The other services that call
HTTPS endpoints still do not (BUG-4192).

## AWS AppConfig extensions ran their actions through the services they named

The extension pages of the AWS AppConfig User Guide describe an action as a
URI AWS AppConfig calls at an action point with the role the action names:
an AWS Lambda function, an Amazon SQS queue, an Amazon SNS topic or the
default Amazon EventBridge bus. The simulator called each through the
cross-service path every other slice uses, assuming the action's role, so a
queue policy or a role's permissions decided the delivery as they do in AWS.
At `PRE_CREATE_HOSTED_CONFIGURATION_VERSION` and `PRE_START_DEPLOYMENT` a
function's reply replaced the content or refused the call; at
`AT_DEPLOYMENT_TICK` a `ROLL_BACK` directive rolled the deployment back; the
`ON_` points invoked asynchronously. A goroutine per deployment ran its
points, woken by the deployment's own events, never by a poll, and resumed
after a restart. The five AWS authored extensions came from the AWS CLI's
bundled examples, and the Terraform test created its queue through the SDK
because the provider's queue resources wait a fixed time whatever the
simulator answers (BUG-4191).

## Exports carried documentation parts into the entities they document

`api-gateway-documenting-api-content-representation` says API Gateway
propagates a part's OpenAPI-compliant attributes and extensions into the
exported entity definitions and drops the rest, and that an entity with no
part of its own inherits from the part whose general location pattern
matches it, the most specific path first and then the most specific status
code. GetExport applied the stage's documentation version that way after
building the document: the API part's `info` merged into the document's, a
`RESOURCE` part reached the OpenAPI 3.0 path item, `METHOD`, parameter,
request body, response and response header parts reached the operation and
its members, inheriting by path prefix, and `MODEL` and `AUTHORIZER` parts
reached the schema and security scheme of their name. Only the types the
page's table marks inheritable inherited, so a resource never took its
parent's summary. Which attributes count as compliant for each type the page
shows only by example, so BUGS.md records that reading.

## HTTP API stages checked the permissions to turn on access logging

`http-api-logging` lists the log delivery permissions a user needs to turn
on an HTTP API stage's access logging. CreateStage and UpdateStage checked
the caller's identity policies for the eight delivery actions whenever the
input named a destination, and refused a caller without them with the 400
`BadRequestException` "Insufficient permissions to enable logging", the
reply a Serverless Framework user reported from the service. A stage without
access logging needed none of them. WebSocket and REST stages kept the
account's `cloudwatchRoleArn` gate their pages describe.

## Integrations passed through only the caller IAM authorization verified

An integration whose credentials were `arn:aws:iam::*:user/*` called its
service as the caller, as the Smithy models' `credentials` and
`CredentialsArn` documentation says: a REST API method, an HTTP API route
and every event of a WebSocket API connection presented the access key and
the session token that signed the request, or the connection's opening
handshake, so an assumed-role session's call reached the service as that
session. The simulator passed through only a signature IAM authorization had
verified: an unverified `Authorization` header names an access key whose
secret the simulator holds, and calling as that key would have let a
request act as any principal it named. A caller-credentials integration
without a verified caller failed as any other integration failed. The
Terraform provider validates `aws_apigatewayv2_integration`'s
`credentials_arn` as an account-qualified ARN, so the Terraform suite covered
caller credentials on a REST API's `credentials` only.

## WebSocket stages answered through custom domain names

A custom domain name's API mapping to a WebSocket API stage took the
opening handshake at its base path and carried the domain into
`$context.domainName`, and a backend posted to `@connections` at the base
path with no stage in it, as the `@connections` page tells a custom domain's
Lambda function to drop the stage. The custom domain page's considerations
held at mapping time: a WebSocket API mapped only to a Regional domain name
on `TLS_1_2`, and a domain name that mapped one mapped no REST API or HTTP
API, nor the reverse. `disableExecuteApiEndpoint` refused only the
`execute-api` host, as it did for an HTTP API.

## WebSocket routes took API keys, validated messages and converted payloads

A `$connect` route with `apiKeyRequired` admitted a client only with an
enabled API key, from `x-api-key` or the Lambda authorizer's
`usageIdentifierKey` as the API's key selection expression named, that a
usage plan covering the stage held; the plan metered each connection
against its quota and throttle through the metering REST methods used, so
`GetUsage` counted connections. A route's `requestModels`, keyed by its
model selection expression or `$default`, validated each message of a
non-proxy integration against the JSON Schema draft 4 model in the
deployment, through the REST validator, and a message that broke it got the
routes page's `"Bad request body"` reply with its `connectionId` and
`messageId` and never reached the backend. `contentHandlingStrategy`
decoded a text frame's base64 for the integration (`CONVERT_TO_BINARY`) and
encoded the backend's answer for the route response (`CONVERT_TO_TEXT`), as
the binary media types page describes; since a JSON route selection
expression cannot read base64, a binary route was the `$default` one. An
HTTP or HTTP proxy integration with `connectionType` `VPC_LINK` reached its
URI through the VPC link V1's Network Load Balancer, with the client the
REST private integration used.

## WebSocket stages logged and published metrics as the monitoring pages list

A WebSocket stage recorded each `CONNECT`, `MESSAGE` and `DISCONNECT` event.
`websocket-api-logging` sent a stage's logging set-up to
`set-up-access-logging`, so the account's `cloudwatchRoleArn` gated the
access log as it did a REST stage's. The line rendered the page's `$context`
variables into the stage's `{api-id}_{stage}` stream, through the delivery
the REST and HTTP API stages shared. Every event published `ClientError`,
`IntegrationError` and `ExecutionError` (0 or 1); a `$connect` integration
call published `ConnectCount`; messages in and out published `MessageCount`,
the route's answer, API Gateway's own messages and a backend's
`@connections` posts included; and a call to any integration but a mock one
published `IntegrationLatency`, under `ApiId`, `ApiId, Stage`, and the route
under `detailedMetricsEnabled`. The simulator wrote an event's line and
metrics before the client saw the outcome, so a test read them without
waiting; only `$disconnect`, which ran after the close, needed a read until
its line arrived. Terraform's `default_route_settings` sent zero throttling
limits unless the stack set them, and a zero burst admitted nothing, so the
stack set both.

## REST stages log and publish metrics as the monitoring guide describes

A REST stage now records its requests. Once the account names an existing
`cloudwatchRoleArn`, as `set-up-logging` requires, the stage writes its
access log line in its `accessLogSettings` format, rendering the access
logging `$context` variables and `-` for the empty ones, to the destination
log group or Amazon Data Firehose stream. A method setting's `loggingLevel`
writes the request's execution trace to
`API-Gateway-Execution-Logs_{rest-api-id}/{stage_name}`, each line under the
request ID and cut at 1 KB, with the header and body lines only under
`dataTrace`. Every request publishes `Count`, `4XXError`, `5XXError`,
`Latency`, `IntegrationLatency` and, under a cache, `CacheHitCount` and
`CacheMissCount` by `ApiName` and by `ApiName` and `Stage`, and by method
and resource as well under `metricsEnabled`. The SDK and CLI tests that set
the account's role set one role, since the account is the Region's and the
tests run in parallel.

## REST payloads convert as the payload encodings workflow tabulates

A non-proxy REST integration converts payloads by the tables of
`api-gateway-payload-encodings-workflow`. A request is binary when its
`Content-Type` is one of the API's `binaryMediaTypes`; the integration's
`contentHandling` base64-decodes a text request (`CONVERT_TO_BINARY`, a
500 when it is not base64) or base64-encodes a binary one
(`CONVERT_TO_TEXT`, which mapping templates then read through
`$input.body`), and otherwise passes it as it came. A response converts to
the integration response's `contentHandling`, or else to binary exactly
when the request's first `Accept` media type is a binary media type, so a
binary endpoint answer reaches a text `Accept` base64-encoded. No mapping
template reads a payload that stays binary.

## REST stage caches answer as the caching guide describes

A stage's cache cluster answers once its `cacheClusterStatus` reads
`AVAILABLE`. The stage's `*/*` method setting caches GET methods only, and a
method's own setting caches that method whatever its verb, as
`api-gateway-caching` orders; a TTL of 0 caches nothing. The cache holds the
method response, keyed by the method and the values of the integration's
`cacheKeyParameters`, an absent value included, so a parameter outside the
key shares its entry. A response that compresses to more than 1 MB is not
held. A client's `Cache-Control: max-age=0` reloads the entry; with
`requireAuthorizationForCacheControl`, only a signer holding
`execute-api:InvalidateCache` on the method may, and the
`unauthorizedCacheControlHeaderStrategy` decides what everyone else gets.
FlushStageCache, disabling the cluster, resizing it and deleting the stage
each empty the cache. UpdateStage now patches the stored stage under the
store's lock: two Terraform `aws_api_gateway_method_settings` resources of
one stage applied together used to lose one another's setting.

## REST stages throttle and validate bodies as the guide orders

A REST API stage applies its own throttles: a method's `throttling/*`
setting, else the stage's `*/*` default, each method in its own token
bucket, after a usage plan's limits and before the account's, the order
`api-gateway-request-throttling` gives. A method setting's key names the
method either way clients send it, `~1pets/GET` as the AWS CLI escapes it or
`pets/GET` as the Terraform provider's `method_path` does. A request
validator that validates bodies checks the body against the method's model
for its content type, or `$default`, as JSON Schema draft 4, resolving a
`$ref` to another model by its `https://apigateway.amazonaws.com/restapis/`
URL; a failure answers `BAD_REQUEST_BODY`'s `Invalid request body` and fills
`$context.error.validationErrorString`.

## REST API refusals answer as the service's recordings do

LocalStack's snapshot files record what Amazon API Gateway answers to bad
input, and the REST API control plane now answers the same.

- **Input validation precedes every lookup.** A bad patch `op`, endpoint
  type, IP address type, integration type, documentation location type,
  `statusCode` label or `responseType` label is a ValidationException that
  lists every violation, in the Smithy member path's form
  (`createRestApiInput.endpointConfiguration.types`), before the API or the
  resource is looked up. A scalar where the body holds a string is a
  SerializationException naming the Java class the service read it as.
- **Patches refuse as the service does.** A replace-only member refuses any
  other op; a replace or remove of a map entry the resource lacks is a
  NotFoundException; an unknown path names the path; a stage patch lists the
  paths it takes. Resource moves refuse a root resource, a cycle, a greedy
  parent, a sibling of the same name and a second variable sibling, and carry
  the descendants' paths with them.
- **Identifiers read as the service words them.** A missing REST API is
  `Invalid API identifier specified <account>:<id>`; a missing resource,
  method or integration is checked in that order, each with its own message.

The AWS CLI's examples print output recorded from the service, so they fix
ID shapes too: a REST API and its root resource carry ten characters, and
every resource, deployment, model, authorizer and VPC link below them six.
An HTTP API's automatic deployment, stage status message and quick-create
Lambda integration read as those examples show. Placeholder IDs in an
example (`a1b2c3`, `abcdef`) fix nothing.

The same examples settle a VPC endpoint's state: the service sends a
gateway, interface or Gateway Load Balancer endpoint's state, and an
endpoint connection's, in lower camel case (`available`,
`pendingAcceptance`), which the `vpc-endpoint-state` filter takes too, and
a resource or service network endpoint's as the model's enum spells it
(`Pending`). The SDK's `State` constants carry the model's spelling, so
tests compare against the service's.

The surface-table generator now follows a wrapper nested inside another to
the handler it wraps, so a registration such as
`cloudTrailRecordedREST(…, apigwValidated("Op", handleX))` names `handleX`.

## Recordings of the service settle details the pages left open

The API Gateway, AWS AppConfig and VPC endpoint rows listed details no
vendored page fixed. Many of them were settled without capturing anything:
LocalStack's snapshot files hold responses recorded against AWS, the AWS
CLI's examples print real output, and the API Reference's examples are
recordings too. Emulators' own code is no evidence, only a pointer to where
evidence lives. Those files are vendored like any page and the simulator
matches them.

- **AWS AppConfig.** Deployment events read as the API Reference's
  `GetDeployment` example records them: "Configuration available to 25.00% of
  clients", and "Deployment bake time started" even for a bake of no time.
  A second deployment is refused as a published capture words it, naming
  the environment's ID and state. The legacy `GetConfiguration` refuses a
  feature flag profile, as the feature flag reference says.
- **Amazon API Gateway.** DeleteModel names the method request it refuses
  for as `//ANY`. Removing a stage a usage plan lacks answers a
  NotFoundException naming the API, stage and plan, and naming none answers
  "Invalid API Stage specified". A resource policy takes effect at the next
  deployment, as the resource policy page says: a stage serves the policy
  its deployment froze. An explicit deny names the policy it came from: a
  resource-based policy, a VPC endpoint policy, or the identity-based policy
  a Lambda authorizer returned.
- **VPC endpoints.** A Gateway endpoint's default policy reads back compact
  with `"Version":"2008-10-17"`, an interface endpoint's pretty-printed with
  sorted keys and no version, as the AWS CLI's examples show. A service named
  in several labels takes them reversed in its endpoint names
  (`com.amazonaws.<region>.ecr.api` answers at `api.ecr`). An execute-api
  endpoint with private DNS lists its wildcard name too.
- **Patch refusals.** UpdateUsagePlan's patch operations can refuse with a
  NotFoundException as well as a BadRequestException, through a patch
  handler that takes a refusal's code and status.

## Interface endpoint nodes hold their security groups in force

An endpoint node stood at its network interface whatever the interface's
security groups admitted. The node now long-polls the simulator for the
ingress stages of the interface's groups, as a Gateway Load Balancer node
polls for its targets, and programs them as an nftables input filter in its
own namespace, the one capability it gains: return traffic of what it opened
and loopback pass, and anything else passes each stage or is dropped, so a
caller the groups do not admit times out as it does against AWS. The node
applies its first state before it serves, so an endpoint turns `available`
only with its groups in force. A rule change, a group change on the
interface, and a member arriving or leaving all answer the polls, and the
call that made the change returns once every node of the VPC holds it. An
Amazon ECS task and an EC2 instance reapply their VPC's groups before they
start as well as once they run, so a neighbour admits them from their first
packet.

- **The VPC endpoint API.** An interface endpoint created without groups
  joins the VPC's default group, and an endpoint of an AWS service created
  without a policy holds the default full-access policy, as the PrivateLink
  pages say. `ModifyVpcEndpoint` had ignored `AddSecurityGroupId`,
  `RemoveSecurityGroupId`, `RemoveRouteTableId` and `ResetPolicy`; it now
  moves the endpoint's and its interfaces' groups, removes route tables and
  resets the policy to the default.
- **Port 0.** A rule's `FromPort` of 0 had read as no port, so a group
  admitting TCP 0-65535 admitted only port 65535 at a microVM guest's tap.
  `netrules.Ports` reads 0 as the port it is, and only 0 to 0 as every
  port, for the node and the node agent alike.

## Callers inside a VPC reach private APIs through endpoint nodes

Private DNS reuses an API's default name, `<api-id>.execute-api.<region>.amazonaws.com`,
so the `Host` of a request cannot say whether it came from inside a VPC. The
simulator now places the caller instead of guessing: an interface endpoint
for execute-api stands a node, a network sidecar in `endpoint` mode, at the
address of each of its network interfaces on the VPC's engine network, and
the node carries what callers send there to the simulator with a token
registered for that endpoint and interface and the caller's address. The
endpoint stays `pending` until every node serves, then turns `available`,
so a client's waiter marks the moment the endpoint carries traffic.

- **DNS.** Route 53 answers the endpoint's Regional and zonal names with
  its interfaces' addresses, and, with private DNS on, gives the endpoint's
  VPC a private zone for `execute-api.<region>.amazonaws.com` whose apex and
  wildcard answer the same addresses. The names serve as alias targets too.
- **Routing.** A request that arrives through a node reaches the private API
  its `Host` names, the endpoint's own names, an alias of that same
  endpoint, or a private custom domain name; a public API answers 403. It
  carries `aws:VpcSourceIp`, the caller's address in the VPC, in place of
  `aws:SourceIp`, as the condition key reference documents.
- **Private custom domain names.** A PRIVATE domain name requires a
  certificate and a policy, takes the dualstack address type, and answers
  only through an endpoint a domain name access association names. The
  endpoint's policy and the domain's policy are evaluated on the domain's
  `execute-api` ARN, the domain's policy with `execute-api:/` expanded to
  the account's prefix, and the request carries `execute-api:viaDomainArn`
  into the API's own policy.
- **Sidecar trust outermost.** The server's wrappers, which host the
  `execute-api` host routers, had run outside `SidecarTrust` and never saw
  which node carried a request; `SidecarTrust` now wraps the whole handler.

`aws_api_gateway_domain_name` waits a fixed minute before its first status
poll in terraform-provider-aws 6.75.0, whatever the simulator answers, so
each Terraform test that creates one spends that minute (BUG-4184).

## The AWS Smithy models and Service Reference documents follow upstream again

The freshness check had reported 34 vendored Smithy models and 29 Service
Reference documents behind upstream on every pull request. Each was
re-vendored at the commit that last touched it upstream, and the change
brought what the new revisions declare:

- **Amazon CloudWatch's metric data query definitions.** CloudWatch's model
  admits no exemption, so `PutMetricDataQueryDefinition`,
  `GetMetricDataQueryDefinition`, `ListMetricDataQueryDefinitions` and
  `DeleteMetricDataQueryDefinition` are served over the query and JSON
  protocols, and over Smithy RPC v2 CBOR through the bridge. A Put without
  an `Id` creates a definition with a service-assigned one and applies its
  tags; a Put with one replaces the path, expression and type in place and
  keeps `CreatedAt`; a path another definition holds answers
  `ConflictException` (409), an unknown `Id` `ResourceNotFoundException`
  (404), and the 1,001st definition `LimitExceededException`. The list pages
  in `Path` order with a token carrying the last path served, so a delete
  between pages neither skips nor repeats a definition. The ARN is
  `metric-query-definition/<Id>`, which the IAM gate derives from `Id`.
  terraform-provider-aws 6.75.0 has no resource for it.
- **CloudWatch's `ResourceNotFoundException` answers 404.** The model's
  `awsQueryError` trait gives it 404, and the metric stream, alarm mute rule
  and tagging handlers had answered 400 on every protocol.
- **Condition keys.** `kms:PolicyName` comes from `PolicyName`, `default`
  when the request names none, as the KMS model documents, and
  `glue:ConnectionType` from `ConnectionInput.ConnectionType`. The keys the
  new revisions declare for features the simulator does not serve, or whose
  values no vendored page names, are classified in
  `iamUnmodelledConditionKeys`; the `sts:RequestContext` keys, now declared
  on `AssumeRole`, `SetSourceIdentity` and `TagSession` too, still need a
  trusted context provider. `iam:DelegationRequestOwner`, now declared on
  the delegation request actions, has no stored owner to report
  (`delegation-owner-unrecorded`).
- **The SSM supplement went away.** Upstream widened
  `AutomationActionName` to `{3,40}`, which covers the 26-letter action name
  the supplement had admitted.
- **Operations not yet served** are exempted against a row per service
  (BUG-4166 to BUG-4177, BUG-3889 for Amazon Cognito and BUG-3996 for AWS
  Glue) and listed in the conformance ratchets, so each one still fails a
  gate the day it is served without its exemption being removed.

## Azure Container Apps ingress answers at once when no replica is ready

A request to a revision whose replicas had all failed their readiness probe
had waited for one to turn ready again, until the ingress's 240-second
request timeout, and only then answered 502.
`TestSDK_ContainerAppsProbes_ReadinessTakesAReplicaOutOfIngress` had taken
244 seconds, and once pushed the Azure SDK shard past its 15-minute limit.
The ingress now holds a request only for a replica still starting, one that
has not been ready since its container last started, as when a request
scales a revision from zero; with every replica started and none ready it
answers 502 at once, as the Container Apps GPU tutorial's troubleshooting
table gives for a container that is not ready. The test takes four seconds.
The ingress reads whether a replica is starting before it picks one, so a
replica turning ready between the two is picked rather than refused, and a
start still in flight counts as a starting replica: `sim/replicas`' `Set`
reports its starts through `Starting`, so a request that arrives while
another request's replica scales the revision from zero waits for that
replica instead of answering 502.

## Private APIs answer only through their VPC endpoints

A private REST API had answered on its default endpoint like a public one.
It now answers only on the names an interface VPC endpoint for execute-api
gives it: the endpoint's Regional and zonal DNS names, with the API named in
`x-apigw-api-id`, and the Route 53 alias `<api-id>-<vpce-id>` of an endpoint
the API is associated with. The host names the endpoint, so the request
carries `aws:SourceVpce` and `aws:SourceVpc` into the endpoint's policy,
evaluated first, and the API's resource policy, which a private API must
have before it deploys. Interface endpoints, which had reported one DNS name
with the whole service name in it, report the Regional, zonal and private
names PrivateLink documents and follow their subnets and private DNS
setting.

A REST API's `policy` had read back as the JSON it was written as. API
Gateway answers it with its quotes escaped once more inside the string,
which the Terraform provider unquotes before it compares the policy, so a
Terraform-managed resource policy failed to apply until the simulator
escaped it the same way.

## WebSocket APIs hold their connections open

A WebSocket API's endpoint had answered nothing. The simulator now speaks RFC
6455 itself rather than through a library, because API Gateway's limits sit
on frames as well as messages: a frame over 32 KB closes the connection with
1009 even when the message is small, which a library that hands over whole
messages cannot see. The opening handshake waits on `$connect`, its
authorization and its integration, whose `Sec-WebSocket-Protocol` header
reaches the 101; a message's route comes from evaluating the route selection
expression over the message, `$default` when nothing matches or the message
is not JSON; and a route answers the client only through a `$default` route
response, so a proxy integration without one stays one-way. Connections live
in memory, because a TCP session does not outlive the process that holds it;
`@connections` finds them by ID, and `$disconnect` runs once the TCP
connection has closed, with the close code the client or the server sent.

A deployment now freezes a WebSocket API's route and integration responses
with its routes, and changing either redeploys a stage that deploys
automatically, as changing a route does.

## Private integrations travel through their VPC links

A VPC link V2 had turned `AVAILABLE` at once without a subnet it named
existing, and a private integration had answered 500 on an HTTP API and
called its URI's host directly on a REST API. A link now starts `PENDING`,
creates a requester-managed network interface in each subnet, tagged with
its `VpcLinkId`, and turns `AVAILABLE`, or `FAILED` when a subnet or
security group is missing; deleting it deletes the interfaces. A private
integration never resolves its URI: the HTTP API reaches the listener its
integration URI names, or asks AWS Cloud Map's `DiscoverInstances` for a
healthy instance, with the stage in the path; the REST API reaches the
listener on its URI's port of the load balancer `integrationTarget` names,
or of a VPC link V1's Network Load Balancer, sending the URI's host as
`Host`. An HTTP listener serves the request in process with the link's
interface as the client, so the target's `X-Forwarded-For` names it. API
Gateway's Cloud Map calls go through its service-linked role,
AWSServiceRoleForAPIGateway, which now carries the APIGatewayServiceRolePolicy
document the AWS Managed Policy Reference publishes: a service principal
calling a service without a resource policy is refused, as it is in AWS, so
a service that acts across services needs its real role and policy.

## Custom domain names route by their rules and mappings

A custom domain name had stored its API mappings and routing rules without
serving a request. Its host now reaches the simulator's front end, as a DNS
alias to the Regional domain name does, and the front end follows the
developer guide: routing rules in priority order (header globs matched per
header line, case-sensitive values, a base path condition that strips its
path when asked), then the mapping with the longest matching path, then
the empty mapping, and 403 when nothing matches. A domain with multi-level
mappings matches a key as a prefix; one with single-level mappings matches
whole segments, so `/ordersandmore` falls to the empty mapping. The stage
is served as on the default endpoint, so `DisableExecuteApiEndpoint` closes
only the default endpoint. A payload format 2.0 `rawPath` leaves the mapping
out and format 1.0's `path` keeps it, as the Lambda integration page states.
Routing rules now hold to the guide's restrictions; a rule on an
`API_MAPPING_ONLY` domain, a shared priority or an unknown API is refused,
and an HTTP API maps only to a Regional TLS 1.2 domain name. The front end
meets every request into the simulator, so it reads domain names through a
generation index rather than the store.

## AWS AppConfig serves the configuration an HTTP API integration asks for

An HTTP API's `AppConfig-GetConfiguration` integration had answered 500,
because the simulator served no AWS AppConfig. The slice now follows the
API Reference and the User Guide's deployment pages. A deployment reads its
version from the hosted store, an S3 object version or a parameter version
once, at start, and runs the profile's validators over it; its state and
percentage follow from the clock and the strategy (linear steps of the
growth factor, `G*(2^N)` for exponential growth, then the bake time), so
nothing ticks in the background. A monitored alarm entering `ALARM` or
`INSUFFICIENT_DATA` with its actions enabled rolls back the environment's
deployment in progress, through the same hook that reconciles Amazon ECS
services. A client receives the newest deployment that has reached it,
passing over rolled-back and reverted ones, so a rollback restores the
previous version. Feature flag data is checked against the type reference's
schema, embedded from the vendored page, and reduced to the flags' values on
the way out.

Amazon API Gateway, AWS Amplify and AWS AppConfig all tag through
`/tags/{resourceArn}` on their own hosts. On the simulator's single mux
API Gateway's single-segment route had shadowed Amplify's, so Amplify's
tagging calls had answered with API Gateway's 404. The routes now dispatch on
the service the request is signed for.

The AWS AppConfig Smithy model types `DeploymentStrategy.Id` as the generic
`Id`, whose pattern admits only generated identifiers, while the predefined
strategies' identifiers are their names, such as `AppConfig.AllAtOnce`. The
spec-shape ratchet had flagged every `ListDeploymentStrategies` answer. A
supplement in `specs/cloud-api/aws/appconfig.supplement.json` now widens that
pattern to the predefined form `StartDeployment`'s `DeploymentStrategyId`
declares, and nothing else. The same supplement adds 204 to the success
codes `GetConfiguration`'s trait declares, because the model's own
`Configuration.Content` documentation says AppConfig answers 204 No Content
when `ClientConfigurationVersion` already matches the current version.

## An HTTP API stage logs and reports what it served

A stage's `accessLogSettings` and `detailedMetricsEnabled` had saved and
changed nothing. Every request a stage serves now writes one line in the
stage's format to the destination log group, with the `$context` variables
of `http-api-logging-variables` filled in from the request and its reply
(`status`, `responseLength`, `responseLatency`, `error.message`,
`integration.status` and the rest), and publishes the `Count`, `4xx`,
`5xx`, `Latency`, `IntegrationLatency` and `DataProcessed` metrics of
`http-api-metrics` under `ApiId` and `ApiId, Stage`, and under
`ApiId, Method, Resource, Stage` with detailed metrics on. The recorder
wraps the reply writer, so what is logged is what the client received; a
413 writes neither, as `http-api-monitor` warns. A destination group that
does not exist, or belongs to another account or Region, receives nothing.

Every REST and HTTP API of an account also shares the account's throttle
in the Region (the Throttle rate quota, L-8A5B8E43, and the fixed burst of
`gr-quotas-apigateway`), so a raised quota raises it.

CloudWatch's ListMetrics had read only `Namespace` and `MetricName`, so a
`Dimensions` filter, `RecentlyActive` and `NextToken` changed nothing; the
HTTP API's Terraform test asked for one route's metrics and got all seven.
ListMetrics now applies all three, 500 metrics a page, over each protocol.

## An HTTP API's OpenAPI import builds the API it describes

ImportApi and ReimportApi had read only `info.title`, so an imported API
served nothing. The import now follows the `http-api-open-api` page and the
extension pages vendored beside it: paths become routes (`basepath`
`ignore`, `prepend` or `split`, as for REST imports),
`x-amazon-apigateway-integration` becomes an integration, shared through
`components` and `$ref`, security schemes become IAM, JWT and Lambda
authorizers, `x-amazon-apigateway-cors` the API's CORS configuration, and
`${AWS::AccountId}`, `${AWS::Partition}` and `${AWS::Region}` resolve in
both REST and HTTP imports. A Swagger 2.0 document and an operation with
two security requirements are errors; a non-proxy integration is a warning
that `failOnWarnings` turns into a refusal. An import with errors commits
nothing, and a reimport replaces the routes, integrations and authorizers,
so an automatic stage redeploys. ExportApi writes the deployed or live API
back as OpenAPI 3.0 in JSON or YAML, which imports again to the same
routes.

The Terraform provider updates `name`, `description` and `version` from the
body's `info` after it reimports, and its acceptance tests expect `version`
from `info.version`; the simulator sets it the same way, so a
configuration that omits `version` plans a change, as it does against AWS.

## Amazon API Gateway HTTP APIs serve their stages on `sim/gateway`

An HTTP API's `apiEndpoint` answered nothing, and its control plane stored
whatever it was sent. The `execute-api` host router now hands a request for
an HTTP API to its own pipeline on `sim/gateway`, and the control plane
checks what the vendored HTTP API pages require:

- **A stage serves a deployment, not the live API.** CreateDeployment
  freezes the API, its routes, integrations and authorizers into a
  snapshot; a stage serves the snapshot its `deploymentId` names. A stage
  with `autoDeploy` redeploys on every change to the API, so a test that
  deletes a route sees an automatic stage stop serving it while a manually
  deployed stage still does. The data plane reads only the snapshot and
  keyed lookups, never a store scan.
- **Validation follows the pages.** Route keys, authorization types against
  the authorizer's type, scopes only with JWT, integration subtypes and
  their required and allowed parameters, payload format versions, the
  parameter mapping keys and reserved headers, stage variable names and
  values, and the access log format's `$context.requestId` are all checked
  at save. Quick create builds the managed integration, `$default` route
  and `$default` stage, which the service then refuses to delete.
- **Authorizers run as the troubleshooting pages show.** A JWT authorizer
  discovers its issuer over OpenID Connect, or verifies an Amazon Cognito
  user pool's tokens directly, and checks `aud` before `client_id`; a
  Lambda authorizer is invoked as `apigateway.amazonaws.com` under the
  function's resource policy and caches by identity source; IAM
  authorization verifies the SigV4 signature and evaluates
  `execute-api:Invoke` on the route's ARN.
- **What no page fixes is filed, not guessed silently.** The reply bodies,
  timeout status, preflight details and several payload 2.0 details have no
  vendored source; BUG-4150 lists each one the simulator chose.

The Terraform provider sends `$request.method $request.path` as an HTTP
API's route selection expression, where the API Reference spells it
`${request.method} ${request.path}`; the simulator accepts both, because
refusing the provider's default broke every Terraform HTTP API.

## A list summary can require what its create leaves optional

Amazon API Gateway's `PortalProductSummary` requires `description`, which
CreatePortalProduct may omit, and ListPortalProducts had echoed the stored
product, dropping the empty member. The spec violation check caught it only
when a test that creates a product without a description happened to run
before a list on the shared simulator. The list now answers each item in
the summary shape, and a test lists such a product on its own.

## Azure API Management serves its `gatewayUrl` on `sim/gateway`

A service advertised `https://<service>.azure-api.<host>` and nothing
answered there. The gateway now serves that host through `lbplane.HostRouter`
and runs each request through the `sim/gateway` pipeline:

- **Policies are sourced page by page.** The policy reference, the policy
  expression page, the error-handling page and each implemented policy's
  page are vendored under `specs/cloud-api/azure/apim-*`, with the policies
  swagger. A document saves only when every element is a policy the
  simulator runs, with the attributes its page allows; any other policy is
  refused at PUT rather than stored and ignored, so a saved document never
  claims behaviour the gateway lacks (BUG-4148). Saving returns 201 on
  create, and GET renders either `xml` or `rawxml`.
- **Scopes compose through `<base/>`.** Global, product, API and operation
  documents run section by section, a missing section inherits its
  parent's, and the global scope defaults to `forward-request` in
  `backend`, as the policies page states. The product scope applies only to
  a product subscription's key or an open product.
- **Policy expressions run in an interpreter, not a translation.** A C#
  subset — statements, LINQ-free expressions, the `context` object and the
  .NET types the expression page lists — is parsed at save, so a document
  with a syntax error or an unsupported construct is refused then, and runs
  per request with .NET's exception names in `context.LastError`.
- **A revision suffix names the current revision.** The definition says only
  a non-current revision's identifier keeps `;rev=n`, and the azurerm
  provider creates every API as `<api>;rev=1`; the simulator had stored that
  as a second API, so its operations and policies, filed under `<api>`, hung
  off an API that did not exist. The Azure path rewrite now addresses the
  current revision, or an API not yet created, as the API itself.
- **Explicit subscription keys stay secret.** A subscription created with
  `primaryKey` or `secondaryKey` keeps them in their own store, returned by
  listSecrets and never by GET, as the service does.
- The HTTPS gateway's Caddyfile terminates `*.azure-api.azure.sockerless.localhost`
  so Terraform's run reaches the gateway at the `gateway_url` it reads.
  The gateway's own replies that no page fixes are recorded in BUG-4149.

## Google Cloud API Gateway serves its gateways on `sim/gateway`

A gateway's `defaultHostname` was `<gateway>-<location>.example` and nothing
answered there. Each gateway now takes a `<gateway>-<hash>.<region
code>.gateway.dev` host, which `lbplane.HostRouter` serves, and its requests
run the `sim/gateway` pipeline over the deployed API config:

- **The engine is ESPv2.** API Gateway runs Google's Extensible Service Proxy
  v2, so its behaviour is sourced from the ESPv2 code (vendored under
  `specs/cloud-api/gcp/espv2-*`) and `jwt_verify_lib`'s status strings, beside
  the API Gateway and Cloud Endpoints pages: the local replies' JSON shape and
  wording, the 15-second default and 600-second maximum deadline, the
  path translation rules, and how backend authentication moves the caller's
  `Authorization` to `X-Forwarded-Authorization`. `refresh-drifted-specs.sh`
  refreshes those GitHub-sourced rows and `check-spec-freshness.sh` checks
  the commit they pin.
- **Google's path templates differ from Amazon's.** `{name=**}` matches any
  number of segments, `{name=*}` one, and ESPv2 keeps slashes as sent, so
  `sim/gateway.Table` gained `KeepSlashes` and the `=*`/`=**` forms; a match
  returns its parameters both as sent and decoded, since a CONSTANT_ADDRESS
  backend receives them in the query.
- **A gateway reaches Google's workloads inside Google's network.** A backend
  on `run.app` or `cloudfunctions.net` is served through the simulator's own
  handler chain, so Cloud Run checks the ID token the gateway minted for the
  config's service account (or the Compute Engine default one) exactly as it
  checks any caller's. Pub/Sub and Cloud Tasks pushes take the same path for
  every workload host, where they used to reach only Cloud Run services.
- **A config that cannot be served fails.** The create operation ends in an
  error and the config stays `FAILED`, and a gateway refuses a config that is
  not `ACTIVE`; the wording of both is the simulator's own (BUG-4143).
- **The Terraform provider speaks v1beta.** `google-beta` calls
  `apigateway.googleapis.com/v1beta/` and sends the backend account as
  `gatewayConfig.backendConfig.googleServiceAccount`, which v1 does not
  declare, so the suite's `/v1/` override had silently dropped it. The
  simulator serves both versions over one store, each answering in its own
  types and fields, and vendors the v1beta Discovery document. Both versions
  now serve getIamPolicy on APIs and configs, which v1 had answered as a
  missing API, and API Gateway's own locations, which v1 had answered with
  Eventarc's.

## The specification refresh fits its job

The scheduled `open the bump pull request` job ran out of its fifteen minutes
before it re-vendored anything for 732 drifted rows, for three reasons:

- `sources_row` spawned an `echo | tr` pipeline per `SOURCES.md` row for every
  lookup, and the script looks each drifted row up twice, which kept the
  step silent for three and a half minutes. One `awk` pass now finds the row.
- `fetch-azure-doc.sh` cloned each MicrosoftDocs repository, blobless, to ask
  `git log` for the page's last commit, which took eighty seconds per page.
  It now asks `commits?path=…&sha=<branch>`, the query the freshness check
  compares against, and downloads the page at that commit.
- The job installed no pandoc, so every Google Cloud documentation page
  failed to convert. It now installs pandoc with jq.

## gcloud impersonates through the HTTPS gateway

gcloud 596.0.0's google-auth refuses an IAM Service Account Credentials
endpoint override that is not `https`, so every `--impersonate-service-account`
command failed against the simulator's plain-HTTP origin. The gcloud suite's
`TestMain` now runs the repository's HTTPS gateway once, shared with the
Artifact Registry Docker test, and `gcloudCLI` names its `https://localhost`
site for `iamcredentials`. gcloud's own sessions trust the gateway's root
through `core/custom_ca_certs_file`; google-auth mints an impersonated ID
token on a `requests` session of its own, which reads only
`REQUESTS_CA_BUNDLE`, so the suite sets both. `docs/iam.md` runs its
impersonation example through the same gateway.

gcloud 596.0.1's `auth login --cred-file` refuses an external-account file
whose `token_url` leaves googleapis.com unless the file names its
`universe_domain`. `gcloud iam workforce-pools create-cred-config` writes
`"universe_domain": "googleapis.com"` into every file it makes, so the
workforce login test's file now carries it too.

## Azure Monitor pages come from Microsoft Learn

Microsoft withdrew the public `MicrosoftDocs/azure-monitor-docs` mirror: its
files answer 404 at every commit, and each Learn page's
`original_content_git_url` now names the private `azure-monitor-docs-pr`.
The six Azure Monitor pages the simulator cites are vendored from
learn.microsoft.com with `fetch-azure-learn-page.sh`, pinned at the
`git_commit_id` the page serves, which is the commit the mirror pinned.

`MicrosoftDocs/azure-compute-docs` went the same way, and its two IMDS pages
(instance metadata and Linux Scheduled Events) moved to Learn too. Learn's
Scheduled Events page had moved on to a later commit that adds the preview
`SpotRebalanceRecommendation` event, which the simulator does not issue
(BUG-4146); the event types, notice periods and version gates it implements
are unchanged.

## A restored node agent image loads behind the base images

The `sim (azure sdk web-microvm)` job timed out after three minutes in a
foreground `docker load` of the 32 MB node agent image: the base images were
still loading in the background, and the engine serves one load at a time.
`scripts/ci-engine-image.sh node-agent-image start <tarball>` now loads the
restored image in its background job, after the base-image lock, before the
build that finds it by its tag, so no foreground step waits on the engine.

## Amazon API Gateway REST APIs serve their stages on `sim/gateway`

The three clouds' API gateways share one mechanism, so it lives in
`sim/gateway`: a route table over `{name}`, `{name+}` and `{*name}` path
templates that prefers a literal segment to a parameter and a parameter to a
greedy capture, and an exact method to `ANY`; a pipeline of authorize,
request, backend and response hooks over each cloud's own execution type, each
stage timed by a trace; refusals that carry a gateway response kind and
status; and HTTP backend calls that report a timeout apart from a failure.
Each cloud keeps its vocabulary in its hooks. Amazon API Gateway's
transformation language needed two more libraries: `sim/velocity`, an
Apache Velocity 1.7 engine whose values behave as Java's (string `+`
concatenates, `#set` of a null leaves the target alone, macro arguments
pass by name, macros nest at most 20 deep), and `sim/jsonpath`, Goessner's
JSONPath over objects that keep their member order, so `$input.json` writes
a payload back as it arrived.

A deployment freezes the API, resource IDs included, and a stage serves that
snapshot; TestInvokeMethod runs the same pipeline over the API as defined
now, on `test-invoke-stage`, skipping the method's authorization as the
console's test does. API Gateway invokes a Lambda function, an authorizer's
included, as `apigateway.amazonaws.com` with the method's `execute-api`
ARN as the source, so the function's resource-based policy decides; an
integration's `credentials` role or the caller's own identity
(`arn:aws:iam::*:user/*`) replaces that. A usage plan meters each request
an API key makes, per UTC day, and GetUsage and the quota read those counts;
UpdateUsage's granted remainder replaces what the key had used that day.
Throttles are token buckets holding the burst limit and refilling at the rate
limit. The data plane's tests call the API's own
`<api-id>.execute-api.<region>.amazonaws.com` host: the SDK suite resolves it
to the simulator and the CLI and Terraform suites reach it through the
simulator as their proxy, the one coordinate that differs.

## The Dedicated Host capacity test runs alone

`TestEC2_DedicatedHostCapacitySDK` launches an `m5.large` onto a Dedicated
Host, and every instance, a host's included, runs on the one engine and
needs its type's memory free there. Beside the parallel Amazon EC2 and Auto
Scaling SDK tests on a 15 GB host, their instances left no room for its 8 GiB
and the launch failed with `InsufficientInstanceCapacity`. The test is listed
in `simulator-aws/sdk-tests/serial-tests.txt`, so Go runs it before any
parallel test starts.

## A runtime package's publication time may drift between CDN edges

Alpine's CDN edges answer one file's `Last-Modified` up to a minute apart:
`musl-1.2.6-r7` read 08:05:11 from most edges and 08:06:10 from one shield
path, with identical bytes, and an exact comparison with the manifest failed
CI's runtime package check on one request in twelve.
`scripts/install-runtime-packages.sh` holds the live time within one
quarantine period of the recorded one and holds both to the 24-hour
quarantine; the checksum fixes the bytes. `scripts/test-runtime-packages.sh`
installs a manifest whose time is a minute off and still refuses a forged one.

## Performance Insights stamps a sample with the engine's clock

Each sampling query's first column is the engine's own clock at the moment
it read its sessions (`clock_timestamp()` on PostgreSQL, `SYSDATE(6)` on
MySQL and MariaDB), and `piEngineSample` stamps the sample with it. A stamp
taken when the sampler's tick fired put a sample seconds early whenever
`docker exec` or the client was slow to start, or an automated backup had
paused the engine for a full-copy capture: load landed in the window before
the one it belonged to, and an analysis report compared the wrong windows.

## Fast snapshot restore stages the snapshot and spends credits

EnableFastSnapshotRestores answers `enabling` and optimizes behind the
request: once the snapshot's capture completes (`ec2SnapshotCaptures`
announces it), the restore reports `optimizing`, copies the snapshot's data
into a staged copy for that Availability Zone, and reports `enabled` when
the copy is in place, or `disabling` and then `disabled` if it fails.
DisableFastSnapshotRestores removes the staged copy before reporting
`disabled`. DescribeFastSnapshotRestores only reads, and reports
`optimizingTime`. Each restore keeps the volume creation credit bucket
ebs-fsr-volume-creation-credits defines: it starts empty, fills at
MIN(10, 1024 ÷ size GiB) credits an hour, and holds at most
MAX(1, that rate). CreateVolume from the snapshot in an enabled zone with a
credit takes one, hydrates from the staged copy, and DescribeVolumes reports
the volume `fastRestored`. A unit test moves `ec2FSRNow` to fill the bucket.

## A root volume replacement reboots the instance onto a new disk

CreateReplaceRootVolumeTask resolves its source, then reboots the running
instance onto a new root disk in the background (`ec2_replace_root_volume.go`):
the task reports pending, then in-progress while the machine's disk is
discarded and a fresh one boots, then succeeded. The launch state boots the
AMI or captured image the current root came from, an AMI boots that AMI and
becomes the instance's `ImageId` (and so its instance metadata), and a
snapshot or volume boots the root filesystem a `CreateImage` capture of the
instance's root volume holds. The instance keeps its network interface and
address. The replacement gets a new volume ID, which DescribeInstances
reports in the block device mapping; the replaced volume stays detached
unless DeleteReplacedRootVolume deletes it, and its snapshots can restore the
root again. A source that holds no root filesystem fails the task, which
reboots the instance on its original volume, as ec2-replace-root describes.
DescribeReplaceRootVolumeTasks only reads, and filters by `instance-id`.

The Auto Scaling unit fixtures register the AMIs they launch, since
RunInstances refuses an AMI that does not exist.

## EC2 fleets launch through RunInstances

EC2 Fleet, Spot Fleet, RequestSpotInstances and RunScheduledInstances launch
each instance as a RunInstances request built from the configuration they
name (`ec2LaunchOne` in `ec2_fleet_launch.go`), so a fleet instance boots the
same machine, is refused for the same reasons and claims the same capacity as
any other. Before, they recorded instances that ran nothing, with the made-up
AMI `ami-12345678`, the state `running` from the start and the first
configuration's instance type.

A fleet reads every launch template configuration and override (or Spot Fleet
launch specification) as a pool, one per subnet in a comma-separated list, and
fills its On-Demand and Spot targets by weighted capacity, trying the pools by
priority and then in request order and moving past a pool RunInstances
refuses. An instant fleet returns the launches and the refusals in
`fleetInstanceSet` and `errorSet`; DescribeFleets and DescribeSpotFleetRequests
echo the configurations and compute the fulfilled capacity from the instances
still pending or running. ModifyFleet and ModifySpotFleetRequest, for
`maintain` fleets only, launch on a raised target and terminate the excess on a
lowered one unless the policy says not to. The history records each state
change, launch, termination and refusal when it happens, under the EC2 Fleet
event type names (`instance-change`, `fleet-change`, `service-error`) or the
Spot Fleet ones, and honours `StartTime`. DeleteFleets and CancelSpotFleetRequests with
`TerminateInstances` terminate the instances as TerminateInstances does,
releasing their network interfaces and delete-on-termination volumes, and the
fleet moves on from `deleted-terminating` or `cancelled_terminating` to
`deleted` or `cancelled` when its last instance has terminated.
RequestSpotInstances launches a Spot
Instance per request and leaves a request `open` with `capacity-not-available`
when capacity runs out; RunScheduledInstances launches the schedule's
instance type in its Availability Zone.

RunInstances now refuses a launch template that does not exist or a version it
does not have, as DescribeLaunchTemplateVersions does, where it had launched
without the template. DescribeInstances filters by `spot-instance-request-id`
and `instance-lifecycle`, and its `availability-zone` filter compares the
instance's zone rather than the Region's first.

## Amazon EC2 boots by the AMI's boot mode and the instance type

An instance's boot mode, its NitroTPM and its UEFI variable store come from
the AMI and the instance type, as the vendored boot-mode, Nitro System and
NitroTPM pages decide them. `scripts/gen-aws-ec2-platform.go` reads those
pages into `ec2_platform_vendored.json`: the families built on the Nitro
System, the UEFI exceptions (bare metal, DL1, G4ad, P4, the U-*tb1 sizes and
VT1) and the NitroTPM families. RunInstances resolves the AMI's boot mode
parameter against the type (Graviton boots UEFI only, a Xen type Legacy BIOS
only, `uefi-preferred` takes UEFI where the type offers it) and refuses with
`UnsupportedOperation` what the type cannot boot; ModifyInstanceAttribute
applies the same rule to a stopped instance's new type. DescribeInstances
reports `bootMode`, `currentInstanceBootMode` and `tpmSupport`.

RegisterImage keeps `TpmSupport`, `UefiData`, `SriovNetSupport`, `KernelId`
and `RamdiskId`, which it had dropped, and DescribeImages and
DescribeImageAttribute report them from the AMI; DescribeImageAttribute had
answered `uefi` for every boot mode, `simple` for every `sriovNetSupport` and
nothing from the published AMIs. A NitroTPM instance holds an RSA-2048 and an
ECC P-384 endorsement key generated at launch. GetInstanceTpmEkPub returns
either as a PKIX key or as the TPMT_PUBLIC the documented `tpmt` example
decodes to (TCG EK template L-1 for RSA), and refuses an instance without a
NitroTPM with `InstanceTpmEkPubNotFound`. A UEFI instance's variable store
starts as the AMI's `UefiData`, persists across stop/start and passes to an
AMI CreateImage captures. GetConsoleScreenshot draws the console's last 25
rows into a JPG under 100 KB, where it had returned a fixed 1x1 PNG.

## jsdom answers media queries

jsdom 31.1 implements `window.matchMedia`, and like a browser whose user chose
no scheme, it prefers light. The console test setup had installed a
`matchMedia` that answered every query false, only where the window lacked
one, so it stopped installing. The theme hook then resolved light on first
mount, and its tests, which had asserted the dark fallback, failed. The tests
assert the preference jsdom reports, and the dead polyfill is gone. A test
that depends on what the environment expresses states that expression rather
than inheriting it from a shim.

## The AWS Terraform suite passes its endpoint through the environment

Every AWS Terraform command cost a near-constant 7 to 13 seconds whatever the
configuration held, and the `tf (aws IAM multi-account)` shard ran past its
fifteen-minute ceiling. The simulator answered each request in under a
millisecond; the time was CPU in the provider. hashicorp/aws 6.75.0 declares
`endpoints` as a set-nested block of 329 attributes, and
terraform-plugin-framework renders each attribute's path for logging while it
validates the provider configuration. A set element's path step renders the
whole element, and `ObjectValue.String` copies the attribute map once per
key, so each validation costs about two seconds, in every provider process,
however few services the block names: a `plan` paid it twice and an `apply`
three times. The configurations now carry no `endpoints` block and no
`endpoint` variable; `tfsim` and the root suite set `AWS_ENDPOINT_URL`, which
the provider reads as the AWS CLI does. A configuration is now the one a
real-cloud user applies, and `plan` dropped from about 8 to about 4 seconds.
A per-service `s3` endpoint had also kept the provider on S3's own tagging
API; without it, a configuration that requests its account ID reads a
bucket's tags through Amazon S3 Control as it does on AWS, so the AWS Glue
crawler fixture routes host-prefixed requests as the S3 Control fixtures do.
The Google Cloud and Azure providers take endpoints as plain attributes and
keep `TF_VAR_endpoint`.

## CloudWatch periods run from the query's start

GetMetricData, GetMetricStatistics and Metrics Insights grouped datapoints
into periods aligned to the Unix epoch, and an alarm's sliding window
counted the period in progress from its epoch boundary. The GetMetricData
reference's examples return timestamps StartTime, StartTime+Period and
onward. `cloudwatch-alarm-evaluation` evaluates an alarm of a minute or longer
at the end of every minute on the data up to that minute's end, and one of 10,
20 or 30 seconds every 10 seconds; `cloudwatch-alarm-evaluation-window` slides
the window with each evaluation: 13:07–14:07, then 13:08–14:08. `cwPeriodOf`
starts every period at the query's rounded start, `cwLatestEvaluation` ends a
sliding window at the alarm's latest evaluation, and the Application Auto
Scaling step reader takes the same window. Standard-resolution datapoints sit
on their minute, so a datapoint in the minute in progress counts once that
minute ends. A metric math alarm's wall clock window queries its series from
the start of the oldest local period, so time zones off whole hours and weekly
periods read the span the zone sets. A daylight saving change makes a local
day or week an hour shorter or longer and moves each later one an hour off the
series' grid; the alarm reads each such slot on its own, over its own length,
so a 23-hour day ends at local midnight. Anomaly detection trains from the hour,
so the model's periods still fall on clock boundaries.
terraform-provider-aws's `evaluation_window` takes only `wall_clock_window`,
so its sliding alarm leaves the block out, which slides by default.

## CloudWatch metric widget images round their start as GetMetricData does

`GetMetricWidgetImage` read its data from the unrounded start of the graph,
so its period buckets began at whatever second the request arrived. Whether
the minute still being aggregated was held back without `liveData` then
depended on the wall clock. The graph reads its data through GetMetricData,
so the image now rounds the start the same way, by the shortest period of its
metrics, and a period appears a minute after it ends whenever the image is drawn.

## AWS CloudTrail records carry the call's parameters

A CloudTrail record of an API call named its event, caller and resources, but
not what the call asked for or got back. A call over awsJson1_0 or awsJson1_1
now records its request body as `requestParameters` and, when it succeeds,
its response body as `responseElements`, which the cloudtrail-log-file-examples
records carry. Member names take a lowercase first letter. Map keys and
documents pass through verbatim, because they are data rather than member names.
A member the Smithy model marks `@sensitive` arrives as `****`, the mask the
organizations-cloudtrail page shows. A timestamp is written `Sep 16, 2020 9:20:50 PM`,
as that page's CreateAccount record writes `requestedTimestamp`. `scripts/gen-aws-cloudtrail-elements.go`
reads the vendored models and writes the paths of every operation's sensitive
members, maps, documents and timestamps into `cloudtrail_elements_gen.go`. The
spec-derived freshness test regenerates the file and compares the result
against the checked-in copy.

A call over awsQuery, such as IAM's and AWS STS's, records the same fields.
The generator also writes each awsQuery model's operation shapes, keyed by the
`Version` the request carries. The recorder reads the form's
`Member.member.N` and `Member.entry.N.key` keys and the members of the
response's `<Operation>Result` element. IAM's CreateUser then records
`userName` and the created `user`, and AddUserToGroup records its two names
with null `responseElements`, as cloudtrail-log-file-examples shows. The
vendored cloudtrail-event-reference-record-contents page fixes two more rules,
which the recorder applies to every protocol: a read-only call's
`responseElements` is null, and a field past 100 KB is omitted.

A restJson1 call to AWS Lambda or Amazon EFS records the same fields, which
lambda-logging-using-cloudtrail and efs-logging-using-cloudtrail show: the
members travelling in the path, the query string and the headers sit beside
the body's, so DeleteFunction records `functionName` and EFS's TagResource its
`resourceId` with the tags. The generator writes each operation's URI pattern
and member bindings for those two models; the recorder matches the request's
escaped path against the pattern, so it reads the labels without the
simulator's route names. The examples' `aWSServiceName` confirms that a name
starting with an acronym loses only its first capital. AWS Lambda's records
leave out `Environment` and `ZipFile` and use the versioned event names its
page lists (`CreateFunction20150331`, `TagResource20170331v2`), while IAM
actions, usage metrics and the conformance gate keep the operation names. The
records of the other REST services keep no parameters: API Gateway's example
records a `template` member its model lacks, so its spelling departs from the
model, and no vendored page shows the others'.

Amazon Route 53's restXml calls record the same way, as
route53-logging-using-cloudtrail shows: ChangeResourceRecordSets records the
`hostedZoneId` label beside the `changeBatch` body, a wrapped XML list
(`<Changes><Change>`) as an array, `TTL` as `tTL`, and CreateHostedZone's
`Location` header as `location` in `responseElements`. The generator writes a
restXml model's structure shapes in the awsQuery shape table's form, so the
recorder reads the request's and the response's root element with the reader
that reads an awsQuery result; it refuses a model that flattens a list or
binds an XML attribute, neither of which Route 53 or Amazon CloudFront does.
Amazon CloudFront's records, as cloudfront-logging-using-cloudtrail shows them,
put an XML payload under its member's name (`distributionConfig`,
`distribution`), keep a wrapped list beside its `quantity`, spell `ARN` and
`ETag` `aRN` and `eTag`, and hide a sensitive value such as a distribution's
comment as `HIDDEN_DUE_TO_SECURITY_REASONS` rather than `****`.

The recorder writes a call IAM refused on any front end under its `errorCode`
with null parameters, as the AccessDenied record of
lambda-logging-using-cloudtrail does.

## Amazon EC2 IPAM pools take their CIDRs from their source

`ProvisionIpamPoolCidr` with only `NetmaskLength` recorded a CIDR with no
address in it. It now follows the vendored sequential Elastic IP address
tutorial and the Smithy model, which says the provisioning process fills the
CIDR in. The call answers `pending-provision` without a CIDR, and
`GetIpamPoolCidrs` shows the provisioned block. A public IPv4 pool whose
`PublicIpSource` is `amazon` takes a block aligned on its size from the
simulator's AWS public range. `sim/ipam`'s `ReserveBlock` leases every address
of the block, so Amazon's own pool lends none of them again, and a persistent
simulator leases them again on restart. A pool with a source pool takes its
CIDR, by netmask or by `Cidr`, as an allocation of resource type `ipam-pool`
in the source. A CIDR the source cannot give ends in `failed-provision` with
the `cidr-not-available` failure reason. Deprovisioning the CIDR, or deleting
its pool, gives the space back. The failure reason now goes on the wire as the
model's `code` and `message` structure, and `GetIpamPoolCidrs` honours the
`ipam-pool-cidr-id` filter the Terraform provider looks CIDRs up by.

## Reachability Analyzer traces the reply and honours its filters

An analysis that found a path reported only its forward components and
ignored `FilterInArns` and `FilterOutArns`. The analyzer now retraces the
forward hops from the destination back to the source and reports them as
`ReturnPathComponents`. Security groups are stateful and admit the reply
without a rule; network ACLs are stateless, so each subnet the reply crosses
must admit it, and the route table at the destination must route it back
along the way it came, through the same VPC peering connection or the
local route. A network ACL that refuses the reply blocks the path with
`SUBNET_ACL_RESTRICTION`. A path that misses a resource `FilterInArns` names,
or crosses one `FilterOutArns` names, is not found. The analysis stores and
echoes its filters and `AdditionalAccounts`. The vendored how-it-works page
describes the filters and the path components.

## Amazon EC2 IPv6 BYOIP ranges become IPv6 pools

`ProvisionByoipCidr` made a public IPv4 pool for an IPv4 range and nothing for
an IPv6 one, so `DescribeIpv6Pools` always answered empty and `CreateVpc` and
`AssociateVpcCidrBlock` ignored `Ipv6Pool`. An IPv6 range now becomes an IPv6
pool carrying the request's `PoolTagSpecifications`, and its ID travels in the
`ByoipCidr`'s `StatusMessage`, which the Smithy model documents as holding the
pool ID on success. A VPC request that names the pool takes the block it names
when that block lies in the pool and no other VPC holds it, or else the
pool's first free /56, the size Amazon gives a VPC from its own range; the
handlers settle the block before they write anything. `GetAssociatedIpv6PoolCidrs`
lists the blocks VPCs hold, and disassociating a block or deleting its VPC
returns it. Provisioning refuses a range more specific than the vendored
onboarding page allows: /24 for IPv4, /48 for IPv6 and /56 for IPv6 that is
not publicly advertisable.

## Compute Engine disk types carry their sizes, and zones their processors

The zonal and regional disk type catalogues held `pd-standard`, `pd-balanced`
and `pd-ssd` alone, each with a 100 GB default and no `validDiskSize`, a disk
of any size was created, and every zone reported `Intel Skylake` as its only
processor. `computeDiskTypes` now holds every type the vendored Persistent
Disk, Hyperdisk and Local SSD pages list, with each one's minimum (zonal and
regional), maximum and default size. The catalogues publish each type where it
exists — `pd-extreme` and the zonal Hyperdisk types in zones, `hyperdisk-balanced-high-availability`
in regions, `local-ssd` in zones — with its default and its range spelled as
the API's own `"10GB-10TB"` example spells it. `disks.insert` and
`regionDisks.insert` size a disk as asked, as its image or snapshot, or as its
type's default, and refuse a size outside the type's range, a size below the
source's, an unknown type and a Local SSD, which an instance gets only when it
is created. An instance's `initializeParams` disk takes the type its machine
series defaults to and 500 GB when blank, as `AttachedDiskInitializeParams`
documents. `scripts/gen-gcp-compute-zones.go` reads each zone's processors from
the regions and zones page and spells them with the specify-min-cpu-platform
page's syntax table, so `availableCpuPlatforms` differs zone by zone. The
vendored CPU platforms page maps each machine series to its processors: a zone
offers a machine type in `machineTypes.get`, `list` and `aggregatedList` only
where it carries one of them, `instances.insert` and `setMachineType` refuse a
type the zone does not offer, and an instance that names no minimum runs on the
newest processor of its series the zone carries (N2 types of 96 vCPUs or more
on Intel Ice Lake alone).

The dependency freshness check asked the Terraform registry about a provider
once per file that pins it; during a registry outage it spent its fifteen
minutes retrying the same provider and was cancelled. A provider whose three
attempts failed now fails at once for every later file. The registry's v1
provider documents then answered 502 to every request while its v2 API kept
answering, so the check reads each provider's versions and their
`published-at` times from `/v2/providers/<namespace>/<type>?include=provider-versions`,
one document per provider, and fetches it again only when a version it lists
carries no publication time yet.

## AWS Glue job runs survive a persistent restart, and adopted logs resume

A job run that was running when a persistent simulator restarted stayed
`RUNNING`: nothing adopted its environment, so neither BatchStopJobRun nor its
timeout ended it and its workflow run never completed. The restarted
simulator now finds each running run's environment by its label and adopts
it, counting the timeout from the run's start; a run whose environment never
started starts it. Each run keeps its script in a directory named after the
run, so the simulator that adopts it removes the directory when it ends.

Adopting a container replays its whole log, so an Amazon ECS task, an AWS
Batch job or an AWS Glue run adopted across a restart wrote every line it had
printed before the restart into its CloudWatch Logs stream a second time.
`cwResumeFilter` reads the stream's last write time and passes on only the
lines after it. The AWS SDK for Go test restarts the simulator while a Python
shell run sleeps between two lines and sees the run succeed with each line
once.

## A Redis node's readiness PING takes the command deadline

Once a Redis node logged that it accepts connections, `sim/cacheengine`
confirmed it with one AUTH and PING under a half-second deadline and dropped
the error. On a loaded CI runner the exchange outlasted that deadline, and
`az redis create` failed with an engine that was up. The PING now runs under
the command deadline, which bounds only a broken node, and the refusal
carries the dial or reply error.

## Amazon API Gateway keeps a model a method still names

DeleteModel removed a model that a method request's `requestModels` or a
method response's `responseModels` still named, so the method pointed at
nothing. It now answers the ConflictException the Smithy model lists for the
operation until the reference goes, naming the method that holds it. The
`api-gateway-stage` Terraform stack names its model from a method response,
so `terraform destroy` removes the method response before the model.

## Terraform installs cached providers from a filesystem mirror

The `install-terraform` action restored the providers into Terraform's plugin
cache, but `terraform init` still asked registry.terraform.io for each
provider's version list before it read the cache, so a registry timeout failed
Terraform shards whose providers sat on disk. `scripts/terraform-provider-mirror.sh`
reads every pinned `required_providers` entry in the repository's `.tf`
files, hard-links each provider whose pinned version the cache holds into a
filesystem mirror beside it, and writes the CLI configuration the action
exports as `TF_CLI_CONFIG_FILE`: the mirror serves those providers and the
direct installation method excludes them. A provider bump the cache lacks, or
a version constraint that is not one release, installs from the registry and
lands in the plugin cache for the next run. The mirror is a separate
directory because Terraform's plugin cache must not also be a filesystem
mirror.

## AWS Glue conditional triggers follow only trigger-started runs

A CONDITIONAL trigger fired when any watched job run or crawl ended,
including one StartJobRun or StartCrawler began. The vendored
`glue-about-triggers` page says AWS Glue starts dependent jobs and crawlers
only when the job or crawler that completes was started by a trigger, so
that every chain descends from a scheduled or on-demand trigger. A crawl now
records the trigger that started it, as a job run already did, and a run or
crawl no trigger started fires no conditional trigger. The AWS SDK for Go
test sees a crawl StartCrawler began leave the watching trigger's crawler
idle, and the same crawl started through an ON_DEMAND trigger start it.

## Amazon API Gateway documentation import and export

ImportDocumentationParts read its request as a JSON object with `body` and
`mode` members, where the Smithy model sends the OpenAPI document as the raw
payload and `mode` in the query string, and stored the whole document as one
API-level part. `apigateway_documentation.go` now reads the parts from the
document's `x-amazon-apigateway-documentation` object, as the vendored import
page and extension page give it. Merge mode adds new parts and lays an
imported part's attributes over the part already at its location; overwrite
mode replaces the collection. Each location is checked against the fields its
type takes and filled with the defaults the vendored representation page
lists: path `/`, method and status code `*`. ImportRestApi and PutRestApi
import the same object unless `ignore=documentation`, and a failed import
restores the parts. CreateDocumentationPart refuses a second part at one
location with ConflictException. CreateDocumentationVersion snapshots the
parts, refuses a taken version and associates a named stage with it, and
GetExport writes the stage's version back under
`x-amazon-apigateway-documentation`. The AWS SDK for Go, AWS CLI and Terraform
tests import, version and export documentation.

## Amazon CloudFront lists page through Marker and MaxItems

The lists of streaming distributions, key value stores, invalidations,
distribution tenants and their invalidations, connection groups, trust stores,
connection functions, VPC origins, Anycast IP lists, real-time log
configurations and conflicting aliases, and every `ListDistributionsBy…`
projection, answered every item at once and ignored `Marker` and `MaxItems`.
Each now reads the page from the query string or, for the operations whose
Smithy model puts it in the request body, from the body, sorts by the
resource's identifier, and answers `Marker`, `NextMarker`, `IsTruncated` and
`MaxItems` as its output shape names them. `ListDistributionTenants` and
`ListConnectionGroups` apply their `AssociationFilter`. A `MaxItems` below 1 is
refused with `InvalidArgument`. Three list handlers had discarded a request
body that failed to decode and listed everything; `cfDecodeListRequest`
answers `MalformedXML` instead. The AWS SDK for Go and the AWS CLI tests walk
the lists one item a page, the CLI through its own paginator for the lists it
paginates.

## Amazon CloudFront distributions refuse references to missing resources

CreateDistribution and UpdateDistribution stored a cache behavior whose origin,
cache policy, origin request policy, response headers policy, field-level
encryption configuration, real-time log configuration or trusted key group did
not exist, an origin whose origin access identity or origin access control did
not exist, and a continuous deployment policy that did not exist.
`cfDanglingReference` in `cloudfront_references.go` checks every reference
before either operation stores the configuration. It refuses a missing one with
the error the Smithy model lists on both operations, and with the HTTP status
and documentation text the model gives. A behavior's target can name an origin
or an origin group, and an origin group's members must name origins. The tests
that had named made-up policy and key group IDs now name the AWS managed
policies and a key group they create.

## Amazon CloudFront serves the AWS managed policies

`GetCachePolicy` on a managed policy ID such as
`658327ea-f89d-4fab-a63d-7e88639e58f6` answered NoSuchCachePolicy, and
`Type=managed` listed nothing. So a distribution or a Terraform
`aws_cloudfront_cache_policy` data source naming a managed policy could not
resolve it. `cloudfront_managed_policies.go` holds the managed cache, origin
request and response headers policies of the vendored
`cloudfront-managed-*-policies` pages, under the IDs and settings they
publish. They use the `Managed-` names that the vendored Terraform data source
pages give. The simulator stores them alongside the account's own policies
with a managed flag, so Get, Get…Config and the list operations serve them,
and the `Type` filter separates the two. Update and Delete refuse a managed
policy with the model's IllegalUpdate and IllegalDelete.

## AWS Glue crawlers crawl Amazon S3 and write the Data Catalog

StartCrawler moved a crawler to `RUNNING` and nothing moved it on: no target
was read, no table written, `LastCrawl` never set and a schedule never fired.
`glue_crawl.go` runs each crawl in the background as the crawler's role, the
way the vendored `glue-add-crawler`, `glue-crawler-configuration` and
`glue-crawler-schema-changes-prevent` pages describe. The crawl lists and
samples the S3 targets through ListObjectsV2 and GetObject and honours
exclusion globs and `SampleSize`. It classifies each file with the built-in
JSON and CSV classifiers in `glue_crawl_classify.go`, which detect gzip and
bzip2 and use the CSV header heuristic the `glue-add-classifier` page gives.
`glue_crawl_group.go` groups files into tables and partitions: `k=v` folders
name partition keys, unlike schemas split into one table per folder unless
`CombineCompatibleSchemas`, and `TableLevelConfiguration` counts the bucket as
level 1.

The crawl writes through AWS Glue's own GetTable, CreateTable, UpdateTable,
BatchCreatePartition and DeleteTable as the role. So the role's IAM policy
decides what reaches the catalog, as it does in AWS. It honours the
`SchemaChangePolicy`, `MergeNewColumns`, `InheritFromTable`,
`TableThreshold` and `CRAWL_NEW_FOLDERS_ONLY`, which only takes `LOG` update
and delete behaviors. It writes its log to `/aws-glue/crawlers` in a stream
named after the crawler. StopCrawler moves a crawl through `STOPPING` to a
`CANCELLED` `LastCrawl`. Schedules fire on a cron ticker.

ListCrawls answers each crawl with its filters, and GetCrawlerMetrics answers
from the finished crawls. A crawl's end fires `CONDITIONAL` triggers that watch
`CrawlerName`/`CrawlState` and completes the workflow-run nodes that wait on
it. A crawl that is running when a persistent simulator restarts starts again.

Existing tests asserted that a started crawler stays `RUNNING`. They now wait
for the crawl's end by polling GetCrawler, the only view of a crawl that AWS
Glue offers.

## Amazon CloudWatch alarms honour warm-up, wall clock windows and low sample counts

PutMetricAlarm dropped `EvaluateLowSampleCountPercentile`, `EvaluationWindow`
and `WarmUpConfiguration`, so DescribeAlarms returned none of them and
Terraform's `evaluate_low_sample_count_percentiles`, `evaluation_window` and
`warm_up_configuration` drifted. `cloudwatch_alarm_settings.go` follows the
pages vendored as `cloudwatch-alarm-warm-up`,
`cloudwatch-alarm-evaluation-window` and
`cloudwatch-percentiles-with-low-samples`. A wall clock window takes a period
of a minute, five minutes, an hour, a day or a week, and a time zone that is an
IANA name or an offset on the five-minute grid. It evaluates only completed
periods aligned to that zone: a day starts at local midnight and a week at
Monday 00:00. An alarm that ignores low sample counts keeps its state while a
period holds fewer samples than the percentile needs: 10/(1-p) above the
median, 10/p below it. A new alarm with a warm-up stays in INSUFFICIENT_DATA
with `EvaluationState` `IN_WARM_UP`. It ends the warm-up once the window has
filled, or after the whole duration when
`OnlyStartEvaluatingAfterWarmUpPeriodEnds` is true. An update never starts a
warm-up. DescribeAlarms returns the settings, the metric's `Unit` and
`AlarmConfigurationUpdatedTimestamp`. It reports the times the alarm stored for
`StateUpdatedTimestamp` and `StateTransitionedTimestamp`, not the time of the
read. terraform-provider-aws sends no evaluation window for a
`wall_clock_window` block without a `timezone`. Log alarms take the same
warm-up, as the page says they do: PutLogAlarm stores `WarmUpConfiguration`,
the alarm holds INSUFFICIENT_DATA with `IN_WARM_UP` until its newest query
returns a result and its log groups hold events from its oldest window on, and
DescribeAlarms reports the times a log alarm stored for its state. BUG-4101
keeps PromQL alarms and evaluation intervals.

## The Amazon SNS delivery status Terraform shard splits in two

The `tf (aws Amazon SNS delivery status)` job ran eight Terraform packages and
outgrew the fifteen-minute job ceiling on a slow runner. `iam-multi-account`,
`acm-certificate-tags` and `ec2-tags` run in their own `tf (aws IAM
multi-account)` job.

## Compute Engine zones and regions come from the published catalogue

`scripts/gen-gcp-compute-zones.go` compiles the zones of the vendored regions
and zones page into `simulator-gcp/compute_zones_vendored.json`, and every
zone and region read serves that one catalogue: `zones.get` and
`regions.get` answer 404 for a name outside it, each region lists its own
zones, and the zone, region and zonal catalogue lists and aggregated lists
cover the same zones. The catalogue lists honour `filter` and `orderBy`, so
the Google provider's `google_compute_zones` data source reads a region's
zones.

## Amazon API Gateway REST lists page and model references resolve

Every REST API list that takes `position` and `limit` pages on them: 25 items
unless the caller asks for more, at most 500, with `position` naming where
the next page starts and BadRequestException for a position the service never
issued. GetApiKeys filters on the name prefix and customer and leaves out key
values unless `includeValues` is set, as GetApiKey does without
`includeValue`; GetUsagePlans filters on `keyId` and GetUsagePlanKeys on the
name prefix. CreateRestApi gives each new API the default `Empty` and `Error`
models the GetModels reference shows, CreateModel refuses a name the API
already uses, and PutMethod, PutMethodResponse and UpdateMethodResponse refuse
a request or response model the API does not define.

## Amazon API Gateway deployments freeze the API they deploy

CreateDeployment snapshots the API's methods, integrations, models,
authorizers, request validators and gateway responses, and refuses an API
without methods or a method without an integration, as the service does.
GetDeployment answers `embed=apisummary` from the snapshot, and DeleteDeployment
and DeleteRestApi drop it. GetExport writes the stage's snapshot, not the API
as it stands now, as OpenAPI 3.0 or Swagger 2.0 in JSON or YAML per `Accept`,
with operation IDs, parameters, request and response models, security schemes
and the `integrations`, `authorizers` and `apigateway` extensions the request
names, and a `Content-Disposition` naming the file. A stage without a
deployment snapshot answers NotFoundException. The AWS SDK for Go always sends
`Accept: application/json`, so the CLI test covers the YAML export.

## Amazon API Gateway imports OpenAPI documents whole

ImportRestApi and PutRestApi read OpenAPI 2.0 and 3.0 in JSON or YAML and
refuse a document that does not parse or declares neither version. They
build the resource tree one path segment at a time and apply what the API
Gateway extensions to OpenAPI describe: the API key source, binary media
types, minimum compression size, policy and endpoint configuration; models
from `definitions` or `components.schemas`, their local references pointing
at the API's model URLs; request validators, the document's default and each
operation's own; authorizers from security schemes; gateway responses; and
for each operation its parameters, request and response models, security
requirement, method responses, `x-amazon-apigateway-integration` and its
responses. `basepath` ignores, prepends or splits the document's base path,
`endpointConfigurationTypes` picks the endpoint type, `mode` merges or
overwrites, and `failonwarnings` turns warnings into a refusal; otherwise
they come back in `warnings`. An import that hits an error refuses the whole
document with BadRequestException and leaves the API as it was.

## Amazon API Gateway methods and integrations keep every member

PutMethod stores `authorizerId`, `requestValidatorId`, `operationName` and
`authorizationScopes`, refuses an authorization type the service lacks, an
authorizer that is missing or of the wrong kind, scopes on anything but a
Cognito user pool authorizer, a missing request validator and a method that
already exists. PutIntegration stores the connection, credentials, cache key
parameters, TLS configuration, response transfer mode and integration
target, fills the documented defaults (an `INTERNET` connection,
`WHEN_NO_MATCH` pass-through, a 29-second timeout and the resource ID as cache
namespace), refuses an HTTP or AWS integration without its HTTP method, a
timeout outside 50 ms to 29 s on an edge-optimized API and a cache key the
method does not declare, and drops the old integration's responses.
GetMethod and GetIntegration answer with their method and integration
responses, GetResources and GetResource with `resourceMethods`, whole under
`embed=methods`. UpdateMethod, UpdateIntegration, UpdateMethodResponse,
UpdateIntegrationResponse and UpdateAuthorizer apply each path and `op` of
the patch-operations table and refuse the rest; the last two had not been
served at all. DeleteResource removes the resources beneath it, and
DeleteMethod and DeleteIntegration their responses.

## Amazon API Gateway REST APIs keep every member

CreateRestApi stores `version`, `binaryMediaTypes`, `minimumCompressionSize`,
`apiKeySource`, `endpointConfiguration`, `policy`,
`disableExecuteApiEndpoint`, `securityPolicy` and `endpointAccessMode`, and
fills what API Gateway defaults: a `HEADER` API key source and an
edge-optimized endpoint, IPv4 for a public endpoint and dualstack, the only
type a private API takes. `cloneFrom` copies the source API's resource tree
under new resource IDs with its methods, integrations, responses, models,
request validators, authorizers and gateway responses. UpdateRestApi applies
each path and `op` the Developer Guide's patch-operations table admits, and
refuses every other with BadRequestException. DeleteRestApi drops everything
keyed under the API, where it had left method and integration responses,
models, validators, authorizers, gateway responses and documentation behind.

## Amazon CloudFront refuses to delete what is in use, and its lists page

Deleting a cache, origin request or response headers policy, an origin access
identity or control, a key group, a public key, a continuous deployment policy
or a field-level encryption configuration or profile that something still
references answers the model's 409 (CachePolicyInUse, PublicKeyInUse,
ResourceInUse for a key group, and so on). `cfConfigResource` takes the check
as `inUse`, and the scans read the references where they live: distributions'
cache behaviors and origins, streaming distributions' S3 origins, key groups,
field-level encryption profiles' entities and configurations' query-argument
and content-type profiles. Those profile mappings and a distribution's
`ContinuousDeploymentPolicyId`, `TenantConfig` and `CacheTagConfig` had been
dropped on decode. A field-level encryption profile over a missing public key
and a configuration over a missing profile are refused with NoSuchPublicKey
and NoSuchFieldLevelEncryptionProfile, and Update… runs the same checks as
Create….

The lists of distributions, origin access identities and controls, public
keys, key groups, the three policy kinds, continuous deployment policies and
field-level encryption configurations and profiles answer `MaxItems` items in
ID order, 100 unless set, from after `Marker`; `NextMarker` is the page's last
ID, as the models document. The policy lists honour `Type`.

## Amazon EC2 describes refuse an unknown ID

DescribeSecurityGroups refuses a `GroupId` no security group has with
InvalidGroup.NotFound, and DescribeAddresses an `AllocationId` or `PublicIp`
no address has with InvalidAllocationID.NotFound or InvalidAddress.NotFound,
as `ec2-api-error-codes` names them. `ec2DescribeSelected` takes the refusal
per list parameter, so a describe opts in by naming the code. They had left an
unknown ID out of the answer.

## Amazon RDS and Amazon ElastiCache describes page

The describes that share `awsQueryDescribeNamed` (DB subnet groups, DB and DB
cluster parameter groups, option groups, event subscriptions, DB proxies, DB
security groups, cache subnet groups, cache parameter groups and global
replication groups) answer `MaxRecords` resources at a time in name order, 100
unless set, and a `Marker` naming the next page's first resource. A
`MaxRecords` outside the 20–100 the models document is refused with
InvalidParameterValue; DescribeGlobalReplicationGroups documents no range and
takes any positive value. They had answered every resource in one page.

## AWS ARNs take the partition of their Region

Some three hundred sites built ARNs by hand as `fmt.Sprintf("arn:aws:…")` or
a concatenation, so a simulator configured for `cn-north-1` or
`us-gov-west-1` still answered `arn:aws:` ARNs, and the CloudFront VPC origin
ARN named `us-east-1` where the model's example names no Region.
`aws_partition.go` resolves a Region's partition as the SDKs' `aws.partition`
function does — the partition that lists the Region, else the first whose
`regionRegex` matches, else `aws` — from `aws_partitions_vendored.json`, the
partitions model of the AWS SDK for Go that `simulator-aws/sdk-tests`
requires; `scripts/gen-aws-partitions.go` copies it, and a pre-commit hook
fails when the copy and that SDK version's differ. `awsARNOf`,
`awsRegionalARN` and `awsGlobalARN` build every ARN those sites built; an ARN
in another Region, such as a Multi-Region Access Point request in
`us-west-2`, takes that Region's partition. The readers follow it too:
`awsARNOfService`, `awsIsARNOf` and `awsBareARNResource` parse an ARN and
accept it only in the configured partition, so the routers that sent a target
by its `arn:aws:sqs:` prefix, the Amazon S3 bucket and Step Functions service
integration readers, the root user checks and the AWS managed policy, data
identifier and AWS Private CA template ARNs no longer name `aws`. The
root-task policies keep their documents as the IAM User Guide prints them and
take the partition of the ARN that names them when read.

AWS CloudTrail `LookupEvents` sorted the whole event history before matching
the lookup attribute, parsing both `EventTime`s inside the comparator, on every
page. Late in the SDK suite one paginated lookup outlasted the ten seconds
`TestCloudTrailRecordsRESTServiceAPICallsSDK` waits. It matches first and
parses each time once, in the same order.

## Every AWS unit test runs alone

Thirteen unit tests of `simulator-aws` passed only after another test had
opened the stores they read, and panicked on a nil store when run by name:
the root user's credential tests, the CloudWatch Logs sink tests, the Network
Load Balancer proxy, two KMS resource-ARN tests, the Route 53 resolver's, two
Amazon RDS lifecycle tests and the Secrets Manager recovery window. Each now
opens what its code path reads; `swapInFreshStore` in `store_swap_test.go`
swaps an empty store in for the test and restores the old one after it.
Running each test by name (`go test -run '^Name$'`) finds the next one.

`TestPerformanceInsights_PostgreSQL_SDK` read the first of the minute buckets
`GetResourceMetrics` returns for a ten-second window. Performance Insights
aligns a 60-second period to the clock, so the window can straddle two
minutes and the first bucket hold only the idle second before the statement
began; the test takes the busiest bucket.

## Amazon CloudWatch alarms evaluate M out of N

PutMetricAlarm dropped `DatapointsToAlarm`, so every alarm needed all N
periods to breach and an alarm Terraform made with `datapoints_to_alarm` read
back drifted. `cloudwatch_alarm_window.go` follows the two pages the
documentation gives the rule, vendored as `cloudwatch-alarm-evaluation` and
`cloudwatch-alarms-and-missing-data`: the simulator reads the evaluation range
as slots, newest first; with N or more real datapoints it judges the N most
recent; with fewer it fills the gaps as `TreatMissingData` says; and under
`missing` it raises a premature ALARM only when every real datapoint breaches
and the oldest of them is at least M periods old, the rule the documentation's
tables show. Both tables run as a unit test. Alarms, the JSON, CBOR and Query
protocols, DescribeAlarmsForMetric and the anomaly detection band all share
the window, and DescribeAlarms returns `DatapointsToAlarm` when an alarm set
it. BUG-4101 keeps the evaluation members still dropped.

## The copy-paste gate holds at 100 tokens

`scripts/simulators-dupl.sh` passed at 150 tokens while `dupl` found 39 clone
groups at 120: handlers that differed only in the store they read, the error
they answered and the element they wrote. Each group became one helper the
copies call: in AWS, `awsQueryDescribeNamed` for the awsQuery describes of
Amazon RDS and Amazon ElastiCache, `cfConfigResource` for the ten CloudFront
configuration resources, `ec2DescribeSelected`, `ec2Find`, `ec2SelectByID` and
the filter-field tables for Amazon EC2, and batch-get, list-page and
delete-with-children helpers for AWS Glue and AWS CodeBuild; in Google Cloud,
`knativeList` for the Cloud Run Admin API v1 lists; in Azure, `armWritePage`,
`kvLiveRecord` and `kvLiveItems` for ARM and Key Vault lists and lookups. The
gate now runs at 120 tokens.

`dupl` ignores identifier names, so a homogeneous struct literal or a run of
same-shaped registrations counts as a clone. Route registrations stay literal:
`scripts/classify-sim-handlers.go` resolves a route only from literals,
constants and a direct caller's literal prefix, and a route a helper builds
from a struct of handlers drops out of the surface tables. The Microsoft Graph
application and service principal registrars split into a CRUD registrar and a
credential registrar, each called with the version literal.

Folding the copies together also fixed what one copy did and its twin did
not: the CBOR PutMetricAlarm path refuses a missing `ComparisonOperator` as
the JSON path did, both parameter group creates require `Description` as the
model marks it, the local gateway and declarative policies report describes
read every ID in their lists instead of the first, and
ModifyVerifiedAccessGroup and ModifyVerifiedAccessEndpoint refuse an instance
or group that does not exist, as the creates do. The gaps the reading turned
up are BUG-4096 to BUG-4101.

At 100 tokens `dupl` found 72 more groups (38 in AWS, 16 in Google Cloud,
18 in Azure), and each became a helper in the same way: `glueDeleteEntity`
for twenty AWS Glue deletes, `ec2MatchFieldFilters` over a map of field values
for eighteen Amazon EC2 filter matchers, `ec2Modify`, `ec2DescribeUnder` and
`ec2DescribeChildren`, `rdsMoveCluster` and `rdsChangeRole`, `awsFind` for
JSON-protocol lookups; `computeWriteCatalogList`, `dnsWriteList`,
`bigtableListResources` with each kind's parent check, and one Cloud Storage
ACL registrar called with `"acl"` or `"defaultObjectAcl"`; `armWriteFound`,
`armWriteChildren`, `azurePatchTags` and `armParseResourceID`. The generated
Elastic Load Balancing hosted zone table moved to `elbv2_hosted_zones_gen.go`,
the suffix the gate leaves out, and the gate runs at 100 tokens.

The copies again disagreed. RemoveRoleFromDBCluster and the DB instance role
calls now require `RoleArn` and `FeatureName` as the model marks them; API
Gateway method and integration responses answer `NotFoundException` and
`BadRequestException` instead of a bare message, and refuse a missing method
or integration; Compute Engine network profiles and region disk types list as
`compute#networkProfileList` and `compute#regionDiskTypeList`, every published
catalogue carries `id` and `selfLink` and keeps an entry's `id` across reads,
and a get of a name the catalogue lacks answers 404 instead of inventing the
entry; Cloud DNS lists set `kind` only where the Discovery schema has one;
Cloud Storage ACL get and delete on a missing bucket answer bucket-not-found
as the other verbs do; a default security rule get checks its network
security group; Azure Private DNS lists sort by ID; and Service Bus
disaster-recovery role changes update the alias atomically.

`scripts/classify-sim-handlers.go` now reads a registration loop over a map
literal of literal operation names, `for op, h := range
map[string]http.HandlerFunc{…} { r.Register(op, h) }`, one row per entry,
and the seeder no longer skips a file whose only registrations sit in such a
loop: about twenty AWS files, 440 operations, had been missing from the
surface tables. The gaps this reading turned up are BUG-4105 to BUG-4108.

## Amazon RDS reaches its engines through the data plane

Read replicas, the Multi-AZ standby and Performance Insights found an
instance's engine container by its labels and inspected, joined and ran
commands in it through the engine client. They now ask the instance's
`dbengine.Instance`, whose `Output` runs a command and returns its standard
output and whose `JoinNetwork` attaches the engine to a replication network
once. `Exec` and `Output` separate the engine's output streams, so a failed
command's error carries its text without the stream framing it carried
before.

## Interactive sessions run through the placement backend

Container Instances exec and attach and Amazon ECS Exec created engine execs
against the container ID their records held, so a container group or a task
placed on a microVM had no session at all. `placement.Handle` gained
`Session`: an interactive command on a terminal of a given size or on pipes,
whose standard input, window and output the caller drives and whose exit it
reads. The container backend runs an engine exec with or without a TTY and
reads its exit from the exec's state. The microVM backend asks the node
agent, which switches the connection to `sockerless-session` and splices it
to guestinit over vsock; guestinit runs the command on a pseudo-terminal it
opens through `/dev/ptmx`, or on pipes, and frames stdin, its end, resizes,
output and the exit code both ways. A peer that leaves closes the command's
input: on a terminal, closing the master hangs it up. guestinit had run exec
commands in its own directory rather than the process's working directory,
as the engine's exec does; every command a process runs now starts there,
and guestinit creates a working directory the image lacks, root-owned, as the
engine's runtime does, before it starts the process.

Container Instances followed the Azure CLI's protocol only in part: the
websocket URI carried the password, and the password the client sends as its
first message reached the command's standard input. The URI carries none
now, the first message must match the password or the session closes with a
policy violation, and the command runs on a terminal of the request's
`terminalSize`. Attach streams the lines the container writes after the
client attached, from the same sink its logs fill, and closes when the
container exits; an ACI container has no standard input, so what the client
sends goes nowhere. A group's stop ends each container through its handle,
members before the container whose namespace they share, and the handle
removes the workload; a container the stop ended stays `Stopped` rather than
reading as having exited on its own. ECS Exec keeps its pipes, which `cat`, `tar` and `gzip`
need, and its Session Manager framing. App Service sitecontainers remove
their volumes through `sim.RemoveVolumeSettled`. The KVM job runs terminal
and piped sessions on a guest and a member, the microVM shards run the
Container Instances and ECS Exec tests on Firecracker, and a CLI test drives
`az container exec`, whose websockets trust the operator's authority through
`WEBSOCKET_CLIENT_CA_BUNDLE` as its HTTP requests do through
`REQUESTS_CA_BUNDLE`.

A persistent simulator that restarted held no Container Instances container:
records still read `Running` under the earlier process's workload IDs and no
handle reached them. On startup it finds the workloads by their `aci-group`
label and adopts each one a `Running` record names, the first container
holding its address again, its log rebuilt from the workload's own, which
adoption replays; a workload that exited meanwhile reports its exit through
the adopted handle, a record whose workload is gone reads `Terminated`, and
workloads no record names are removed. Closed BUG-4109.

## App Service reads process images through the placement backend

App Service's process dumps, loaded modules and Kudu minidumps read a
process's mapping table and core through a sidecar that joined the
container's pid namespace, so a site placed on a microVM had neither.
`placement.Handle` gained `ReadProcess`, which reads one process the handle's
`Processes` listed and refuses with `ErrProcessGone` once its PID names
another command line, or `ErrProcessUnreadable` where the backend cannot see
the process. The container backend keeps the sidecar, behind the host's
`/proc` confirming the process. On a microVM the node agent forwards the read
to guestinit, which runs as root in the guest's one pid namespace, confirms
the PID is in the tree it was asked about with the command line listed, and
reads `/proc/<pid>/maps` or writes the core with `sim/procimage`, which the
agent's image build carries as a module of its own. App Service answers a
process gone since the listing as not found, as Kudu does. The KVM job reads a
member's mapping table and core, and the web microVM shard runs the process
modules and dump test on Firecracker. `procimage.WriteCore` finds the readable
runs first and then streams them a page at a time: guestinit had built the
core in memory, the guest ran out of it, and the machine stopped mid-dump.
A read that fails after the first byte breaks the response, so no reader
takes a truncated core for a whole one.

## App Service reads its instance through the placement backend

A site instance's process table, threads, statistics and detectors read the
engine's `top`, `stats` and `inspect` of a container ID, so a site placed on
a microVM answered none of them. `placement.Handle` gained `Processes` and
`Stats`: the container backend merges the engine's `ps` projections and maps
its statistics, and the microVM backend asks the node agent, whose
`GET /v1/guests/{id}/processes` and `/stats` guestinit answers from the guest
kernel's `/proc` for the process tree of the first process or a member.
guestinit names a process's owner from the passwd file of the process's own
root and reads two CPU samples a second apart, as the engine does; a guest
runs under no CPU quota and the kernel keeps no peak for a set of processes,
so its throttling counters and peak memory read zero. `ProcessResult` carries
`OOMKilled`, from the engine's inspect of an exited container and from a
guest's out-of-memory kill count rising over the life of a process guestinit
did not kill itself. The crash detector had only ever seen a running
container, because it inspected the instance only while it ran; it reads the
handle's exit, so a workload that exits on its own reports the crash and its
code. ProcessInfo's CPU times are .NET TimeSpans, and the performance
counters' span is the backend's two readings rather than the moment of the
request less a second. The web-microvm shard runs the process, detector and
crash tests on Firecracker.

## Amazon EC2 tags reach every resource that carries them

CreateTags wrote tags on nine resource kinds and DeleteTags and DescribeTags
on four, by switching on ID prefixes; on a VPC, a subnet or a security group
the calls answered success and changed nothing, so a Terraform tag change
never reached the resource. `ec2_tag_stores.go` registers every EC2 store
whose resources carry `[]EC2Tag` with the `resource-type` DescribeTags
reports, a unit test holds each to the model's `ResourceType` enum, and an
ID resolves to whichever store holds it. CreateTags refuses an ID no store
holds with `InvalidID` and a 51st tag with `TagLimitExceeded` before it
writes anything. DeleteTags follows the model's `Tags` member: a key alone
removes the tag whatever its value, a key with a value (an empty one too)
only on a match, and no tags at all removes every tag outside `aws:`.

## AWS tag sets merge and shrink in one place

Each service carried its own tag merge, and several rebuilt the set through a
Go map, so ListTagsForResource answered Step Functions, Amazon ECS, ACM and
Amazon EC2 tags in a different order on each call. `awsMergeTags` and
`awsRemoveTags` work on any tag shape through its `tagKey` method: a merge
replaces a tag whose key the set holds in place and appends the rest, and a
removal builds a new slice instead of filtering the stored one in place.
AWS Certificate Manager's RemoveTagsFromCertificate honours a tag's value as the model
documents: a tag given with a value goes only when the values match, and a
key alone removes the tag whatever its value.

## AWS ARNs parse in one place

Twenty-odd services each read an ARN by slicing at a marker string such as
`":function:"` or `"distribution/"`, and one of them sliced from the marker's
index without checking that it was there. `parseAWSARN` splits an ARN into
partition, service, region, account and resource, and the parsers read the
resource from it: `awsARNResourceID` for a resource type's ID,
`awsNameOrARN` for a parameter that takes a name or an ARN, and
`awsARNPathName` where the resource's last "/" segment keeps a ":" of its
own, as in a Batch `job-definition/name:revision` or a CodeBuild
`build/project:id`. A value that is not an ARN never matches a resource type.

## IAM keeps a service-linked role its linked service still uses

DeleteServiceLinkedRole deleted any service-linked role at once. The IAM
model has the deletion task fail while the linked service still uses the
role, and GetServiceLinkedRoleDeletionStatus return the reason with the
resources that use it. Each linked service registers in `iamSLRUsage` what
uses its role in an account; a deletion task the service reports usage for
ends `FAILED` with that reason and `RoleUsageList`, and leaves the role.
Organizations reports `AWSServiceRoleForOrganizations` in use in every
account of an organization with all features, which organizations-invites
lets an account delete the role only without.

## AWS CloudTrail logs the StopLogging call that stops a trail

StopLogging turned the trail off inside its handler, before the recorder,
which runs after the handler, recorded the call, so the StopLogging event
reached no log file and the final digest covered the events before it. The
recorder now gives each request a slot for work its handler defers until the
call's own event is recorded: StopLogging leaves the trail logging, the
recorder delivers the StopLogging event to it, and only then does the trail
stop and deliver the final digest, which covers events "up to and including
the `StopLogging` event", as cloudtrail-digest-file-structure says. The
client receives the response after both, since net/http holds a small
response until the handler returns.

## AWS CloudTrail serves organization trails

`IsOrganizationTrail` was stored and did nothing. An organization trail is
the management account's: CreateTrail and UpdateTrail refuse it to any other
account, and until the organization has all features, trusts CloudTrail and
holds the management account's `AWSServiceRoleForOrganizations`, which
Organizations now creates with the organization, as
cloudtrail-organization-trail-prepare lists them. Every member account sees
the trail and gets `NotOrganizationMasterAccountException` for any change
to it. The trail delivers each account's events under
`AWSLogs/<organization>/<account>/` and keeps a digest chain per account,
whose digests go under the same prefix, as
cloudtrail-creating-trail-organization and cloudtrail-digest-file-structure
lay the bucket out.

## AWS CloudTrail keeps trails per account

Every trail lived in the simulator's own account, so a member account's
CreateTrail made a management account trail and its events reached no trail.
Each account keeps its own trails, keyed by account and name, and sees only
those through DescribeTrails, ListTrails and the trail operations. A trail
delivers its account's events alone, under `AWSLogs/<account>/`, to any
bucket whose policy admits its ARN, as
cloudtrail-receive-logs-from-multiple-accounts sets it up; another account
reaching the trail by ARN gets AccessDenied, since trails take no
resource-based policy. A second CreateTrail of one name in one account
answers `TrailAlreadyExistsException`.

## AWS CloudTrail signs each digest under one key

Settling an hourly digest ahead of real time made a signing key whose validity
starts then, and a later digest at real time made a second key overlapping
it; picking whichever key the store listed first signed one instant under
either, and the digest chain test failed about half its runs. Of the keys
valid at an instant the newest signs, and the test verifies each digest
under the key its `digestPublicKeyFingerprint` names, as a validator does.

## CI keeps base-image subsets under their own cache prefix

The warm job's small image sets (the Amazon RDS stacks' three images, the
contributing tutorial's two) had saved under the same
`base-images-<os>-<arch>-<cloud>-` prefix as the cloud's whole set, so a job
whose exact key missed restored the newest subset through its restore key
and pulled every other image from the registries, which ran an AWS CLI shard
past its fifteen-minute budget before its tests began. The subsets save
under `base-images-subset-`, and a whole set falls back only to an earlier
whole set.

## CI installs the Azure CLI from its repository alone

Microsoft's one-line installer refreshes every apt source the runner carries,
so a stalled Ubuntu mirror held the Azure suites' install step until its
timeout killed it twice and failed the job. `scripts/ci-install-azure-cli.sh`
follows Microsoft's step-by-step instructions instead: it adds the
azure-cli repository, refreshes that repository's index alone under the
bounded, retried `apt-get update` `ci-apt-update.sh` uses, and installs the
package against the runner's existing indices, answering any conffile
prompt with the installed file.

## AWS Organizations keeps its service-linked role in member accounts

A member account held no `AWSServiceRoleForOrganizations`, so the standard
migration to all features never asked a created account to recreate one.
Organizations creates the role in each account it creates and in each that
accepts an invitation, as the invitations page describes; EnableAllFeatures
sends a created account whose administrator deleted the role an
`ADD_ORGANIZATIONS_SERVICE_LINKED_ROLE` request, and accepting it, or an
invited account's `APPROVE_ALL_FEATURES` approval, recreates the role. Ending
the migration any other way cancels these requests with the approvals. The
request's ARN names its action in the segment the model's `HandshakeArn`
pattern holds to 32 characters, so `add_organizations_service_linked_role`
keeps its first 32, and CI's spec validator checks every handshake ARN
against that pattern.

## AWS CloudTrail keeps each account's event history

CloudTrail held one event history for every account the simulator hosts, so a
member account's LookupEvents read the management account's calls. Each
event records the account of the credential that made the call as its
`recipientAccountId`, LookupEvents answers the caller's account alone, and
event data stores, which live in the simulator's own account, receive only
its events, with an organization event data store taking its members' too. CloudTrail delivers an invitation's AcceptHandshake to both the
invited account and the management account, as organizations-cloudtrail
shows it: two events with their own `eventID` under one `sharedEventID`.

## AWS Secrets Manager records rotation service events

A rotation left no trace in CloudTrail beyond the RotateSecret call. Secrets
Manager records `RotationStarted` once it admits a rotation, from RotateSecret
or the secret's schedule, and `RotationSucceeded` or `RotationFailed` when the
rotation ends; a rotation that only runs `testSecret` records the
`TestRotation` forms. Each is an `AwsServiceEvent` from
`secretsmanager.amazonaws.com`, invoked by Secrets Manager itself and naming
the secret, so LookupEvents by ResourceName finds the rotation's history
beside the API calls. A RotateSecret that Secrets Manager cannot invoke the
function for fails before the rotation starts and records no service event.

## AWS Lambda splits a weighted alias's provisioned concurrency

Provisioned concurrency on an alias went wholly to the alias's primary
version, so on a weighted alias the additional version's share of the traffic
always started cold. The API reference says the allocated count on a weighted
alias "fluctuates depending on the amount of concurrency that is provisioned
for the function versions"; the simulator gives each additional version
its weight's share of the requested count and the primary version the rest,
holds provisioned environments in both, and reports the configuration's
allocated count as their sum, READY once both are. An alias update that
changes the weights moves the environments with it.

## AWS CloudTrail delivers signed digest files

A trail with log file integrity validation on hashes the uncompressed content
of each log file it delivers and, every hour from the start of logging, writes
a digest file through PutObject as `cloudtrail.amazonaws.com` under
`CloudTrail-Digest/`, listing that hour's log files with their SHA-256 hashes
and naming the previous digest, its hash and its signature. CloudTrail signs
each digest SHA256withRSA over its end time, path, content hash and the
previous signature, under a key pair of its Region, and puts the signature in
the object's `x-amz-meta-signature`. The first digest after validation or
logging starts is a starting digest with null previous fields; StopLogging
delivers a final digest, disabling validation ends the chain at the next
hour, and DeleteTrail ends it with no digest. ListPublicKeys returns the
Region's PKCS #1 public keys, each valid for 30 days, by fingerprint, and
refuses a start after the end with InvalidTimeRangeException; GetTrailStatus
reports the latest digest delivery and its error. The AWS CLI's
`cloudtrail validate-logs` validates the chain and names a rewritten log file
invalid. The AWS CLI hands a blob to its own code still base64-encoded, so its
validator decodes the key once: the wire carries the DER once encoded, as the
Smithy model says.

## Amazon S3 serves SSE-C

Once a bucket's encryption rule sets BlockedEncryptionTypes to NONE, PutObject,
CopyObject and CreateMultipartUpload take a customer-provided key in the three
`x-amz-server-side-encryption-customer-*` headers: Amazon S3 checks the key's
MD5, keeps a randomly salted HMAC of the key and never the key, and echoes
the algorithm and key MD5 on the write and every read. GetObject, HeadObject,
GetObjectAttributes and SelectObjectContent open an SSE-C object only with
the key it was written with; CopyObject and UploadPartCopy read an SSE-C
source with the `x-amz-copy-source-server-side-encryption-customer-*` headers;
each UploadPart and UploadPartCopy presents the key the upload was initiated
with; replication copies the HMAC to the replica; UpdateObjectEncryption and
annotations refuse an SSE-C object. A service read without the key fails as
any client's would, since no AWS managed service holds a customer's key.

## S3 Control serves account-level Block Public Access

S3 Control's PutPublicAccessBlock, GetPublicAccessBlock and
DeletePublicAccessBlock keep the account's Block Public Access settings,
authorized as `s3:PutAccountPublicAccessBlock` and
`s3:GetAccountPublicAccessBlock`. Every bucket of the account meets the most
restrictive of its own settings and the account's, so the account's
`BlockPublicPolicy` refuses a public bucket policy even where the bucket's
block is lifted. CreateAccessPoint keeps the access point's own
`PublicAccessBlockConfiguration`, all on when the request names none, and
GetAccessPoint returns it; PutAccessPointPolicy refuses a public policy under
the access point's, its bucket's or its account's `BlockPublicPolicy`. The
public-policy evaluator takes an access point flag: a wildcard
`s3:DataAccessPointArn` keeps a bucket policy non-public but leaves an access
point policy public, and an access point with a VPC network origin is never
public. Tests that change the account's settings are listed in their suite's
`serial-tests.txt` and run without `t.Parallel()`, so they finish before
the parallel ones start.

GetObject, HeadObject and GetObjectAttributes on a general purpose bucket
answer a key that does not exist with 404 only to a caller allowed
`s3:ListBucket` on the bucket, as the Smithy model documents; any other
caller, anonymous ones included, gets 403 `AccessDenied`.

## Amazon S3 starts buckets private and refuses public access

CreateBucket gives a general purpose bucket the settings S3 gives every new
one: Object Ownership `BucketOwnerEnforced`, unless `x-amz-object-ownership`
names another, and all four Block Public Access settings on, readable through
GetBucketOwnershipControls and GetPublicAccessBlock like any the caller put.
With ACLs disabled, PutBucketAcl, PutObjectAcl and the `x-amz-acl` and
`x-amz-grant-*` headers of PutObject, CopyObject and CreateMultipartUpload
accept only the bucket owner's full control and answer the rest with
`AccessControlListNotSupported`; with ACLs on, those headers store the ACL
on the object they write, which GetObjectAcl returns. Under
`BucketOwnerEnforced` the ACL reads show only the owner's full control, and
CreateBucket and PutBucketOwnershipControls refuse to set it over a bucket
ACL that grants anyone else with `InvalidBucketAclWithObjectOwnership`.
`BlockPublicAcls`
refuses a public ACL and `BlockPublicPolicy` a public bucket policy. One
evaluator, `s3PolicyIsPublic`, decides "public" from the conditions the Block
Public Access page lists, for GetBucketPolicyStatus, the access point,
Object Lambda and Multi-Region Access Point policy statuses and
`RestrictPublicBuckets`, which withholds only a public policy's grant.
Tests that need a public bucket lift the block with DeletePublicAccessBlock
and turn ACLs on with `ObjectOwnership`, as a real client must; AWS Private
CA tests write their CRLs with `BUCKET_OWNER_FULL_CONTROL`, the setting its
CRL page names for a bucket under Block Public Access.

## Amazon S3 replication honours the owner override

A rule's `Destination.Account` and `AccessControlTranslation` were stored and
ignored, so a replica always carried the source's ACL. Under
`AccessControlTranslation`'s `Owner` `Destination` the replica now drops the
source's ACL for the destination bucket owner's full control, as
s3-replication-change-owner describes, and the role needs
`s3:ObjectOwnerOverrideToBucketOwner` on the destination unless that bucket
enforces bucket ownership; without it the version fails with
`DstPutObjectNotPermitted`. The replica keeps a mark of the override, so a
later source ACL change skips it even after the override leaves the rule, as
the page says S3 does for replicas whose ownership it changed. S3 does not
check whether the accounts differ, so the tests exercise the override within
one account. GetObjectAcl's default ACL names the bucket's owner instead of
the simulator's account, which a bucket another account created had shown
wrongly.

## Amazon S3 publishes S3 Replication metrics

A rule's `Metrics` block had only gated the failure event. Every replication
operation (a new version, a delete marker, or a tag, ACL or Object Lock
change) now runs through one tracker that holds the
rule's backlog: the operation joins it when its worker starts and leaves it
when the write lands or fails. Each change of the backlog publishes
`OperationsPendingReplication`, `BytesPendingReplication` and
`ReplicationLatency` in `AWS/S3` under `SourceBucket`, `DestinationBucket` and
`RuleId`, and a minute's ticker publishes them again for rules that replicated
nothing, as the metrics page says S3 does. Publishing on each change, rather
than sampling once a minute, keeps a sub-second operation visible in the
minute's Maximum, so a test reads the metric as soon as the version leaves
PENDING. `OperationsFailedReplication` takes one sample per operation, 1 for a
failure and 0 otherwise, which makes the page's Sum, Average and SampleCount
mean what it says; S3 Batch Replication publishes only that metric. The
tracker never holds its lock while it stores a datum.

A tmpfs volume was weighed for AWS Lambda's sized /tmp and rejected: the
kernel charges tmpfs pages to the memory cgroup of the writer, so a function's
/tmp would come out of its memory size.

## Amazon S3 syncs metadata changes between sources and replicas

A replication rule's `ReplicaModifications` had been dropped, and only ACL
and annotation changes ever reached a replica after it replicated. Tag
changes (PutObjectTagging, DeleteObjectTagging) and Object Lock changes
(PutObjectRetention, PutObjectLegalHold) now follow the ACL path: the
replication role reads them from the source version and writes them onto the
replica's version of the same ID, failing with the reasons
s3-replication-metrics-events names when the role lacks a permission. A change made to a replica travels the same path back to
its source when its bucket has a rule toward the source with replica
modification sync on and the source's rule has it on too, as the replica
modification sync page requires of both. A sync writes the version directly,
not through a request, so it never starts a sync in the other direction.

## Amazon S3 runs lifecycle configurations

PutBucketLifecycleConfiguration had stored a configuration that nothing ever
acted on. S3 Lifecycle now runs a bucket's configuration on a `sim/deadline`
queue when it is written and at every midnight UTC after, since every action
falls due at a midnight: a Days count rounds up to the next one and a Date is
one, so a Date in the past makes an object eligible at once, which is how the
tests drive it. A run weighs each key's current version, its noncurrent
versions and the bucket's incomplete multipart uploads against the enabled
rules, under the precedence the expiration page sets: a permanent deletion
outranks a transition, which outranks creating a delete marker. A version
whose replication is pending or failed is left alone. The deletes go through
the same delete path a caller's request takes, as S3 Lifecycle, so their
notifications come out as `LifecycleExpiration:*` with `s3.amazonaws.com` as
the principal, and EventBridge prints them as the lifecycle example in
s3-ev-events does, with no source address. PutObject, GetObject and
HeadObject send `x-amz-expiration` from the same rules, so a client sees the
date a run will act on.

## Amazon S3 sends its events to Amazon EventBridge

A bucket's `EventBridgeConfiguration` had been stored and ignored. With it on,
Amazon S3 now puts every event type s3-ev-mapping-troubleshooting maps on the
default event bus, whatever the queue, topic and function configurations
choose: source `aws.s3`, the bucket's ARN as the resource, the detail type
the page maps the event to, and the detail s3-ev-events prints — the object,
the request ID, the caller's account (or the service principal that called),
the source address, the API as `reason`, the deletion type, the restore's
storage class and expiry, and the multipart, retention and annotation data.
Amazon S3 completes a restore itself, so that event names `s3.amazonaws.com`
as its requester. Building those events showed two record faults, both
fixed: `hasObjectAnnotation` had sat beside the record's `s3` member instead
of inside its `object` block, and an annotation event had carried no
`objectAnnotation`. The docs vendoring script's title check had piped into
`grep -q`, which under `pipefail` failed on a page with a title whenever
`head` took SIGPIPE; one awk pass replaced it.

## Amazon S3 refuses notification filters that overlap

PutBucketNotificationConfiguration had stored any set of configurations, so
two of them could hear one event about one key and deliver it twice.
notification-how-to-filtering forbids that: two configurations overlap when
their event types overlap and a key can begin with both prefixes and end with
both suffixes, a missing prefix or suffix overlapping every other. The
simulator now refuses such a configuration with InvalidArgument before it
validates any destination, and the bucket keeps the configuration it had.

## Amazon S3 event records name the request behind them

The simulator's S3 event records had carried eventVersion 2.1 (2.2 for
replication), the raw key, a sequencer on every event and no
`userIdentity`, `requestParameters` or `responseElements`, and Amazon S3's
responses had named the request only by `x-amzn-RequestId`, so neither the SDK
nor a consumer could match an event to the request that caused it.
s3-notification-content-structure fixes one eventVersion, 2.7, for every
event type, and has a record repeat the `x-amz-request-id` and `x-amz-id-2`
the response carried. Every S3 response now carries those two headers, and
each record of a caller's request names the caller's unique ID (the UserId
GetCallerIdentity reports), its address and those two IDs, URL-encodes the
key, keeps a sequencer for writes and deletes only, and adds the upload ID to
CompleteMultipartUpload, `glacierEventData` to a completed restore and
`objectRetentionEventData` to a retention change. The details the page leaves
open are in BUGS.md.

## AWS Amplify reads Amazon S3 deployment sources as its service principal

StartDeployment with an `s3://` source had copied the objects straight from
the store, past the bucket policy and the key policy. deploy-with-sdks has the bucket owner grant
`amplify.amazonaws.com` s3:ListBucket and s3:GetObject under an
`aws:SourceArn` condition on the percent-encoded branch ARN, so Amplify now
lists a BUCKET_PREFIX source through ListObjectsV2 and reads each object
through GetObject as that service principal, presenting the encoded ARN; a
branch the policy does not name fails StartDeployment with Amazon S3's
AccessDenied. The vendoring script accepts a page whose title follows a
banner pointing at a newer guide, as the Amplify Hosting guide's pages do.

## Aurora's restore from Amazon S3 reads the backup as the ingestion role

RestoreDBClusterFromS3 had checked the ingestion role's identity policy and
then listed and copied the backup's files straight from the object store, so a
bucket policy that denied the role could not stop the restore. The restore now
lists the prefix through ListObjectsV2 and streams each file through GetObject
as the role, assumed by `rds.amazonaws.com`, sharing the streaming reader
(`awsGetObjectTo`, `awsListObjectKeys`) VM Import/Export uses; a refused read
leaves the cluster in `migration-failed`.

## VM Import/Export reads disk images as its service role

ImportSnapshot and ImportImage had checked the service role's identity policy
when the task started and then read the disk image straight from the object
store, so a bucket policy or a key policy could not stop the import, and a role
with the trust policy vmie-required-permissions prints, which admits
`vmie.amazonaws.com` only with the external ID `vmimport`, was refused because
the simulator presented none. A service now carries the external ID it
presents into its sts:AssumeRole evaluation (`awsActor.ExternalID`), and VM
Import/Export assumes the role with `vmimport` and reads the image through
GetObject, streaming the body into a staging file beside the EBS snapshots
rather than holding it in memory; a refused read fails the task with Amazon
S3's error.

## AWS Lambda counts Lambda-managed code storage per version

GetAccountSettings had reported a 75 GB code storage limit and summed only
each function's `$LATEST`, whatever its storage mode. lambda-quotas gives each
account 300 GB of Lambda-managed storage that every function version and layer
version consumes, and lambda-self-managed-storage leaves a REFERENCE package
and a container image out of it; the usage now sums the `CodeSize` of
`$LATEST`, each published version and each layer version that Lambda keeps a
copy of, so deleting a function frees every version's share.

No write was refused on that quota. The Smithy model names
`CodeStorageExceededException` on CreateFunction, UpdateFunctionCode,
PublishVersion and PublishLayerVersion, and lambda-self-managed-storage says a
switch to COPY fails past the limit; each of those writes now checks the
storage it adds, less the `$LATEST` package an update replaces, against the
quota and refuses with that error, holding one lock from the check to the
commit so two writes cannot both spend the same headroom.

## Amazon S3 event notifications cover tagging, ACL, retention, annotation, multipart and restore activity

notification-how-to-event-types-and-destinations lists an event type for each
change to an object beyond its creation and removal, and the simulator sent
none of them. PutObjectTagging and DeleteObjectTagging send `ObjectTagging:Put`
and `:Delete`, PutObjectAcl sends `ObjectAcl:Put` only when the grants differ
from the ones the object had (compared as grantee and permission pairs, an
object without an ACL granting its owner FULL_CONTROL, so a `private` canned
ACL on a new object changes nothing), PutObjectRetention sends
`ObjectRetention:Put`, PutObjectAnnotation and DeleteObjectAnnotation send
`ObjectAnnotation:Put` and `:Delete`, UploadPart, UploadPartCopy and
AbortMultipartUpload send the `MultipartUpload` events with the
`multipartUploadEventData` block the page names, a first RestoreObject sends
`ObjectRestore:Post` and `:Completed`, and a CopyObject of an annotated object
sets `hasObjectAnnotation`.

## Amazon S3 event notifications filter, name their configuration and report failed replications

Amazon S3 event notifications had reached every destination whose event list
matched, whatever its key filter, carried no `configurationId`, and fired only
for PutObject and deletes. Each destination now hears only the keys its prefix
and suffix rules admit, each record names the destination's configuration,
PutBucketNotificationConfiguration assigns an Id to a configuration that names
none (inserted into the stored document so every other element stays as
written), and CopyObject and CompleteMultipartUpload send
`ObjectCreated:Copy` and `ObjectCreated:CompleteMultipartUpload`. A
replication rule with S3 Replication metrics on publishes
`s3:Replication:OperationFailedReplication` with the rule, the destination and
the failure reason s3-replication-metrics-events tabulates, which the
simulator's replication already classified each failure by.

## AWS CloudTrail delivers global service events by the trail's scope

A trail had logged every event the simulator recorded whatever its
`IncludeGlobalServiceEvents`. cloudtrail-concepts records the events of AWS
Identity and Access Management and Amazon CloudFront in us-east-1 and delivers
them only to a trail that includes global service events and is multi-Region
or homed there, and cloudtrail-update-trail requires a multi-Region trail to
include them; the simulator now filters each delivery that way, writes the
event's `awsRegion` as us-east-1 in log files and CloudTrail Lake, and refuses
a multi-Region trail that excludes them. AWS STS events stay regional: one
endpoint answers every caller, so the global endpoint cannot be told apart.

## Contributor Insights orders ingestion against rule state by sequence

A Contributor Insights rule counts the events ingested while it was
`ENABLED`, and the simulator had kept each enabled span and each event's
ingestion in epoch milliseconds. An event ingested in the millisecond a rule
was disabled then fell outside the span, and `TestCloudWatch_InsightRuleReportCountsContributors`
read an aggregate of 0 in CI when its writes and its `DisableInsightRules`
call shared a millisecond. Ingestion and rule state changes now draw from one
monotonic sequence floored at the clock in nanoseconds, so each event falls on
the side of a state change it reached first; a window or event stored before
sequencing orders at its millisecond.

## AWS Lambda copies its deployment packages, or references them

AWS Lambda had kept a function's Amazon S3 coordinates and read the object
from the store on every use: the code hash, GetFunction and each cold
start, so a function, and every version published from it, ran whatever the
key held now, and a deleted object broke the function. CreateFunction,
UpdateFunctionCode and PublishLayerVersion now read the package once,
through GetObject. In COPY mode, the default, Lambda reads with the caller's
permissions and keeps its own copy, which GetFunction's `Location` serves;
in REFERENCE mode, which lambda-self-managed-storage describes, it reads as
`lambda.amazonaws.com` on behalf of the function or layer, so the bucket
policy decides, requires a versioned bucket, and answers `ResolvedS3Object`
with the version it read. UpdateFunctionCode copies unless the call names
REFERENCE again. A function or version an earlier simulator stored by its
coordinates takes its copy once at startup.

AWS Glue had read a job's script straight from the store when StartJobRun
was called, refusing the call when it was missing. The run now reads it
through GetObject as the job's role, which glue-create-an-iam-role says must
grant access to the job's scripts, so a role without that access, a bucket
policy or a key that refuses it fails the run with its `ErrorMessage` while
StartJobRun returns the run's ID.

AWS Glue triggers start runs. StartTrigger on an `ON_DEMAND` trigger starts
each action's job run, or the action's crawler, and the trigger stays
`CREATED`; a run a trigger starts carries the trigger's `TriggerName`, the
action's `Arguments` and its `Timeout`. When a job run completes, each
activated standalone `CONDITIONAL` trigger whose predicate watches that job
for that state fires its actions, so a chain of triggers runs end to end.
The script sees the job's `DefaultArguments` with the run's arguments laid
over them; it had seen only the run's. BatchStopJobRun stops the run's
environment and the run ends `STOPPED`, where it had only relabelled the run
`STOPPING` and the script ran on. A job keeps its `Timeout`, defaulting to
2,880 minutes up to Glue version 4.0 and to 480 from 5.0, as Glue's model
states, and a run that outlives its timeout ends `TIMEOUT`. CreateTrigger
refuses StartOnCreation on an `ON_DEMAND` trigger; the Terraform AWS provider
calls StartTrigger itself after creating an enabled one.
An activated standalone `SCHEDULED` trigger fires its actions on its
`Schedule`, a six-field UTC `cron()` expression read through `sim/cron`'s AWS
dialect; CreateTrigger and UpdateTrigger refuse any other form, and a
`SCHEDULED` trigger without one. Stopping the trigger drops its schedule, so
starting it again waits for the next occurrence instead of firing one it
missed.

AWS Glue workflow runs run their trigger graph. StartWorkflowRun starts the
run `RUNNING` with the workflow's `DefaultRunProperties` under the run's
properties and fires the workflow's triggers that have no predicate; an
activated `SCHEDULED` trigger in a workflow starts a run on its schedule
instead. Each job run a workflow starts receives `--WORKFLOW_NAME` and
`--WORKFLOW_RUN_ID`, as AWS Glue passes them, and when one completes, the
workflow's activated `CONDITIONAL` triggers whose predicates the run's job
runs now meet fire, each once per run. The run completes when no action is
running, and GetWorkflowRun, GetWorkflowRuns and GetWorkflow's `LastRun`
report the run's `Statistics`. A run past `MaxConcurrentRuns` is refused
with ConcurrentRunsExceededException, or recorded in `ERROR` with the
message the model names when a schedule starts it. StopWorkflowRun stops the
run's job runs and crawls and settles the run `STOPPED` once they end; it
refuses a run that is not running with IllegalWorkflowStateException. The run
had been recorded `COMPLETED` in the request without firing a trigger.

GetWorkflow, GetWorkflowRun, GetWorkflowRuns and BatchGetWorkflows answer the
workflow's `Graph` when asked with `IncludeGraph`: a `TRIGGER` node for each
trigger, a `JOB` or `CRAWLER` node for each action and condition, an edge from
a trigger to each action and from each watched job or crawler to its trigger,
and node IDs stable per workflow, type and name. A run's graph carries the job
runs, crawls and trigger each node had in that run. ResumeWorkflowRun takes a
`COMPLETED` or `STOPPED` run and the node IDs to rerun, refuses a node that
had no run attempt with InvalidInputException, and starts a new run with
`PreviousRunId` that keeps the earlier run's job runs outside the named nodes
and their downstream nodes, reruns those nodes with the arguments of their
last attempt, and fires the triggers below them as their predicates come
true. ResumeWorkflowRun had recorded a fresh run `COMPLETED` without rerunning
a node, and BatchGetWorkflows had answered every workflow without a graph.

BatchGetCustomEntityTypes answers the custom entity types it holds and lists
the rest under `CustomEntityTypesNotFound`; it had listed every name as not
found.

An Amazon EventBridge rule starts an AWS Glue workflow through the workflow's
`EVENT` trigger. A target naming a workflow ARN delivers as its role, which
must trust `events.amazonaws.com` and allow `glue:notifyEvent` on the
workflow. Each activated `EVENT` trigger collects the events in a batch and
starts a run once the batch holds its `EventBatchingCondition`'s `BatchSize`,
or once its `BatchWindow` (900 seconds unless set), opened by the batch's first
event, ends; a trigger without the condition starts a run per event. The run
lists the batch's event IDs under the `aws:eventIds` run property, in the
bracketed form AWS Glue writes, and reports the `StartingEventBatchCondition`
that started it. The batch and its window live in the simulator's stores, so a
persistent simulator closes a window that ended while it was down. CreateTrigger
and UpdateTrigger keep the condition and refuse one outside its ranges; an
`EVENT` trigger had stored no condition and never fired.

TagResource, UntagResource and GetTags resolve a resource ARN by its AWS Glue
resource type (database, job, crawler, trigger, workflow, registry, schema,
ML transform, data quality ruleset, session, development endpoint,
blueprint, custom entity type and usage profile) and refuse one that names no
resource with EntityNotFoundException. TagResource and UntagResource had
reached databases and jobs alone, and GetTags those and crawlers and
triggers; any other ARN fell through to a job of the same name.

## Amazon ElastiCache and CloudWatch Logs scheduled queries write through PutObject

Amazon ElastiCache had written exported snapshots straight into the bucket's
store and read seed files out of it, and CloudWatch Logs had done the same
with a scheduled query's results, so neither met the bucket's default
encryption nor its policies' and key's decisions as a request. An export now
goes through PutObject and a seed read through GetObject as the Region's
ElastiCache snapshot service, and a scheduled query's results through
PutObject as its destination's role; a refusal fails the run with the
service's code and message. Amazon S3 decides an unsigned service call by
the bucket policy and by the ACL grants the S3 ACL migration page names: the
snapshot service's canonical user ID counts as its grantee, the AllUsers
group counts only while the bucket does not ignore public ACLs.

UploadPartCopy and SelectObjectContent had read an SSE-KMS object without
asking AWS KMS, so a caller holding Amazon S3 permissions alone could copy or
query what GetObject refused it. Both now decrypt the object's data key as
the caller, and UploadPartCopy the upload's too, as UploadPart does. AWS Glue
keeps its system logs in a bucket it owns, so they stay outside a customer
bucket's default encryption.

## AWS CloudTrail delivers through the bucket and key policies

CreateTrail and UpdateTrail had kept only a trail's name, bucket and prefix,
and the trail wrote its log files into the bucket directly, past any bucket
policy, under a key the trail's name made. A trail now keeps every setting
the two calls take, GetTrail and DescribeTrails return them with the KMS key
as an ARN, and CreateTrail and UpdateTrail refuse a bucket that does not
exist, a bucket policy that would not let `cloudtrail.amazonaws.com` read the
bucket's ACL and write the trail's log files, and a key whose policy would
not let it generate data keys for the trail. Each log file goes through
PutObject as `cloudtrail.amazonaws.com` on the trail's behalf, with
`bucket-owner-full-control` and, under a KMS key, SSE-KMS with the trail's
ARN as the encryption context, under the name cloudtrail-log-file-examples
gives. A call an AWS service makes as its own principal now meets the
request's condition keys too, not only the source's, so a key policy's
`kms:EncryptionContext:aws:cloudtrail:arn` condition decides. The suites'
trails, the Terraform stack's and the console's new buckets carry the bucket
policy the CloudTrail User Guide gives.

A trail with an Amazon SNS topic publishes, after each log file, the
notification cloudtrail-sns-notifications shows, as `cloudtrail.amazonaws.com`
on the trail's behalf, so the topic policy decides; a trail with a CloudWatch
Logs log group writes each event into the stream
`<account>_CloudTrail_<region>` as its CloudWatch Logs role. CreateTrail and
UpdateTrail refuse a topic whose policy would refuse the notification, a log
group without a role or a role without a log group, a log group that does not
exist, and a role that does not trust CloudTrail or allow the role policy the
User Guide gives, and GetTrailStatus reports each channel's latest delivery
and error. CloudTrail does not log CloudWatch Logs PutLogEvents, which
logs-cloudtrail-logged-actions leaves off its list, so a trail's own writes
to its log group do not feed back into the trail; the trail creates its log
stream only while the stream is missing, because CreateLogStream is logged.

## Amazon S3 replicates through the bucket's replication configuration

PutBucketReplication had stored a configuration that nothing read, and a
Batch Operations job of S3ReplicateObject failed every task. Amazon S3 now
replicates as the replication pages describe. A write a rule selects marks
the new version PENDING and replicates it in the background as the
configuration's role, assumed by `s3.amazonaws.com`: the role's permissions
on the source and the destination decide each step, the replica keeps the
source's version id, contents, metadata and retention, takes the rule's
storage class and, for SSE-KMS, the rule's replica key, and the source
records COMPLETED or FAILED while the replica reads REPLICA. Among the rules
naming one destination the highest priority wins; tag filters read the tags
the write gave the object; archived versions and unselected SSE-KMS versions
stay behind; delete markers replicate under rules that ask for them and do
not filter by tag; annotations travel with their version, and annotations
and ACL changes made once it has replicated follow it to the replica; and a
version a restart left PENDING resumes. A
failure carries the reason s3-replication-metrics-events names, which a
Batch Replication task reports as its error code. Batch Replication needs
`s3:InitiateReplication` from the job's role and then replicates the version
the manifest names through the same path, whatever its status, failing
`SrcObjectNotEligible` when no rule selects it. PutBucketReplication refuses
a source bucket without versioning and a filtered rule without Priority or
DeleteMarkerReplication, so the suites' existing configurations gained both.

## Amazon S3 Batch Operations runs every operation but replication

Amazon S3 Batch Operations had accepted every operation CreateJob takes but
ran only some, so a job replacing access control lists, restoring archived
objects, updating encryption or computing checksums failed every task. Each
now runs through the Amazon S3 call it stands for, as the job's role:
PutObjectAcl with the canned ACL or the grants the operation lists,
RestoreObject for the operation's days and tier, UpdateObjectEncryption with
its SSE-KMS key, and a Compute checksum task reads the object's metadata and
checksums its bytes at rest, whatever their storage class, recording the
JSON result batch-ops-examples-reports shows. A composite checksum covers
the parts the object was uploaded in, which the completed object now keeps.
UpdateObjectEncryption itself had re-keyed the current object whatever the
request said; it now addresses the version the request names and answers
the refusals its model documents: SSE-KMS is the only new type, the key is a
full key ARN of the bucket owner's account, a DSSE-KMS source stays as it
is, and so does a version under a legal hold or a retention period.

## Amazon S3 serves all ten checksum algorithms

Amazon S3 had checksummed with five of the ten algorithms
s3-checking-object-integrity-upload lists, so an upload that named MD5,
SHA-512 or an xxHash variant was checksummed as though it named none. The
simulator now serves all ten, the xxHash family through the canonical
big-endian digests of xxHash's own implementations. CreateMultipartUpload
refuses a full object checksum of an algorithm that does not linearize and
a composite CRC-64/NVME one, CompleteMultipartUpload refuses a stated
checksum of an algorithm the upload never named unless the page lets that
pass, and a full object checksum a completion states must match the
assembled object. The unit tests that build stores by hand did not build
the annotation store the copy and store paths now read: a test that wires
globals by hand has to wire every one the code under test reaches.

## Amazon S3 annotations hang off an object version

Amazon S3 object annotations had been kept per key, so a new version, a
delete marker or a copy treated them as the object's rather than the
version's, and the operations took any name, any payload and any number of
them. An annotation now belongs to one object version, keyed by the version
it was written on: a new version starts with none, overwriting an
unversioned object or deleting a version drops that version's annotations,
and a delete marker leaves the noncurrent version's in place.
PutObjectAnnotation refuses a name outside s3-annotations-overview's
characters or starting with `aws` or `s3`, a payload outside 1 byte to
1 MiB or not UTF-8, and a 1,001st annotation, honours
`x-amz-object-if-match`, and answers the annotation's checksum and the
encryption it inherits; a version Object Lock protects takes no annotation
change, whatever the governance bypass says. CopyObject checksums the copy
with the requested algorithm, else the source's, else CRC64NVME, answers it
in the result, and carries the source version's annotations unless the
annotation directive is EXCLUDE, asking the caller, or a Batch Operations
job's role, for permission to read and write them. PutObject answers the
checksum it stored. Persisted annotations recorded per object move onto the
version that was current when the simulator starts.

## The specification refresh acts on the drift the daily check listed

The daily specification refresh re-ran the whole freshness check for each
cloud before re-vendoring anything, which spent ten of its fifteen minutes
sampling every upstream a second time, so a refresh of some three hundred
rows never reached its commit. The freshness check now writes each drifted
row and the pin it measured under `drifted-rows/` in its capture directory,
the matrix uploads that with its captures, and the refresh re-vendors
exactly those rows, skipping one whose pin the branch it lands on has
already moved. The bump commit stages every file the refresh and the
derived-table generators changed, and `gen-gcp-audit-methods.go` no longer
stamps the day it ran into its table, so regenerating an unchanged input
changes nothing. A job that measures and then acts should hand the
measurement over rather than take it again.

Every fetch in `check-spec-freshness.sh` sent curl's stderr to `/dev/null`,
so a page that stayed unreachable after the retries reported "cannot fetch"
with no cause, and a transient Google Cloud documentation failure could not
be told from a moved page. `fetch` keeps the last line curl writes to stderr
and each "cannot fetch" line prints it.

## Metric streams send closed minutes, and Firehose delivers outside its lock

A CloudWatch metric stream had sent a record for every datum, and Amazon Data
Firehose had delivered its buffer to Amazon S3 while holding the lock every
record takes. A stream taking every namespace into a delivery stream that
buffers nothing fed the Amazon S3 request metrics of the delivery's own
PutObject back into that delivery stream, which then waited on the lock its
own delivery held, and any Amazon S3 request after it hung. A metric stream
now builds one data point per metric and minute and sends it once the
minute has closed, and never again, as cloudwatch-metric-streams-troubleshoot
says; a datum for a minute already past goes out at once. Firehose takes the
buffer under its lock and delivers it outside, one delivery per stream at a
time, putting a failed delivery's records back at the head of the buffer; a
record that arrives during a delivery waits for the next one. A service that
calls another while holding a lock that the other's side effects can take
again deadlocks: release the lock before the call.

## Amazon S3 Object Lock serves variable retention

Object Lock had served only fixed retention, so the event hold headers of
PutObject, CopyObject and CreateMultipartUpload, the Retention's EventHold
and EventHoldDuration, and a default retention's DefaultEventHold were
dropped. A version may carry an event hold with a duration in days or years:
while the hold is on, its retain-until date is the current time plus the
duration, never earlier than the floor its request or a shortened duration
left, and GetObject, HeadObject and GetObjectRetention answer that date as
s3-object-lock-managing says; releasing the hold through PutObjectRetention
fixes the date at the release time plus the duration, or the floor when that
is later, as s3-object-lock describes. A bucket default with DefaultEventHold
puts the hold on every version written without retention of its own, its
Days or Years becoming the floor. Amazon S3 Batch Operations' copy passes
ObjectLockEventHold and ObjectLockEventHoldDuration, and its
S3PutObjectRetention operation sends the job's Retention through
PutObjectRetention as the job's role.

## Amazon S3 objects keep their system metadata, and copies follow their directives

Objects had kept only their content type and user metadata, so
`Cache-Control`, `Content-Disposition`, `Content-Encoding`,
`Content-Language`, `Expires` and `x-amz-website-redirect-location` vanished
on every write, CreateMultipartUpload dropped `x-amz-tagging`, and CopyObject
carried no tags and copied whatever its `x-amz-copy-source-if-*` conditions
said. An object keeps the system metadata its PutObject, CreateMultipartUpload
or CopyObject set, GetObject and HeadObject answer it, and a signed request's
response-* parameters override it in that response. CopyObject copies the
source's system metadata under the COPY metadata directive and takes the
request's under REPLACE, never copies the website redirect location, which the
Smithy model calls unique to each object, copies the source's tags under the
COPY tagging directive or takes `x-amz-tagging` under REPLACE, and answers 412
when a copy-source condition fails, an If-Match that holds outweighing a
failing If-Unmodified-Since as the model states; UploadPartCopy honours the
same conditions. Amazon S3 Batch Operations' copy operation sends its
`S3CopyObjectOperation` settings as those CopyObject headers, under
TargetKeyPrefix.

## Amazon S3 Batch Operations invokes AWS Lambda as the job's role

A LambdaInvoke task had handed its event straight to the function's
execution environment, so the job's role never needed
`lambda:InvokeFunction`. Each task calls Lambda's Invoke API as the role
`batchoperations.s3.amazonaws.com` assumes for the job, as
s3-batch-ops-iam-role-policies lists; Lambda's refusal of the role fails the
task with its status and code, and a throttle or service error leaves the
task without a result, so it takes TemporaryFailure and is redriven.

## AWS CodeBuild encrypts its artifacts under the project's key

CodeBuild had uploaded artifacts through PutObject as its service role but
sent no encryption headers, so `encryptionKey`, `encryptionKeyOverride` and
`encryptionDisabled` changed nothing. Each upload asks for SSE-KMS under the
build's key, or under the AWS managed key for Amazon S3 when the project
names none, as the Smithy model's `encryptionKey` documentation says; the
service role therefore needs `kms:GenerateDataKey` on a customer managed key.
An artifact with `encryptionDisabled` sends no encryption headers and takes
the bucket's default encryption, and CreateProject, UpdateProject and
StartBuild refuse `encryptionDisabled` on an artifact whose type is not S3
with InvalidInputException, as `ProjectArtifacts.encryptionDisabled` states.

## Amazon S3 Batch Operations acts as the job's role

Batch Operations had stored `RoleArn` and run every task, the manifest read
and the report write straight against the object store, so no permission
decided them and a copy took SSE-S3 whatever the target bucket's default. A
job now makes each of those calls through Amazon S3 as its role, assumed by
`batchoperations.s3.amazonaws.com` with the job as `aws:SourceArn`, as
s3-batch-ops-iam-role-policies describes: tagging, legal hold and the copy
(as CopyObject) go through the same handlers a client reaches, so the role's
permissions, the bucket policies, the target's default encryption and the
role's AWS KMS permissions decide each task, and a refused task records
Amazon S3's code and status in the report.

## CloudWatch Logs delivers findings to Amazon S3 through PutObject

CloudWatch Logs had stored data protection findings straight into the bucket
after evaluating the bucket policy itself, so the bucket's default encryption
and the key policy decided nothing. Delivery now calls PutObject as
`delivery.logs.amazonaws.com` with the log group as `aws:SourceArn` and the
`bucket-owner-full-control` canned ACL, so the bucket policy logs-delivery-s3
prescribes, the bucket's default encryption and the key policy statement the
same page gives a customer managed key decide it. Amazon S3 calls AWS KMS as a
service principal that writes as itself, where a signed caller reaches the key
through Amazon S3. A write carrying the `bucket-owner-full-control` canned ACL
needs `s3:PutObject` alone, as s3-object-ownership-acl-prerequisites shows;
every other ACL header still needs `s3:PutObjectAcl`.

## AWS Private CA writes into Amazon S3 as acm-pca.amazonaws.com

AWS Private CA had stored CRLs and audit reports straight into the bucket under
keys of its own, so no bucket policy decided them and an issued certificate
named no CRL Distribution Point. A CA whose revocation configuration publishes
a CRL now writes the permission test object when the CRL is configured, the
first CRL once the CA is active and the CRL again at each revocation, all to
`crl/<CA-ID>.crl` through PutObject as `acm-pca.amazonaws.com` with the CA as
`aws:SourceArn`, so the bucket policy privateca-crl-planning prescribes
decides each write; every certificate the CA issues names that object as its
CRL Distribution Point. Audit reports go through the same call and list the
columns privateca-audit-report documents, serials as colon-separated
hexadecimal and times as `2006-01-02T15:04:05-0700`, with
`requestedByServicePrincipal` set on certificates AWS Certificate Manager
issued. RevokeCertificate reads `CertificateSerial` as hexadecimal, as the
Smithy model states, and answers a second revocation with the model's
`RequestAlreadyProcessedException`.

## Amazon Data Firehose writes through PutObject as its role

Firehose had stored delivered objects straight into the bucket, so they took
SSE-S3 whatever the bucket's default encryption said, and a destination's
`EncryptionConfiguration` was dropped and described as `NoEncryption`. A
delivery calls Amazon S3's PutObject as the stream's role, so the bucket
policy, the bucket's default encryption and the role's AWS KMS permissions
decide it, as firehose-controlling-access describes; a destination whose
`KMSEncryptionConfig` names a key asks for SSE-KMS under it and describes it.
A role without `kms:GenerateDataKey` through Amazon S3 holds the records until
it gains the permission, as for any other refused delivery.

## AWS KMS key policies decide first

An identity policy had allowed a KMS key operation whatever the key policy
said, and an AWS managed key such as aws/s3 had carried the default key
policy, so any administrator could encrypt under it directly and a caller with
only Amazon S3 permissions could not use it through Amazon S3. kms-key-policies
says IAM policies allow nothing on a key unless its key policy enables them, so
the gate refuses a key operation that the key policy neither grants the caller
nor delegates to the account. Each AWS managed key carries the statement
kms-conditions quotes from aws/ebs, any principal under `kms:CallerAccount`
and `kms:ViaService` for its service, beside a viewing statement for the
account, so the account can describe the key and read its policy but cannot
use it directly, change its policy, disable it or delete it, as kms-concepts
says. A request naming a key by alias authorizes against the key the alias
resolves to. CreateKey and PutKeyPolicy run the policy lockout safety check and
refuse a policy that would leave the caller unable to call PutKeyPolicy, unless
the request sets BypassPolicyLockoutSafetyCheck.

## Amazon S3 encrypts every write

PutObject had ignored its encryption headers, and an object reported
encryption only after UpdateObjectEncryption. Every write now takes the
encryption its x-amz-server-side-encryption headers ask for, else the
bucket's PutBucketEncryption rule, else SSE-S3, as the default-encryption
page orders them. SSE-KMS and DSSE-KMS call AWS KMS GenerateDataKey as the
caller, signed with the caller's credential and carrying `kms:ViaService`
s3.<region>.amazonaws.com, under the encryption context `aws:s3:arn` (the
object's ARN, or the bucket's under an S3 Bucket Key) and the AWS managed key
aws/s3 when no key is named; GetObject and UploadPart call Decrypt the same
way, so a caller needs `kms:GenerateDataKey` to write and `kms:Decrypt` to
read, as the SSE-KMS page says. SSE-C stays blocked, with 403, until a
bucket's rule sets BlockedEncryptionTypes to NONE. CreateMultipartUpload had
also dropped its user metadata; the completed object carries it.

## AWS CodeBuild uploads build artifacts to Amazon S3

A build had reported its `artifacts` settings and uploaded nothing. A
succeeded build reads the buildspec's `artifacts` section, from an inline
buildspec or the source's buildspec file, collects its `files` under each
`base-directory` match less its `exclude-paths`, flattens them under
`discard-paths`, and uploads them as the project's service role to the S3
`location` at `path`, the build ID under `BUILD_ID`, and `name`: one ZIP with
its SHA-256 and MD5 sums under `ZIP` packaging, a folder otherwise. Each object
carries `x-amz-meta-codebuild-buildarn`. `secondary-artifacts` go to the
`secondaryArtifacts` entry with the same identifier. The build's shell
evaluates a buildspec `name` after the commands, as the reference says it
"uses the Shell command language", and `overrideArtifactName` picks it. The
upload runs as an UPLOAD_ARTIFACTS phase, whose failure, a refused PutObject
or no matching file, fails the build. The workspace reader follows a symbolic
link only within the source directory, for artifacts and reports alike, so a
build cannot read the simulator host's files.

Amazon S3 returns user-defined metadata keys in lowercase, as it stores them;
the simulator had canonicalized them into `X-Amz-Meta-Codebuild-Buildarn`,
which botocore reads back as `Codebuild-Buildarn`.

## IAM answers 403 through the `-` wildcard when a name gives it no project

Only `undelete` had answered a missing service account named through the `-`
project wildcard with 403. The Discovery document warns that
`projects/-/serviceAccounts/fake@example.com`, which does not exist, answers
403 rather than 404, for accounts and their keys alike. Every service-account
and key method follows it when the name gives IAM no project to look in: an
unknown unique ID, or an email outside the service-account domains. An email
in those domains names its project, so a missing account there answers 404,
as gcloud, which names every account through the wildcard, reports.

## DynamoDB Local takes the port the engine picks

The DynamoDB differential test had probed a free port, closed it and
published DynamoDB Local on it, which another process could take in between.
It publishes container port 8000 on a port the engine picks as it binds and
reads it back with `docker port`. The Cosmos DB and Firestore emulators cannot
do the same (BUGS.md).

## Cloud Scheduler reads English-like schedules

Cloud Scheduler had answered a declared 501 for a schedule in the
English-like (groc) format. The simulator parses the grammar of the vendored
App Engine cron reference, `appengine-cronref.md.gz`, and the examples of
`scheduler-cron-job-schedules.md.gz`: an end-time interval ("every 5
minutes") counts its interval from the end of the job's last scheduled
execution, or from when the schedule was set; a start-time interval ("every 5
minutes from 10:00 to 14:00", "every 2 hours synchronized") starts on its
fixed times; a custom interval ("1st,third monday of month 04:00", "1 of
jan,april,july,oct 00:00", "second,4th tue of 3rd month of quarter 18:30")
runs once on each day it names. The page's interval types sit in tabs, and
`scripts/fetch-gcp-doc.sh` had cut every tabbed page at the first tab's
closing `</article>`; it ends the article at the tag that balances its
opening one.

## AWS Lambda writes failed invocation records to Amazon S3

An asynchronous invocation whose `OnFailure` destination is an Amazon S3
bucket had delivered nothing. AWS Lambda writes the record with `PutObject`
as the execution role under the key
`lambda-invocation-async-retain-records.md.gz` names,
`aws/lambda/async/<function-name>/YYYY/MM/DD/YYYY-MM-DDTHH.MM.SS-<UUID>`.
The same page fixed the Amazon EventBridge destination's event: its
`detail-type` ends in ` - Success` or ` - Failure`, and its `resources` name
the function and the event bus.

## Amazon EventBridge replays run in the background

`StartReplay` had replayed every event before it answered and reported the
replay `COMPLETED`, with `EventLastReplayedTime` set to the window's end. The
replay answers `STARTING` and a background step sends the archive's events
back to its event bus one minute of event time after another, each event
carrying `replay-name`, as `eventbridge-archive.md.gz` describes;
`EventLastReplayedTime` follows the last event sent, `CancelReplay` moves the
replay to `CANCELLING` until the step stops at its next minute, and a restart
resumes a replay after the last minute it sent. `DescribeReplay` returns the
`Destination`, which the store had dropped. `StartReplay` refuses a name in
use, a replay to another event bus and an eleventh active replay, and a
replay is deleted 90 days on. An archive had kept its events only in
memory, outside the persisted row, and at most the newest ten thousand of an
archive without `RetentionDays`, a bound EventBridge does not have: each
archived event is a row keyed by the archive and the event's time, kept
until `RetentionDays` ages it out or the archive is deleted. A replayed event
never reaches an archive, as the rule EventBridge manages per archive
refuses events with `replay-name`.

## AWS Organizations closes accounts in the background

`CloseAccount` had suspended the account inside the request. Its reference
says the closure runs in the background, `DescribeAccount` reports
`PENDING_CLOSURE` until it completes as `SUSPENDED`, and CloudTrail records
`CloseAccountResult`: the handler marks the account `PENDING_CLOSURE`, a
background step suspends it and publishes the event, and a restart resumes a
closure in flight. CloudTrail records `AwsServiceEvent` entries with the
fields `organizations-cloudtrail.md.gz` shows (`invokedBy`,
`serviceEventDetails`, `recipientAccountId`), and `CreateAccount` publishes
`CreateAccountResult` beside its `AwsApiCall`.

## Amazon Data Firehose holds what it cannot deliver

`PutRecord` and `PutRecordBatch` flushed a full buffer inside the request
and answered `ServiceUnavailableException` when the role could not write the
bucket or use the stream's key. `firehose-retry.md.gz` says Firehose keeps
retrying an Amazon S3 delivery for up to 24 hours, and the `PutRecord`
documentation that it stores records for 24 hours: a failed delivery
keeps the buffer, retries at the stream's buffering interval (a second when
it buffers nothing), survives a restart through the stored retry time, and
drops each record 24 hours after it arrived. `DeleteDeliveryStream` without
`AllowForceDelete` refuses a stream still holding records. A delivered object
is named as `firehose-s3-object-name.md.gz` gives it: the prefix, by default
the UTC hour, then the stream's name and version, the delivery time to the
second and a UUID. `PutMetricData` refuses a time stamp more than two weeks
old or two hours ahead, as its documentation bounds it; a test that streamed
a 1970 datum through a metric stream publishes a recent one.

## Audited calls captured through sim/audit

AWS CloudTrail, Cloud Audit Logs and the Azure Activity Log each wrapped the
response writer to learn what a handler answered, and two of them read the
request body ahead of the handler and put it back. `sim/audit` holds that
once. `Recorder` keeps the first status written — the one the client
receives, since net/http ignores a later `WriteHeader` — where CloudTrail's
recorder had kept the last; `CaptureBody` bounds the body it keeps and still
hands the handler all of it. Cloud Audit Logs claims its calls through
`Middleware`; CloudTrail and the Activity Log use the recorder directly,
because CloudTrail authenticates and authorizes between capture and
handler, and the Activity Log writes its `BeginRequest` event before the
handler runs.

## Metric statistics in sim/metricstat

`sim/metricstat` holds one period of a metric: raw values with their weights
and pre-aggregated statistic sets. It answers sample count, sum, mean,
minimum and maximum over both, and percentiles, trimmed and winsorized
means, trimmed counts and sums, and percentile ranks over the raw values. A
statistic set whose minimum equals its maximum joins the raw values; any
other set hides them, and the distribution statistics then have no value, as
CloudWatch's statistics definitions say. Amazon CloudWatch parses every
statistic the definitions page names (`p99.9`, `tm90`, `TM(2%:98%)`, `IQM`,
`WM`, `TC`, `TS` and `PR` with percentage or value bounds) in one place, and
`GetMetricData`, `GetMetricStatistics`, alarms, metric math, Metrics Insights,
metric streams, Application Auto Scaling and Service Quotas usage read it.
`PutMetricData` takes `Values` with `Counts`, statistic sets and
`EntityMetricData` over CBOR, JSON and Query, validates every datum before it
stores any, and `GetMetricStatistics` answers `ExtendedStatistics`. A
percentile skips a period holding a negative value. Azure Monitor metrics and
the Azure Cosmos DB metrics aggregate through the same period.

Amazon CloudWatch and Amazon SQS carry `awsQueryCompatible`: the SDKs find
a modeled exception by the shape in `__type` and report the query code from
`X-Amzn-Query-Error`. The CBOR and awsJson error writers had sent the query
code in `__type` and no header (one SQS refusal set it by hand), so their
refusals reached the SDK as generic API errors.
`scripts/gen-aws-error-message-members.go` emits each query-compatible
model's `awsQueryError` codes, and both writers resolve a query code to its
shape and set the header; the one code two CloudWatch shapes share,
`ResourceNotFound`, resolves to the shape of that name, so the dashboard
handlers name `DashboardNotFoundError` themselves. The simulator's own
in-process callers read a failed call as the SDKs do: `awsCall`,
`awsCallJSON` and `awsCallQuery` hand back the response headers, and
`awsJSONError` and CloudTrail's `errorCode` take the header's query code, so
EventBridge, Scheduler and Lambda dead letters and Step Functions task
errors still name `AWS.SimpleQueueService.NonExistentQueue`.

`PutMetricData` honours `StorageResolution` over CBOR, JSON and Query, and
Embedded Metric Format honours it per metric definition: a regular datum,
the default, is stored at its minute and a high-resolution one at its
second; any other value is refused. `GetMetricStatistics` and
`GetMetricData` round a query's start down as the model documents it — to
the minute under 15 days, five minutes under 63, the hour beyond, or a
division of the minute for a period of 5 to 30 seconds — and return no data
for a period too short for the start's age. A single-metric alarm's window
starts on a period boundary, as a Metrics-array alarm's already did, so a
datum stored at its minute stays in the window that covers it.
Every read of stored data — statistics, alarms, metric math, anomaly
training and service quota usage — holds a datum at the resolution its age
keeps, as the `GetMetricData` reference describes CloudWatch's aggregation
for long-term storage: its second for three hours, then its minute, its
five minutes after 15 days and its hour after 63, and nothing after 455.

## Azure Container Registry refuses the cache rules the overview forbids

The artifact cache overview caps a registry at 1,000 cache rules, forbids a
target repository the registry already holds, and lists the upstream
registries artifact cache supports. `acrCacheRuleRefusal` applies all three
before the overlap check: a source outside the support table is refused on
every write, and the other two on a rule's creation, so an update of an
existing rule whose target now holds cached images stands.

## Amazon ECS client tokens launch a task or create a service once

Amazon ECS's idempotency page makes `RunTask`, `CreateService` and
`CreateTaskSet` idempotent per cluster under a client token, and the simulator
ignored the token, so a retry launched a second task. `RunTask` keeps what a
token launched on a `sim/idem` ledger for the page's 24 hours, and lets the
token lapse an hour after the last of its tasks stopped through the ledger's
`LapseWhen` hook; a retry answers those tasks as they stand, a stopped one by
its ARN and statuses alone, and other parameters answer `ConflictException`
with the tasks in `resourceIds`, which `sim/idem` returns beside
`ErrMismatch`. `CreateService`, `CreateTaskSet` and `CreateDaemon` share the
JSON client-token wrapper AWS Glue uses (`awsJSONClientToken`), held per
cluster. `CreateGateway` moved onto the same wrapper: its model says a request
whose token matches a previous one is ignored without an error, so a reused
token answers the first answer whatever the other parameters, and a gateway no
longer carries its token.

## AWS Glue client tokens replay the first answer

Fifteen served AWS Glue operations take a `ClientToken` that their Smithy
model marks with the `idempotencyToken` trait or documents as used for
idempotency. Three checked it each their own way (`CreateGlossary` and
`CreateGlossaryTerm` answered the resource as it stood, and
`PublishDataQualityResultV2` kept a fingerprint on the result) and the rest
ignored it, so a retried `UpdateGlossary` or `StartDataQualityRulesetEvaluationRun`
ran again. `registerGlueClientTokens` wraps every one of them on a `sim/idem`
ledger, as Amazon EC2's actions are: a retry with the same parameters answers
the first answer, and one with other parameters answers
`IdempotentParameterMismatchException`. A spec test holds the list to the
served operations the model names.

## Two flakes the race and data shards found

The Compute Engine health-check sweep started inside `registerCompute`,
before `registerComputeMore` made the target pool store the sweep reads, so a
simulator built while the sweep ran raced on the store's variable. The sweep
now starts in `startGCPListeners` with the other clocks of the serving
process, once every slice has registered, and a simulator built in-process
for a test runs no sweep the test does not drive itself.

A DynamoDB export without an `ExportTime` reports the current instant in
milliseconds, as the wire's epoch seconds do, but each change keeps its time to
the nanosecond: reading the table at the reported millisecond undid a write
made earlier in that same millisecond. The export now keeps the instant it
took to the nanosecond and reads the table at that. Counting each change at
its millisecond instead would have broken the other edge: a write just after
point-in-time recovery was enabled, in the millisecond
`EarliestRestorableDateTime` names, would have joined a restore to that time.

The `maintaining` and `specifications` documentation jobs restored and loaded
every AWS base image, 2.7 GB, though building every binary and vendoring
specifications start no container; on a runner whose cache downloads ran at
7 MB/s that alone overran the job's fifteen minutes. Both jobs take
`base_images: none`, as the install and image parts of the READMEs do.

## An Azure machine's route follows the last change to its interface

A change to a subnet, a virtual network or a route table reroutes every
running machine, and a change to a network interface reroutes its machine.
Two reroutes ran side by side: one that read an interface before a public IP
address was attached could set "no route out" after the attachment's own
reroute had restored the default route, and the guest found its network
unreachable. `azureRerouteVMs` now reads the interfaces and applies their
routes under one lock, so the reroute that runs last read the latest state. A
machine still booting is not yet among the running ones a reroute visits, so
a boot that finishes checks its interface again and reroutes when the route
it booted with no longer holds.

## Amazon EC2 client tokens cover every action the idempotency page lists

`ec2-api-idempotency.md.gz` lists the Amazon EC2 actions a client token makes
idempotent, and the SDKs and the AWS CLI fill the token on each of them, so a
retry the SDK makes after a lost answer reaches the simulator under the first
token. `registerEC2ClientTokens` wraps each listed action's handler once every
EC2 slice has registered: the first successful answer goes on a `sim/idem`
ledger, a retry with the same parameters writes it again under a new request
ID, and one with other parameters answers `IdempotentParameterMismatch`. The
ledger keys a token by action and by any Availability Zone the request names,
the zonal idempotency the page's `AllocateHosts` example describes. A failed
answer records nothing, so its retry runs. `RunInstances` keeps its own ledger,
which replays a reservation's instances as they stand.

The launch template test caught `DescribeLaunchTemplates` answering an empty
set for a name no template holds; it now answers
`InvalidLaunchTemplateName.NotFoundException`, as
`ec2-api-error-codes.md.gz` lists.

## An Amazon EFS access point holds its client token

Amazon EFS's Smithy model makes `CreateAccessPoint`'s `ClientToken` the same
promise `CreateFileSystem`'s `CreationToken` makes: a second create under a
token in use answers `AccessPointAlreadyExists` with the existing access
point's ID instead of a second access point. The token lives on the access
point, not on a `sim/idem` ledger, because the answer is a refusal naming the
resource rather than a replay of the first answer; deleting the access point
frees it.

## A Compute Engine or Memorystore retry under its `requestId` answers the original operation

Compute Engine's Discovery document describes `requestId` on every write that
takes it: a retry under an ID the server has seen is ignored, and the ID is a
UUID other than the zero UUID. `gcpRequestIDMiddleware` reads which methods
take it from the vendored Discovery methods, so no route list repeats it, and
sits inside the IAM gate so a denied retry stays denied. A request whose answer
is a `compute#operation` records the operation's path on a `sim/idem` ledger
keyed by project and ID; a retry answers that operation as it stands now, read
through the same mux a client's poll reaches. A refused or failed request
records nothing, so its retry runs. Memorystore for Redis Cluster's create,
update and delete take the same parameter and answer a
`google.longrunning.Operation`; the middleware records its name under the
request's version prefix, so a retried delete of a cluster already gone answers
the delete's operation, not `NOT_FOUND`. Cloud DNS's outbound endpoints also
take it, and the simulator does not serve them.

## Secrets Manager rotates in the window its schedule opens

`RotateSecret` takes a `ScheduleExpression`, `cron()` or `rate()`, and a
`Duration`, and holds them to `secretsmanager-rotation-schedule.md.gz` and
the Smithy members: windows start on the hour in UTC, a `cron()` minute is 0
and its year `*`, no rotation comes more often than every four hours or
less often than every 999 days, a window in hours closes after an hour and
one in days at the end of the UTC day unless `Duration` sets it, no window
reaches into the next window or the next UTC day, and a rule names
`AutomaticallyAfterDays` or `ScheduleExpression`, never both. The secret
rotates when its next window opens, on the `sim/deadline` queue that already
held `AutomaticallyAfterDays` rotations, and `NextRotationDate` reports the
window's end, the latest the rotation occurs. A `ScheduleExpression` had been
stored and ignored.

## A Cloud Scheduler job fires the occurrence it reported

A job's schedule starts from the instant it was set, its `userUpdateTime`,
rather than from the first tick of `sim/cron`'s ticker that sees the job,
and `scheduleTime` reads the ticker's persisted next occurrence. A job
created a moment before a minute boundary had reported that boundary and
then fired a minute later, whenever the ticker's next tick came after it,
which a loaded host made likely.

## Cloud Run streams a response as the instance sends it

`sim/lbplane.Upstream.Stream` relays each piece of a target's answer as it
arrives, and the Cloud Run front end sets it: `cloudrun-quotas.md.gz` spares
a streamed or chunked response the HTTP/1 response size limit, so Cloud Run
relays one as the container writes it. The front end had held a response in
the client connection's buffer until the body ended.

The concurrency tests rest on it. `container-command instance-http` with
`hold=open` sends its host at once and holds the request until the client
hangs up, so a test knows an instance holds its request when the host
arrives, and frees the place by hanging up. Two held requests prove a second
instance, a third that waits for a place lands on the instance a release
freed, and a request beyond a full single-instance revision answers 429
after the pending queue. They had held each request for a fixed time, which
a loaded host outran.

## Cloud Tasks answers the Go client's default gRPC transport

`cloudtasks.NewClient` speaks gRPC, and the simulator served Cloud Tasks over
REST only.

- **One set of functions behind both doors.** The REST handlers became thin
  readers of the request around functions that take and return the REST
  resources (`ctCreateQueue`, `ctUpdateQueue`, `ctChangeQueue`,
  `ctListTasks`, `ctBatchCreate` …) and refuse with a `ctError` that renders
  as either a JSON error or a gRPC status. The gRPC service converts each
  message through protojson, since the REST resources are the protos' JSON
  mapping, and pages with the same name-ordered tokens.
- **One gRPC IAM helper.** `grpcResourceIAM` serves GetIamPolicy and
  SetIamPolicy over the shared policy store for Cloud Bigtable and Cloud
  Tasks alike.
- **Both transports run the same tests.** The core Cloud Tasks SDK tests run
  once per transport, and `TestCrossDoor_CloudTasks` writes through one door
  and reads through the other.

## Cloud Build and ACR Tasks run their step graphs on `sim/buildrun`

Cloud Build ran its steps one after another, ignored `waitFor`, step
timeouts, tolerated failures, `script`, volumes and most of the substitution
rules, reported no `results` and pushed `images` without their digests;
ACR Tasks ran its own copy of a step graph.

- **One graph runner.** `buildrun.Run` starts each step once the steps it
  depends on succeed and cancels the rest with the first failure as the
  cause, so a service reads why a step stopped from `context.Cause`. Cloud
  Build maps `waitFor` onto it (empty for every earlier step, `-` for none),
  ACR Tasks map `when`.
- **Every documented rule, before the build queues.** `cbAdmitBuild` holds
  the steps, volumes, timeouts and substitutions to the vendored pages and
  answers INVALID_ARGUMENT, so a build the real service refuses never
  starts. A step's own shell variable is `$$NAME`; a bare `$NAME` is a
  substitution and must be defined.
- **Clients spell enums two ways.** The Go client's REST transport sends
  `substitutionOption` as its number and gcloud sends its name; the build
  reads both.
- **The digest comes from the engine's status line.** The containerd image
  store sends no aux push result, only the `<tag>: digest: <digest> size:
  <n>` status both image stores print, so `buildrun.Push` reads that.
- **A push always carries `X-Registry-Auth`.** moby refuses a push without
  the header, so `buildrun.Push` sends the empty `AuthConfig` the docker CLI
  sends for a registry it holds no login for.

## DynamoDB export and import move their data through Amazon S3

`ExportTableToPointInTime` answered `COMPLETED` at once and wrote nothing to
the bucket, `ImportTable` created an empty table, and point-in-time recovery
was a flag that restored the table as it stood at the call.

- **Point-in-time recovery keeps the table's history.** While it is enabled,
  every item change the stream capture sees also goes to a per-table
  `kvstore.ChangeLog` trimmed to `RecoveryPeriodInDays` (1 to 35). A table
  at a time in the window is its items now with every later change undone,
  which serves `RestoreTableToPointInTime` with `RestoreDateTime` or
  `UseLatestRestorableTime`, a full export at a past `ExportTime`, and an
  incremental export, which writes each item's net change over a period of
  15 minutes to 24 hours. Deleting such a table keeps a `SYSTEM` backup
  named `<table>$DeletedTableBackup`, and `ListBackups` filters by
  `BackupType` and creation time. The Smithy `BackupName` pattern has no `$`,
  so `dynamodb.supplement.json` admits the suffix the guide names.
- **Export and import run as background jobs over the caller's own Amazon
  S3 calls.** Each answers `IN_PROGRESS` and finishes in a job that resumes
  after a restart. The job starts once the response is written: a short
  import had settled `FAILED` before its own ImportTable answered. The job calls Amazon S3 through `awsCallResponse` as the
  requester, so the bucket's policy, owner check and encryption settings
  apply as they would to the caller, and an Amazon S3 refusal ends the job
  `FAILED` with that error.
- **The objects follow `ddb-export-output.md.gz` and the import pages.** An
  export writes `_started`, a gzipped data file in DynamoDB JSON or Amazon
  Ion, `manifest-files.json`, `manifest-summary.json` and their checksums
  under `AWSDynamoDB/<export-id>/`; `ExportManifest` names the summary. An
  import reads every object under the prefix, uncompressed, GZIP or ZSTD,
  in DynamoDB JSON, Amazon Ion or CSV, creates the table `CREATING`, and
  logs each item it refuses to the `/aws-dynamodb/imports` log group.
  BUG-4039 holds the details no vendored page fixes.
- **Amazon S3 answers `NoSuchBucket` on object routes.** An object request to
  a bucket that did not exist fell through to the mux's plain-text 404; the
  four object dispatchers answer the S3 error document first.

## DynamoDB Streams feeds AWS Lambda through its own API

The simulator served no DynamoDB Streams API, so an AWS Lambda event source
mapping over a table's stream was stored and never polled.

- **A table's change capture is a `kvstore.ChangeLog`.** `PutItem`,
  `UpdateItem`, `DeleteItem` and the Time to Live sweeper append a record
  to the open stream's log, and a write that changes nothing appends none,
  as `ddb-streams.md.gz` says. `ChangeLog.Trim` drops records past the
  24-hour retention, and a disabled stream expires 24 hours after it
  closed. Re-enabling a stream opens a new one with a new label.
- **Iterators carry their position.** A shard iterator encodes the stream,
  the shard, the position and its issue time, so `GetRecords` needs no
  server-side cursor, and refuses an iterator older than 15 minutes with
  `ExpiredIteratorException`.
- **AWS Lambda reads a stream as a client does.** The poller calls
  `GetShardIterator` and `GetRecords` as the function's execution role,
  through the same engine (`lambda_stream_batch.go`) that reads Amazon
  Kinesis shards: batching, retries, bisection, the on-failure destination
  (`DDBStreamBatchInfo`), tumbling windows and the parallelization factor,
  which keeps each item's records on one poller. Only the read and the
  event shape differ per source.
- **IAM and AWS CloudTrail name the stream's service.** The actions are
  `dynamodb:*` on the stream ARN, which the authorizer reads from the
  iterator for `GetRecords`; CloudTrail records the calls from
  `dynamodbstreams.amazonaws.com`, `GetRecords` and `GetShardIterator` as
  data events. BUG-4035 holds what no vendored page fixes.
- **Kinesis Data Streams for DynamoDB reads the same capture.** Every item
  change that reaches the stream log also goes to the table's ACTIVE
  Kinesis destination, with both images and `ApproximateCreationDateTime`
  in the destination's precision, milliseconds unless the enable or an
  update asks for microseconds. Enabling requires the stream to exist,
  refuses a second destination, and creates the service-linked role
  `AWSServiceRoleForDynamoDBKinesisDataStreamsReplication` the record
  writes go through (`ddb-kds-iam.md.gz`); disabling leaves the destination
  listed as `DISABLED`. BUG-4038 holds what no vendored page fixes.
- **An error's model comes from X-Amz-Target where every request has one.**
  DynamoDB Streams signs as `dynamodb`, like DynamoDB. The generated
  `awsModelsBySigningName` lists only models whose requests can arrive
  without an `X-Amz-Target`, so two awsJson-only models may share a signing
  name with no path rule, and the error writer reads their model from the
  target.

## A crashed AWS Lambda runtime resets its execution environment

A function that crashed or timed out during the Invoke phase lost its
execution environment: the next invocation started a new container with an
empty /tmp, a new log stream and a cold start's `Init Duration`, where AWS
Lambda resets the environment and re-runs Init inside the next Invoke phase.

- **The reset shuts down the runtime and keeps the environment.** Lambda
  ends the runtime container, gives the Runtime API sidecar a fresh runtime
  state, and returns the environment to the pool. The next invocation starts
  a new runtime in it and counts that suppressed init inside `Duration`, with
  no `Init Duration` line, as `lambda-runtime-environment.md.gz` describes.
- **/tmp outlives the runtime.** Each environment binds a directory of its
  own at /tmp, because "the Lambda reset does not clear the /tmp directory
  content"; the sandbox profile's tmpfs died with the container. The size
  limit the tmpfs carried went with it (BUG-4033), and `sim.SandboxProfile`
  lost its `TmpfsSize` field, which nothing else used.
- **A reset environment reports no exit.** The pool retires an idle
  environment whose workload exits, so `Exited` answers for the environment,
  not for the runtime it shut down. BUG-4034 holds the extension and
  telemetry events a reset sends.

## Amazon SNS reaches its AWS managed endpoints through their APIs

Amazon SNS delivered to Amazon SQS, AWS Lambda and Amazon Data Firehose by
calling the services' functions directly and checking their resource
policies itself, so no delivery could meet a throttle or a server error, and
the delivery policy for AWS managed endpoints never retried anything.

- **Each delivery is an API call.** SNS calls SQS `SendMessage` and Lambda
  `Invoke` (`Event`) as `sns.amazonaws.com` on behalf of the topic, and
  Firehose `PutRecord` as the subscription's `SubscriptionRoleArn`, through
  `sim.Server.Call`. The receiving service authorizes the call and answers
  in its own shapes.
- **What the endpoint answers decides the retry.** A 429 or 5xx answer is
  retried under the delivery policy, and any other refusal is final, as
  `sns-message-delivery-retries.md.gz` states. A throttled Firehose record
  moves onto the policy for customer managed endpoints.
- **Firehose answers `ServiceUnavailableException` with 503**, the status
  `firehose.smithy.json.gz` gives it, instead of 400. BUG-4031 and BUG-4032
  list what remains.

## A throttled function leaves S3 Batch Operations and S3 Object Lambda no answer

Amazon S3 Batch Operations and S3 Object Lambda dropped the error AWS Lambda
returns when it refuses an invocation, and read the empty answer as the
function's own.

- **A Batch Operations task without a result is redriven.** A task the
  function's answer leaves out takes the answer's `treatMissingKeysAs`,
  which defaults to `TemporaryFailure` (`s3-batch-ops-invoke-lambda.md.gz`),
  not `PermanentFailure`. A throttled invocation answers nothing, so its
  task takes the same default and runs again before the job completes. An
  answer that is not JSON fails its task with the page's "Invalid JSON
  returned in Lambda payload".
- **An Object Lambda read without `WriteGetObjectResponse` answers 500.**
  Whether the function returned early, failed or never ran, the caller
  receives 500 (Internal Server Error), as `s3-olap-writing-lambda.md.gz`
  states, never the untransformed object. BUG-4030 lists the details no
  page fixes.

## Cloud NAT allocates its automatic addresses

A Cloud NAT whose `natIpAllocateOption` was `AUTO_ONLY` held no external
address, so its logs carried no `nat_ip`, a call through it reached Cloud
Audit Logs from the sidecar's address, and `getRouterStatus` and
`getNatIpInfo` answered nothing about it. It follows
`cloud-nat-ports-and-addresses.md.gz`: each address offers 64,512 source
ports, a VM takes `minPortsPerVm` (64 by default), so the NAT holds
⌈VMs × ports per VM ÷ 64,512⌉ addresses. The VMs it serves are the running
instances without an external address in the subnetworks it covers. It adds
addresses as they become needed and, since it never moves a VM between
addresses, keeps them until no VM uses any port, when it removes them all.
A switch to manual assignment, or the router's deletion, releases them.

The allocation lives in its own store and leases its addresses again after a
restart. The simulator brings it up to date wherever the address shows: the
NAT's flow logs, caller attribution, `getRouterStatus` (`natStatus` with
automatic or user-allocated addresses, the VM count and `minExtraNatIpsNeeded`
for a manual NAT short of addresses) and `getNatIpInfo` (each address's mode,
and `IN_USE` for the ones the VMs need).

A manual NAT whose `natIps` named its address by a URL on the client's own
endpoint, as gcloud writes it, translated to no address; both paths now
resolve the reference whatever its host. BUG-4024 tracks the automatic
addresses' names in the address list and `getNatMappingInfo`.

## Event-driven Container Apps jobs start on their scale rules

A Container Apps job with `triggerType: Event` started only through the `start`
operation, and `eventTriggerConfig.scale` did not round-trip at all. The job
now stores its scale (`pollingInterval`, `minExecutions`, `maxExecutions`,
`rules`) as written and evaluates it every polling interval (30 seconds by
default) as a KEDA ScaledJob does with the default scaling strategy, the
strategy Container Apps leaves no way to change. The rules come from the
vendored KEDA ScaledJob page and its pinned sources (`keda-scaledjob-spec.md.gz`,
`keda-scaledjob-metrics.go.gz`, `keda-scale-jobs.go.gz`):

- a rule is active when its length exceeds its activation threshold
  (`activationQueueLength`, `activationMessageCount`, 0 by default), and asks
  for length ÷ target executions, held to `maxExecutions`; of several rules
  the one with the longest queue decides;
- below `minExecutions` running executions the job starts the shortfall,
  whatever the queues hold;
- otherwise it starts the lesser of the queue length and the asked-for count
  less the executions running beyond the minimum.

`azure-queue` rules read the queue through Get Queue Metadata, or through Peek
Messages under `queueLengthStrategy: visibleonly`, counting every message once
32 or more are visible (`keda-scaler-azure-storage-queue.md.gz`);
`azure-servicebus` rules read the entity's active messages, both with the
reader the app scaler already used and the job's own secrets and identity.

The Terraform case surfaced a second fault: a queue created through Azure
Resource Manager (`queueServices/default/queues`, which `azurerm_storage_queue`
writes) lived in a store of its
own that the Queue service never read, so the data plane answered
`QueueNotFound` for it and a queue the data plane created was missing from the
ARM list. Both now read and write the Queue service's queue; the ARM `Get`
reports its `approximateMessageCount`, and a migration moves the queues
earlier builds stored apart into the Queue service.

## Deleted storage accounts stay listed for their recovery period

Deleting a storage account removed its tables and nothing else, and the
`deletedAccounts` list and get always answered empty, so an account created
again under the same name served the old account's containers, blobs, shares,
files and queues. `storage-account-recover.md.gz` keeps a deleted account
recoverable for 14 days unless a new account takes its name. The simulator
now records the deleted account (`storageAccountResourceId`, `location`,
`creationTime`, `deletionTime`, `restoreReference`) on deletion, lists it
under the subscription and gets it in its location, and keeps its data for the
period. When the period ends, or a new account takes the name, it purges the
account's blobs, blocks, containers, shares, files, queues and tables,
retained soft deletions included, with the containers, shares and tables
Azure Resource Manager listed under it. A storage account update no longer
resets the account's `creationTime`. BUG-4026 tracks recovery itself.

The same page says deleting an account removes its linked private endpoints,
which the simulator had left in place, each still holding its network
interface and address in the subnet. Deleting the account now deletes every
private endpoint whose connection names it, as an endpoint's own delete does:
its DNS zone groups and their records, its connections and its network
interface.

## Public addresses keep their leases across a restart

The public IPv4 pools in `sim/ipam` live in memory, and nothing leased the
stored resources' addresses again when a persistent simulator restarted, so
its next allocation handed out an address a stored resource still held: a
Google Cloud address reserved after a restart took `8.34.210.2` from one
reserved before it. `ipam.Restore<Cloud>PublicIPv4` now leases a stored
address to its owner, leaving one outside the pool or already leased alone,
and each simulator calls it from its serving-start hook before anything
allocates: Google Cloud for reserved addresses, instance access configs and
global forwarding rules; AWS for Elastic IP addresses and NAT gateway
addresses; Azure for public IP addresses and App Service Environment
outbound addresses. Each cloud's restart test allocates once on each side of
the restart and asserts the two differ.

Deleting a global forwarding rule released its address even when the rule
only used a reserved address; it now releases only an address it leased
itself, as deleting an instance already did.

## Private Azure subnets withhold default outbound access

A subnet's `defaultOutboundAccess` was neither stored nor honoured, so every
machine without a NAT gateway reached the outside. It follows
`vnet-default-outbound-access.md.gz`:

- The subnet stores the property as written; unset means the earlier API
  versions' implicit default outbound access.
- Azure decides a machine's access when it allocates the machine, and records
  it in the interface's read-only `defaultOutboundConnectivityEnabled`. The
  simulator sets that field when it creates the machine and when it starts
  one from `deallocated`, so a subnet made private, or public again, reaches
  a running machine only after a deallocation, as the page says.
- A machine without default outbound access and without an explicit method
  gets no default route (`sim.NoGateway`). The explicit methods are the
  page's four: a NAT gateway on the subnet, a public IP address on the
  interface, a backend pool of a standard load balancer an outbound rule
  covers, or of a basic public load balancer. Writing an interface or a load
  balancer re-routes only the running machines it touches.
- The page keeps same-region Azure Storage reachable from a private subnet.
  The simulator serves every endpoint from one front-end address, so it
  cannot open Storage alone; BUG-4023 tracks that.

The SDK test proved two framework gaps on the way. The interface PUT built
its record from the request alone and dropped the read-only `virtualMachine`
reference on every rewrite; it now keeps the stored read-only fields. And a
machine's namespace holder outlives a stop, so `ContainerBackend.Restart`
left the route its previous placement set; it now reapplies the workload's
gateway and routes to a holder that kept running, resolving the empty gateway
to the network's own.

## Amazon ECS services replace tasks whose container health check fails

The service scheduler replaced only tasks whose Elastic Load Balancing target
failed, so a task whose essential container reported `UNHEALTHY` kept
serving. It follows `ecs-services.md.gz` and
`ecs-service-definition-parameters.md.gz` now.

- **A failed container health check makes the task unhealthy**, after the
  service's health check grace period, which covers container and load
  balancer checks alike. The stop carries the reason `Task failed container
  health checks` (BUG-4022 tracks its source).
- **A task with an essential health check counts as healthy only once it
  reports `HEALTHY`**, so the unhealthy task stops once its replacement
  passes, as the page orders.
- **A health change wakes the scheduler**, and so does the end of the grace
  period, rather than the next unrelated reconciliation.
- **An unhealthy replacement gives way.** When `maximumPercent` leaves no
  room, the scheduler stops unhealthy tasks oldest first, so the first
  unhealthy task leaves and the service returns to its desired count.

## Kinesis event source mappings parallelize shards, aggregate windows and read consumers

An Amazon Kinesis event source mapping read each shard with one poller
whatever its `ParallelizationFactor`, dropped `TumblingWindowInSeconds`
from the mapping altogether, and never read a stream consumer's ARN.
`with-kinesis.md.gz`, `services-kinesis-windows.md.gz` and
`services-kinesis-create.md.gz` set all three.

- **A shard runs `ParallelizationFactor` pollers.** Each handles the records
  whose partition key's MD5 hash, the one Kinesis Data Streams maps keys by,
  falls to its slot, so one key's records stay in order while two keys'
  batches run at once. Each slot keeps its own checkpoint, and a shard's
  children open once every slot read it to its end.
- **A change of factor loses nothing.** Keys move between slots, so every
  slot restarts from the earliest checkpoint any slot held; a record some
  slot handled may come again, as Lambda's at-least-once delivery allows.
- **A tumbling window aligns on its size.** A record belongs to the window
  its arrival time falls in, counted in multiples of the window from the
  epoch. Each invocation carries `window`, `state`, `shardId`,
  `eventSourceARN`, `isFinalInvokeForWindow` and `isWindowTerminatedEarly`,
  and an answer without `state` fails the invocation.
- **A window ends three ways**: a record past its end arrives, its shard
  ends, or 2 minutes pass after its end. Its final invocation carries no
  records and repeats until it succeeds; state above 1 MB ends the window
  early. BUG-4028 lists the choices the page leaves open.
- **A mapping reads an enhanced fan-out consumer.** A consumer ARN as
  `EventSourceArn` subscribes to each shard with `SubscribeToShard`, as the
  function's execution role, through `sim.Server.Stream`: an in-process call
  that hands the handler a writer whose every flush reaches the caller while
  the handler still runs. `awsEventStreamRead` decodes the event-stream
  frames and checks both CRCs.
- **Enhanced fan-out splits Kinesis Producer Library aggregates.** A record
  that opens with the format's magic number and ends with its message's MD5
  (`kpl-aggregation-format.md.gz`) splits into its user records, each under
  its own partition key. A user record whose explicit hash key, or the MD5 of
  whose partition key, falls outside the shard's range is dropped, as
  `kinesis-aggregation-potential-data-loss.md.gz` describes. BUG-4029 lists
  the event fields no source fixes.

## Cloud Run liveness probes shut a wedged container down

A container's `livenessProbe` read back on the wire and never ran. Each
service instance runs it once the container's startup probe passes, on
`replicas.Probe.Watch`, and `cloudrun-healthchecks.md.gz` sets what a
failure does.

- **`placement.Handle` gained `Kill`.** A failed liveness probe shuts the
  container down with SIGKILL, which neither `Stop` (SIGTERM, then the grace)
  nor `Cancel` sends. The container backend calls the engine's kill with
  `KILL`; the node agent serves `POST /v1/guests/{id}/kill` and
  `/members/{name}/kill`, which guestinit answers by killing the process
  group at once.
- **A killed instance takes no request.** It leaves service the moment its
  probe fails, before the container's exit reaches the revision's replica
  set, so the next request starts or picks another instance. The request
  it was serving ends with 503, as the page states, through the front
  end's answer to a dropped upstream connection.
- **The instance is replaced, not the container restarted.** The page says
  Cloud Run starts a new instance after the shutdown, so a sidecar's failed
  probe also stops the ingress container, which ends the instance.
- **Defaults come from the v2 `Probe`.** Period 10 seconds, timeout 1
  second, failure threshold 3; readiness probes share them.
- **Only services run it.** The health-check page covers services, and no
  source says what a job does with the field (BUG-4027).
- **A test tells SIGKILL from SIGTERM.** The test image's `/wedge` fails the
  probe and answers only on SIGTERM, so a 503 without its answer proves the
  kill, and a later request reports a different process ID.

## Cloud Run readiness probes gate traffic

A container's `readinessProbe` read back on the wire and never ran. Each
instance runs it once the container's startup probe passes, as
`cloudrun-healthchecks.md.gz` lays out, on `replicas.Probe.Watch`.

- **A failing probe takes the instance out of service without stopping it.**
  After `failureThreshold` failures in a row the revision's request routing
  passes the instance over, and a request waits in the pending queue, or
  starts another instance below the maximum; two passes in a row return the
  instance to service. A Cloud Run instance resource holds its request for
  the pending queue's minimum and answers 429 after.
- **Defaults come from the page.** Period 10 seconds, timeout 1 second,
  failure threshold 3, success threshold 2; the v2 `Probe` carries no
  `successThreshold`, so two passes always return an instance to service.
- **The probe's port is published** with the ingress and startup probe
  ports, since a host that routes no container address reaches it only
  there.
- **The Knative surface carries `livenessProbe` and `readinessProbe`**, so
  `gcloud beta run deploy --readiness-probe` reaches the revision.
- **A test proves the gate without timing it.** The test image answers
  `/unready` only after its second failing probe, which `Probe.Watch` sends
  only after it has acted on the first, and a later request reports how many
  probes passed before it arrived.

## Archived blobs are offline until they rehydrate

Set Blob Tier to `Archive` changed a label: the blob still read, copied and
took metadata like any other. An archived blob refuses Get Blob and every
modification outside the access tiers page's list with `BlobArchived`, and
comes back only through a rehydration on `sim/deadline`.

- **The tier stays `Archive` until the rehydration ends.** Set Blob Tier to
  an online tier answers 202, reports `x-ms-archive-status`
  `rehydrate-pending-to-<tier>` and `x-ms-rehydrate-priority`, and refuses
  another tier with `BlobBeingRehydrated`, as the Set Blob Tier reference's
  table lays out. Repeating the same tier with `High` raises the priority;
  nothing lowers it.
- **Each priority ends at its documented bound.** Standard ends 15 hours on,
  high one hour on.
- **A copy rehydrates into a new blob.** Copying an archived blob to an
  online tier creates the destination archived with a pending copy, and both
  complete together; the source stays archived.
- **A version or overwrite ends a rehydration.** A deleted current version
  becomes an archived previous version with no pending status, and an
  overwritten blob no longer awaits its rehydration's end.

## Azure Storage lifecycle management policies run

`managementPolicies/default` was stored and read back, and no rule ever
acted. Each policy runs on `sim/deadline`, once a day.

- **The schedule takes both ends of the documented bound.** The overview
  gives a written policy up to 24 hours before its first run and calls later
  runs periodic; the simulator runs 24 hours after each write and daily after
  each run, and a policy whose rules are all disabled has no run.
- **A run is the data plane's own operations.** It deletes through the
  function Delete Blob uses (versioning, soft delete and permanent delete
  alike), skips what an immutability protection or a lease keeps, deletes a
  current version only once its previous versions and snapshots are gone, and
  tiers only block blobs.
- **The cheapest due action wins.** Of all matching rules' due actions on an
  object, delete beats archive, archive beats cold, cold beats cool.
- **Each object reads its own clock.** A current version reads its last
  modification, creation or last access; a previous version the time it was
  written, which its version ID records; a snapshot its timestamp.
- **Access time tracking is the blob service's.** Turning on
  `lastAccessTimeTrackingPolicy` records when it was enabled, which a
  never-read blob's access condition reads; writes and the first read in a day
  set `LastAccessTime`, and a read returns a blob that a rule with
  `enableAutoTierToHotFromCool` cooled to hot, no more than once in 30 days.
- **Day-edge assertions sit a day away.** A run falls whole days after the
  policy was written and the objects date from the same second, so a test
  asserting an N-day condition checks days N−1 and N+1, never day N.

## The Recycle Bin keeps what EC2 deletes

Amazon EC2's `ListSnapshotsInRecycleBin` and the restore operations answered
from stores no retention rule fed, so a deleted snapshot either vanished or
sat in a bin no rule had asked for. The `rbin` service holds the rules,
and EC2's delete paths ask it what to keep.

- **Deletion consults the rules, never the other way round.**
  `DeleteSnapshot`, `DeleteVolume`, `DeregisterImage` and an instance's
  delete-on-termination volumes hand the resource to `ec2Discard*`, which
  keeps it for the longest retention period among the available rules that
  match its tags (`ebs-recycle-bin-factors.md.gz`) or deletes its data at
  once. A tag-level rule matches a resource carrying one of its tags; a
  Region-level rule matches every resource carrying none of its exclusion
  tags.
- **Both clocks run on `sim/deadline`.** One queue ends each binned
  resource's stay and removes its data; another ends a rule's unlock delay.
  A rule in `pending_unlock` refuses update and delete like a locked one, and
  re-locking it with the same delay cancels the pending unlock.
- **The shared `/tags/{arn}` route belongs to the signer.** Several REST
  services serve `GET /tags/{resourceArn}`; the Recycle Bin's handler claims a
  request only when its SigV4 credential scope names `rbin`.
- **The provider asks for the account.** `aws_rbin_rule` composes the rule's
  ARN from the caller's account, so its Terraform stack reaches AWS STS
  instead of skipping the account lookup.

## Field masks in sim/fieldmask and merge patch in sim/mergepatch

Twenty-seven files of Google Cloud update handlers each split an
`updateMask`, and each settled differently which spellings it accepted: some
only camelCase, some only snake_case, some both through a hand-written case
per field, and the Resource Manager project and tag updates through a
substring test that took any path containing `description` for the
description. `sim/fieldmask` reads every mask once.

- **One spelling inside the simulator.** `Parse` and `FromPaths` turn each
  path into lowerCamelCase, as protojson's FieldMask parsing does, so a
  handler switches on the JSON field names alone and a gRPC request's
  snake_case paths land in the same cases as a REST request's.
- **A path names a field and what lies below it.** `Has("labels")` holds
  for `labels.env`; a handler that replaces whole top-level fields reads
  `Fields`, and one that writes nested paths uses `Apply`.
- **Azure's merge patch lives beside it.** Container Apps applied PATCH
  bodies through its own RFC 7396 merge; `sim/mergepatch` holds it with the
  RFC's appendix A as its test.

## Certificates in sim/simca

Sixteen sites across the three simulators and two engines each drew a
serial, called `x509.CreateCertificate`, parsed the result back and wrote the
PEM. `sim/simca` holds those steps; each caller keeps the fields its cloud
documents in its own template.

- **The serial's width is the caller's.** `Serial(bits)` draws from
  [1, 2^bits): AWS Private CA and AWS Certificate Manager use 128 bits, Amazon
  RDS and Cloud SQL 127, the cache engine 63. A template without a serial gets
  128 bits. A certificate whose serial derives from its key (a service
  account key's ID, the Azure attested document's Region) keeps it.
- **One call signs both ways.** `Sign` issues under an authority, or
  self-signed when the issuer is nil, and returns the DER with the parsed
  certificate; `AuthorityTemplate` is a CA whose key signs certificates and
  revocation lists, and a caller adds digital signature where its cloud's
  authority carries it.
- **Persisted keys keep their encoding.** New keys encode as PKCS #8; the
  Amazon SNS signing key and the cache authority's key stay PKCS #1, as the
  stores that hold them already do.

## Long-running operations in sim/lro

Google Cloud's long-running, Compute Engine and Cloud SQL operations and Azure
Resource Manager's asynchronous operations each kept their own running-to-done
bookkeeping, wake-ups and restart handling. `sim/lro` now holds it.

- **The cloud keeps its record.** A tracker wraps a `sim.Store` of the
  cloud's own operation type, a google.longrunning `Operation`, a
  `compute#operation` record or an `AsyncOperationStatus`, and a function
  that says whether one still runs; the wire shapes stay where they were.
- **Ending is once.** `Finish` applies a settle only while the operation
  runs and announces the end to the waiters on its key, so a cancel and the
  work it cancelled cannot both write an outcome; a settle may leave the
  operation running to record progress, which wakes no one.
- **Work runs on `sim/bg`.** `Run` records the running operation and settles
  it with what its work returns; `Record` stores an operation its request
  already finished.
- **The caller bounds a wait.** `Await` returns once the operation ended or
  the caller's context did; Compute Engine's two-minute `wait` and an Azure
  resource-group delete waiting on a provider's operation set their own
  limits.
- **Restarts settle by cloud.** `Recover` hands each operation a previous
  process left running to the cloud: Azure Resource Manager fails it with
  `OperationInterrupted`, and Google Cloud's operations resume from the
  resources whose state drives them. Trackers over several stores share one
  ended signal, so `WaitOperation` serves every Google Cloud operation store.
- **A tracker announces its store key.** Cloud SQL keys an operation by
  project and name, so the audit record of a Cloud SQL call waits on that key
  rather than the operation's name before it writes the closing entry.

## Time-bounded deletions in sim/deadline

Azure Key Vault recorded a `scheduledPurgeDate` and never purged, an AWS KMS
key stayed `PendingDeletion` past its `DeletionDate`, an AWS Secrets Manager
secret outlived its recovery window, and Cloud Storage soft delete and Cloud
KMS version destruction settled lazily when a read happened to look.
`sim/deadline` now holds every such deadline.

- **One queue, one timer.** A queue persists each key's due time in a
  `sim.Store` under a key that sorts by time, and arms one `sim/bg` timer
  for the earliest. `Start` re-arms from the store, so a deadline that passed
  while the simulator was down settles at start.
- **The record decides.** The settle callback receives the key and the due
  time it was scheduled for and acts only if the record still awaits that
  deadline, so a restore, a cancelled deletion or a rescheduled date that
  raced the timer leaves the record alone.
- **Records from before the queue.** A `sim.Migrate` step per service
  enqueues the soft-deleted records already in a persisted database; an AWS
  KMS key or Secrets Manager secret deleted without a recorded date waits
  the default period from the upgrade.
- **Due times are whole seconds.** The services report the date in seconds,
  so the queue holds the same truncated instant the response carried and the
  callback's comparison matches.
- **Key states from the documentation.** A key pending deletion refuses
  management operations with `KMSInvalidStateException` and cryptographic
  ones with `DisabledException`, both "is pending deletion."
  (`kms-key-state.md.gz`); a multi-Region primary with replicas waits in
  `PendingReplicaDeletion` with no `DeletionDate` (`kms-deleting-keys.md.gz`).
- **Azure Storage fixes the expiry at the deletion.** A soft-deleted blob,
  container or share keeps the retention period in force when it was deleted
  (`storage-blob-soft-delete.md.gz`, `storage-files-soft-delete.md.gz`), and
  `RemainingRetentionDays` counts down from it, a part day as a whole one. A
  soft-deleted container files its blobs under its own version, apart from a
  new container of its name, and Restore Container moves them back; deletes
  through Azure Resource Manager honour the same policies as the data plane.
- **An overwrite keeps the prior state.** Under blob soft delete, Put Blob,
  Put Block List and Copy Blob over a blob keep its state before the write as
  a soft-deleted snapshot with the period in force, which Undelete Blob
  restores; a write over a soft-deleted blob of another type deletes its
  soft-deleted data permanently (`storage-blob-soft-delete.md.gz`). Neither
  applies in a hierarchical namespace or with blob versioning on.
- **Every write to a versioned blob keeps a version.** With
  `isVersioningEnabled` on the blob service, Put Blob, Put Block List, Copy
  Blob, Set Blob Metadata and Snapshot Blob file the current version as a
  previous version at `?versionid=<id>` and answer `x-ms-version-id`; Delete
  Blob leaves only previous versions, a delete by version ID soft-deletes the
  version under blob soft delete, Undelete Blob restores versions without
  making one current, and a copy from a version promotes it
  (`storage-blob-versioning.md.gz`). List Blobs and Find Blobs by Tags name
  each version's `VersionId` and mark the current one. A snapshot or version
  SAS signs the `snapshot` or `versionid` its request addresses, deleting a
  previous version takes the SAS `x` permission or the
  `deleteBlobVersion/action` data action.
- **Immutable storage protects what its policy names.** A container-level
  WORM policy refuses the overwrite, metadata write, property write and
  snapshot of every blob in its container, and its delete until the interval
  since the blob's creation runs out (`storage-blob-immutable-container-level.md.gz`).
  A container created with `immutableStorageWithVersioning`, or migrated to it
  through `BlobContainers_ObjectLevelWorm`, stamps each version a write
  creates with the policy the write names or the container's default; an
  overwrite then makes a new version, and each version's own policy and legal
  hold refuse its delete and metadata write
  (`storage-blob-immutable-version-level.md.gz`). The migration fails without
  a container-level policy and stamps the blobs the container held. Get
  Container Properties and List Containers report the policy, the legal hold
  and version-level support. An account created with
  `immutableStorageWithVersioning` turns blob versioning on, gives every
  container version-level support, and stamps a version with its default
  policy when neither the write nor the container names one, unless the
  default is Disabled; the support stays as the account's creation set it,
  and an update changes only the default policy.
- **A vault's protections only tighten.** Key Vault refuses, with the
  `BadRequest` messages public captures quote, any request that sets
  `enablePurgeProtection` to false, turns soft delete off on an existing
  vault, or moves `softDeleteRetentionInDays` once set; a create that names
  no soft-delete setting turns soft delete on at 90 days, and a PUT that names
  none keeps the vault's. Purge protection refuses every purge: the deleted
  vault's with `MethodNotAllowed`, and each deleted key's, secret's and
  certificate's with the data plane's 403 `Forbidden`, whose message ends in
  the vault's name and location.
- **A share lease is one lease on every plane.** Lease Share through the
  resource provider, Lease Share and Lease File on the Files data plane, and
  every read and write the lease guards run one engine that follows the
  outcome tables of Microsoft's Lease Share and Lease File references: a lease
  is available, leased, breaking, broken or expired, the record outlives its
  clock so a holder can renew an expired lease, and each refusal carries the
  Files error code (`LeaseIdMissingWithFileShareOperation`,
  `LeaseNotPresentWithFileLeaseOperation`, …) rather than its Blob cousin. A
  share snapshot holds its own lease, and Delete Share takes snapshots only as
  `x-ms-delete-snapshots` or the resource provider's `$include` says. The Blob
  lease engine keeps the same table: a breaking lease takes no renew, a broken
  lease keeps its ID for its holder to release, and a write naming an ended
  lease answers `LeaseLost`.
- **A deleted vault keeps its name.** A create over a soft-deleted Key
  Vault's name is refused in the default mode, since the deleted vault still
  holds its keys, secrets and certificates under that name; `createMode:
  recover` brings the vault back as it stood when deleted, whatever the
  request's other properties say (`az keyvault recover` sends a bare
  standard SKU), and cancels its purge. A deleted vault reports its tags and
  purge protection.
- **A deleted share keeps all of its contents.** Under a share
  delete-retention policy, Delete Share files the share's snapshots,
  directory and file records and permissions under the deleted share's
  version with its files, apart from a new share of its name; Restore Share
  brings them all back, and the expiry deletes them all
  (`storage-files-soft-delete.md.gz`). A share's access tier and root squash
  survive the round trip too.
- **One container, one share, on both planes.** A container or share
  created, changed, restored or deleted on the data plane is the same
  resource through Azure Resource Manager, and an ARM update reaches the data
  plane. The ARM lists serve `$filter`, `$maxpagesize` with a `$skiptoken`
  `nextLink`, and the soft-deleted containers (`$include=deleted`) and shares
  (`$expand=deleted`) from the data plane's own records, with `version`,
  `deletedTime` and `remainingRetentionDays`; `$expand=snapshots` lists share
  snapshots by `snapshotTime`, a share create under it takes one, and
  `x-ms-snapshot` reads or deletes one. FileShares_Restore and
  BlobContainers_Lease run the data plane's own Restore Share and lease
  engine, and an ARM container read takes its lease state from the data plane
  at read time, since a lease expires on its own clock.
- **Coordinates in the environment.** Python reads `no_proxy` before
  `NO_PROXY`, so a gcloud command routed to a regional host through
  `HTTP_PROXY` clears both, or an inherited `no_proxy` naming loopback sends
  it to a name nothing resolves.

## Asymmetric cryptography in sim/simkms

AWS KMS, Cloud KMS and Azure Key Vault each carried their own key
generation, encodings and signing, and each lacked what the others had: AWS
KMS generated `ECC_SECG_P256K1` keys on NIST P-256 and held no SM2 material,
Cloud KMS refused secp256k1 and every post-quantum signer, and Key Vault kept
no private half for an EC key, so it could not sign with one. `sim/simkms`
now holds the asymmetric primitives once, and the three services call it.

- **Libraries.** `github.com/decred/dcrd/dcrec/secp256k1/v4` backs secp256k1,
  `github.com/emmansun/gmsm` SM2, SM3 and the SM2PKE ASN.1 form, and circl
  ML-DSA and SLH-DSA. Go's `crypto/x509` encodes neither secp256k1 nor SM2, so
  `simkms` writes their PKCS #8 and SubjectPublicKeyInfo itself; OpenSSL reads
  both back as `secp256k1` and `SM2`.
- **Tests verify with a second implementation where one exists.** The SDK,
  CLI and Terraform tests check signatures offline: gmsm verifies the ML-DSA
  and SLH-DSA signatures circl made, and decred the secp256k1 signatures
  `crypto/ecdsa` made, so a bug in the signer cannot pass its own check. SM2
  has gmsm alone.
- **Symmetric Key Vault keys.** An oct or oct-HSM key encrypts, decrypts,
  wraps and unwraps with AES-GCM, AES-CBC (with or without PKCS #7 padding)
  and AES Key Wrap, and signs with HS256, HS384 and HS512
  (`keyvault-about-keys-details.md.gz`). An algorithm whose name fixes a key
  size refuses another; `CKM_AES_KEY_WRAP` takes any. Key Vault chooses the
  AES-GCM nonce and answers it with the tag, which the Azure SDK for Python
  documents and whose remote encrypt sends no IV, and an AES-CBC encrypt
  without an IV gets a fresh one.
- **SM2DSA.** A RAW message is hashed as SM3(Z_A || M) under the default
  distinguishing ID `1234567812345678`; a DIGEST is signed as given, so a
  caller may use its own ID (`kms-offline-operations.md.gz`).
- **Encryption context.** AWS KMS binds the context into the symmetric
  ciphertext as additional authenticated data, a length-prefixed encoding of
  the pairs in key order, and an empty context binds nothing, so blobs sealed
  before the change still open. Decrypt, ReEncrypt and the data key
  operations need the same context, and the data key operations refuse an
  asymmetric key.
- **Persisted keys.** An `ECC_SECG_P256K1` key created before the change keeps
  its P-256 material; only keys created after it lie on secp256k1.
- **JWK coordinates** span the curve's whole field (RFC 7518 section
  6.2.1.2), and Key Vault's `PS256`, `PS384` and `PS512` salt is the hash
  length (section 3.5) where Go's default salt was the maximum.
- **Test environments.** The gcloud suite installs its alpha and beta
  components from `dl.google.com`, the Terraform suites their providers from
  `registry.terraform.io`, and the Azure Terraform suite's gateway names
  resolve under `*.localhost`, which CI's resolver answers with loopback and a
  plain resolver does not.

## Specification refresh by origin

The daily specification refresh failed on every run from late November. It
sent every row of the AWS `SOURCES.md` table to `fetch-aws-spec.sh` as an SDK
model, and stopped at the first user-guide page, while the vendored AWS corpus
had grown to user-guide pages, docs.aws.amazon.com pages, CloudWatch captures,
OCSF dossiers and single source files of AWS's own clients. Azure's Kudu
sources would have reached `fetch-azure-spec.sh` the same way. The refresh
chose each row's fetcher by the origin the row names, re-ran a fetcher that
vendors a family of rows once, and refreshed the hand-vendored source files
through `scripts/fetch-github-source.sh`; an origin with no fetcher failed the
run by name. A fetcher that failed recorded the failure and the other drifted
rows still refreshed, where `set -e` had ended the run at the first.

The freshness check took whatever `gh api` printed as the upstream commit, and
gh prints a refusal's JSON body on stdout, so a 403 or a rate limit read as
drift on every row. Only a 40-hex commit ID counts as an answer; anything else
is an upstream the check could not read.

Microsoft Learn serves a page's Markdown in two shapes, one whose front
matter names `git_commit_id` and a short one without it, and the check read
"names no git_commit_id" for whichever pages got the short one that day. The
HTML rendering names the commit in `<meta name="git_commit_id">` every time;
`scripts/lib/learn-commit.sh` reads it there when the Markdown does not. The
public MicrosoftDocs/azure-management-docs repository went away, and the
Azure Container Registry pages vendored from it moved to their Learn pages at
the same commits.

## CloudWatch metric persistence

Persisting NAT and API usage metrics read and rewrote every sample in each
series under a single store lock. On the Scaleway guest, the writer was decoding
a series while signed ECS calls and NAT reports queued behind it. The simulator
appended one indexed SQLite row per new sample and continued reading the old
series without rewriting them. The real SQLite regression exercised concurrent
appends, reads and listings across both layouts.

## ECS-managed volume authorization

An ECS workspace launch reached the infrastructure role and failed at
`ec2:CreateVolume`. IAM exposed the published AWS-managed volume policy and
evaluated its permissions. ECS supplied the service-managed tags on the
volume it created, which let the same role clean up that task's volume.
The deferred snapshot restore fixture also exercised CreateTags and verified
both ECS-managed tags after hydration.

## Simulator CI coverage

The AWS browser checks exercised the visible authenticated account panel and
its real sign-out button. The CloudWatch Logs shape check followed the dated
Essentials read contract. The ElastiCache migration checks passed an explicit
60-second duration to Redis WAIT, which uses milliseconds on the wire.
The sidecar and RDS plugin builds used the immutable local image ID of their
restored bases to avoid registry quota failures. The Amplify freshness check
used the published Smithy model for Branch after its Markdown URL returned 404.
The signed runtime package check prefetched its pinned Alpine base with the
shared registry retries before running the package installation controls.
The browser jobs fetch the pinned passt package, Ubuntu 24.04's release
build, from the release pool of the Ubuntu archive and Ubuntu Ports, and keep
the verified package in the Actions cache: the live archive had timed out and
the dated snapshot that replaced it then answered 5xx for every attempt, so
only a cached copy keeps either host's outage out of the job.

## AWS console account controls

The AWS console exposed the signed-in operator on a keyboard-operable account
button and submitted sign-out through the real Shauth logout form. The account
panel retained the AWS principal and account ID alongside the Shauth identity.

## Cloud Logging startup migration

Google Cloud Logging migrated retained entries after Cloud Resource Manager
opened its project and folder stores. It applied legacy sink exclusions before
routing retained entries through the stored project hierarchy and finished before the simulator accepted
requests. A startup test used persisted legacy rows and an organization sink
to verify routing and retention across an upgrade.

## Runtime security patches

The simulator, sidecar and microVM-agent builders adopted Go 1.27.5. The
runtime images moved to Alpine 3.25 and installed exact signed packages from
its main repository through SHA-256 manifests for AMD64 and ARM64, including
OpenSSL 3.5.10-r0 and zlib 1.4-r0. Installation
rejected changed hashes or publication dates and versions younger than
24 hours. Both native architectures passed the package installation check.
The manifests included wget's complete dependency closure, so APK resolved
no floating package versions during an image build. The installer once sent
wget's errors into the headers file it parses and tried each package once, so
a dropped CDN request failed CI's runtime package check with a bare exit 1; it
retries a download in four bounded attempts and prints wget's error when the
last one fails, and every refusal names its reason. Linux build constraints
kept the guest-init and network sidecar executables and their kernel tests
out of Darwin package loads;
the Linux suites continued to build and exercise them.
Alpine removes a superseded package from its CDN, so a manifest that names one
fails every image build. `scripts/refresh-runtime-apks.sh` rewrote both
manifests to the versions APKINDEX lists, recording each file's SHA-256 and
Last-Modified time and refusing a version inside the 24-hour quarantine.
Alpine 3.25 ships clang 23 as its default compiler, and only the default
package installs the unversioned `clang`, so the engine build of Amazon RDS's
`AWSAuthenticationPlugin` installs `clang23` and `lld23`.

Bun keeps a nested copy of a package through an upgrade while the copy still
meets its parent's range. After the Fluent UI upgrade,
`react-motion-components-preview` 0.15.11 kept its own `react-motion` 9.16.4
under a `*` range, and every Azure console dialog crashed with "e is not a
function". `scripts/check-bun-lock-duplicates.ts`, run by CI's console job and
by the pre-commit hook on `ui/bun.lock`, fails on any nested copy where the
copy its parent would otherwise reach also satisfies the parent's range.

## Origin

The simulators came out of the sockerless monorepo as a fresh snapshot without
history. The per-cloud directories became `simulator-{aws,gcp,azure}` so
`go install` produces binaries with those names, and every module path moved
to `github.com/e6qu/sockerless-cloud/*`.

The simulators are a general-purpose reimplementation of slices of the clouds,
not a component of their first consumer. No image path, app setting or header
named after a consumer changes what a simulator does.

## The framework is one module

Each simulator once carried its own `shared/` copy of the framework, and the
copies drifted: fixes landed in one and never the others. The framework became
the `sim` module, pinned by pseudo-version like `ui-auth`. What is a cloud's
own stays in that cloud's module and reaches the framework through hooks: the
error writers (`AWSError`, `S3ErrorXML`, `GCPError`, `AzureError`), the AWS
JSON and Query routers, the sandbox profiles, the console coordinates
(`ConsoleOptions`, through which Azure registers its Microsoft Entra
federation broker), the request rewrites (Amazon S3's zonal virtual-hosted
addressing and Azure Resource Manager's case folding, both
`Config.RewriteRequest`), and the registry behaviours the three registries
disagree on (`BaseResponse`, `RefuseChunkedUpload`, `AdmitRepository`,
`Scope`, `Authorize`, `HydrateManifest`). A Google Cloud method served over
both REST and gRPC shares one implementation returning a gRPC status, which
the REST handler writes through `GCPStatusError`.

A pin must carry the working tree's content, and
`check-support-module-pins.sh` fails when it does not: `go.work` resolves the
tree, so a stale pin passes every workspace build while the installed binary
lacks the fix. A support-module change lands in two pushes — push, pin the
pushed commit, push again — and the pin moves onto the merge commit
afterwards, because a pin on a branch head stops resolving once the branch is
deleted. The scheduled dependency bump follows the same sequence: when
`make upgrade-deps` moves `sim` or `ui-auth`, the bump job pushes, pins the
simulators on that commit, and pushes again.

`sim.Main` is the startup every binary runs, described by a `sim.Program`: the
provider and default port, a `Configure` hook, the cloud's `Build`, and a
`Start` for what serves beside the HTTP port, returning a stop that runs after
the HTTP server shuts down. `sim.Main` binds the listeners before `Build` and
hands the build the resolved callback address: a persistent simulator resumes
its previous process's work during the build (Amazon ECS reconciles, Step
Functions executions, Lambda invocations), and when the address became known
only after the build, the sidecars memoized an empty port and every resumed
task failed. `ConfigFromEnv` reads `SIM_<PROVIDER>_PORT` ahead of
`SIM_LISTEN_ADDR`, so no binary rewrites a placeholder address.

## Mechanisms the simulators share live in sim

Each mechanism the three simulators built alone moved into one cloud-neutral
package, with wire shapes, error envelopes and names left in the cloud's
module. What each move taught:

- **`EnsureEngineBuild`**: a build holds a file lock named for its tag across
  processes as well as a lock within one. Two test binaries sharing an engine
  had built the sidecar's tag at once, and while the engine named the second
  result, the first found no image to create its container from.
- **`archive`**: every zip and tar extraction goes through an `os.Root` with a
  size limit; a string-prefix containment check let a sibling directory
  through.
- **`blobstore`, `sparse`, `Server.Payloads`**: an object's contents are not
  in its row, since a row is decoded whole on every read. A write is always a
  new file, written before the row that names it; the replaced file is
  released after, so a crash leaves at worst an unreferenced file the startup
  sweep removes. A file belongs to exactly one row; a copy writes its own. A
  server that does not persist records its temporary payload directories and
  removes them when it stops; it once left over a thousand behind in a long
  session.
- **`simjwt`, `oidcfed`**: one signing-key store and one cached, bounded
  external-issuer verifier.
- **`listq`**: a page token the simulator never issued is refused with the
  service's own error. Offset tokens let a create or delete between two page
  reads repeat or skip an item, so every AWS and Azure list pages through
  `KeyPage` (the last key returned behind a marker byte) and every Google
  Cloud list resumes strictly after the last item's sort values under the
  client's `orderBy` through `ColumnPage`, of which `KeyPage` is the
  one-column case. A token carries those sort values as bytes: carried as a
  string it lost non-UTF-8 keys, which Amplify's pagination test caught.
  `IntKey` replaced the AWS and Azure copies of the integer key spelling.
  BigQuery `tabledata.list` alone keeps a row-index token, because a table
  only grows between truncations (BUG-3448 holds the truncation case).
- **`kvstore`**: throughput token buckets, ordered read-write locks, TTL
  sweeping and change logs, behind Cosmos DB, Azure Table storage and DynamoDB.
  A requests-per-second limiter was rejected as a fake: provisioned
  throughput spends the units the request consumes.
- **`msgq`, `streamlog`, `delivery`, `cron`**: Amazon SQS, Pub/Sub, Azure
  Service Bus, Queue Storage and Cloud Tasks lease from one queue engine;
  Amazon Kinesis and Azure Event Hubs append to one partitioned log; push
  delivery persists each attempt and resumes after a restart; one cron
  evaluator fires EventBridge rules, EventBridge Scheduler schedules and Cloud
  Scheduler jobs in their time zones, Application Auto Scaling scheduled
  actions, Container Apps scheduled jobs and Logic Apps recurrences. `delivery.Post` keeps the receiver's answer, up to a mebibyte,
  so Amazon SNS's delivery-status log records it as `providerResponse`.
- **`lbplane`**: one load-balancer and front-end data plane that never follows
  a target's redirect and grades a probe by the cloud's own matcher. A
  forward that fails after the target's status reached the client says so
  with `ErrAnswerStarted`; callers that inferred it from what the error was
  not read a security-group refusal as a started answer, so three load
  balancers sent 200 and cut the stream where they document a 502 or 503.
- **`signals`**: one keyed change signal in place of nine hand-written
  channel maps, with one rule a waiter follows — take the channel before
  reading the state it guards — which its unit tests prove by racing a writer
  against a waiter. `sim.Announcing` wraps a store so every write announces
  itself.
- **`Wildcard`**: one `*` matcher, with `?`, escapes and case folding as
  options, behind five services' copies. Matchers whose syntax is
  segment-aware or richer (`**`, classes, alternation) keep their own.
- **`dbengine`** with `pgwire` and `mysqlwire`: the managed relational data
  plane of Amazon RDS, Cloud SQL and Azure Database for PostgreSQL. The MySQL
  relay answers an auth switch and, with no TLS to the engine, completes a full
  authentication under the engine's RSA key, so a refused login reaches the
  client as the engine's own 1045. The data plane holds a client's first
  connection until the engine accepts clients, so the Azure Database for
  PostgreSQL tests connect once after the create completes instead of
  retrying for three minutes.
- **`simkms`**: one AES-256-GCM seal, one RFC 5649 key wrap, and one
  "create the service's key on first use" under the store's `Upsert`. Each
  cloud's ciphertext keeps its own header and ends in the nonce and sealed
  bytes, so values sealed before the move still open. An AWS owned key gets
  its material under the store's lock, since two concurrent first uses once
  sealed under different material.
- **`logstore`**: log entries one row each, keyed by scope and arrival
  sequence. CloudWatch Logs moved from one row per stream that every append
  rewrote; Cloud Logging gained the `_Required` and `_Default` buckets, sinks,
  exclusions, views and routing to other projects, Pub/Sub, Cloud Storage and
  BigQuery; Azure Monitor Logs gained per-table retention. Retention goes by
  each entry's own timestamp, and the per-log row caps went with the move.
- **`dnsserver`**: one listener on UDP and TCP for every simulator; a cloud
  hands it a `Catalog` of the zones a query can see given where it came from.
  The package owns everything that is DNS rather than cloud.
- **`sim/sidecar`, `ipam`, `netrules`, `placement`, `machine`, `vminstance`,
  `nodeagent`, `fileshare`, `workload`, `replicas`, `revisions`**: see
  Execution and The service libraries below.

## Fidelity rules that came from bugs

Each rule below was paid for by a bug; together they are the checklist a new
handler is held to.

- **Answer with the state the call set, not the state its work reached.** S3
  Control's UpdateJobStatus answers Ready while the job runs on; a caller that
  wants the end state polls the status the service exposes.
- **A capture is a resource of its own.** CreateImage records the EBS snapshot
  its mapping names; DeleteSnapshot refuses it while an image maps it.
- **An address belongs to its instance until the instance is deleted.**
  `dbengine.ListenLoopback` keeps an identifier's loopback address through a
  stop; a delete releases it.
- **A delivery leaves a record.** A refused Amazon SNS delivery had left no
  trace, so a test watched 500 ms for an invoke that must not happen; the
  delivery-status log made the refusal observable.
- **Two APIs that publish one path are told apart by host.** Spanner's REST
  routes had lived under a `/spanner/v1/` the real service does not have,
  because Cloud SQL Admin publishes the same `/v1/projects/{p}/instances`.
  They are registered on `spanner.googleapis.com` instead, and the IAM gate
  and the audit log resolve Spanner's methods only for a call whose host names
  it. A client reaches that host through the simulator as its HTTP proxy, or
  at `spanner.<the simulator's host name>` under `.localhost`, the simulator's
  universe domain. The console reaches Spanner there, cross-origin, so the
  simulator answers CORS on a service host as Google's front end does, from a
  capture of that front end's answer. Every check that asks the route table
  whether a method publishes a call, the bearer check first among them, sees
  the canonical host too: one that saw the request's own host found no route
  for `spanner.localhost` and let it through without a credential.
- **A served count is not proof a handler exists.** A multi-segment wildcard
  counted Cloud Storage's per-object ACLs as served while `objects.get`
  answered them; a served method must reach a route naming its literal path
  segments.
- **A status speaks the operation's own enum.** A CloudWatch Logs anomaly
  detector reported `ENABLED`, which its enum lacks.
- **Mail honours a null MX.** A trimmed `.` MX record dialled port 25 on the
  local machine and landed an SNS confirmation in a parallel test's SMTP
  receiver.
- **A method the specification drops leaves the simulator**, as Cloud
  Storage's `channels.stop` did, whose handler had answered 200 without
  stopping anything.
- **A resource group goes with what it holds, and a resource lives in a group
  that exists.** Azure Resource Manager deletes a group as a long-running
  operation through each resource's provider and answers a request beneath a
  missing group `404 ResourceGroupNotFound` before any provider runs.
- **A job's log is its containers' output.** Cloud Run executions once wrote
  "Container started" lines no container printed.
- **A log read that fails says so**, and a drain retries without duplicating
  a line.
- **An unserved operation declares itself** with a 501 naming what is
  missing; the mux's 404 is indistinguishable from a missing resource.
- **A registered operation is not an implemented one.**
  `scripts/classify-sim-handlers.go` marks handlers that answer without
  reaching state, and the surface tables carry the marker.
- **An answer never invents the record it describes.** A member the simulator
  has no basis for is omitted rather than filled; an error reply carries no
  tracking identifier the simulator would have to mint.
- **Read the schema, not the floor comment.** Only a response whose required
  content the simulator would have to invent is declined. Published catalogues
  that can be read deterministically are vendored with source, retrieval and
  counts locked by a test (Azure WAF rule sets, interconnect locations, Cloud
  Armor expression sets, the AWS Price List's instance types, Elastic Load
  Balancing hosted zones).
- **A catalogue and a finding differ.** A published set exists whether or not
  anyone asks, so an empty answer is false; a finding is something an analysis
  detected, so an empty collection is true of a simulator that runs none.
- **Judge a route on every client.** The Go client sends `softDeleted=true`
  and gcloud `softDeleted=True`; `docker push` sends a blob in one `PATCH` and
  Podman sends it on the `PUT`, so Artifact Registry refuses the *second*
  write into a session, which is the chunking Google names.
- **Real clients decide what a document does not list.** Cloud Run's
  condition `reason` is enum-typed but incomplete; gcloud compares against
  the literal `Cancelled`. The validator leaves such fields unjudged with the
  evidence beside it.
- **The simulator is never stricter than the service.** Corrections to a
  model live in `specs/cloud-api/<cloud>/<document>.supplement.json`, each
  pinning the value it replaces and its evidence. An AWS enum that omits a
  value the service documents takes an `enum` correction pinned to the full
  value set it extends: `cloudwatch.supplement.json` adds the `IN_WARM_UP`
  evaluation state the alarm evaluation and warm-up pages list, which both
  `MetricAlarms` and `LogAlarms` report, instead of an allowlist line per
  alarm kind.
- **The validators judge three dimensions**: unknown fields, an omitted
  required member, and a value outside a declared enum (Azure's
  `modelAsString` enums permit others). Discovery expresses required-ness only
  for requests, so a test drives each insert with a required property removed.
- **Google Cloud wire types read back as Google writes them.** An int64 answers
  as a decimal string; an enum the Go REST clients send as its proto number
  maps to its name through one table-driven `protoEnum` (a number once read
  back as `"2"`, and comparisons with `MANUAL` never matched).
- **A workload's answer is not the cloud's.** The Azure validator skips
  responses served on a site's host or a container app's ingress FQDN.
- **An error shape is attested, never invented.** Where the service documents
  a refusal but not its code, the simulator carries the attested message with
  no leaf code. Each registry's `/v2/` answer and challenge was captured.
- **Two APIs onto one setting are one store.** Blob soft delete behind ARM and
  the data plane; Cloud Run v1 as a projection over the v2 stores; every
  Google Cloud gRPC and REST door over one store, crossed by a test.
- **A state and the event that explains it are one write.**
- **A filter the simulator cannot evaluate is refused**, since an ignored
  filter answers everything and reads as a result; a malformed page token or
  cursor is refused rather than read as none.
- **Optimistic concurrency holds the record until the write is done.** Of two
  writers carrying one etag exactly one writes; Cloud IAM, Secret Manager,
  Bigtable, Organization Policy and Spanner quorum changes each once let
  both through.
- **An asynchronous operation answers as its specification says.** An Azure
  operation declared long-running answers 202 and serves its result through
  the `Location` poll (azcore's no-op poller overwrites a pager with nil on a
  synchronous answer). Compute operations poll at
  `locations/{location}/operations/{id}`; every other provider uses
  `operationStatuses`.
- **A stubbed external dependency fails loudly and names itself.** Amazon SNS
  SMS and mobile push say they need a carrier or Apple's and Google's hosts.
- **A retention the service reports also bounds what the simulator holds.**
  Filtering expired rows out of answers alone let a deployment reach 21,409
  task rows and 1.2 million credentials; sweepers delete through
  `Store.Prune` 500 rows at a time. Where deleting would change an answer,
  the answer moves into what the client presents: a session token carries its
  expiration under the simulator's key.
- **A figure the service refreshes lazily comes from a cache**, as DynamoDB's
  DescribeTable counts do.
- **A resource the service moves through transitional states moves through
  them** (Kinesis consumers, Client VPN policies, resharding streams).
- **Engine work never runs under a store's write lock.** An `Update` callback
  returns what to remove and the caller removes it afterwards.
- **A trust policy is evaluated, and a federated identity verified, as AWS
  does**, against signed tokens and SAML assertions the tests mint
  (`testutil/samlidp`).
- **A request is authorized as the action AWS names, not as its operation.**
  The two differ for 94 operations; the unambiguous ones are generated from the
  Service Reference and the rest resolve from the request, down to each entry
  of a batch.
- **A key counts as built only where code writes its whole name.** A bare-word
  scan credited nine keys nothing built; the measure reads Go string literals
  through `go/ast` and credits only whole names, templated prefixes and the
  tables a populator writes under one service prefix. A generated wire table
  is never read as gate code.
- **Each service spells its keys, tags and errors its own way.** Amazon RDS has
  `rds:db-tag/` and no `rds:ResourceTag/`; tags are read from the member path
  each model serializes; an AWS error carries the message member its model
  declares, resolved per request.
- **A key that says who called is set only when someone else called**
  (`kms:ViaService`, `kms:GrantIsForAWSResource`).
- **A key about a source is read from the source** (a daemon's task
  definition, the DB instance a blue/green deployment clones).
- **An ARN is minted in the Service Reference's format**, so a policy naming it
  matches what the gate derives.
- **A resource that exists implicitly is not minted on reference.**
- **Maintenance may not end the service.** A persistence fault panics in a
  handler, where net/http answers 500; on a background goroutine a busy
  database ends the sweep, which resumes next pass.
- **A stopping simulator lets go of work in flight, and a request ends with
  the server.** Background steps return once their context is done and leave
  their work for the next process; the server's `BaseContext` is cancelled
  before `Shutdown`, so every long poll returns at once.
  `sim.LifetimeContext` gives work a request starts the server's lifetime,
  not the caller's.
- **A create is decided when it is accepted.** The AWS SDK retries a request
  its HTTP client stopped waiting for, and two provisionings of one Amazon RDS
  identifier once ran initdb on one volume; every create and rename claims its
  identifier before checking for the resource.
- **A create abandoned mid-request leaves no container.** A create that fails
  because its context ended removes whatever the engine made under the
  workload's name.
- **A test drives the production write path**, and a listing takes each key
  from the id the object is stored under.
- **An operation answers on every protocol its model declares.** The Go SDK
  speaks only rpc-v2-cbor to Amazon CloudWatch; operations without a CBOR
  route are served from their JSON handlers through generated shapes.
- **An operation names a type that exists.** Every Google Cloud long-running
  operation carries the metadata message its document declares; the
  constructor requires the builder.
- **An event reaches its subscribers because something emitted it.**
- **A subscription stays open as long as the cloud holds it** (Kinesis
  `SubscribeToShard`'s five minutes, declared with `sim.DeclareWait`).
- **AMQP is a byte stream**: a WebSocket message or TCP read can end inside a
  frame. A management reply link never receives the entity's messages.
- **A receive waits for its own event.** Service Bus REST receives, Pub/Sub
  `Pull` and Amazon SQS long polls wake on the entity's change signal and on a
  timer to the next moment the queue changes by itself; StreamingPull checks
  its stream is open before it leases, so a nack racing the client's
  cancellation cannot strand a message.
- **A query runs or is refused, never half-read.** The Log Analytics engine
  types every expression against the schema before reading a row; BigQuery
  once ran DML against a temporary copy and reported success while changing
  nothing, and once honoured one equality in WHERE.
- **A proxy's bound comes from the resource, and idle is not a deadline.**
  `lbplane` keeps `Upstream.Timeout` apart from `Upstream.IdleTimeout`.
- **A load balancer adds its own headers after the hop-by-hop ones are gone**,
  and a platform front end adds only the headers its documentation states;
  undocumented headers seen on the real platforms stay out (BUG-3422).
- **A front end that loses its target mid-response closes the stream**, as a
  streaming proxy does; a failure before the status reached the client gets
  the front end's own error.
- **A page token proves where it came from.**
- **A location's operations belong to the service that started them**, read
  from the Host, since Google serves each collection from its own host.
- **A service a project never enabled is DISABLED.** Answering ENABLED for
  everything meant no harness ever had to enable an API; harnesses now enable
  what they drive on the project they create, as a user does.
- **A project exists before anything lives in it.** Seeding the harnesses'
  project was runner-aware special-casing; every harness creates its project
  through `projects.create`, and each service refuses a missing project with
  its own error.
- **A workload's HTTP server reads the request before it answers.** An `nc -e`
  handler that printed at accept made Go's transport see an unsolicited
  response and answer 503.

## Execution

### Containers, engines and lifetimes

Every workload is a real container (or a guest, below); there is no
host-process path. Each SDK suite scans its module and `sim/` for `os/exec`
and allows each sanctioned call by its exact expression; an allowance whose
expression no longer exists fails the scan. Startup refuses to serve in any
mode that executes workloads when no engine answers: a process that passes its
health check and fails every workload in the background is worse than one
that does not start. Each product's sandbox profile applies, and every
profile refuses the host network and the engine socket.

A workload's stop grace comes from the cloud's own setting (an ECS
`stopTimeout`, Cloud Run's ten seconds, a Container App's
`terminationGracePeriodSeconds`, App Service's
`WEBSITES_CONTAINER_STOP_TIME_LIMIT`); services that publish none keep five
seconds. An AWS Lambda timeout starts when the runtime first asks for work.

The engine allocates every published loopback port and the simulator reads it
back after each start; picking a free port first raced whatever bound it in
between. A resumed container gets a new port, so adoption reads ports after
resuming.

A run's containers are collectable from their labels alone: a detached reaper
collects its own run, the next simulator over the same state directory
collects what a killed one left, and a concurrent suite's workloads are never
touched. `SOCKERLESS_PARENT_PID` is explicit because a guessed `os.Getppid()`
ended a `nohup`ed run when its shell closed; the watch waits on a pidfd on
Linux and kqueue on macOS. A simulator binds its port before printing its
banner, so `Listening on` means the port answers. Every container `sim`
removes goes with `RemoveVolumes`, so the anonymous volumes an image declares
go with it; `StopAndRemoveContainer` returns only once the engine has removed
it. A container create whose name a dead simulator's container holds removes
that container and retries, since a run that died before cleanup leaves
names no live simulator drives.

A product that reports what a workload consumed reads the engine's memory
accounting, whose content depends on the host's cgroup version: on cgroup v1
it carries the kernel's high-water mark (`max_usage`), on cgroup v2 only the
current usage, since the Engine API leaves `max_usage` unset there and serves
no `memory.peak`. The observer keeps the highest of its 50 ms one-shot readings
and reads once more when the figure is asked for; an AWS Lambda REPORT that
read only the polls lost Max Memory Used, or reported an early moment's usage,
whenever the invocation ended before a poll landed after it. A handle's
`StartedAt` is the instant the backend was asked to start the process, which
the process can only follow: a duration counted from `Place`'s return is
negative for a process that answers before that call returns.

A read of a workload's process that the host refuses goes through a platform
helper: the sidecar program joins the container's pid namespace with the one
permission `/proc/<pid>/mem` needs (`sidecar.ReadProcess`). Its proof dumps a
child that has said it runs, because `Start` returns when the exec pipe
closes, before the new program is mapped.

### Execution modes and the no-privilege rule

The simulators once ran workloads two ways: containers on engine networks,
and a host-namespace tier of veths, `nftables` rules and in-process
Firecracker guests needing `CAP_NET_ADMIN`, `CAP_SYS_ADMIN` and `/dev/kvm`,
beside two helper containers that held privilege on the simulator's behalf (a
`CAP_NET_ADMIN` container plumbing an ECS task's ENI address, a `--privileged`
one attaching an EBS image to a loop device). The tier could not run in CI or
on a developer machine, so everything behind it answered a refusal there, and
the two network models diverged: one resolved through the engine, the other
through the cloud's resolver.

The replacement, landed in one pull request so the tree never held both:
three modes under one rule — the simulator holds no host privilege and a
workload container holds no capability. Where a workload runs is a property
of the service in the simulator's configuration (`SIM_PLACEMENT`), never
something a cloud API or a workload sees. `lbplane`, `ipam` and `netrules`
moved from the `realexec` module into `sim`, and `realexec` went. The
privilege a cloud lets a workload ask for (`privileged`, `privilegedMode`) is
not granted on the container backend; what then fails is a `BUGS.md` row a
guest closes.

### Networks, sidecars and the platform network

A VPC, subnetwork or virtual network is an engine network over the resource's
own CIDR, created at first attach (`sim.EnsureCloudNetwork`), and a workload's
address is fixed at attach to the one its interface reports. A bridge network
carries one subnet, so the engine refuses two live networks over one range;
tests therefore name ranges no other test of their suite uses
(`check-test-network-ranges.go`). The AWS CLI ECS tests once probed the engine
for a free /16 at start: two tests in the same moment found the same one. An
Azure virtual network with several prefixes is one engine network per prefix,
since the bridge driver refuses several subnets; an engine network's name
carries the simulator's workload scope so two simulators on one engine never
share one.

The same single subnet is why the sidecar does not sit at the clouds'
link-local addresses: it sits at the address the cloud reserves for its
resolver inside the range, every workload names it with `--dns`, and the
metadata URL travels in the variable the SDKs honour. The sidecar forwards DNS
to a per-network listener that attributes the query to that network — never
to anything inside the message — and metadata to the simulator under a token
minted at start; the trust middleware rewrites the remote address to the
workload's and drops the header, so a workload cannot forge the sidecar.
`sim.Main` opens a plain-HTTP callback listener when the API listener
terminates TLS, because a scratch sidecar carries no trust store.

The platform network — for workloads on no cloud network — is a user-defined
/24 of 100.64.0.0/10 chosen by name, because Docker admits a fixed address only
on a network whose subnet the user configured. Its lower half is the
simulator's to lease (`sim.LeasePlatformAddress`) and the engine allocates
from the upper half (`--ip-range`), so a workload on either backend takes an
address no container can. A lease goes back only once the container that held
it is gone: releasing it when a stop was requested handed the next job an
address the engine still held.

Each workload holds its role through its own service's channel: only an EC2
instance reaches IMDS, Lambda and Amplify compute take sessions in their
environment, and ECS tasks, CodeBuild builds, Batch jobs and Glue runs read
the container credentials endpoint. The AWS SDKs accept a plain-HTTP full URI
only on loopback or the endpoint's link-local address, so a URI naming the
sidecar left every default credential chain empty; the container backend
serves the endpoint on the workload's own `127.0.0.1:51679` through a
forwarder that owns the workload's network namespace. The forwarder is placed
first and the workload joins it, because placing it beside a running workload
raced the SDK's first read and the engine cannot join a namespace before its
owner runs.

### Placement, node agents and guests

Every launch path places through the placement table's backend and holds a
`Handle` — wait, stop, cancel, exec, address, published port, console,
capture — so the container and microVM implementations are interchangeable.
Group-shaped workloads (Cloud Run instances, awsvpc tasks, Container Apps
replicas and jobs, App Service sitecontainers) shared a namespace through the
engine's `container:<id>` mode, so the placement table had nothing to say
about them; `PlaceMember` gave the backend the group's shape.

The node agent is the only container with a device: `/dev/kvm`,
`/dev/net/tun` and `CAP_NET_ADMIN` inside its own namespace, where it bridges
its interface, gives each guest a tap, and boots Firecracker guests from root
filesystems built out of the same OCI images (`mkfs.ext4 -d`). Lessons from
running it:

- Firecracker's API server admits a handful of connections and answers 503
  past that, so the agent's client closes its connection after each request.
- A guest's API socket path is a digest of its ID, to stay within 107 bytes.
- Firecracker creates its API socket file at bind and accepts connections
  only once it listens, so the agent waits for the socket to accept a
  connection, not for the file: a restarted guest whose first request landed
  in between failed with `connection refused`.
- guestinit ended machines with a power-off, which halts a microVM's
  processor and leaves it running for the hypervisor: every guest exit had
  been the agent's fifteen-second backstop kill. guestinit reboots instead,
  which `reboot=k` turns into the reset Firecracker exits on.
- A member's image becomes an ext4 root of its own handed to one of the
  guest's disk slots, which exist from boot because Firecracker takes a new
  backing file for a drive it holds but no new drive; guestinit waits for the
  kernel to see the new size, mounts and chroots into it.
- Each guest process leads its own process group and reports its exit with
  its line count, so a log reader ends exactly when the last line is out, and
  guestinit holds the machine up until the agent has read the console.
- A network the cloud deletes must be left by the agent first: the engine
  removes no network a container is still on, and every ECS test on guests
  hung in VPC cleanup until `MicroVMBackend.Leave` existed.
- A guest has no bind mounts. The guest kernel carries one network
  filesystem, the NFSv4 client, and no pure-Go server spoke NFSv4 read-write,
  so `sim/fileshare` is one; engine volumes are served by a share container in
  the agent's namespace, one per workload, gone with it.
- A guest's further networks are interfaces it boots with
  (`ContainerConfig.ExtraNetworks`), since Firecracker takes interfaces only
  before boot.
- A persistent simulator leaves the agent running and the next process adopts
  it by label and attaches with the token from its environment; `Backend.Find`
  lists workloads by label on both backends, so adoption never reaches around
  the backend.

Security groups, firewall rules and NSGs are enforced on the flows the
simulator mediates through `lbplane`'s `Admit` hooks, and on guests at the tap
through nftables bridge stages each cloud compiles and replaces on every rule
change. Running the clouds' tests on guests found what the KVM proof could
not: CreateVpc had never created the default security group, so everything
joining it carried one empty stage that admits nothing; a transport rule with
no port range rendered a bare keyword nftables rejects; an instance init that
waited on `tee` held its ready marker for ever behind a daemon keeping the pipe
open; an instance naming a subnetwork alone landed on the default network.

NAT gateways are egress sidecars holding `CAP_NET_ADMIN` in their own
namespace, redirecting TCP and UDP to a proxy that dials from the gateway's
address. A datagram's original destination comes from the connection tracker,
because `IP_RECVORIGDSTADDR` reports the rewritten one; a single-entry
conntrack query hung under mdlayher/socket v0.6, found by bisecting the
dependency bump, so the sidecar dumps its namespace's table instead.

A container takes the route its subnet names as a guest does. A workload with
a gateway joins a holder sidecar that owns its namespace, and a one-shot
`sidecar route` holding `NET_ADMIN` alone sets or deletes the default route
there before the workload starts, so the first packet takes the subnet's
route; a later route table change reruns it in the same namespace. A kept
workload (an instance that stops on its disk) joins a kept holder that
outlives its stops and goes with its removal, because a route set after the
start raced the startup script past the NAT. A subnet whose table names no
0.0.0.0/0 route, or a target with no data plane, leaves the workload with no
route out, as does a Compute Engine instance with neither an external address
nor a Cloud NAT; the Amazon ECS test helper's VPCs carry an internet gateway
route, as a public subnet's tasks need to reach the simulator. The NAT
data-plane tests of all three clouds moved off the guest-only shards.
What a workload sends through a gateway reaches the simulator from the
gateway's sidecar, at its private address; the simulator attributes it to the
gateway's public address, as the cloud sees it: IAM's `aws:SourceIp`, Cloud
Audit Logs' `callerIp` and the Activity Log's `clientIpAddress`. Writing the
test found `DescribeNatGateways` reading only its first ID and answering an
unknown one with an empty list, which left the SDK's `NatGatewayDeleted`
waiter waiting out its whole budget; it answers `NatGatewayNotFound`.

A workload reaches its cloud's metadata at the address the cloud serves it
on. Each network sidecar answers at `169.254.169.254`, and on AWS at
`169.254.170.2` too: a one-shot `sidecar address` holding `NET_ADMIN` adds
them to its loopback. Each workload routes those addresses to the sidecar, a
container in the namespace it joins before it starts and a microVM guest from
its init before its first process. The sim-only variables went with it:
`AWS_EC2_METADATA_SERVICE_ENDPOINT`, `GCE_METADATA_HOST` and its siblings, and
`AZURE_INSTANCE_METADATA_ENDPOINT`; container credentials take the Amazon ECS
agent's `AWS_CONTAINER_CREDENTIALS_RELATIVE_URI` in place of a loopback
forwarder, and `metadata.google.internal` resolves to `169.254.169.254`.
Google Cloud's metadata server knows a caller by the container at its address,
which is now the holder a workload joined, so the lookup follows the holder's
`placement.ForwardedLabel` back to the workload.

### VM instances and cloud-init

`sim/machine` holds the lifecycle the three clouds each wrote: boot and wait
for the init's ready marker, watch, stop keeping the disk, start, discard,
adopt, capture and the console across boots, with each cloud's state names as
hooks. Merging the copies fixed what they did differently: a failed start
leaves an EC2 instance stopped with its disk, a Compute Engine stop during
boot owns the status instead of unwinding the insert, an Azure guest that
never becomes ready is stopped rather than left running, and the readiness
polls and five-minute boot timers the clouds have no counterpart for went.

An instance's init runs the image's cloud-init over the user data, rendered at
placement into `/var/lib/cloud/instances/<id>/` so a new instance from a
captured image runs its own user data while a restarted one keeps its
semaphores. The guest library is POSIX sh and edits `/etc/passwd` and
`/etc/shadow` itself, because Amazon Linux 2023 has no shadow-utils. Compute
Engine's `startup-script` runs at every boot after cloud-init; the init honours
systemd's SIGRTMIN+4 and busybox's SIGUSR2 so a guest's own poweroff ends it.
A poweroff, the guest's or the stop's SIGTERM, sends SIGTERM to every other
process of the instance and waits for them to exit before the init does, as a
Linux init does, with the stop's grace period as the hard power-off. The init
had exited at once, which killed every guest process with it: a guest
approving an Azure Scheduled Event raced the operation it approved and could
lose the answer to it, even though it ignored SIGTERM. The approval's answer
also carries `Content-Length: 0`, so it is complete before the operation starts;
a body of unknown length ended only when the handler returned, after the
approval.
The metadata services read the instance's current record; each cloud's
metadata service answers its own workloads and nothing else, since an
invented default machine answered every other caller.
An EC2 launch takes each metadata option from the launch, then the account's
`ModifyInstanceMetadataDefaults`, then (tokens and hop limit) the AMI, then
EC2's default, as the vendored options page orders them, and an account that
enforces IMDSv2 refuses an IMDSv1 launch with `UnsupportedOperation`. Each
Amazon ECS container has an `ECS_CONTAINER_METADATA_URI_V4` of its own, which
answers that container's record, the engine's stats at `/stats` and the task's
at `/task/stats`; a container that has not started has no stats, because the
engine's one-shot read waits on it. Amazon ECS issues no
`AWS_CONTAINER_AUTHORIZATION_TOKEN` (EKS Pod Identity does), so neither does
the simulator. Each awslogs container writes to its own
`<prefix>/<container>/<task>` stream; a shared sink once put every
container's lines in the first one's.

The Google Cloud metadata server resolved every read against one tree, so a
listing named nothing that did not answer, and each workload read only the
keys its service documented: a Compute Engine instance its predefined keys,
a Cloud Run container the id, region, `<region>-1` zone and Direct VPC address
its container contract states, a Cloud Build step no instance keys at all.
The fixed `sim-instance-1`, `1000000000001` and `us-central1-a` answers went,
since a fixed answer reads as a real instance. The vendored Compute Engine
pages set `alt`, the token's enforced scopes, the identity token's `full`
format and the guest attributes a guest writes; scopes came from the
instance's service account rather than a constant `cloud-platform`.

The Azure Instance Metadata Service follows its vendored Learn pages
(`imds-instance-metadata-service`, `imds-scheduled-events`,
`imds-load-balancer-metadata`): each category refuses an absent or unserved
`api-version` with the documented body and its three newest versions, route
parameters walk the document to any node, a leaf answers only with
`format=text`, and the network section carries each IP configuration's public
address. Load balancer metadata lists the Standard load balancers' rules that
reach the machine's interface. Scheduled Events turn on with the machine's
first request and off after 24 hours without one; while on, a restart, a
redeploy and a Spot eviction schedule a Reboot, Redeploy or Preempt event with
the documented minimum notice and wait for the guest's `StartRequests`
approval or `NotBefore`, so a machine that never asks keeps the immediate
operation.
The attested document's `signature` is a PKCS#7 SignedData laid out as the
page's example decodes: the document attached, the signing certificate
inside, one SignerInfo without signed attributes. The certificate names the
machine's Region's subdomain of `metadata.azure.com` and `metadata.azure.com`,
the names the page tells a verifier to check, and is issued from the
simulator's persisted signing key with fixed fields, so a client trusts it
once.
A virtual machine resolves through Azure's wire server, `168.63.129.16`, as
the vendored page says a machine without a custom DNS server does: the
network sidecar holds that address beside `169.254.169.254`, and the machine
routes both to it. The sidecar answers each UDP query from the address it was
sent to; bound to every address, it had answered from its own, which a stub
resolver's connected socket drops.

A VM's `/run` is volatile: each boot starts with an empty one
(`SandboxProfile.VolatileRun` mounts a tmpfs, as the microVM guest init
already did). On the root disk, the readiness marker, cloud-init's
`result.json` and the per-boot status files survived a restart, so a rebooted
instance reported ready before its second boot ran.

## Services

### App Service and Azure Functions

A site runs its image as App Service runs a Linux custom container, on
`WEBSITES_PORT` (80 unset), started by a request or Always On and bounded by
`WEBSITES_CONTAINER_START_TIME_LIMIT`. Built-in stacks run the platform's
`mcr.microsoft.com/appsvc` images pinned to one build; a Linux `Node|22`
function app runs the Azure Functions host with the platform environment
without which the host neither runs in App Service mode nor writes keys.
Function keys are written as the host writes them — ASP.NET Core Data
Protection payloads and identifiable secrets with the `AzFu` signature — so
the host reads what the ARM key operations wrote (BUG-3237 holds the rest).

The SCM site serves Kudu at the app's SCM host, routed by a generation index
so every read answers from an index. Deployment, WebJobs (with NCRONTAB
schedules that, like Kudu's, run none missed while down), the VFS, the command
API, settings and the log stream follow Kudu's controllers. The VFS once
declared a growing file's stat size and copied the whole file, overrunning
`Content-Length`; it stats the open file and copies exactly what it declared.
Slots run their own containers and swap with sticky settings; `/home` is one
persistent share the app, Kudu and every instance mount. Key Vault references
resolve as the app's `keyVaultReferenceIdentity` under the vault's own
authorization decision and are re-fetched every 24 hours.

### Cloud Run and Cloud Run functions

A service is served at its own run.app URL behind a Google-signed ID token
whose principal holds `run.routes.invoke`, conditions included; an access
token answers 401. Probes and traffic go to the container's own address where
the host can route to it, found from the host's interfaces rather than by
connecting, because the engine's published port accepts before the workload
listens (BUG-3242 holds hosts that cannot route). A Cloud Run function is the
Cloud Run service CreateFunction creates, also served at its
cloudfunctions.net URL.

Cloud Run's regional CPU quota was once a sliding window of CPU-minutes each
deploy debited, sized by two simulator variables that Google Cloud does not
have. It became what `cloudrun-quotas.md.gz` describes: the milli vCPU every
running instance of a service, function, job task or worker pool holds in its
project and region, from start to stop, against the value Cloud Quotas holds
in effect for `run.googleapis.com`'s `CpuAllocPerProjectRegion`, set through
the Cloud Quotas API's quota preferences (v1 and v1beta, gated and audited
from `cloudquotas-audit-logging.md.gz`). A deleted or unrouted revision's
instances stop holding CPU when the change completes, not when their
containers finish stopping, so a client that deletes and redeploys sees the
room at once. Cloud Quotas is absent from the public Discovery directory, so
the directory capture names it as unlisted.

`RunJob` answers with an operation that stays running while the execution
runs and completes from the execution's settle; `operations.wait` blocks on
the signal `gcpFinishOperation` raises. A restarted simulator keeps every
worker pool's and instance's workloads running, as Cloud Run's control plane
never restarts what it runs, and adopts whole instances of the current template
by label and template digest; adoption precedes the recovery that fails
executions without a workload. A cancel records its condition before stopping
instances, since a stop that settled first once marked a cancelled deploy
failed. Structured JSON log lines become `jsonPayload` with the Logging
agent's special fields lifted, through one builder for every sink.

An instance is ready the moment its ingress container passes its startup
probe, at the route read while that container ran; reading the route again
after the probe turned a container that exited right after passing into a
failed start instead of a ready instance's exit for the restart policy. A
`CancelExecution` operation stays running until the execution's tasks have
stopped and completes with the settled execution, kept apart from the
`RunJob` operation that reports a cancellation as its error; done early, it
let the execution's etag change after the caller read it. Every Knative list
carries `metadata`, with `continue` only when more pages exist, because
gcloud reads `metadata.continue_` without checking.

### Cloud Tasks and Cloud Scheduler

Both are served from their vendored Discovery documents on the shared
libraries, as the AWS and Azure counterparts were. A Cloud Tasks queue's
tasks live in a `msgq` queue: the next attempt is the message's availability
and a dispatch its lease for the dispatch deadline, so a simulator that stops
mid-dispatch dispatches the task again once the lease lapses. Dispatches wake
on the queue's signal and next-change timer — a schedule or retry time, a
lapsed lease, the token bucket's next token — never on a ticker. A Cloud
Scheduler job fires on `sim/cron` in its time zone and delivers through
`sim/delivery`, which gained `Policy.BothLimits` because Cloud Scheduler
retries until both `retryCount` and `maxRetryDuration` run out, and
`Request.Method` because both services send the target's own method. The two
share their Google retry backoff (doubling `maxDoublings` times, then linear,
capped), their push authorization and their HTTP-status-to-code mapping.
What no vendored page states is a `BUGS.md` row, not a guess written as
fact.

### Image pulls and build services

A workload host pulls its image as the cloud pulls it: Cloud Run presents its
service agent only to Artifact Registry and Container Registry, Azure hosts
pull with what the workload declared, the Lambda and ECS hosts resolve
pull-through-cache references through ECR. A pull asks the host first, and a
registry's data-cap refusal is not retried. Build services give their docker
steps a Docker configuration built on the host's own whose credential helper
answers the build's registries with the build identity's token; it names those
registries outright, because the legacy `docker build` sends the daemon only
the credentials of registries the configuration names. Every docker
invocation interrupts on cancel and bounds the unwind with `WaitDelay`, since
a killed CLI never tells buildkit to stop. ACR Tasks' `scheduleRun` answers
200 with the run at once — the Azure CLI accepts nothing else — and runs it in
the background; the run engine drives steps through the Engine API and keeps
only `docker build` as a CLI call.

A registry that caches an upstream — Amazon ECR pull-through cache, Artifact
Registry remote repositories, Azure Container Registry cache rules — fills
itself through one ingest, `sim.OCIRegistry.IngestEngineImage`: the engine
pulls the upstream image, and the registry stores its config, its layers and
an OCI manifest under the repository and reference the client asked for. Each
cloud keeps only its mapping from repository to upstream: the ECR rule's
prefix, the remote repository's upstream, and the cache rule's target, where a
static rule wins over a wildcard one and wildcard targets may not include one
another, as the vendored wildcard page lays out.

### Amazon ECS, EC2 and VPC placement

RunTask commits each task's declared memory and CPU against the simulator's
own cgroup or machine, with in-flight reservations in the ledger so two
concurrent RunTasks cannot both take the last slot. Amazon EC2 Capacity
Manager's supportability scores read the same host: what its CPUs and memory
hold once running instances and placed tasks take theirs, divided by each
instance type's size, banded high, medium and low against the requested amount
as AWS documents. Every Availability Zone the simulator serves shares that
host, so zones score alike and the aggregate is the best combination's score. The
same host bounds a launch by memory: `RunInstances`, `StartInstances` and
Auto Scaling refuse an instance the host's free memory cannot hold with
`InsufficientInstanceCapacity`, the server error the vendored error-code page
lists, while vCPUs overcommit as a hypervisor's do. Spot placement scores read
it too, 10 at three times the target and linear below, never under 1.
A task belongs to the
deployment that started it by `startedBy`. An awsvpc task creates its
interface at `RunTask`, so DeleteSubnet refuses while it holds it. A
container's metadata endpoint waits only for that container's placement,
because a container that read it at once found a 404 and a task-wide wait
would hold a running setup container until the container waiting on it
started. Express Mode and gateways build their load
balancers, certificates and scaling through the services' APIs as the
infrastructure role; writing straight into another service's store skipped
that service's rules.

A task's containers start in their `dependsOn` order, as the Amazon ECS agent
starts them: each waits until every dependency has started (`START`), exited
(`COMPLETE`), exited 0 (`SUCCESS`) or passed its health check (`HEALTHY`). The
dependency's own `startTimeout`, counted from its start, bounds the three
conditions after `START`, and no timeout applies when it is unset, since the
developer guide bounds the wait only when one is specified. A `SUCCESS`
dependency that exits non-zero, or one whose timeout runs out, stops the task
without starting the container waiting on it. The task stays PENDING, with the
waiting container PENDING, until every container has started or exited,
because the agent reports a task at its containers' earliest state. A
non-essential container that exits stops alone with its own exit code; an
essential one stops the task. Health checks run on the definition's interval
through the workload's exec, with Docker's retries and start-period rules,
and set `healthStatus` on the container and, from the essential containers
that declare one, on the task. In awsvpc mode the first container placed owns
the task's network namespace; once every container in it has exited, the
next one placed takes the task's interface in a new namespace, because a
container cannot join the namespace of one that is gone.

A regional NAT gateway is a VPC-level gateway. In automatic mode it takes an
address in every zone that has a subnet and follows subnets as they come and
go; with `AvailabilityZoneAddresses` it covers exactly the zones and Elastic
IP addresses given. Its data plane is the zonal gateway's: one egress sidecar
per covered zone at an address in that zone's subnet, and each subnet routed
to the gateway leaves through its own zone's sidecar. What the EC2 model
leaves unstated is inferred from terraform-provider-aws's acceptance tests,
which run against AWS, and recorded as a bug until a capture replaces it.

A NAT gateway reports its `availabilityMode`: terraform-provider-aws reads a
zonal gateway's addresses only when the mode says zonal, so a gateway without it
left `public_ip` empty.

Every service that takes a role refuses one IAM does not hold or whose trust
policy does not admit the service (`iamServiceTrustedRole`), and tests that
had passed invented role ARNs create real roles. A trust policy's `Service`
principal matches the regional name as well as the global one.

### Managed databases

Managed caches run as managed databases do: `sim/cacheengine` runs real
Valkey, Redis and Memcached nodes on `placement.Backend` behind loopback
endpoints the simulator owns, as primary/replica instances or Redis Cluster
shards, with resharding, failover, reboot, restart and adoption, and TLS
required, preferred or off per endpoint. Memorystore for Redis moved onto it
unchanged. Amazon ElastiCache clusters, replication groups and serverless
caches report `creating` until their engine answers, and report the
endpoints it serves. Azure Cache for Redis serves its `hostName` on TLS
6380, and on plaintext 6379 when enabled, to either access key.

Cache data moves through the engine's own formats. An ElastiCache snapshot
is each shard primary's RDB file, restored by restarting the primary from
it or importing it into a cluster; online migration follows the source with
`REPLICAOF`, or a host-side PSYNC link where Redis Cluster refuses
`REPLICAOF`, and cuts over by pausing writes until each link reaches the
source's replication offset. Azure Cache for Redis export writes the RDB to
a page blob through the Blob data plane as the cache itself, with the URL's
SAS or the cache's managed identity, so storage authorizes it like any
client. ElastiCache users become Redis ACL users, so the plane manages nodes
as an admin user of its own: a user group may switch `default` off without
locking the plane out. Redis `WAIT` counts acknowledgements of the
writes made on its own connection, so a test that writes and then waits for
a replica does both on one connection: `Plane.Command` dials afresh per call,
and a `WAIT` sent through it returned at once while the replica still lacked
the write.

A cluster's nodes listen on the port its node endpoints serve, so the
redirections and topology a node answers name that port. Redis takes
`cluster-announce-hostname` only from 7.0 and refuses it as a startup
directive before, so a node sets it with `CONFIG SET` once it runs; on an
older engine, which names its nodes' network addresses, the endpoints parse
each reply and rewrite the addresses in a `MOVED` or `ASK` redirection and in
the `CLUSTER SLOTS`, `SHARDS`, `NODES` and `REPLICAS` answers, pairing replies
with commands until a connection subscribes. A cluster forms with `CLUSTER
ADDSLOTS`, which every version has. An upgrade rolls through the nodes:
replicas restart on the new image, an upgraded replica takes over, and the old
primary restarts as a replica without first following a primary whose
snapshot format it cannot read; only a primary without a replica restarts in
place. An identifier serving several ports takes the first loopback address
on which all of them are free. The credential hook receives the AUTH
username and the client's address, and a grant with a lifetime closes the
connection unless a later credential extends it: an ElastiCache IAM
connection lasts 12 hours, the token's user must be the AUTH username, and
the client's address is `aws:SourceIp`. A Memcached plane dumps its items
with `lru_crawler metadump` and `get`, which backs Serverless Memcached
snapshots, and answers a binary-protocol `config get` (opcode `0x60`, as the
vendored ElastiCache Cluster Client source frames it) in turn with the
node's replies. `CopyFrom` copies each database of an instance source into
the database of the same number.

ElastiCache reports a change in flight as the resource's
`PendingModifiedValues`, or a user group's `PendingChanges`, until it lands.
Tagging answers the faults the model lists: `InvalidARN`, the not-found
fault of the ARN's resource type, `TagQuotaPerResourceExceeded` past 50,
`TagNotFound`, and the state faults while a replication group or serverless
cache is not available. Errors go out under the model's `awsQueryError`
code, which is how an SDK picks the typed error; several ElastiCache and
Amazon RDS refusals had used the shape name. A create records what it
restores from, so a simulator restarted mid-create loads it again, and
recovery settles snapshots before resuming transitions; a syncing serverless
migration starts its full synchronisation over on a cleared target. That
recovery runs once every slice is registered: an engine start needs the
Route 53 Resolver's network sidecars, and `awsNetworkSidecars` had cached the
"not running" answer a call made before the resolver started, failing every
later start in the process. Azure
Cache for Redis loads every import file in a scratch `redis-server` before it
stops the cache's engine, so a file that fails to load leaves the cache
serving; its identity resolves through `SystemAssignedIdentities_GetByScope`;
and its operations catalog takes the descriptions of the vendored
`rbac-permissions-databases` page. With SAS authentication an import or export
refuses a storage account outside the cache's subscription, an import one
outside the cache's region, and an export a token without the `racwdtm`
permissions the import and export guide lists; managed identity reaches
another subscription, as the guide allows.

Amazon ElastiCache keeps the events it logs: `DescribeEvents` reads them by
source type, identifier and time window (the last hour by default, 14 days
kept), newest first with a `Marker`, where it had invented one "created"
event per resource stamped with the time of the call. Creation, snapshots and
every migration transition log one. `PrepareMigration` answers `preparing`
and validates afterwards, as the online migration guide describes: a failure
logs an event naming the reason and removes the migration. ElastiCache reads
the migration secret first with the caller's credentials and then as
`elasticache.amazonaws.com`, so the secret's resource policy and its key's
policy must admit the service principal, at prepare and again at start.
Until cutover the cache's endpoint serves from the source: `sim/cacheengine`
diverts the endpoint's connections, sends each command to the source node
that owns its key, follows the source's redirections and answers the
topology from the cache, and the cutover ends the diversion while the
source's writers are still paused. A cluster-mode replication group target
takes the source's slot layout before it syncs, refuses writes through its
endpoints with the read-only replica error until the migration completes
(a refusal also closes the connections relayed without a guard, so each
client reconnects into one), and replays each propagated `MULTI` block as
one transaction on a connection it keeps open. Export to Amazon S3 and
seeding from it check the bucket the way ElastiCache does: through a bucket
policy for `<region>.elasticache-snapshot.amazonaws.com` or an ACL grant to
ElastiCache's canonical user. That check found that `PutBucketAcl` and
`PutObjectAcl` ignored the `x-amz-grant-*` headers; they set exactly the
grantees the headers name.

Amazon RDS, Cloud SQL and Azure Database for PostgreSQL run real engines on
named volumes, readiness classified by SQLSTATE (57P03 is not ready whatever
the socket answers). Lessons:

- **A capture is crash-consistent.** `sim.SnapshotVolume` freezes every
  container that mounts the volume writable through the cgroup freezer for the
  length of a reflink copy; the Engine API refuses `exec` into a paused
  container, so engine commands run under `sim.HoldThawed`.
- **A MySQL base backup is stored recovered.** Crash recovery commits prepared
  transactions only when run with the binary log, so the capture runs the
  engine on the snapshot with its own arguments until it accepts connections
  and shuts it down cleanly.
- **Point-in-time restore replays the engine's own log**: PostgreSQL archive
  recovery to `recovery_target_time`; MySQL, whose image ships no
  `mysqlbinlog`, by cutting the binary log at the first transaction after the
  time and applying it as a relay log; MariaDB by its GTID events, which date
  in whole seconds.
- **A deletion discards the engine** rather than stopping it, because the MySQL
  entrypoint ignores SIGTERM while it initialises.
- **IAM authentication on MySQL-family engines** needs a server plugin the
  stock images lack, so the simulator ships `AWSAuthenticationPlugin` as C
  with no C library dependency, compiled on the engine per ABI and loaded from
  the data volume so snapshots carry it. PostgreSQL passwords other than the
  master's are checked against `pg_authid` by a `DO` block with the values
  passed as settings, never spliced into SQL.
- **Parameter catalogs are the engines' own**, captured by
  `scripts/capture-rds-parameter-catalogs.go`; PostgreSQL takes dynamic
  parameters from a file, because a reload never overrides a command-line
  setting.
- **Every engine version runs its release's image**; a PostgreSQL major
  upgrade needs `pg_upgrade` with both releases' binaries, which no official
  image carries (BUG-3398).
- **Replicas, Multi-AZ standbys and blue/green greens** are real engines on
  the engines' own replication. Every PostgreSQL primary start resets
  `synchronous_standby_names`, since the data directory carries it into
  copies.
- **Events come from a store wrapper** (`rdsObserve`) that sees every write,
  so a status change records its event whichever code path makes it, with
  the vendored event table's messages.
- **A Cloud SQL instance action acts on the engine or refuses.** `restart`,
  `failover`, the storage shrink pair, `truncateLog` and the PostgreSQL
  `preCheckMajorVersionUpgrade` run against the instance's engine and volume;
  a replica action on an instance that cannot be a replica refuses as Cloud
  SQL does. A restart of the simulator finishes, with an error, any operation
  it left RUNNING, since a RUNNING operation refuses every later one on the
  instance.
- **A Cloud SQL `databaseVersion` runs its own release.** The version table
  (`simulator-gcp/sqladmin_versions.go`) maps every version of the vendored
  enum that has a community image to that release by its release tag, as
  Amazon RDS's version table does (the dependency freshness gate keeps one
  moving digest per major series, which frozen minors such as MySQL 8.0.30
  cannot meet), and `databaseInstalledVersion` names the minor it runs; a MySQL
  8.0 version that carries its minor runs that minor. An earlier simulator ran
  PostgreSQL 16 and MySQL 8.0 for every version, so a restart records the
  version whose engine wrote an existing volume. Engine statements follow the
  release (MySQL 5.6 has no `CREATE USER IF NOT EXISTS`, PostgreSQL 12 no
  `DROP DATABASE ... WITH (FORCE)`, MySQL 8.4 no
  `--default-authentication-plugin`). `instances.patch` and `instances.update`
  with a later version run Cloud SQL's in-place upgrade as a
  `MAJOR_VERSION_UPGRADE` operation, with its labelled pre- and post-upgrade
  backup runs: MySQL's server upgrades the volume (`mysql_upgrade` before
  8.0.16), and PostgreSQL's data moves through `pg_dumpall` into a fresh
  cluster of the target; a failure restores the pre-upgrade backup. CI warms
  only the engine images the suites name, resolved from the table by
  `scripts/cloudsql-version-images-for.sh`, as the AWS Lambda runtimes are.
  An instance nobody has connected to has started no engine, so its upgrade
  swaps the release without carrying data or needing an admin credential.
- **Cloud SQL certificates are real X.509 material.** Each instance holds a
  per-instance CA rotation set, or a server certificate signed by the region's
  shared subordinate CA, and the data plane presents the active one;
  `serverCaCert` follows the instance's `serverCaMode` through patch and
  update. Export and import run the engine's own tools inside its container
  and move the bytes through the Cloud Storage API as the instance's service
  account, so the bucket's policy decides; `executeSql` reads its password
  from Secret Manager with the caller's credential.

Memorystore for Redis runs one Redis container per node. Settling waits on the
engine, never a simulator timer: every node sends `CLUSTER MEET` to every
other before the topology is read, since a node learns a peer's role only from
a packet the peer sends. A cluster reshape moves slots with Redis Cluster's
own commands.

### Storage

An object store's conditional write is one step: evaluation and store under
one per-object lock (`sim.KeyedLocks`) at each service's single write path,
because a client keeping its consistency in an object store relies on exactly
one of two conditional writers winning. The object stores are
`sim.PrefixStore`s, which have no whole-store read; the store-scan gate counts
scans, not bytes, so the type is what keeps a listing to its prefix. Amazon S3
keeps the current version in `s3Objects` and every other version apart, with
one write path applying versioning and Object Lock. Buckets a service hands
out presigned URLs into belong to an AWS-owned account, signed with a
credential only the simulator process holds; kept in the caller's account they
were listable and overwritable.

A Cloud Run Cloud Storage volume writes back as Cloud Storage FUSE does
without a FUSE file system: inotify events prompt a comparison with the
simulator's view of each path, every change the simulator makes happens under
one mutex, and a barrier makes each JSON API request wait for the events
queued before it. Files open with `RESOLVE_BENEATH | RESOLVE_NO_SYMLINKS`
(BUG-3084 holds the rest).

Azure Storage's CRC64 is computed in simulator-azure, with the polynomial
and little-endian encoding the azblob SDK implements, rather than in
`sim/blobstore`: it is Azure's alone. Which checksum header a write answers
with depends on the request's service version (`x-ms-version`, then the SAS
`sv`, then the account's `DefaultServiceVersion`), because Azure documents
three regimes (before 2019-02-02, from 2019-02-02, from 2026-10-06). Where the
vendored Swagger and the REST reference disagree, as on Put Blob's CRC64, the
reference wins, as the newer SDK's generated client also does.

Put Block List and Set Blob Properties store the blob's Content-MD5 only from
`x-ms-blob-content-md5` and clear it otherwise, and Put Block List's response
`Content-MD5` covers the block list, as the Blob Storage specification states.
azurerm uploads a blob and then sets its properties without the header, so a
Content-MD5 that survived either step drifted its `content_md5` on every plan.

A Cloud Storage bucket reports its `locationType` (multi-region,
dual-region including the predefined pairs, or region), which a relocation
updates, and an object written without a storage class takes the bucket's
default.

State a cloud derives with nobody calling — a future-dated Capacity
Reservation becoming active — is derived on every read rather than stored,
since a timer could be late. An Azure cross-resource-group move rewrites
references by walking every tracked store, because a hand-kept list rots.

### Authorization and identity

Azure RBAC decides every Azure Resource Manager operation: the bearer gate
runs before every slice, derives the action from the path and verb as ARM
names actions, and evaluates `actions` and `notActions` over the caller's and
its groups' role assignments up to the tenant root management group. The
bootstrap service principal is Owner through a seeded assignment, not a
bypass. Storage authorizes bearers by data action, honours
`allowSharedKeyAccess: false`, and verifies user delegation SAS against its
key; Key Vault RBAC and Event Grid publish share the evaluator. A test
principal gets exactly the role assignments the real cloud would require.

Every surface that the cloud authenticates, the simulator authenticates:
- the AWS REST management services (AWS Amplify, Amazon API Gateway, AWS
  Batch, Amazon EFS, EventBridge Scheduler, Amazon CloudFront, Amazon
  Route 53) verify SigV4 before IAM, and answer the front end's own 403
  codes;
- Amazon S3 treats an unsigned request as the anonymous principal, which
  only a Principal `"*"` bucket policy or an AllUsers ACL grant admits, and
  Block Public Access withdraws;
- Amazon S3 serves a general-purpose bucket virtual-hosted style, as the
  SDKs address it: `<bucket>.s3.<host>` under any S3 endpoint host, and
  `<bucket>.<endpoint host>` for a client given a bare endpoint URL, where a
  name in front of `localhost` counts as a bucket only when the request is
  signed for `s3`, since other services share that family; no suite sets
  `UsePathStyle` or `s3_use_path_style` any more. The HTTPS gateway serves
  `*.localhost` and `*.aws.sockerless.localhost` too: without them the TLS
  handshake for a bucket's virtual-hosted name failed, and a Terraform
  apply retried the bucket's creation until the job's limit. The rewrite keeps a key's
  trailing slash (`photos/` is a key of its own), which the zonal and access
  point rewrites had trimmed. CreateBucket answers by the Region the request
  was signed for and the caller's account, and applies the vendored general
  purpose naming rules; a create is not a cross-account request, so another
  account's taken name answers `BucketAlreadyExists`, not `AccessDenied`;
- Amazon S3 validates the additional checksum an upload states, in a header
  or in the aws-chunked trailer, refuses a mismatch with `BadDigest` before
  anything is stored, keeps CRC32, CRC32C, CRC64NVME, SHA-1 or SHA-256 with
  the object (CRC64NVME when the upload names none) and returns it with
  `ChecksumMode`; a multipart upload keeps each part's and completes with a
  full object or composite checksum. A signed streaming upload's chunks and
  trailer are verified as they are read, each signature chained from the
  previous one as AWS's own signing library builds them, since AWS removed
  the S3 SigV4 pages;
- the Google Cloud gRPC listener verifies every call's bearer, over a TLS
  front end because Google's clients send credentials only over TLS;
- Google Cloud accepts a service account's self-signed JWT, as google-auth
  sends by default, only at the API whose service URL is its audience, and
  names each refusal in an `ErrorInfo` with the `google.api.ErrorReason`
  (`CREDENTIALS_MISSING`, `ACCESS_TOKEN_EXPIRED`,
  `ACCESS_TOKEN_TYPE_UNSUPPORTED`) and the service and RPC the call reached;
- Microsoft Graph requires a token with Graph's audience, and the password
  grant checks a verifier of the password Graph stored.

Each shortcut these replaced let a test pass without the credential its
client sends against the cloud.

Amazon Cognito user pools are an identity provider in their own right, the
one an Application Load Balancer's `authenticate-cognito` action names. The
control plane keeps pools, app clients, prefix domains and users; a password
is stored as a PBKDF2 hash and checked against the pool's policy. The prefix
domain `<prefix>.auth.<region>.amazoncognito.com` serves managed login and
the OAuth 2.0 endpoints the developer guide documents: `/oauth2/authorize`
sends a user without a session to `/login`, which sets the one-hour session
cookie and redirects with a single-use, five-minute code; `/oauth2/token`
redeems it with `client_secret_basic` or `client_secret_post` and PKCE,
refreshes, and grants client credentials; `/oauth2/userInfo` answers the
attributes the access token's scopes release; `/logout` ends the session. Each
pool signs RS256 tokens with its own key, which the issuer
`https://cognito-idp.<region>.amazonaws.com/<pool id>` publishes as its JWKS,
so a relying party verifies a token the way it does against AWS. The Smithy
model's enum values are the wire spelling: token validity units travel in
lower case although their member names are upper case.

The API signs users in as well: `InitiateAuth` and `AdminInitiateAuth` run
the password flows a client's `ExplicitAuthFlows` allow, check the client's
secret hash, and answer a user with a temporary password with the
`NEW_PASSWORD_REQUIRED` challenge, which `RespondToAuthChallenge` completes
under the pool's password policy. The operations the model gives no auth
scheme pass the SigV4 and IAM gates unsigned.

An Application Load Balancer's `authenticate-oidc` and `authenticate-cognito`
actions run on HTTPS listeners as the authentication guide describes. A
request without a session goes to the IdP's authorization endpoint with
`redirect_uri` `https://<host>/oauth2/idpresponse` and a state the load
balancer seals with its own key; the callback must arrive within 15 minutes
and present the `AWSALBAuthNonce` cookie, then the load balancer redeems the
code, reads the user info endpoint and sets the encrypted session cookie,
sharded `-0`, `-1`... at 4K, with a 7-day expiry and the action's
`SessionTimeout` sealed inside. Targets receive `x-amzn-oidc-accesstoken`,
`x-amzn-oidc-identity` and `x-amzn-oidc-data`, an ES256 JWT with padding
whose key `public-keys.auth.elb.<region>.amazonaws.com/<kid>` serves; the
load balancer replaces whatever claims headers a client sent. `deny` answers
401 to a request without a session, `allow` forwards it without claims, and
an expired access token is refreshed with the refresh token. An
authenticate-cognito action reads its app client's secret when it is
configured, through `DescribeUserPoolClient` signed as the caller, which is
the permission the guide says the caller needs; the load balancer reaches a
user pool's endpoints through the simulator's own handler chain and any
other IdP over the network.

Each simulator's first credential is seeded, the way a new account's is: the
AWS simulator's IAM user with the `test` key, the Azure simulator's bootstrap
application with its client secret, and the Google Cloud simulator's bootstrap
service account `sockerless-bootstrap@sockerless.iam.gserviceaccount.com`
with a published RSA key that IAM reports through `serviceAccounts.get` and
`keys.list`. Clients sign in with it the real way: gcloud's
`activate-service-account`, Application Default Credentials, the provider's
`credentials`. The token endpoint therefore refuses a JWT-bearer grant
without an assertion, as Google does; minting a token for one let every
suite skip the flow its clients use against the cloud. The credential file
is written on demand (`testutil/cmd/gcp-bootstrap-key`), never committed.

AWS IAM derives each action's resources from the Service Reference's ARN
formats; identifiers end at the next `/` except names AWS documents as paths.
A create carrying tags is authorized twice, as itself and as the tagging
action, from a generated table of 297 operations. The REST services' routes
pass the gate through `awsRESTRoutes`, compiled from the Smithy `http` traits.
Each condition key is resolved where the service documents its value or
classified with a reason, and `TestIAMConditionKeyCoveragePerAction` renders
every served operation from its model to prove it per action.

An AWS STS session carries its limits with it. Each credential records its
identity policies, the permissions boundary of the user or role behind it and
the session policies its request passed, and the gate evaluates them in the
order the IAM User Guide's policy evaluation logic sets: an explicit deny
anywhere refuses, a resource policy naming the session itself grants past an
implicit deny, and otherwise identity or resource allow must also pass the
boundary and the session policies. `GetFederationToken` sessions intersect
the federating user's policies with the passed policy, and `AssumeRoot`
sessions carry the root-task policy. Durations follow the role's
`MaxSessionDuration` and the one-hour chaining cap, and MFA codes verify as
RFC 6238 codes from the virtual device's seed, so tests compute real codes. A device
remembers its last accepted time step and refuses a replayed code.
`GetSessionToken` sessions call IAM only with MFA and AWS STS only for
`AssumeRole` and `GetCallerIdentity`, and `AssumeRoot` runs only from the
management account or a delegated administrator, with root sessions enabled,
against an active member account. `aws:PrincipalArn` names the role behind a
role session, and a resource policy naming an IAM user matches that user's
federated sessions within their limits.

AWS IAM hosts every account of the organization. A request acts in the
account of the credential that signed it: names key roles, users, groups and
their policies per account, the management account keeps the original
tables, and each member account opens its own on first use. `CreateAccount`
creates `OrganizationAccountAccessRole` trusting the management account, and
a cross-account call passes only when both the caller's policies and the
target's trust or resource policy allow it. An access key with no user
belongs to the account's root user, which only explicit denies and service
control policies limit; the simulator seeds the management account's root
user the key `root`/`root`, as AWS issues the first one from the console, and the root-credential `AssumeRoot` tasks act on the
member root's real login profile, keys, certificates and MFA devices. Service
control policies govern every member-account principal from the root through
each OU down to the account, sparing the management account and
service-linked roles, and AWS Organizations attaches `FullAWSAccess` wherever
AWS does. AWS STS keeps a session's `SourceIdentity` from the request, SAML
attribute or web-identity claim, checks `sts:SetSourceIdentity`, and carries
it unchanged through role chaining and into `AssumeRoot`.

AWS Organizations holds every operation to the callers its model names: the
management account, a delegated administrator for the read-only operations
the User Guide lists, a member account the organization's resource-based
delegation policy allows for the delegable ones, any account in the
organization, or (for the operations that declare no
`AWSOrganizationsNotInUseException`) an account in no organization. A table
keyed on every operation carries the rule, and the simulator refuses to start
when an operation lacks one. A refused member gets `AccessDeniedException`.
`RemoveAccountFromOrganization` and a member's `LeaveOrganization` keep the
account as a standalone account whose principals still act and which no
service control policy governs. Access-denied messages name the resource the
request named and the policy kind that decided, worded as the IAM
troubleshooting page words it. An Amazon EC2 `UnauthorizedOperation` carries
an encoded authorization message, an opaque handle on the refusal's decision,
principal, action, resource and condition values that only AWS STS
`DecodeAuthorizationMessage` opens, for a caller allowed
`sts:DecodeAuthorizationMessage`.
A handshake answers only its parties: the invited account accepts or declines
an invitation, which reaches it by account ID or by its owner's email address,
the management account cancels it, and an account that is no party finds no
such handshake. Accepting an invitation joins the standalone account to the
organization's root under `FullAWSAccess` with `JoinedMethod` `INVITED`. An
unanswered handshake expires after 15 days, a closed one leaves the listings
30 days later, and AWS Organizations, not the cross-account rule, admits a
handshake's parties to it.
`EnableAllFeatures` runs the User Guide's standard migration. It refuses an
organization that has all features or a migration under way, cancels the
invitations still open, and sends every invited account an
`APPROVE_ALL_FEATURES` handshake under a `PARENT_HANDSHAKE` resource. The
management account's `ENABLE_ALL_FEATURES` request opens once the last of
them approves, or at once when no account was invited, and accepting it
enables all features. The attempt lasts 90 days; when it expires or closes
another way, the approvals still open are canceled. An organization created
with consolidated billing alone has no service control policies, and
`EnablePolicyType` refuses one with `PolicyTypeNotAvailableForOrganizationException`
until all features are enabled. Every AWS Organizations list operation pages
by `MaxResults`, at most 20, and `NextToken`, answering `INVALID_NEXT_TOKEN`
for a token it never issued, and `ListCreateAccountStatus` filters by
`States`.
The documentation jobs free the runner's unused preinstalled SDKs on a
runner with less than 20 GB free before they unpack the base-image archive,
as the simulator jobs do.
The `install-bun` action and `scripts/install-caddy.sh` retry their GitHub
release downloads through curl's doubling backoff on every error, riding out
minutes of 504 answers.
Every CI download through curl aborts a transfer that moves under 1 KiB/s
for 30 seconds and retries it, so a stalled mirror costs a retry, not the
job's time limit.

Azure Key Vault authenticates and authorizes every request in Key Vault's
order: token, network rules, then access policies or RBAC data actions, with
App Service's reference resolution reusing the same decision. Managed
identities get their own `IDENTITY_HEADER` per app, slot, container app or
job.
Every secret, key and certificate reports the recovery level and recoverable
days its vault holds when the response is written: the vault's
`softDeleteRetentionInDays`, `Recoverable` at the 90-day default and
`CustomizedRecoverable` below it, with `+Purgeable` only while purge protection
is off, as the data plane's `DeletionRecoveryLevel` defines them. A certificate
policy's attributes carry neither.

Google Cloud IAM once decided a call in four places only, so a service
account holding `roles/storage.objectViewer` deleted objects. One gate
(`iam_gate.go`) now fronts every authenticated REST and gRPC method: it
resolves the call to its Discovery method, takes the method's permission from
the first source that names one (the method tables Cloud Storage and Pub/Sub
publish, each method's REST reference page, a cited per-method table, the
service's audit-logging page, then Google's `service.resource.verb`
convention), and evaluates the policies on the
resource and every ancestor up to the organization. A gRPC call is decided as
the REST call its `google.api.http` binding spells. The bootstrap account is
an Owner through a seeded organization `roles/owner` binding rather than an
email check, and basic roles grant no impersonation, as on Google Cloud. A
method no source covers admits only an Owner, and `BUGS.md` counts them. A
bucket's `projectOwner:` convenience member matches project bindings the way
every other binding does, so a workforce pool's principal set granted Owner
covers the pool's subjects on the project's buckets too. A project's creator
becomes its Owner, as the Project Creator role documents, and a Resource
Manager operation poll reads the project it produced, since Google publishes
no permission for it and a Project Creator polls its own create.

A REST reference page states its method's permission in prose that Discovery
does not carry, so `scripts/fetch-gcp-method-permissions.go` compiles the pages
into `method-permissions.json.gz` once, with each page's "Last updated" date.
Its rows tell a verb apart from the convention's guess: Compute Engine's
`instanceGroupManagers.listManagedInstances` needs `get` and `resize` needs
`update`. Re-fetching several hundred pages on every freshness run costs more
than it buys, so the freshness check samples a rotating slice of them each day
and reports a page dated after its row.
Where a reference page states nothing, the gate takes the service's own
method table: Cloud SQL's backups take the `cloudsql.backupRuns` permissions
and its flag and tier catalogs none, per its IAM permissions page, and
Firestore's streamed `write` and `executePipeline` take the entity permissions
of the writes a request carries and of the stages a pipeline runs.

AWS KMS serves ML-KEM (FIPS 203) key pairs: `ML_KEM_512`, `ML_KEM_768` and
`ML_KEM_1024` keys with `ENCAPSULATE_DECAPSULATE` usage, kept as their 64-byte
seed, answer `Encapsulate`, `Decapsulate` and `GetPublicKey`, whose
SubjectPublicKeyInfo carries the NIST `id-alg-ml-kem-*` OID. The SDK test
encapsulates with Go's `crypto/mlkem` against the simulator's `circl`, so two
implementations agree on every secret. The CLI suites and the AWS documents
install the current AWS CLI v2 through `scripts/install-aws-cli.sh`, since the
runner image's CLI predates `aws kms encapsulate`.

Google Cloud IAM answers `testIamPermissions` from the stored policy, with
`cel-go` evaluating conditions against the attributes the IAM Conditions
reference lists per resource type — a resource outside the reference supplies
none, as on Google Cloud. A deleted service account lives in a store keyed by
unique ID, because a new account may take the email during the window. A
custom role once never granted, because the lookup used its id where the
store keyed by full name.

Cloud KMS signs with the digest each key's algorithm names and refuses a
digest of another type, signs raw data for the algorithms that take it, and
backs Ed25519 keys with Ed25519. ML-KEM-768 and ML-KEM-1024 keys decapsulate
through `crypto/mlkem`, and HPKE import jobs open their wrapped keys through
`crypto/hpke`. An algorithm the Go standard library cannot back answers
UNIMPLEMENTED: creating one had silently produced symmetric material. A
deleted key leaves a retired resource that holds its name, and Autokey
provisions the key ring and key a key handle names. A scheduled destroy comes
due its full `destroyScheduledDuration` after the request, recorded to the
nanosecond: a destroy time truncated to the second had let a one-second schedule
fall due within milliseconds. Compute Engine and Secret
Manager `testIamPermissions` answer from the policy the IAM gate reads, where
two shared Compute helpers had echoed the request, and `getEffectiveFirewalls`
assembles the VPC rules and firewall policies that apply. Cloud Build refuses
a `secretEnv` no build secret defines, Cloud Logging drops two LogSink body
fields the API does not have, and Firestore keeps microsecond times over gRPC,
which also let update-time preconditions match.

### Work that settles behind the request

AWS work the services finish later finishes later in the simulator, gated on
real inputs: an EC2 instance stays pending until its machine boots, Auto
Scaling answers at once and boots behind, S3 Batch Operations jobs move
through their statuses as background work and resume after a restart, AWS
Batch schedules by fair share and decayed usage. Azure answers and settles
behind (Event Grid validation handshakes, Logic Apps runs, Container Apps
revision provisioning). Google Cloud's builds and BigQuery jobs record
PENDING or QUEUED, answer at once and run behind their operation.

A client token makes a create safe to retry: the SDKs fill it and send it
again on every retry, so a simulator that ignores it doubles the resources a
slow response provokes. `sim/idem` holds one ledger entry per scope and token
with the request's digest and the result, and serializes the requests carrying
one token, so a retry that races its original waits for it and replays it. The
scope is the cloud's: Amazon EC2's `RunInstances` is idempotent per
Availability Zone when the request names one, directly or through its subnet,
and per Region otherwise. A retry with other parameters is refused, and a
failed create records nothing, so the client's next retry runs. Amazon
DynamoDB's `ImportTable` and `ExportTableToPointInTime` keep a `ClientToken`
for the 8 hours their members' documentation gives: a retry answers the job
the first request started, even while the import is creating its table, and
a retry with other parameters is refused with `ImportConflictException` or
`ExportConflictException`, the exceptions each operation's error list names.
They had scanned every job for the token and compared only some members.

A secret's versions carry labels that each name one version at a time:
`sim/secretver` moves a label by taking it from the version that held it,
and retention drops only versions no label names. AWS Secrets Manager's
`ClientRequestToken` is the new version's `VersionId`, so a retry that names
a version with the same data is ignored and one with other data is refused
with `ResourceExistsException`. A version stored under `AWSPENDING`, as a
rotation stores it, leaves `AWSCURRENT` where it is; moving `AWSCURRENT`
carries `AWSPREVIOUS` to the version it left, and a label another version
holds moves only when the request names that version in
`RemoveFromVersionId`. A secret created without a value holds no version
until one is put, and its first version is `AWSCURRENT` whatever the put
names.

`RotateSecret` rotates through the secret's Lambda rotation function, as
Secrets Manager does: it stages an empty version under the request's token
as `AWSPENDING` and invokes the function as `secretsmanager.amazonaws.com`
with `Step`, `SecretId`, `ClientRequestToken` and `RotationToken`, once per
step. The function fills the staged version with `PutSecretValue` in
`createSecret`, and moves `AWSCURRENT` to it in `finishSecret`; a
`GetSecretValue` of the empty version finds nothing, as AWS's template
expects. The request waits for `createSecret`, so a function whose policy
does not admit the service fails it with `AccessDeniedException`; the other
steps run behind it, and a restarted simulator resumes them at the next
step. A rotation that failed leaves its `AWSPENDING` version, which refuses
the next rotation. Without `RotateImmediately` only `testSecret` runs, on a
version the rotation then removes. `AutomaticallyAfterDays` schedules the
next rotation on `sim/deadline`, counted from the last. It had re-stored the
current value as a new `AWSCURRENT` version and invoked no function.
A fixture that rotates a secret grants `secretsmanager.amazonaws.com`
`lambda:InvokeFunction` on its function, as AWS requires; the IAM
condition-key coverage seed does.

AWS Systems Manager Parameter Store keeps a parameter's versions and labels
on `sim/secretver` too. `GetParameter` and `GetParameters` read a version by a
`name:version` or `name:label` selector and answer it with the `Selector`
they read it by, and `GetParametersByPath` with a `Label` filter returns the
version that label names. A label holds the reference's character set and
cannot begin with a number, `aws` or `ssm`; a version holds at most ten, and
a request that would pass ten attaches none. A parameter keeps its newest
100 versions, and `PutParameter` refuses a new one with
`ParameterMaxVersionLimitExceeded` while a label holds the oldest. The new
version, the retention and the parameter's write happen under one lock on
the parameter's versions, so two writes cannot number the same version. It
had kept every version, read no selector, let unknown filter keys match and
checked only a label's length and first character.

`PutParameter` holds a name to the reference: letters, numbers, `_ . -` and
the `/` between at most 15 levels, no space, and no `aws` or `ssm` prefix. A
create names its type; an update keeps the type, tier, data type and key it
does not name and refuses a change of type with
`HierarchyTypeMismatchException`; a value must match the `AllowedPattern`; and
a `SecureString` without a key takes the account's default, `alias/aws/ssm`.
`GetParameter`, `GetParameters` and `GetParameterHistory` take a parameter's
ARN as well as its name. `DescribeParameters` evaluates every
`ParameterFilters` key but `Label` with the options its reference admits,
`Path` one level or recursive, `Name` with `Contains`, `tag:` keys against the
parameter's tags, and the deprecated `Filters` by equality, and answers each
parameter's ARN, key, allowed pattern and policies. It had listed every
parameter whatever the filters, defaulted a missing type to `String` even on
an update, and taken any name.

A parameter's value fits its tier: 4 KB on the standard tier, 8 KB on the
advanced. A create without a tier takes the account's default tier, an update
without one keeps the parameter's, and `Intelligent-Tiering` takes the
advanced tier only for a value over 4 KB or a policy. A standard parameter
moves to the advanced tier and never back, and no value holds a `{{…}}`
reference to another parameter. An advanced parameter carries up to ten
parameter policies: one `Expiration`, which deletes the parameter at its
`ISO_INSTANT` or `ISO_OFFSET_DATE_TIME` timestamp, `ExpirationNotification`s
ahead of it, and `NoChangeNotification`s a period after the last
modification, which each update rearms. `sim/deadline` holds each
parameter's next policy, and each policy that acts raises a `Parameter Store
Policy Action` event and turns `Finished` in `DescribeParameters` and the
version's history. An update without `Policies` keeps the policies and `[{}]`
removes them. Creating, updating, labelling and deleting a parameter raise
`Parameter Store Change` events, and a delete takes the parameter's tags with
it. It had taken any value at any size, ignored `Policies` and reported none,
and kept a deleted parameter's tags for the next parameter of its name.

A `SecureString` value lives only as ciphertext under its AWS KMS key, bound
to the encryption context `PARAMETER_ARN`: a standard parameter's value is
an AWS KMS `Encrypt` blob, which KMS `Decrypt` opens under that context, and
an advanced parameter's is an AWS Encryption SDK message (message format 1,
algorithm suite `01 78`, 4096-byte frames) over a data key KMS wrapped. A
parameter without a key uses the AWS managed key `aws/ssm`, which AWS KMS
creates on first use. `GetParameter`, `GetParameters`,
`GetParametersByPath` and `GetParameterHistory` answer the base64 ciphertext
unless they ask `WithDecryption`, and refuse a key that cannot decrypt with
`InvalidKeyId`; Amazon ECS resolves a task's Parameter Store secrets through
the same decryption. It had stored and answered every value in the clear.

Secret Manager holds a secret's `versionAliases` to the reference: an alias
starts with a letter, runs to 63 letters, numbers, `-` and `_`, is not
`latest` or `new` in any case, and a secret holds at most 50. `CreateSecret`
and `UpdateSecret`, over REST and gRPC, refuse any other with
`INVALID_ARGUMENT`; `GetSecretVersion` and `AccessSecretVersion` read a
version by its alias and answer its number. The aliases stay in the secret's
map, the shape the wire carries, rather than on `sim/secretver`, which keeps
labels on versions. It had stored any alias and read none.

A Google Cloud REST body may name a field by its proto name as well as its
JSON name, as Google's proto3 JSON parser takes it: `secrets.patch` accepts
`{"version_aliases": …}` beside `{"versionAliases": …}`. The simulator
renames each field a body sends under its proto name to the JSON name the
request schema of the call's Discovery method lists, walking `$ref`, arrays
and nested messages, and leaves map keys such as label names as sent. It had
decoded such a field as absent.

Azure Key Vault holds a secret's and a key's attributes to its references. A
create or update keeps every attribute it does not name, so a request that
sends only `exp` leaves the object enabled; keys, certificates and issuers
had read an omitted `enabled` as `false`, and key creation had dropped `nbf`
and `exp`. A disabled secret version refuses its read with 403 Forbidden, and
a read past `exp` or before `nbf` still serves the value. A disabled key
serves no cryptographic operation, and a key outside its window serves only
decrypt, unwrap and verify. A secret value holds 25 KB. Setting and updating
a secret version change the stored secret inside one store update, so two
concurrent sets keep both versions. Key Vault secret versions carry no labels
and no retention limit, so they have nothing to take from `sim/secretver`.

A Key Vault certificate comes with an addressable key and secret of its name,
whose versions share the certificate version's ID and are marked `managed`.
Creating a certificate generates the key its policy's `key_props` describe
and, for the `Self` issuer, signs the certificate its `x509_props` describe:
subject, subject alternative names, key usage, extended key usage and
validity. The certificate's `nbf` and `exp` are the X.509 validity. The
managed secret serves the certificate as a base64 PFX or a PEM bundle, with
the private key only when the policy makes it exportable; the managed key
serves the operations its key usage maps to. An Unknown issuer leaves the
operation in progress with a real PKCS #10 request from the pending key, and
a merge takes only a certificate over that key. An import takes a PFX or a
PEM bundle with its private key. A certificate refuses a name a key or
secret of its own holds with 409 Conflict, the managed key and secret refuse
every write, they mirror the certificate's `enabled`, a deleted certificate
takes them out of sight until it is recovered, and a backup carries them. It
had discarded the key it generated, answered a placeholder request and
stored an imported PFX's bytes as the certificate. Creating or importing a
key adds a version beside the key's others; it had replaced them.

A Go client's REST transport sends a proto enum as its number, and the cloud
answers the name to it as to gcloud. Cloud Build's `BuildOptions` decode
every enum to its name as they are read, so the build reads back
`substitutionOption: ALLOW_LOOSE` whichever form arrived; it had echoed the
number. A data-plane path documented to take a digest takes a digest in the
tests too: the ACR Tasks run test reads the pushed tag with
`GetTagProperties`, not `GetManifestProperties`.

Simulator code waits on the event a wait stands for: a workload's exit, the
engine's removal of a container (`ContainerWait` with the `removed`
condition, which `sim.WaitContainerRemoved` and `sim.RemoveVolumeSettled`
use), a `sim/signals` change signal, a drained serial console. Where nothing
raises an event, it polls the engine's own status on a short cadence and ends
at once on the workload's exit: a port that starts listening (Amplify Hosting
compute, App Service warm-up) and a replica's replication starting (Amazon RDS
read replicas and Multi-AZ standbys, whose engines report it only in
`SHOW REPLICA STATUS` and `pg_stat_wal_receiver`). The remaining tickers are
cadences the clouds document.

## The service libraries

Stage 5 of the plan moved the mechanisms the clouds' compute, eventing and
queueing services share into `sim`:

- **Seams.** A service acting on another's behalf calls its API in-process
  through `sim.Server.Call`, the whole chain a client's request takes, as the
  service principal `sim.Caller` names or a session of the role, signed with
  SigV4 as the SDKs sign. The verifier checks a stated payload hash against
  the body, so a signature no longer survives a swapped payload. EventBridge,
  Scheduler, Lambda's SQS pollers and destinations, Step Functions tasks and
  `.sync` waits, CodeBuild batches, Eventarc and Event Grid dead letters all
  act this way; Step Functions `.sync` wakes on the service's store writes and
  confirms through the API rather than polling.
- **`sim/machine`** (above).
- **`sim/workload`, `sim/replicas`.** Groups start in `dependsOn` order behind
  startup checks; a replica set keeps a count running, restarts or replaces
  with back-off, and adopts after a restart. Cloud Run worker pools and service
  revisions and Container Apps revisions run on it; a Container Apps replica
  restarts in place keeping its name and address. A replica still starting
  counts toward the set's count: `Scale` and `Raise` once counted only the
  replicas the set held, so a Cloud Run service whose minimum and then manual
  instance count changed while its first instances passed their startup
  probes started extra instances and stopped them as surplus.
- **`sim/revisions`.** A template's identity by content and the choice of a
  revision by traffic weight, for Cloud Run (both surfaces, which once minted a
  revision on every write) and Container Apps.
- **`sim/msgq`'s waiter.** Amazon SQS, Pub/Sub and Service Bus each wrote the
  same long poll: a per-queue signal plus a timer to the next moment the
  queue changes by itself. `msgq.Waiter` is that algorithm once, and
  `Queue.NextChange` names the moment. Service Bus's per-message timers became
  the waiter's self-re-arming `Arm`. Dead-letter routing, sessions and
  message moves stayed per cloud, since each is one cloud's concept.
- **The host-routed front end.** `lbplane.HostRouter` claims a request by
  its Host and asks the cloud's `Route` hook, a generation-index lookup, for
  the handler; `lbplane.Serve` is the one forward with a front end's own
  answers. A Lambda function URL routes to an invoke handler instead of a
  forward. The probes moved with it: `replicas.Probes` runs startup,
  liveness and readiness with the kubelet's semantics, and
  `replicas.CrashLoopBackoff` holds the kubelet's back-off, since Cloud Run
  documents no back-off of its own.
- **`sim/eventbus`.** The fan-out loops were small and alike; the filter
  dialects, input transformations, payloads and target calls were not, so
  they stayed per cloud behind hooks. Amazon SNS delivers every protocol
  through one dispatcher with the retry policy SNS documents for that kind of
  endpoint, and a notification that fails for good reaches the
  subscription's dead-letter queue. An EventBridge input transformation is
  applied once, at publish, and stored with the delivery. A queue that owns
  its retries — a Pub/Sub subscription, an Eventarc transport topic — is a
  `Sink`, so push keeps sharing its retries with pull.
- **`sim/jobrun`.** An execution of N tasks with parallelism, per-attempt and
  per-task timeouts, retries, a completion policy, cancellation and
  restart resume, with no store and no wire shape. Cloud Run jobs run one
  container group per task attempt with the documented `CLOUD_RUN_*`
  variables; Container Apps jobs run replicas until `replicaCompletionCount`
  succeed and resume after a restart instead of staying Running for good.
  Amazon ECS `RunTask` and AWS Batch kept their schedulers: ECS tasks are
  independent with no execution, and Batch's RUNNABLE accounting would change
  under the library's loop.
- **`sim/funcrt`.** An AWS Lambda execution environment keeps its container,
  Runtime API listener, address and log stream for its life, so a handler's
  globals persist and sequential invocations share a stream. Its Init phase
  runs from the container's `StartedAt` to the runtime's first Next request,
  and the REPORT's Max Memory Used is the environment's peak read when the
  invocation ends. A unit returns
  to a concurrency limit only once its environment is idle again, so the next
  invocation reuses it instead of starting another. AWS documents no idle
  timeout, so an environment retires on an update, a delete, an alias change
  or before its role session lapses, never on a timer. A throttled
  asynchronous event retries under `delivery.Deferred`, which spends no
  attempt. Azure Functions and Cloud Run functions stayed off the pool: the
  first dispatches inside one long-lived host container, the second is
  already `sim/replicas`.

## Consoles

The three consoles were rebuilt on their real consoles' patterns — the AWS
Management Console's Console Home, Services menu, unified search, Region
selector and per-service navigation; console.cloud.google.com's project
picker, navigation menu, URL structure, filter bar and full-page creates; the
Azure portal's top bar, browse and resource blades and create wizards — still reading only real cloud APIs. Decorative controls nothing
backed (notification bells, support icons, a hardcoded "Service health"
badge, "Not supported" product pages) went, because a control that does
nothing is a fake. A console gap whose API the simulator does not serve is a
`BUGS.md` row naming that API.

- **The Azure header panels hold steady.** The rebuilt portal's header
  panels (Notifications, Settings, Help + support and the account card)
  passed 120 of 120 repeated runs; the Fluent `Popover` whose surface once
  failed to mount after a click went with the rebuild.
- **Sign-in is a deployment's.** The AWS and Google Cloud browser suites
  sign their operator in through simulator-azure's Microsoft Entra ID and
  federate through the cloud's own primitive, provisioned by
  `global-setup.ts` through the real APIs; the Google Cloud vitest tests that
  mocked fetch for the rebuilt pages went in favour of browser flows. ui-auth verifies `at_hash` only when the
  issuer sends one: OpenID Connect Core makes it optional in the code flow,
  Entra omits it, and a console signing in through Entra got a 403 at the
  callback.
- **The signer is the SDK's.** The console's SigV4 signer sends
  `x-amz-content-sha256` to Amazon S3 and builds the canonical query string
  sorted and RFC 3986-encoded, as SigV4 defines it; without the header S3
  cannot verify a request that has a body.
- **Isolate the browser from the host's interfaces.** Chromium's Linux
  network-change notifier treats every rtnetlink address message on its host
  as an IP address change, with no switch to narrow it, and flushes its
  socket pools with `ERR_NETWORK_CHANGED`, aborting every request still
  waiting for a connection. The simulators' workloads add and remove engine
  bridges throughout a run, so a `page.goto` failed at random. Chromium runs
  under `unshare --user --map-root-user pasta --config-net --tcp-ns <ports>`
  (`isolated-chromium.sh`): it sees only its loopback and a tap nothing
  changes, and reaches the console and its identity provider on the host's
  loopback at unchanged URLs. The leading user namespace lets pasta map UID 0
  as root or not. The job runs on `ubuntu-24.04`, the release the pinned
  passt package and its AppArmor profile come from: on Ubuntu 26.04 the
  profile refuses pasta its user namespace. Retrying or serialising the tests would have left the cause
  in place.
- **Wait for a dialog to close before working the page behind it.**
  `GcpDialog` returns focus to the control that opened it when it closes, as
  the real console does. The IAM grant test typed a filter while the save
  was in flight; when the dialog closed between the fill and the Enter, the
  Enter opened "Grant access" again and the filter never applied, so the new
  principal sat on a later page of the table. The test waits for the dialog
  to be hidden, the event a user waits for too.
- **Stop the webServer with SIGTERM.** Playwright kills its webServer's
  process group with SIGKILL by default, so the backend script's exit trap
  never ran and every run leaked its simulator build and the simulators'
  containers and networks; `gracefulShutdown` sends SIGTERM.
- **Attach document-level shortcut listeners before paint.** The Alt+S and
  "/" search shortcuts attach in `useLayoutEffect`, so a key pressed right
  after load is never lost.
- **A write's refresh starts after the write.** TanStack Query joins an
  invalidation onto a fetch still in flight when the query has no data yet,
  so a repository created while the list's first `DescribeRepositories` was
  in flight closed its dialog over an empty list. Every console builds a
  `ConsoleQueryClient` (`@sockerless/ui-core/query`), which cancels that
  fetch before it invalidates, and `check-console-query-client.sh` refuses a
  plain `QueryClient`.
- **Audit settled colours.** An accessibility audit that ran during a
  transition measured a frame's contrast, so each console installs a
  no-transitions sheet as an init script before the audit and waits on the
  element's settled state, never on a sleep.

## Measurement and gates

Every quality gate has been shown to fail on a planted violation of its own
shape, and a gate whose scan set can go empty exits non-zero: two gates once
scanned the monorepo's directories, found nothing, and hid two live
slice-bounds panics. A floor counts only what it measures, and generators
sort under `LC_ALL=C`.

Attribute a slow phase by measuring where the simulator runs, never by reading
code. A duration says only "fast today", so concurrency fixes are proven by
counting or by construction; a lock test whose broken lock blocks the test's
own channel fails the same way on every run, where one bounded by a clock
measures the machine. `RLock`/`Unlock` mismatches, which neither the compiler
nor `go vet` sees, are held at zero by a gate.

The slow-request diagnostic reports a request only once it outlives the wait
its handler declared (`sim.DeclareWait`, `sim.DeclareOpenEndedWait`); the
framework holds no list of slow methods. `bg.Go` and `bg.AfterFunc` count
background work and a drain (`bg.Await`) is a barrier that stops unfired
timers and drops work requested while it runs, because reconciliation
requests more whenever it moves a task; arming a timer holds a read lock a
drain's write lock excludes.

The runtime spec validator judges every protocol the vendored models speak:
awsJson, awsQuery and ec2Query, restXml, and restJson1, whose operation it
finds within the model the request's SigV4 credential scope names, since the
REST JSON services share path shapes. Before it judged restJson1, an internal
`restApiIdRef` member rode every Amazon API Gateway response unseen.

A re-vendored model can name operations newer than the pinned SDK; such an
operation takes a scoped drift exemption citing its `BUGS.md` row, and a test
fails once the row closes or the operation is served.

## Testing discipline

- **A test waits on the state it asserts, from a workload that holds it.** An
  Azure Container Apps execution whose image ran its default command (`sh`
  with no input) ended in milliseconds, so a test that read `Running` after
  the start, or stopped the execution to read `Stopped`, raced the replica's
  exit. Those tests run a replica that lasts until the execution is stopped,
  under the 1800-second `replicaTimeout` Azure defaults to.
- **A document's commands are tested as written.** `testutil/doctest` runs
  every shell block of a tutorial in order, as a reader runs it, and checks the
  output the text promises. Its first runs found commands that had never
  worked: `@latest` resolved the simulators and `gcp-bootstrap-key` to a
  bootstrap `v0.1.0` the module proxy still serves; the Google Cloud stack
  deployed into a project only the Terraform suite's `TestMain` created; the
  contributing tutorial ran a microVM-only test. Every shell block in the
  repository carries an annotation, so a document gains no command nothing
  runs.
  A document job restores its cloud's simulator Go cache, which holds the
  simulator and its SDK and CLI suites; the shared toolchain entry held
  whatever the first job to save it built, and the contributing tutorial
  downloaded and compiled the AWS SDK suites cold inside its 13 minutes.
  `make sdk-test` and `make cli-test` hand the binary `build-api` built to
  the AWS suites through `SOCKERLESS_AWS_SIMULATOR_BINARY`, as
  `terraform-test` does: each suite's `TestMain` had built the simulator a
  second time, about 100 seconds apiece, which had taken the contributing
  tutorial past its 13 minutes. The AWS CLI suite probes the CLI for the
  operations it drives concurrently, since each probe starts the CLI's
  Python runtime for about a second. The Google Cloud and Azure suites build
  their own simulator, so their `sdk-test` and `cli-test` no longer build
  one nothing runs.
  A background block that exits before its ready line fails at once: its
  exit closes a channel rather than filling one, because the failed test's
  cleanup waits on the same exit, and a drained channel had held the README
  image job until the job's limit cancelled it.
  The README install and image parts load no base image: they install a
  simulator or run its release image and start no container, and loading
  every image on a slow runner had taken the Azure install part past 15
  minutes.
- **Console tests run against the real simulators.** The console unit tests
  start the simulators and sign in through Microsoft Entra ID as the consoles
  do; the mocks they replaced had hidden a SigV4 signer that encoded paths
  once where every service but Amazon S3 needs them encoded twice.
- **Comments say what the code cannot.** A pass over every package cut
  restatements, banners, narration, history and bug IDs, put the rest in
  active voice, and corrected comments that disagreed with their code. The
  pass surfaced the fidelity gaps filed as BUG-3778 to 3791.

- **A test waits on the event it asserts**: the SDK's own waiters with short
  delay bounds, `aws … wait`, long polls, Live Tail opened before history is
  read, an operation's `Wait`, azcore's poller (`awaitARMOperation`) and
  `az rest` driven through `azLongRunning`. A Cloud Run job that must be seen
  running holds until the test writes a release object into a bucket it
  mounts. The waits left are the cloud's own (BUG-3154).
- **Count what you mean to count.** An ECS replacement of a stopped
  replacement is the scheduler working; two in flight for one failed task is
  the bug.
- **Tests run in parallel** unless `serial-tests.txt` names why not, and name
  their resources per run (`uniquename.New`, `uniquename.Alnum`: eight hex
  digits from a per-process random start, distinct for every call); an account-wide
  setting is restored at cleanup and never asserted by list length. Shared
  account singletons (the Glue Data Catalog policy) are held by a package
  mutex from put to delete.
- **A boundary is asserted at a small parameterised limit**, a fuzz failure
  becomes a seed, and a soak test sizes its pool to the machine.
- **Drain `sim/bg` before swapping stores.** A test fixture that replaces
  store globals calls `bg.Await` first and as its last cleanup: a Service Bus
  scheduled-message timer armed by one test once fired into the next test's
  stores. A unit test also passes alone and twice in one process; two failed
  only after another test had set state up, or on their second run.
- **A tool a suite needs is installed in `TestMain`**, never skipped: gcloud
  with its `alpha` and `beta` tracks (installing a track on first use ate each
  test's budget), `cbt`, the AWS CLI.
- **A harness holds the ports it hands out** (`testutil/heldports`): it binds
  each one, keeps the socket for the test's life, and gives it to every
  simulator and HTTPS gateway it starts on that port through systemd's
  socket-activation protocol, `LISTEN_PID` and `LISTEN_FDS` with the sockets
  from descriptor 3 on. `sim/listenfds` takes an inherited socket for a
  configured port it binds, matched by type and port as `sd_is_socket_inet`
  matches one: the API listener, the callback and diagnostics listeners, the
  DNS servers, the Google Cloud gRPC port and the Azure Service Bus AMQP port.
  Caddy takes them as `fd/3` and `fd/4`. Picking a free port, closing it and
  passing the number on had let another process take it first, and a
  simulator restarted on the same ports had raced every connection the suite
  opened while it was down.
- **A tutorial is a test.** Each cloud's tutorial configuration is the
  fixture its Terraform test applies, and the test checks the outputs the
  tutorial tells the reader to look for, so a step that stops working fails
  CI. Its function and container steps check real work: the Lambda
  function's return value, the Azure function's response, a Fargate service
  in steady state.
- **A helper two suites need lives in `testutil`**, never as a copy per
  suite: copies of the workload image builder drifted until only five of
  seven built with `GOWORK=off`. What stays per suite is what sets one
  cloud's environment (`runCLI`, `terraformCmd`).
- **smithy-go's closed request body** answers `io.EOF` from `WriteTo`, and
  net/http's extra read then closed connections under parallel event streams;
  the AWS SDK suite hands the transport bodies without `io.WriterTo`
  (BUG-3293).
- **A failure prints its own lines.** `scripts/go-test-summary.sh` groups each
  failing test's output under its `--- FAIL`; `runCLI` bounds every call,
  reads the simulator's in-flight requests and goroutine profile past the
  bound, and never retries.
- **The Caddy HTTPS gateway** starts through `testutil/httpsgateway`, which
  returns once Caddy's log reports every managed certificate cached
  (`certificate obtained successfully` precedes caching); Caddy comes from a
  pinned release, since Ubuntu's is too old and Caddy's apt repository answers
  CI runners 402.

## Smaller lessons by service

- **Amazon ECR images.** The control plane keeps one record per digest
  carrying every tag that names it, so a push under a tag another image held
  moves the tag, `BatchDeleteImage` by tag removes only that tag until it is
  the image's last, and by digest removes the image with every tag. `PutImage`
  stores the manifest in the registry, so its images pull like pushed ones. A
  migration folded the earlier per-tag copies into the digest records.
  Lifecycle policies are validated against the properties page and the
  evaluation rules, and the evaluator reproduces each worked example of
  `ecr-lifecycle-policy-examples.md.gz`, which the unit test reads from the
  vendored page: rules mark at once and apply in priority order, an image a
  rule's tags match is out of reach of lower rules, and an image a manifest
  list references stays while the list does. A `sim/deadline` queue runs each
  policy daily from a day after it is written. Archived images leave the
  default listings, as the filter's documentation states, and the registry's
  `ServeManifest` hook refuses their pulls with 404. Image timestamps carry
  milliseconds, so count rules order images pushed in the same second.
  Tag immutability, with its exclusion filters, refuses a tag move on
  `PutImage` and on a registry push alike: the registry's `AdmitManifest`
  hook runs under the manifest lock, and `PutManifestIf` gives `PutImage` the
  same check-and-store step, so two pushes cannot both move one tag.
- **Amazon ECS and AWS Cloud Map.** A Cloud Map DNS namespace owns a real
  Route 53 hosted zone and tasks resolve through the VPC resolver; the
  simulator writes no `/etc/hosts` block. Tests resolve the fully-qualified
  name, because an awsvpc task's search domain is not the namespace and a bare
  name does not resolve on AWS either. A test that deletes its subnet first
  stops its own cluster's tasks and waits with `aws ecs wait tasks-stopped`.
- **Amazon API Gateway.** `CreateDomainName` mints an edge-optimized
  domain's Amazon CloudFront name or a Regional domain's `execute-api` name,
  with the Route 53 hosted zone the vendored `api-gateway-endpoints.md.gz`
  lists for the Region. It refuses an AWS Certificate Manager certificate that
  is missing, not `ISSUED`, or outside the Region its endpoint type reads
  from, so a Terraform stack takes the ARN from `aws_acm_certificate_validation`.
  `CreateVpcLink` answers `PENDING` and resolves to `AVAILABLE` once every
  target is a Network Load Balancer, or `FAILED`. `UpdateDomainName`,
  `UpdateVpcLink` and `CreateBasePathMapping` answer `NotFoundException` for a
  name nothing created.
  A REST API stage stores every field of the Smithy `Stage` shape, tags
  included, and `UpdateStage` accepts exactly the path and op pairs the
  vendored `api-gateway-patch-operations.md.gz` lists: it keeps a method
  setting under the key the path carries, as that page says the service does.
  Enabling a stage cache reports `CREATE_IN_PROGRESS` until the cluster
  settles at `AVAILABLE`. `CreateDeployment` with a stage name creates or
  repoints that stage, or with canary settings sets the stage's canary and
  leaves its deployment alone, and `DeleteDeployment` refuses a deployment a
  stage still uses. Every API Gateway identifier is ten lowercase letters and
  digits, never a truncated UUID with its hyphen.
  `GenerateClientCertificate` issues a self-signed X.509 client-authentication
  certificate whose common name is its identifier and whose validity ends at
  the `expirationDate` it reports; the private key stays in its own store,
  since no operation returns it.
  `UpdateUsage` replaces `/remaining` alone, as the patch operations page
  lists, and keeps the extension until the plan's quota period ends;
  `GetUsage` answers the model's daily `[used, remaining]` log for every day
  from `startDate` to `endDate`, for one `keyId` or a page of the plan's keys.
  Use stays zero, because no request reaches an execute-api host to count
  against a quota. `UpdateUsagePlan` applies every path the patch operations
  page lists for it: API stages added and removed as `apiId:stageName`, their
  method throttles keyed by resource path and HTTP method, which the Terraform
  provider sends unescaped (`/pets/GET`) and the read takes from the end, and
  the plan's throttle, quota and product code; a quota's `offset` comes off
  the limit in the plan's first period, as the model's `QuotaSettings` says.
  `GetTags` answers every tag at once: the model marks its
  `position` and `limit` "Not currently supported". Deleting an API key takes
  it out of every usage plan.
  Both API versions serve one set of custom domain names: the v2 handlers
  read and write the v1 store and render a record as a v2
  `DomainNameConfiguration`, translating `RoutingMode` between the two enums,
  so a name either version creates conflicts with, reads through, tags
  through and deletes through the other. The v2 `CreateDomainName` checks its
  AWS Certificate Manager certificate as the v1 call does. The v2 API serves
  every operation of its Smithy model, `TagResource`, `UntagResource`,
  `UpdateDomainName`, `UpdateDeployment`, `UpdateModel` and `UpdateVpcLink`
  included.
  A base path mapping and an API mapping are one resource, as the vendored
  `api-gateway-rest-api-mappings.md.gz` describes: each version lists what the
  other created, a multi-level path comes only through the v2 API and only on
  a Regional domain with the `TLS_1_2` policy, a path is unique on its domain,
  and a domain in `ROUTING_RULE_ONLY` mode takes no mapping. Internal parent
  references (`restApiIdRef`, `methodRef`, `domainNameRef`, `apiIdRef`) are
  `json:"-"` fields the store persists and no response carries.
- **AWS Budgets.** An `RUN_SSM_DOCUMENTS` action stops what it names
  through the simulator's own services: `STOP_EC2_INSTANCES` halts the EC2
  instances, and `STOP_RDS_INSTANCES` stops the Amazon RDS DB instances in the
  action's Region with the same preconditions and `stopping` to `stopped`
  lifecycle `StopDBInstance` applies, so a cluster member, a read replica or
  an instance that is not available fails the execution.
- **Amazon EC2.** A test acts on an instance only in the state the action
  requires: EC2 refuses to reboot a pending instance, and an instant committed
  sidecar image had hidden that race until the sidecar was built on the
  engine. The SDK suite's ECS fixture gives every VPC a /20 of its own out of
  400, since 25 /16s let two live VPCs share a range once more than 25 tests
  ran at once.
- **Amazon EC2 Auto Scaling.** A group stores each tag's
  `PropagateAtLaunch`. It copies only the tags marked for launch to its
  instances and adds `aws:autoscaling:groupName`, which `AttachInstances`
  adds and `DetachInstances` removes, as the vendored
  `ec2-auto-scaling-tagging.md.gz` states. `DescribeTags` and
  `DescribeScalingActivities` honour the filters the `Filter` shape
  documents, and every Describe call refuses a filter name its operation does
  not list with `ValidationError`. A lifecycle hook's launch notification
  follows the instance's boot, so the SDK test long-polls the queue until the
  message arrives rather than for one 20-second window.
  An instance a group launches from a launch template carries the template's
  instance tag specifications merged with the group's propagated tags, the
  group's value winning on a shared key, as the vendored
  `ec2-auto-scaling-tagging.md.gz` states.
  A group stores its `InstanceMaintenancePolicy` within the ranges the model
  documents, clears it with `-1`, and lends it to an instance refresh whose
  preferences omit `MinHealthyPercentage` or `MaxHealthyPercentage`.
- **Amazon EC2 ID formats.** Each principal keeps its own ID format per
  resource type: `ModifyIdFormat` and `DescribeIdFormat` act on the caller (an
  assumed-role session on its role), `ModifyIdentityIdFormat` and
  `DescribeIdentityIdFormat` on the named principal, and a principal without
  its own choice takes its account root's. `PrincipalArn` `all` sets the root
  and every principal holding a choice. `DescribePrincipalIdFormat` pages the
  root and those principals, and `DescribeAggregateIdFormat` reports a type on
  long IDs only when every principal uses them.
- **Amazon EC2 BYOIP and public IPv4 pools.** `ProvisionByoipCidr` places an
  IPv4 CIDR's addresses, first and last included, in a public IPv4 pool of
  its own, which `DeprovisionByoipCidr` removes. `ProvisionPublicIpv4PoolCidr`
  carves its CIDR from the named IPAM pool and records the allocation to the
  public IPv4 pool there; `DeprovisionPublicIpv4PoolCidr` drops that range
  alone and releases the allocation. `MoveByoipCidrToIpam` provisions the CIDR
  in the IPAM pool and allocates it to the public IPv4 pool that holds it, as
  the vendored `ipam-byoip-transfer-ipv4.md.gz` tutorial shows; the first call
  reports `pending-transfer` and a repeat reports `complete-transfer`.
- **Amazon EC2 Elastic IP address sources.** `AllocateAddress` takes its
  address from the pool the request names: the lowest free address of a
  public IPv4 pool's ranges for `PublicIpv4Pool`, the next free /32 of a
  public IPAM pool for `IpamPoolId` (recorded there as an `eip` allocation,
  as the vendored `ipam-tutorials-eip-pool.md.gz` tutorial shows), or
  Amazon's pool; `Address` chooses one address of the pool, and an address
  another allocation holds is `InvalidAddress.NotFound`. A public IPv4 pool
  counts its available addresses from the Elastic IP addresses that hold
  them, so a release returns the address. `ReleaseAddress` refuses an
  unknown allocation, an associated address (`InvalidIPAddress.InUse`) and an
  address with a reverse DNS record (`InvalidAddress.Locked`, as the vendored
  `eip-reverse-dns.md.gz` page states), and releases the IPAM allocation with
  the address. An address a NAT gateway uses shows the gateway's association,
  interface and private address in `DescribeAddresses` and stays allocated
  until the gateway is gone; `AssociateAddress` refuses it, refuses an
  associated address under `AllowReassociation` false, and disassociates the
  address an interface or instance held before. `ModifyAddressAttribute` and
  `ResetAddressAttribute` answer with the current record and the PENDING
  update they start; `DescribeAddressesAttribute` lists, for the
  `domain-name` attribute, the addresses with a record of their own, which is
  what the Terraform `aws_eip_domain_name` destroy waits for. A zonal NAT
  gateway owns a requester-managed network interface in its subnet (the
  vendored `requester-managed-eni.md.gz` page): `DescribeNetworkInterfaces`
  lists it with `InterfaceType` `nat_gateway` — the wire value the model's
  `interface-type` filter documents, not the Smithy enum member
  `natGateway` — `RequesterManaged` true, an attachment owned by
  `amazon-aws`, the gateway's private addresses and each Elastic IP
  address's association, and the gateway's deletion removes it.
- **Amazon EC2 Reachability Analyzer.** StartNetworkInsightsAnalysis traces
  the path from its source network interface through the simulator's own
  state: the source's security group egress rules, its subnet's network ACL,
  the subnet's route table, then a local route, a VPC peering connection, a
  zonal public NAT gateway or an internet gateway, and on to the
  destination's network ACL and security group ingress rules. A found path
  lists each hop in `ForwardPathComponents`; a blocked one names the blocking
  component in `Explanations` with the explanation code AWS documents
  (`ENI_SG_RULES_MISMATCH`, `SUBNET_ACL_RESTRICTION`,
  `NO_ROUTE_TO_DESTINATION`, `BAD_STATE_ROUTE`,
  `IGW_PUBLIC_IP_ASSOCIATION_FOR_EGRESS`). A component the simulator does not
  trace fails the analysis with a `StatusMessage` rather than a guessed
  answer. An Amazon EC2 Query list parameter takes its wire name from the
  Smithy `xmlName` (`NetworkInsightsAnalysisId.N`, not the member name), and
  the Describe filters read those names.
- **Elastic Load Balancing.** A Network Load Balancer holds
  `EnablePrefixForIpv6SourceNat`, `off` until set; the setting is `on` only on
  a dualstack load balancer, and a subnet mapping's `SourceNatIpv6Prefix` needs
  it on, as the model states. A load balancer reports the IPAM pool
  `CreateLoadBalancer` or `ModifyIpPools` gave it. A target group routes by its
  `load_balancing.algorithm.type` (round robin, least outstanding requests by
  each target's requests in progress, or weighted random) and holds a client
  with `lb_cookie` or `app_cookie` stickiness, as the vendored
  `alb-target-group-attributes.md.gz` describes: the load balancer generated
  cookie (`AWSALB`, or `AWSALBAPP-0` once the target sets its configured
  cookie) expires in 7 days and carries its issue time, against which the
  stickiness duration is enforced. `ModifyTargetGroupAttributes` refuses the
  combinations that page rules out, and a `stickiness.type` the model gives
  another kind of load balancer. A Network Load Balancer picks each TCP
  connection's target by the flow hash the vendored `nlb-introduction.md.gz`
  describes, over the protocol, both ends' addresses and ports and the TCP
  sequence number; no socket call reads the client's sequence number, so a
  fresh random number takes its place, which RFC 6528 makes equivalent. With
  `source_ip` stickiness it hashes the client's address alone, except behind
  a TLS listener. `sim/lbplane` hands the resolver each connection's `Flow`.
  A Gateway Load Balancer runs one node per load balancer and zone, a
  `sidecar gwlb` container on the load balancer's network at its address in
  the zone's subnet and on each Gateway Load Balancer endpoint's network at
  the endpoint's address, both held by network interfaces of the types the
  model names. A route naming the endpoint sends a subnet's traffic to that
  address; a policy rule routes what arrives there into a TUN device, and the
  node wraps each packet in GENEVE with the option class 0x0108 endpoint,
  attachment and flow-cookie options the vendored tunnel handler parses, to a
  healthy appliance picked by 5-tuple, `source_ip_dest_ip_proto` or
  `source_ip_dest_ip`, keeping a flow on its appliance unless failover says
  `rebalance`. What the appliance returns leaves through a second rule as the
  endpoint's subnet routes it. The node long-polls the simulator for its
  targets' health and the group's stickiness, and the health sweep wakes it.
  `ModifyTargetGroupAttributes` wakes the nodes too, and answers once each
  has asked again holding the new state, so flows that follow the change see
  it: it had woken none, and a stickiness change reached the nodes only at the
  next health sweep, after a CI client's flows had crossed.
  Its health checks come from its own addresses, which the appliances'
  security groups must admit. The node reconciler starts with the other
  workload starters once every slice is registered: started inside
  `registerELBv2`, it read the Amazon EC2 stores while a conformance test
  re-registered them. A Gateway Load Balancer endpoint is `Pending`
  until a node has applied state that names it, and its client waits for
  `Available` before routing through it: CreateVpcEndpoint had answered
  `Available` while the node serving it was still being replaced, and a
  client whose flows crossed the replacement lost a connection. Each node
  instance answers to its own name and loses its token before its container
  stops: the replaced node, still asking while it wound down, had made the new
  node's endpoints `Available` before the new node existed, which a slow CI
  runner exposed. A Gateway Load Balancer listener carries no `Port` or
  `Protocol`, before and after a restart: CreateListener had defaulted both to
  `HTTP` on port 80, which `aws_lb_listener` read back as drift.
  `sim.ContainerConfig.JoinNetworks` puts a
  container on further networks before it starts, so the node finds every
  endpoint's interface at its first instruction. Interface endpoints hold
  real network interfaces too, a route to an endpoint reads back under
  `GatewayId`, and `DescribeInternetGateways`, which had ignored its filters
  and every ID after the first, applies both.
  Each endpoint has its own TUN device: a rule per subnet whose route table
  sends its default route through the endpoint picks it by source, so two
  endpoints of one load balancer on one VPC network name the right one in the
  GENEVE options. Engine networks carry each cloud's documented MTU through
  `sim.CloudNetwork.MTU`: 9001 for an Amazon VPC, a Compute Engine network's
  own `mtu` (1460 unless created with another value from 1300 to 8896, which
  the network now stores and reads back) and 1500 for an Azure virtual
  network. The node drops packets over 8,500 bytes and sends GENEVE with
  fragmentation forbidden, so a full-sized packet crosses whole. The node
  turns its reverse-path filter off through `sim.ContainerConfig.Sysctls`:
  it inherited the host's, loose on Ubuntu, which dropped what an appliance
  returned through a TUN device that holds no address, so on GitHub's runners
  every connection through a node's second endpoint timed out.
- **NAT data planes under parallel changes.** Azure NAT Gateway and Cloud NAT
  reconcile one gateway at a time. A reconcile that a parallel virtual
  network or router change started found no sidecar in the map and removed,
  as stale, the container a machine's boot was still starting, which failed
  the boot with `AllocationFailed`.
  A sidecar that ends before it serves — an egress sidecar, a Gateway Load
  Balancer node, a share container — reports its last five lines in the
  error, so a failed boot names the cause even where the simulator passes
  the sidecar no log sink.
- **Route 53 and AWS Cloud Map.** `GetChange` answers `NoSuchChange` (404)
  for an ID no call returned, as the Smithy model declares; every change the
  simulator reports is stored. Cloud Map's `ListOperations` filters
  `UPDATE_DATE` with `BETWEEN` over Unix times and refuses any other
  condition with `InvalidInput`.
- **Amazon RDS.** The AWS CLI's waiter polls every 30 seconds, so CLI tests
  whose instance needs no backups create it with `--backup-retention-period
  0`. Amazon RDS events and Elastic Load Balancing's hosted zones and DNS names
  come from vendored guide pages (`scripts/fetch-aws-doc.sh` pins the branch
  an archived guide lives on, because its default branch deletes its pages).
- **AWS Amplify.** An app, branch, webhook, job and domain association carry
  every member the model marks required: an unset description, repository,
  display name, framework or active job reads back `""`, environment variables
  `{}`, custom domains `[]`, and a job with no commit reports its start as
  `commitTime`. Clearing a description through an update therefore reads back
  the empty string rather than dropping the member.
- **AWS Lambda.** The CLI tests create functions with the architecture of the
  images `TestMain` builds, which match the host's. A reserved runtime
  variable in a function configuration is refused with Lambda's own message. A background
  worker starts the moment it is registered, so the event source pollers
  start after every slice is registered and the role-session stores open
  first of all: a mapping restored from an earlier process once polled
  through a role-credential store that did not exist yet and panicked. `PublishVersion` and
  `ListVersionsByFunction` answer the function configuration shape, never the
  stored code location. An event source mapping keeps the version or alias
  qualifier its `FunctionName` names and invokes that version, as AWS does.
  Amazon EFS returns a file system's `Tags` as a list
  even when it has none, since the model requires the member.
- **Amazon EFS and AWS KMS.** `CreateFileSystem` keeps `Encrypted` and
  `KmsKeyId` and reports the key as its ARN. An encrypted file system created
  without a key uses the AWS managed key `aws/elasticfilesystem`, which
  `kmsAWSManagedKey` creates in the account the first time it is needed, with
  `KeyManager` `AWS`. A replication's new destination file system is encrypted
  the same way. `KmsKeyId` without `Encrypted` is refused, as is a key that is
  not symmetric. A creation token already in use answers
  `FileSystemAlreadyExists` with the existing file system's ID. `CreateAlias`
  refuses the `alias/aws/` prefix, which the model reserves for AWS managed
  keys, and a key reference may also be an alias ARN.
- **Amazon CloudWatch.** `registerCloudWatchMetrics` makes CloudWatch's
  stores after the Amazon ECS, Elastic Load Balancing and Application Auto
  Scaling slices, so their metric publishers and the target-tracking
  evaluator start after every slice is registered: the ELB publisher's first
  flush, due at the next minute, once raced the store's creation in a
  simulator built just before the minute turned.
- **Amazon CloudWatch Logs transformers.** `PutTransformer` and
  `TestTransformer` came to compile every processor of the Smithy model's
  `Processor` structure against the model's lengths and the transformation
  guide's rules (a parser first, at most five parsers, one vended-log parser
  and only first, one `grok`, one `addKeys`, one `copyValue`, nested key depth
  three), answering `InvalidParameterException` for a refused configuration.
  `PutLogEvents` and every other ingestion path run the log group's
  transformer once, at ingestion, and keep the transformed event beside the
  original: `GetLogEvents` and `FilterLogEvents` return the original, while
  CloudWatch Logs Insights, field discovery, `GetLogRecord` and metric filters
  read the transformed one, and an event that fails carries
  `@transformationError` (Insights gained `ispresent()` for the guide's query).
  Ingestion publishes `TransformedLogEvents`, `TransformedBytes` and
  `TransformationErrors` to `AWS/Logs` under the guide's `LogGroupname`
  dimension. The processors' semantics came from the guide's examples, which
  `cloudwatch_logs_transformer_test.go` runs as input-to-output vectors: grok
  matches its whole source with literal text between the documented patterns
  only, `moveKeys` moves a key into a target that is an object,
  and the transformed event keeps its keys in the order the processors wrote
  them. The guide's `dateTimeConverter` example
  output (`1998-12-05T17:00:00 MEZ` for 11:00 Berlin time converted to New
  York) contradicts its own zones, so the test asserts the converted
  instant instead, and the documented default target format, missing its
  closing quote, became `yyyy-MM-dd'T'HH:mm:ss.SSS'Z'`.
- **`dateTimeConverter` is Java SE 17's `DateTimeFormatter`.** The guide links
  Java's pattern page and names Java's zone IDs and available locales, so the
  converter ports `DateTimeFormatterBuilder`'s printer-parsers (adjacent value
  parsing, optional sections, padding, every pattern letter), `Parsed`'s SMART
  resolver and `WeekFields`, from the JDK 17 sources vendored beside the
  specifications. Its locale data is what Java SE 17 ships: CLDR 39's
  resolved names for every CLDR locale, the root locale's month names the
  JDK's converter replaces with the US short names, week data by region with
  the US standing in for a locale without one, day period rules, and time zone
  names from CLDR's zone and metazone entries with the JDK's COMPAT names
  filling the slots CLDR leaves empty, which is how `America/Sao_Paulo` prints
  `BRT`. `scripts/fetch-cloudwatch-logs-transformer-sources.sh` vendors the
  sources and `scripts/gen-cloudwatch-logs-cldr.go` interns their strings into
  one pool; the zone and COMPAT names ship as text the simulator indexes on
  first use, because map literals of that size compile slowly. Zone rules come
  from Go's time zone database, as a serviced Java 17 runtime carries current
  tzdata, while CLDR stays at 39, which Java 17 updates never move.
- **`parseToOCSF` follows Amazon Security Lake's mapping dossiers.** The
  guide's event sources are the five Security Lake publishes OCSF mappings for
  in ocsf/examples (`mappings/markdown/AWS/v1.1.0` and `v1.5.0`), and the
  guide's `ocsfVersion` values name those directories. A generator reads each
  dossier's constants, Mapping and Conditional Mapping tables and the OCSF
  schema of its version (dictionary, classes, objects, profiles and includes);
  the mapper types every value by the schema (ports and counts as integers,
  timestamps as epoch milliseconds with a `_dt` datetime beside each as the
  datetime profile adds, JSON attributes as strings), derives each activity,
  action and disposition from the schema's enumerations, flattens every raw
  field no row reads into `unmapped` the way the samples do (dotted keys, `[]`
  for arrays, comma-joined values, nulls dropped) and lists the observables
  each dossier names. `TestParseToOCSFMatchesDossierSamples` converts every
  raw sample and compares each value its OCSF sample shows; where a sample
  contradicts its dossier, the schema or another sample, the test names the
  value and why. Only mapping version 1.5.0, the guide's current one, exists.
- **Amazon CloudWatch Logs subscriptions and log groups.** Every ingestion
  path forwards, after the transformer, the events each of the log group's
  subscription filters matches (the transformed version when the filter sets
  `applyOnTransformedLogs`) as one gzipped `DATA_MESSAGE` per filter and
  batch, in the subscription guide's envelope, through `awsCall` as
  `logs.amazonaws.com` with the log group's ARN and `:*` as the source: to
  Amazon Kinesis Data Streams and Amazon Data Firehose with `PutRecord` as the
  filter's role, to AWS Lambda as an `Event` invocation of
  `{"awslogs":{"data":…}}` the function's resource policy must admit, and to a
  destination's stream as the destination's role. A `sim/delivery` dispatcher
  retries a retryable refusal for the guide's 24 hours and disables a filter
  for ten minutes after a non-retryable one. `PutSubscriptionFilter` and
  `PutDestination` prove the destination first, as terraform-provider-aws's
  retries on "Could not deliver test message" and "Could not execute the
  lambda function" show the service does: a `CONTROL_MESSAGE` to a stream, a
  `DryRun` invocation of a function. A log group takes five filters, the
  quotas page's figure over the model's stale two. `DescribeLogGroups` answers
  `arn` with the model's trailing `:*` and `logGroupArn` without it, so tests
  that pass an ARN to tagging, Live Tail or anomaly detectors read
  `logGroupArn`; it reports `metricFilterCount`, `deletionProtectionEnabled`,
  `dataProtectionStatus` (`ACTIVATED`, then `DELETED`) and the class
  `CreateLogGroup` stored, and filters by class and name pattern. Deletion
  protection moved onto the log group (a migration carries the old table) and
  refuses `DeleteLogGroup` with the guide's `ValidationException`; deleting a
  group deletes its metric and subscription filters and data protection
  policy. Subscription filters and transformers refuse a non-Standard group.
- **Amazon CloudWatch Logs account policies, log classes and event IDs.**
  Every ingestion path, the Lambda runtime's own lines included, runs through
  `cwAppendLogEvents`, which gives each event its one ID and, for a Standard
  group only, the transformer, Live Tail, subscriptions, embedded metric
  format extraction and metric filters. An event ID decodes, in the
  subscription guide's examples and a published capture alike, to the event's
  timestamp shifted 144 bits above its ingestion time shifted 80 above a
  per-batch salt and the event's index, so `FilterLogEvents` and the
  forwarded envelope answer the same 56-digit ID; a migration gives stored
  events theirs. `PutAccountPolicy` parses `selectionCriteria` in the API
  reference's operator syntax per policy type, refuses `aws/` names, and
  holds each type to its limits: one subscription filter policy, twenty
  transformer policies with no overlapping prefixes (the API reference's
  example document is the processor array), twenty retention policies. The
  account-level subscription filter policy forwards with `policyLevel`
  `ACCOUNT_LEVEL_POLICY` (a log group-level envelope carries none, as the log
  group-level guide's samples and Powertools' optional field show) and never
  to its destination function's own log group. An account-level transformer
  applies where a group has none, publishing under `PolicyLevel`
  `AccountPolicy`. A retention policy takes effect 24 hours after each put,
  the longest applicable one wins and `NEW_ONLY` spares older groups;
  `DescribeLogGroups` reports it in `retentionInDays` and
  `retentionPolicyName`, the retention sweep honours it, and `dryRun` on put
  and delete previews the change. Forwarding publishes `ForwardedLogEvents`,
  `ForwardedBytes`, `DeliveryErrors` and `DeliveryThrottling` with the metrics
  page's dimensions; `DestinationType` is `Kinesis`, `Firehose` or `Lambda`,
  the short names the control messages use, because the page describes the
  values without spelling them. A batch whose gzipped envelope exceeds the
  destination's record limit (the Kinesis stream's maximum record size,
  Firehose's 1,000 KiB, Lambda's 1 MB asynchronous payload) splits in halves
  until each part fits. Retries follow the AWS SDKs and Tools Reference
  Guide's standard mode: full jitter over a 1-second base after a throttling
  code from its list, 50 ms otherwise, capped at 20 seconds. The control
  message follows a published capture: owner `CloudwatchLogs`, empty group,
  stream, filters and ID, and "Checking health of destination Kinesis
  stream." or "… Firehose.". `fieldSelectionCriteria` filters by the
  `@aws.account`, `@aws.region` and `@source.log` system fields and
  `emitSystemFields` adds them to each forwarded event; metric filters take
  the same criteria, `emitSystemFieldDimensions` and `applyOnTransformedLogs`,
  reading the original event unless it is set, as the API reference says. A
  destination's access policy is its resource policy, so the gate admits or
  refuses another account's `PutSubscriptionFilter` on it. The log classes
  guide's limits hold: an Essentials (formerly Infrequent Access) group,
  under either input name, takes no metric filters, subscription filters,
  transformers, Live Tail, anomaly detectors or field indexes, answers no
  `GetLogEvents` or `FilterLogEvents`, and extracts no EMF; a Delivery group
  keeps two days whatever its policy and runs no Insights queries. Read paths
  answer `ESSENTIALS` for the class from December 2026, as the guide
  announces. The vendored CloudWatch Logs model moved to the commit that adds
  `ESSENTIALS`, which also brought `RETENTION_POLICY` and `dryRun`.
- **Java regular expressions for `substituteString`.** The guide links Java SE
  17's `Pattern` page and adds Python-style `(?P<name>…)` groups, so
  `cwjCompile` parses that syntax and emits a pattern for
  `github.com/dlclark/regexp2`'s backtracking engine with every class resolved
  to explicit code point ranges: Java's ASCII `\w`, `\d`, `\s` and POSIX
  classes (Unicode under `(?U)`), `\b` on `Character.isLetterOrDigit`, its five
  line terminators for `.`, `^` and `$`, ASCII-only `(?i)` unless `(?u)`,
  scripts, Unicode 13 blocks (generated by `scripts/gen-java-unicode-blocks.go`)
  and categories, class unions and intersections, possessive quantifiers as
  atomic groups, `\Q…\E`, and groups numbered left to right whatever their
  names. A look-behind without a bounded length is refused, as `Pattern`
  refuses it.
- **Amazon CloudWatch alarm state.** `SetAlarmState` runs the new state's
  actions when the state changes, as the API reference says. A metric alarm
  keeps the set state only until its next evaluation, which returns it to its
  actual state and runs that state's actions; tests read the change from the
  history and the delivered notifications, and the Amazon ECS rollback test
  breaches its alarm with `PutMetricData` instead. A composite alarm parses
  its `AlarmRule` by the User Guide's grammar, `AT_LEAST` included, and the
  evaluator moves it to ALARM while the rule holds and OK otherwise, after
  the metric alarms it reads; a transition publishes the composite
  notification with `AlarmRule` and `TriggeringChildren` and the reason
  wording the alarm events show. A `SetAlarmState` on a composite alarm holds
  until a child's state changes or the alarm is updated; every child
  transition is recorded on its parents, so a child that changes and changes
  back between two evaluations ends the hold, where comparing snapshots of the
  children's states had missed it. An update that changes the outcome says
  "was updated and its new alarm rule evaluates to", where the simulator had
  invented a reason. No AWS document states the rule's operator precedence or
  the refusals, so they follow captures of CloudWatch published with
  ministackorg/ministack#2260, aws/aws-cdk#13953,
  hashicorp/terraform-provider-aws#19575 and
  awsdocs/aws-cloudformation-user-guide#911: NOT binds tighter than AND and
  AND tighter than OR; `PutCompositeAlarm` refuses a rule that does not parse
  (`ValidationError` "Error in AlarmRule [Unsupported token '…' at char N,
  must be: …]"), one with surrounding whitespace and one naming an alarm the
  Region does not hold, where the simulator had stored the first never to
  evaluate it and read a missing child as INSUFFICIENT_DATA; and
  `DeleteAlarms` refuses more than one composite alarm per request and any
  alarm a composite alarm references, so a child cannot go missing. A
  `DeleteAlarms` that also names an alarm the Region does not hold deletes
  the alarms it names correctly, as the API reference states, before it
  answers `ResourceNotFound`. Where the captures stop, `BUGS.md` holds the
  inference.
  Every metric and composite alarm transition also reaches the default
  event bus as a "CloudWatch Alarm State Change" event shaped like the User
  Guide's examples, and an alarm with `AlarmTagsPropagation` enabled carries
  its included or non-excluded tags, never an `aws:` key, in that event and
  in its Amazon SNS notification.
  An action naming an AWS Lambda function invokes it asynchronously with the
  User Guide's alarm payload when the function grants
  `lambda.alarms.cloudwatch.amazonaws.com` `lambda:InvokeFunction`. Log
  alarms evaluate on their scheduled query's schedule, accept
  `SetAlarmState`, and run their actions and events as metric alarms do.
  Creating, updating and deleting any alarm sends a "CloudWatch Alarm
  Configuration Change" event, an update with its previous configuration,
  and an update leaves the alarm's state unchanged as the API reference
  says, where the simulator had reset it to INSUFFICIENT_DATA. A composite
  alarm returns its `StateReasonData` and its real state timestamp over all
  three protocols, and its query-protocol describe its `StateReason`.
- **Amazon CloudWatch anomaly detection, metric math, widget images and
  Contributor Insights.** One evaluator answers `GetMetricData`, metric
  alarms on a `Metrics` array and widget graphs over all three protocols:
  arithmetic, the aggregate and rounding functions, `METRICS()` and
  `ANOMALY_DETECTION_BAND`, refusing any other function with
  `ValidationError` rather than answering an empty series. A trainer re-fits
  each anomaly detector whenever its two-week window, less its excluded time
  ranges, gains or loses a datapoint, moving it from `PENDING_TRAINING` to
  `TRAINED` (or `TRAINED_INSUFFICIENT_DATA`); a band alarm creates the model
  behind its band, as the User Guide says CloudWatch generates it, and
  compares each datapoint with the band's edges under the three range
  operators. `GetMetricWidgetImage` draws the widget's series, bands,
  horizontal annotations, title and legend into a PNG with the standard
  library and `x/image`'s bitmap font, where it had drawn an empty frame.
  Contributor Insights reads only the events a rule's log groups ingested
  while the rule was ENABLED, kept as enabled windows, so disabling a rule
  stops its report growing.
- **Amazon CloudWatch metric math, metric math anomaly detectors and widget
  options.** The evaluator implements every function the User Guide's "Math
  expressions with metrics" table lists and the operators it defines, to the
  page's own examples: comparison and logical operators, arrays of time series
  in brackets, missing values counting as 0 between two series, `IF` with the
  tables' exact drop-or-zero rules, `FILL` with a number, a series, `REPEAT`
  or `LINEAR`, `SORT`, `SLICE`, `FIRST`, `LAST`, `RATE`, `DIFF`,
  `RUNNING_SUM`, the calendar functions, `PERIOD`, `TIME_SERIES`, `SEARCH`
  with the search syntax page's tokenization and Boolean operators,
  `INSIGHT_RULE_METRIC` over a Contributor Insights report, and `LAMBDA`,
  which invokes a function that grants the data source principal with the
  documented `GetMetricData` event, holds it to 10 seconds (4.5 for an alarm)
  and 6 MB, discards off-grid datapoints and carries its `StatusCode` and
  `Messages` into the result. An expression that starts with `SELECT` is a
  Metrics Insights query with `SCHEMA`, `WHERE`, `GROUP BY`, `ORDER BY` and
  `LIMIT`. `ANOMALY_DETECTION_BAND` answers its lower edge first, as
  `LAST(ANOMALY_DETECTION_BAND(m1))` being the upper bound requires, where the
  simulator had answered the upper first. `PutAnomalyDetector` accepts a
  `MetricMathAnomalyDetector`, validated against the guide's list of what
  anomaly detection on metric math does not support, returns an
  `AnomalyDetectorId`, and `DescribeAnomalyDetectors` and
  `DeleteAnomalyDetector` take ids, types, dimensions and pages; a band alarm
  on an expression generates the metric math model. `AdaptationSpeed`,
  `OutlierFilteringStrength` and `PeriodicSpikes` shape the model in the
  direction the API Reference describes each. `GetMetricWidgetImage` draws
  vertical annotations, a right y-axis with its own scale and caption,
  stacked graphs, the pie view and, without `liveData`, only periods that
  ended a minute ago, and translucent fills blend rather than tint, as
  premultiplied colours had made them. `SERVICE_QUOTA` answers the applied
  value of the quota whose usage metric its argument is, and
  `DB_PERF_INSIGHTS` reads Performance Insights at the periods and data point
  counts the metric math table states. Metrics Insights `tag.` filters wait
  on Observability Admin and AWS Resource Explorer (BUG-3990); the details no
  source states stay in BUG-3951.
- **Amazon CloudWatch refusals and records from public captures.** Where no
  AWS document states a detail, a verbatim public record of CloudWatch's
  answer to a real client counts as a capture, vendored by
  `scripts/fetch-cloudwatch-captures.sh`: LocalStack's AWS-validated
  CloudWatch snapshot file, pinned at its commit, and Grafana community posts,
  served as Markdown by Discourse and pinned at their SHA-256 like an AWS
  documentation page. `GetMetricData` names the expression a refusal arose in
  as "Error in expression 'e1': …", once, however deep the expression that
  failed; an unknown id answers "ID 't5xx' not found"; a scalar result "The
  return value of the expression must be TimeSeries or Array[TimeSeries]"; a
  function given operands it does not take "Unsupported operand type(s) for
  PERIOD: '[Array[TimeSeries]]'", naming each operand Scalar, TimeSeries,
  Array[TimeSeries] or, for an array literal holding numbers, its element
  types; and a Metrics Insights query with another function "Invalid syntax.
  'ANOMALY_DETECTION_BAND' is not a valid aggregate function". `PERIOD` reads
  the period of any single time series. `DescribeAnomalyDetectors` leaves
  out `MetricCharacteristics` for a detector created without it, as the
  snapshot records, where the simulator had answered an empty structure.
- **`GetMetricData` paging and dynamic labels.** All three protocols return
  at most `MaxDatapoints` points, 100,800 by default, in `ScanBy` order across
  the results in request order, mark a result with points left
  `PartialData`, and page by a `NextToken` bound to the request it pages,
  which a different request refuses with `InvalidNextToken`. A request that
  performs a math expression gets no `NextToken`, as `MetricDataResult`
  states. A label expands the dynamic values the "Use dynamic labels" page
  lists over the whole series, at most six of them and `${LABEL}` once,
  with `LabelOptions.Timezone` moving the times; no page states how a value
  is written, so a number is written in its shortest form, a time as
  `2006-01-02 15:04:05 -0700` and a relative time in days, hours, minutes and
  seconds. `metricsKey` sorts a metric's dimensions, as CloudWatch treats the
  set as unordered.
- **AWS usage metrics and Service Quotas.** CloudWatch counts each signed
  call to a service the "AWS API usage metrics" table lists in `AWS/Usage`
  `CallCount` with that table's `Service` value; CloudWatch and Amazon ECR
  count only the operations their own pages list, Amazon ECR without a
  `Class` dimension, and CloudWatch Logs also counts `CallCount`,
  `ErrorCount` and `ThrottleCount` in `AWS/Logs`. The hook sits where
  CloudTrail records a call, before the data-event filter. `ResourceCount`
  follows each usage page: running On-Demand vCPUs by the Amazon EC2 classes
  and the Fargate class, Amazon ECR's repositories and images per repository
  under `Type` `RESOURCE`, and Firehose streams, published at each page's
  cadence and at once when a call to the service changes a count. The quota
  catalog is generated from 36 vendored General Reference pages and the
  Amazon EC2 instance type quota page by `scripts/gen-aws-service-quotas.go`:
  a row counts only when its Adjustable cell links the Service Quotas
  console, the one place a page names a quota code, so non-adjustable quotas
  stay out, and the name of a service is its page section's heading. A quota
  names a usage metric where a usage page ties the two, and a request-rate
  quota names its operation's `CallCount`. No source states when AWS approves
  an increase, so Service Quotas approves every request it accepts and
  applies the value; `CreateSupportCase` therefore always finds the request
  past `PENDING`. A template needs an organization with all features, the
  management account and trusted access, holds ten requests, and requests
  its increases for every account the organization then creates. Automatic
  Management keeps its configuration and accepts only `NotifyOnly`, as the
  model says. A utilization report measures the last hour of each usage
  metric against the applied value, per second for a rate quota. AWS
  Lambda's concurrency limit, Amazon RDS's DB instance quota and
  `DescribeAccountAttributes` maxima, Amazon VPC's security group checks and
  IAM's `GetAccountSummary` quotas read the applied value, which moved Read
  replicas per primary to the page's 15 and Managed policies per role to 20.
- **Amazon RDS Performance Insights.** `EnablePerformanceInsights`,
  `PerformanceInsightsRetentionPeriod` (7, a multiple of 31 up to 713, or
  731), `PerformanceInsightsKMSKeyId` (the `aws/rds` key by default) and
  `DatabaseInsightsMode` take effect at once on create and modify. Every
  second the simulator samples each enabled instance's running engine:
  `pg_stat_activity` on PostgreSQL, with `Type:Event` wait names and CPU for
  a session waiting on nothing; the Performance Schema's current statements
  and waits on MySQL, whose consumers Performance Insights turns on; and,
  where the Performance Schema is off, the process list every five seconds,
  as the User Guide's Performance Schema page describes. A statement's
  digest replaces literals with `?` unless the engine gives one, and IDs are
  hashes, with `pi-` IDs where the engine has none. Counters come once a
  minute from the engine's statistics and the host's `/proc`, rates from
  two readings. Load samples also go to `AWS/RDS` `DBLoad`, `DBLoadCPU` and
  `DBLoadNonCPU`. Samples older than the retention go hourly. An analysis
  report compares its window's load with the equally long period before it:
  a higher load is a `HighDBLoad` insight supported by the `DominatingSQLs`
  that carried it, with the recommendation text the model's example uses;
  no source states the thresholds, so severity is high from ten times the
  baseline and medium from twice. `AdditionalMetrics` SQL statistics and the
  `db.blocking_*` groups are not collected. The SDK and the CLI speak
  rpc-v2-cbor, which `awsCBORBridge` serves from the AWS JSON 1.1 handlers
  with shapes `gen-cloudwatch-cbor-shapes.go` now generates per model.
- **Amazon CloudWatch Logs anomaly detection, scheduled queries and
  imports.** A log anomaly detector moves INITIALIZING, TRAINING (two weeks of
  its group's events), ANALYZING on a one-second sweep, then analyzes once per
  its own `evaluationFrequency` the events ingested since its last run: a new
  pattern, a surge in a known pattern's count and a new value of a discrete
  dynamic token become anomalies, visible for `anomalyVisibilityTime` days
  (21 by default, as the guide says) and counted in the `AWS/Logs`
  `AnomalyCount` metric; `UpdateAnomaly` suppresses an anomaly or a pattern,
  LIMITED or INFINITE, or ends the suppression. A scheduled query fires on its
  cron expression through `sim/cron`, assumes its execution role as
  `logs.amazonaws.com`, delivers to Amazon S3 and a lookup table through
  their delivery roles, sends "Scheduled Query Completed" to the default
  event bus and records each run for `GetScheduledQueryHistory`, where the
  history had been empty. `CreateImportTask` checks that the event data store
  is ENABLED and that the role trusts `cloudtrail.amazonaws.com`, then imports
  the store's events in background batches, where the task had settled
  COMPLETED having read nothing.
- **Amazon CloudWatch Logs data protection, field indexes, metric
  extraction and ingestion limits.** A data protection policy, account-level
  or a log group's own, is validated as the data protection guide defines it
  (two statements, Audit with a `FindingsDestination` and Deidentify with an
  empty `MaskConfig`, matching `DataIdentifier` arrays, at most ten custom
  identifiers of the guide's character sets, 30,720 characters) and takes
  effect at ingestion in every class but Delivery: the two policies are
  cumulative, each match becomes asterisks, and the event keeps its
  original beside the masked text, so every egress (reads, Insights, metric
  filters, subscriptions, Live Tail) sees masked data and `unmask` on
  `GetLogEvents`, `FilterLogEvents`, `GetLogRecord`, `GetLogObject` and
  Insights' `unmask(@message)` shows the original to a caller holding
  `logs:Unmask` on the group. The 98 managed identifiers the guide's type
  pages list match their published formats, checksums (Luhn, IBAN, DEA, NPI,
  NHS, CPF, CNPJ, DNI) and keywords within 30 characters, with the spacing
  variants the guide allows; findings reports go to a CloudWatch Logs group,
  an S3 bucket and a Firehose stream as `delivery.logs.amazonaws.com`, after
  the put grants it as the caller (the `AWSLogDeliveryWrite20150319`
  resource policy, the bucket policy's two statements, the
  `LogDeliveryEnabled` tag), and `LogEventsWithFindings` counts the events.
  Field index policies are validated (twenty fields, `Fields` and `FieldsV2`
  disjoint, `@@` for custom `@` fields), keyed by group name and reported
  with the group's ARN; a group's own policy overrides the account-level
  policies that select groups, events are indexed at ingestion for 30 days
  with the default fields, `DescribeFieldIndexes` reports DEFAULT, CUSTOM and
  INACTIVE indexes, and Insights' `filterIndex` reads only indexed events
  and reports the skipped ones in `estimatedRecordsSkipped`. A metric
  extraction policy's document and selection limits (one unscoped or five
  scoped, one `NOT IN`, no overlap) are enforced, and a selected group's EMF
  events create no metrics and count in `EMFDisabledErrors`. `PutLogEvents`
  refuses a batch over 10,000 events or 1,048,576 bytes, an event over
  1,048,576 bytes (both counting 26 bytes per event), an unordered batch and
  one spanning over 24 hours, and rejects too-old, expired and too-new events
  in `rejectedLogEventsInfo`. Amazon Kinesis Data Streams holds a record to
  the stream's maximum record size and `PutRecords` to 500 records and
  10 MiB; Amazon Data Firehose's `PutRecordBatch` refuses a batch over 500
  records, 1,000 KiB a record or 4 MiB as a whole; AWS Lambda refuses a
  synchronous request over 6 MB, an asynchronous one over 1 MB and an
  `InvokeAsync` one over 256 KB with `RequestTooLargeException`, and turns a
  synchronous response over 6 MB into `Function.ResponseSizeTooLarge`.
- **CloudWatch Logs resource policies and data sources.** The account's
  CloudWatch Logs resource policies guard every log group and log stream:
  the IAM gate reads them for any such ARN, through an index keyed on the
  store's generation, and resolves a log-stream ARN to its group, so an AWS
  service writing as its own principal (an Amazon EventBridge CloudWatch Logs
  target, data protection findings as `delivery.logs.amazonaws.com`) is
  refused unless a policy grants it, as the EventBridge user guide requires.
  Each ingested event carries a data source: the name and type its log
  group's `cw:datasource:name` and `cw:datasource:type` tags give, with
  format `Custom`, else `Unknown` with format `Default`, as the data source
  discovery guide defines them. Insights reads them as `@data_source_name`,
  `@data_source_type` and `@data_format`; ingestion records each group's
  schema per data source, which answers `GetLogFields` and
  `ListAggregateLogGroupSummaries`; and an account-level field index policy
  selecting a data source indexes that source's events alongside the
  group's own policy.
- **Test fidelity: Amazon SNS, AWS Systems Manager, Amazon RDS.** Amazon SNS
  confirms an HTTP or email subscription with an opaque random token that only
  the confirmation message carries, where it had been the subscription ARN
  without its colons; the confirmation tests read it from a real endpoint.
  `PutParameter` records each version in the parameter's history as it writes
  it, and a deleted parameter drops its history, where the history had been
  reconciled on read and lost a version overwritten between two reads. The
  RDS snapshot restore test dials the restored endpoint whatever its host
  name, instead of branching on the simulator's.
- **Amazon SNS.** A new topic carries the owner-only `__default_policy_ID`
  policy, and a topic's `DisplayName` defaults to empty, not to its name.
- **Cloud Run image export and Firestore REST listen.** `exportImage` copies
  the image the revision, execution or service runs — from the simulator's
  Artifact Registry or over the Registry v2 API — into the Artifact Registry
  repository `destinationRepo` names, and `exportStatus` reports the exported
  digest or the failure. Firestore's REST `documents:listen` runs the gRPC
  watch for the one request its body carries and streams each ListenResponse
  as an element of a JSON array, so a client reads the target's documents,
  CURRENT, and each later change while the exchange stays open.
- **Google Cloud hosts.** Eventarc and Cloud Build both publish
  `/v1/projects/{p}/locations/{l}/triggers`, and the Host tells them apart;
  harnesses reach each through its own host with an HTTP proxy that delivers
  to the simulator. `bq` builds its client from BigQuery's Discovery document
  and tunnels any proxy, so a bare address serves `v2` as BigQuery's
  (BUG-3337). The gRPC door listens on the HTTP port plus two so the three
  simulators' defaults coexist.
- **gcloud.** The harness pins a release new enough to carry every command
  group the suite drives; an older pin lacked `run worker-pools` and failed on
  the client rather than the simulator. gcloud's worker-pool commands speak
  Cloud Run v2 over gRPC, which the simulator does not serve (BUG-3341), so the
  CLI suite deploys pools over REST.
- **Cloud Logging tails.** A tail streams only what is ingested after Cloud
  Logging reads its request, so tests open it with `openReadyTail`, which
  rewrites a marker until the tail streams it. Cloud Logging's own
  configuration calls write audit entries, so tests that read a whole bucket
  set those aside.
- **BigQuery.** Queries run in an in-memory SQLite copy of the tables they
  name, with GoogleSQL rewritten onto SQLite and functions registered on the
  connection; a cgo-based GoogleSQL engine would break the pure-Go build
  (BUG-3477 holds the untranslated constructs). A SELECT item takes its type
  from what it computes, so a comparison is BOOL and an alias naming a source
  column no longer borrows its type.
- **Azure Event Hubs.** `TestEventHubsSDK_StartPositions` runs alone: it
  learns that its Latest receiver attached from azcore's process-wide log
  listener, whose link line names no event hub, so another test's link once
  read as its own.
- **Azure Cosmos DB emulator.** It needs most of a two-core runner for minutes,
  so it starts once from `TestMain`, its two oracle tests run serially before
  the parallel phase in a shard of their own, and `TestMain` removes it
  explicitly because `os.Exit` skips deferred removal.
- **Azure networking reads.** A load balancer keeps the outbound rules its PUT
  carries, lists and reads them as children, and the instance metadata
  service reports their frontends to each backend. A virtual network's
  usages count each subnet's held addresses against the addresses Azure
  leaves to tenants, and `CheckIPAddressAvailability` answers a taken or
  platform-reserved address with the next free ones, from every subnet when
  the candidate lies outside them, which `az network vnet
  list-available-ips` relies on.
  A network interface's effective route table is its subnet's, as
  `virtual-networks-udr-overview` lays it out: a route per address range,
  Azure's None routes for the reserved ranges the address space does not
  cover, a route per peered range, the Internet default, and the route
  table's user routes, which turn a default route with the same prefix
  Invalid. Network Watcher's next hop picks from the same table by longest
  prefix and names "System Route" for a system route's table, as the
  specification says. Its effective security groups are the interface's and
  the subnet's, each with its association and its rules in priority order.
- **Network Watcher packet capture.** A capture runs where the Network
  Watcher agent extension would: once the machine has
  `NetworkWatcherAgentLinux`, a session places pcapagent in the machine's
  network namespace, where an `AF_PACKET` socket reads every frame crossing
  its interfaces into a libpcap file, through the 5-tuple filters (an entry, a
  range or a `;` list, matched from the machine's side), the per-packet
  truncation and the session's byte and time limits, with the defaults the
  specification declares. The create answers only once the agent's socket
  receives, so traffic the caller sends next is captured. When the session
  stops — on request, at its size, or at its time limit with `TimeExceeded`,
  as `network-watcher-packet-capture-manage` reports it — Network Watcher
  moves the file to `network-watcher-logs/subscriptions/…/packetcapture_{time}.cap`
  in the storage account with an account SAS the account's key signs, and to
  the machine's `/var/captures` path; a failed move reports `StorageFailed` or
  `LocalFileFailed`. Deleting the resource leaves the file. The capture had
  refused every machine with `PacketCaptureTargetNotReady` before.
- **Container Apps system log events.** A revision writes the messages
  `app-containerapps-logging` lists, with its Source and its `Info` or
  `Error` Type, as each step happens: `Creating a new revision`, `Successfully
  mounted volume` for each template volume, `Successfully provisioned
  revision` or `Error provisioning revision … ErrorCode` (`ContainerCrashing`
  for a replica whose container exited, `Timeout` for one never ready, and
  `ErrImagePull` for one whose container never ran), `Setting a traffic
  weight` for the revisions that take traffic, and `Deactivating old
  revisions since 'ActiveRevisionsMode=Single'`. A job execution had logged
  "Container started" when the execution record was written, before any
  container ran; each replica's container now reports its start once it
  runs, and tests wait for that row instead of reading the table at once.
- **Azure Cosmos DB containers own their documents.** A document read,
  write, query or patch against a container that does not exist answers 404
  `Owner resource does not exist`, as reading the container does; the data
  plane had stored documents under any database and container a path named.
  A `SELECT VALUE` query returns bare values (`[2]` for `SELECT VALUE
  COUNT(1)`); it had wrapped each in `{"$1": …}`, which the raw-HTTP query
  test asserted and `azcosmos` exposed once the test drove it.
- **Azure Storage data actions offer choices.** Where
  `storage-authorize-with-entra-id` names alternatives, a Microsoft Entra
  caller holding either is authorized: Put Blob, Put Blob from URL and Copy
  Blob create a blob with `blobs/add/action` but replace one only with
  `blobs/write`; Snapshot Blob and Append Block take either; Put Message takes
  `messages/add/action` or `messages/write`; Get Messages takes
  `process/action` or `delete` and `read` together; Delete Message takes
  `process/action` or `delete`; Insert Entity takes `entities/write` or
  `add/action`, Update and Merge Entity `write` or `update/action`, and the
  insert-or-replace forms `write` or `add/action` with `update/action`. Set
  Queue Service Properties needs `queueServices/read`, as the page lists it.
- **Azure suites wait on events.** The Cosmos DB TTL test reads the item
  until the service answers 404, the queue test waits out the visibility
  instant the dequeue reported, the cross-job DNS test drives
  `armappcontainers` and reads the lookup from the environment's console
  logs rather than execing into containers found by Docker labels, and the
  Cosmos DB query, upsert and patch tests drive `azcosmos`.
- **App Service catalogs and plan actions.** `geoRegions` lists the
  subscription's regions by display name, which `az appservice
  list-locations` matches against, and none for Xenon workers or custom-mode
  plans, which no region here runs. `restartSites` restarts every app and
  slot on the plan, which each site's restart detector then reports; a soft
  restart restarts nothing, since every configuration change applies as it is
  made. `MigrateMySql` and `MigrateStorage` had recorded migrations that moved
  nothing; they answer a declared 501.
- **App Service and Blob reads.** A site's `authsettings` and
  `authsettingsV2` lists answer what PUT stored, as the slot lists did, and
  the v1 settings carry the `configVersion` App Service fills in — `v2` once
  the site holds a v2 configuration, `v1` otherwise — which
  terraform-provider-azurerm requires before it reads `auth_settings` back;
  a setting PUT sends as an empty string reads back as null. A
  path-style Blob request may name an account `internal`; no surface claims
  the segment.
- **Log Analytics soft delete.** Deleting a workspace keeps it, its data, keys
  and tables for 14 days, as `log-analytics-delete-workspace` describes:
  `deletedWorkspaces` lists it, the retention sweep leaves its rows alone,
  and a PUT with its name, group and region recovers it with its customer ID.
  `force=true`, or the end of the 14 days, deletes it for good and releases
  the name. The group-scoped `deletedWorkspaces` route had been registered
  under `resourcegroups`, which the path rewrite never leaves, so it had
  answered 404.
- **Service Bus auto-forwarding.** A queue or subscription with `forwardTo`
  hands each message it receives to the queue or topic it names, and one with
  `forwardDeadLetteredMessagesTo` hands on its dead letters, as
  `service-bus-auto-forwarding` describes: the destination must exist when
  the source is created, a session-enabled entity cannot forward, the source
  accepts no receiver, and a message past four hops, bound for a missing or
  disabled destination, or without the session ID a session-enabled
  destination needs, is dead-lettered on the source.
- **Azure Container Registry webhooks, import and usage.** A push or manifest
  delete that a webhook's actions, scope and status select reaches its
  service URI as `container-registry-webhook-reference` lays out the event,
  with the request's host, method and user agent, which `sim.OCIRegistry`'s
  manifest hooks now carry; ping sends a ping event, and `listEvents`
  returns each exchange, newest first, with Authorization masked.
  `importImage` copies the source image, every manifest an index lists (at
  most 50) and its blobs byte for byte: from the simulator's own stores for
  a registry it serves, otherwise over the Registry v2 API through
  `sim.PullOCIImage`, which answers the bearer challenge with the given
  credentials. `listUsages` counts the stored bytes and the webhooks against
  the SKU's included storage and webhook count from `container-registry-skus`,
  and a webhook past that count is refused. terraform-provider-azurerm 5.13
  addresses webhooks as `webHooks`; the path normalizer folds that segment
  under a registry to the specification's `webhooks`.
- **Azure Cosmos DB metrics.** Every data-plane request leaves a sample with
  its container, status and charge, and every write a snapshot of its
  container's documents, kept 60 days. `Total Requests` and `Total Request
  Units` sum the samples in each grain, `Document Count`, `Data Usage` and
  `Index Usage` carry a container's last snapshot forward, `Service
  Availability` is the share of requests not answered 5xx, and the usages
  count what the containers hold now. A container's one partition keeps a
  stable partition ID.
- **Logic Apps run details.** The engine records a repetition of every action
  inside a For each loop per iteration, a scope repetition of the loop per
  iteration, and the request and response of each Http action, on the action
  or on its repetition; the run stores them, and the Microsoft.Logic and App
  Service workflow routes read them back. `items('loop')` names a loop's
  current item, which nested loops need.
- **PostgreSQL long-term backup.** `startLtrBackup` refuses a SAS URI that
  names no single container or carries no signature, and once the volume is
  captured writes it, as a tar archive `sim.ArchiveVolume` reads through a
  container that never starts, to a block blob in each container through the
  Blob service with that SAS; a refused write fails the backup.
- **Azure Storage endpoints.** The Files, Queue and Table data planes answer
  only at an account's own `<account>.<service>.` host; the `/file/`,
  `/queue/` and `/table/` path prefixes, which no Azure endpoint serves, are
  gone, and the Blob service keeps the IP-style `/<account>/` form the SDKs
  use for an endpoint addressed by IP. The CLI suite advertises
  `<account>.<service>.core.cli-shim.localhost`, the shape the CLI's storage
  SDK reads an account name from, and reaches it through `HTTP_PROXY`.
- **AWS Organizations.** `CreateGovCloudAccount` creates its commercial
  account through the same path as `CreateAccount`, with FullAWSAccess
  attached and the access role the request names, and `PutResourcePolicy`
  refuses a delegation policy with `NotAction` or `NotResource`, which AWS
  stopped accepting on June 30, 2026.
- **Amazon S3 ListBuckets.** A request that names `max-buckets`, `prefix`,
  `bucket-region` or `continuation-token` is paginated, as the model states:
  it pages at `max-buckets` (10,000 by default), sorted by name, with an
  opaque continuation token, and each bucket carries `BucketRegion`; an
  unpaginated request names no Region.
- **IAM policy documents** are URL-encoded RFC 3986-style, every byte but the
  unreserved characters as `%XX`, so the AWS CLI decodes a space as a space,
  not `+`.
- **Azure Compute images.** ComputeRP's `virtualMachineImage.json` and
  `image.json` are vendored, so the conformance probe checks the marketplace
  catalog and `Microsoft.Compute/images` routes instead of an allowlist; the
  edge-zone catalog operations declare a 501, since no Extended Zone runs.
  The 2024-07-01 documents are vendored beside them, and a machine image
  version carries `imageDeprecationStatus` from api-version 2022-11-01, the
  first that declares it.
- **AWS CLI decode-authorization-message test.** The encoded message is
  base64url, so one run in 64 it began with `-`, which the CLI's argument
  parser read as an option; the test passes it as `--encoded-message=…`.
- **Volume helper platform.** The disk copy helper and `sim`'s volume
  snapshot and archive helper ran the Alpine image as `linux/amd64` on every
  engine; they read the platform off the image the engine pulled, so an arm64
  engine runs them natively.
- **Azure managed disks.** DiskRP's `disk.json` (2023-04-02, the version
  `az disk` speaks) is vendored and `Microsoft.Compute/disks` served against
  it: Empty and Copy creates, grow-only resizes, `diskState` derived from the
  holding machine's power state (Unattached, Attached, Reserved), and a 409
  `OperationNotAllowed` for deleting a held disk. A disk's contents are an
  engine volume of its own. A machine's workload mounts a disk bay volume at
  `/dev/disk/azure/scsi1`, and an attached disk is the bay's `lun<N>`
  directory: attaching copies the disk in, detaching copies it back out, so a
  running guest sees disks come and go without a reboot and what it wrote
  follows the disk. `storageProfile.dataDisks` (Attach, Empty, Copy) and
  `attachDetachDataDisks` share one plan, so both paths validate LUNs and the
  size's data disk count alike. `az vm disk attach` and `az vm update` re-send
  the machine without `imageReference`, so a machine PUT keeps the
  creation-only `imageReference` and `osProfile` it was created with. DiskRP
  answers a write 202 and az reads the result from the Location monitor URL
  (final-state-via location), so a disk operation's result is the disk. A
  simulator without a state directory sweeps only its own run's machines at
  shutdown: the engine lists every simulator's, and one CLI test's shutdown
  had removed a concurrent test's running machine.
- **Azure Compute Gallery.** GalleryRP's `gallery.json` (2023-07-03, the
  version terraform-provider-azurerm's image versions speak) is vendored and
  galleries, image definitions and image versions served against it, with the
  creation-only members of a definition (`osType`, `osState`,
  `hyperVGeneration`, `architecture`, `identifier`) and a version's source
  refused as changes. A version's OS disk is an OCI image recorded in the same
  `azureImageBackings` table a managed image uses, so `imageReference.id`
  resolves a version as it resolves a managed image: captured from a machine
  through `machine.Manager.Capture` in a background operation (generalized for
  a Generalized definition, never generalized for a Specialized one), or copied
  from a managed image, another version or a captured VHD blob. The image
  definition's id resolves to the highest version not excluded from latest in
  the machine's region, as the Compute Gallery documentation directs, and a
  machine from a Specialized version refuses an `osProfile`. `az sig ... update`
  reads the version and PUTs it back without `storageProfile.source`, which
  Azure reads as no change, so only a source the write names counts as
  changed. Gallery applications, sharing, community galleries, soft delete,
  data disk images and disk or snapshot sources answer a declared 501.
  Managed images and the three gallery types are tracked resources, so a
  resource group's list, tags and delete reach them.
- **Azure Cosmos DB autoscale migration.** Migrating manual throughput to
  autoscale sets the maximum the autoscale FAQ states: the largest of 1000,
  the manual throughput, a tenth of the highest throughput the resource ever
  had and ten times its storage in GB, rounded to the nearest 1000. The
  simulator records each resource's peak throughput for that rule.
- **Scoped data directories.** With no data directory set,
  `sim.ScopedDataDir` gives each process its own temporary directory, which
  the last of the process's servers to stop removes, so two simulators, or
  two runs of one test, never share App Service site homes.
- **Cloud Logging sinks** honour `customWriterIdentity`, admitted only for a
  sink routing to a log bucket in another project, keep
  `outputVersionFormat`, and carry `createTime` and `updateTime`.
- **Cloud KMS import jobs** expire three days after creation, and a key ring
  that still holds an unexpired import job refuses deletion.
- **Cloud KMS automatic rotation and import-only keys.** At an
  `ENCRYPT_DECRYPT` key's `nextRotationTime`, a `sim/deadline` queue creates
  a version, makes it primary and advances `nextRotationTime` by
  `rotationPeriod`, clearing it when the key has no period. A restarted
  simulator re-arms from the keys it holds. Creates and updates hold the
  rotation fields to the CryptoKey schema's rules: a period of 24 to 876,000
  hours, `nextRotationTime` set whenever the period is, and neither on a key
  of any other purpose. `importOnly` is stored and immutable, and an
  import-only key takes no initial version, no generated version and no
  rotation schedule.
- **Compute Engine firewall policies.** Network firewall policies clone
  another policy's rules with `cloneRules`. Organization firewall policies
  take a numeric `name`, require `shortName` (gcloud's `displayName` stands
  in), record `parent`, and run their operations under
  `locations/global/operations` with an `org-` name and the policy's id as
  `targetId`, which the Terraform provider and gcloud's poller read.
- **Compute Engine IAM verbs.** `getIamPolicy`, `setIamPolicy` and
  `testIamPermissions` on every Compute Engine collection first serve the
  collection's own get method for the resource they name, and a resource
  never created receives that method's 404, so no policy lands on an absent
  resource. A unit test sends every mounted verb to an absent resource and
  expects the structured 404; the SDK suites create each resource before its
  policy verb, a gcloud test binds a policy on an image it created and is
  refused one on an image it never created, and a licence code's policy
  belongs to a code a licence in the project was issued.
- **Compute Engine instance identity.** An instance inserted without a
  service account has no identity on the metadata server, and identity tokens
  name the account by its IAM `uniqueId` in `sub` and `azp`.
- **Cloud Run** refuses a CPU limit outside the values `cloudrun-cpu.md.gz`
  lists, and its invoke check gives binding conditions `request.host` and
  `request.path`.
- **Cloud SQL `databases.list`** reads a running instance's engine catalog,
  so databases `executeSql` or an import created or dropped show as they are.
- **Service Usage.** Enabling `cloudapis.googleapis.com`, as
  `gcloud projects create` does, enables the default services
  `service-usage-enabled-service.md.gz` lists. Workforce pools default
  `sessionDuration` to `3600s`, and Cloud Scheduler's enums read through the
  shared `protoEnum` tables.
- **The gcloud CLI suite** clears an ambient `CLOUDSDK_AUTH_ACCESS_TOKEN` and
  `CLOUDSDK_PROXY_*`, which made gcloud bypass the activated account.
- **Firestore REST `listen`** is a server-streaming method to the spec
  validator, which reads its JSON array element by element.
- **Azure Private DNS.** Auto-registration is a reconcile over links and
  machines run after every relevant write, not a hook per event, and never
  replaces a record set someone created.
- **Container Apps.** A CLI test waits for a template change to provision
  before splitting traffic with `latest`, which resolves to the latest ready
  revision; splitting at once landed on the earlier revision on a slow runner.
  HTTP ingress that names no target port scans the replica's TCP ports, as
  Container Apps documents, and targets the one that accepts; none or several
  set no target. Containers receive the platform's own variables
  (`CONTAINER_APP_NAME`, `CONTAINER_APP_REVISION`, `CONTAINER_APP_PORT` and
  the rest, and `CONTAINER_APP_JOB_NAME` and `CONTAINER_APP_JOB_EXECUTION_NAME`
  in a job) rather than a `PORT` of 8080, and the job execution `exec` route,
  which no `Microsoft.App` API defines, is gone.
- **Lint.** From golangci-lint v2.15.0 errcheck counts a receive from an error
  channel that drops the value; proxies signal completion on a channel of
  their own instead.
- **The mux overlap scanner** once treated `{$}` as a wildcard; it anchors a
  pattern at its end and shadows nothing.
- **The test-network range gate** counts a function as placing when it sends
  the REST body keys (`vnetConfiguration`, `virtualNetworkSubnetId`) as well
  as the SDK fields; a raw-request test was invisible to it and took a range
  another test held.
- **Cloud Storage errors.** Every JSON API route answered the JSON API's
  own envelope, `{"error":{"code","message","errors":[{"domain","reason",
  "message"}]}}` with no `status` and no `details`, and took each reason from
  the vendored `storage-json-status-codes.md.gz`: `invalid`, `required`,
  `notFound`, `conflict`, `forbidden`, `conditionNotMet` and the rest by HTTP
  status. A request without a credential answered `required`/`Login Required`
  located at the `Authorization` header and one with a bad credential
  `authError`; the XML API answered `AuthenticationRequired` and
  `InvalidAuthentication` from `storage-xml-status-codes.md.gz`.
- **Cloud Storage object ACLs at creation.** An object took its ACL when it
  was written, as `storage-access-control-lists.md.gz` describes: the
  `predefinedAcl` or `destinationPredefinedAcl` the write named, else the
  `acl` its resource carried, else the bucket's default object ACL, and in
  every case its uploader, named in the object's `owner`, held `OWNER`. An
  overwrite was a new object with a new ACL and a new owner; a retired
  generation carried its ACL into the soft-deleted entry, which restore's
  `copySourceAcl` brought back. `objects.patch` took `predefinedAcl` too,
  which Terraform's `google_storage_object_acl` sends.
- **Cloud Dataflow reports only what ran.** No worker runs a job's steps, so
  `getMetrics` answered no metric updates, `messages.list` no messages,
  `getExecutionDetails` no stages, a stage's details and the debug methods
  `NOT_FOUND`; the fixed `ElementCount` of 0, the "Worker pool started."
  message, stage `s1` and `worker-0` went. `templates.launch` and
  `flexTemplates.launch` refused a launch without the job name Discovery marks
  required instead of naming the job themselves, and the CLI suite launched its
  job with `gcloud dataflow jobs run`.
- **Firestore timestamps over REST.** A REST write stored each
  `timestampValue`, nested ones included, in UTC rounded down to the
  microsecond, as the Value schema states, and refused one that is no RFC 3339
  time; equality and ordering compared timestamps as instants, so
  `03:04:05.123456Z` and `04:04:05.1234560+01:00` matched, and change streams
  stamped their times to the microsecond.
- **Firestore pipeline operations.** `executePipeline` over REST and gRPC ran
  the pipeline it was given against the stored documents. The stages
  (`collection`, `collection_group`, `database`, `documents`, `literals`,
  `where`, `select`, `add_fields`, `remove_fields`, `sort`, `limit`, `offset`,
  `distinct`, `aggregate`, `replace_with`, `union`, `unnest`, `sample`, `let`,
  `find_nearest`, and `subcollection` inside `array(...)`/`scalar(...)`) and
  the comparison, logical, arithmetic, string, array, map, reference, vector,
  timestamp, type and aggregate functions followed the vendored
  `firestore-pipeline-*.md.gz` pages; values ordered as `firestore-data-types.md.gz`
  states, and the wire form came from the Go client's `pipeline_stage.go`.
  A row carried the document's `__name__`, `__create_time__` and
  `__update_time__` as fields, so a `select(...)` that left them out answered
  a result with no name, as the API describes. `FSValue` held strings and
  bytes as pointers, which kept an empty string a string instead of letting
  `omitempty` turn it into a missing value.
- **Cloud Resource Manager purge.** A project shut down 30 days earlier was
  deleted for good by a background purger that woke when a project was
  deleted or restored and when the next recovery window closed, as
  `resource-manager-delete-restore-projects.md.gz` states. Its ID was
  tombstoned, so `projects.create` refused to reuse it as it refuses an ID in
  use (`resource-manager-creating-managing-projects.md.gz`), and a purged
  default project was not recreated at start.
- **AWS Systems Manager maintenance windows.** A window runs on its
  `Schedule`: the simulator's ticker reads the cron (with the optional seconds
  field), rate or at() expression in `ScheduleTimezone`, moves cron runs
  `ScheduleOffset` days later, keeps runs inside `StartDate` and `EndDate`,
  counts rate intervals from `StartDate`, and skips disabled windows. Each run
  records an execution that runs the tasks in priority order, one priority in
  parallel, starts no task after the window's end minus `Cutoff`, and records
  a run that meets the previous one in progress as `SKIPPED_OVERLAPPING`. A
  task calls its service through that service's API as Systems Manager, with
  the task's service role or `AWSServiceRoleForAmazonSSM`: `RUN_COMMAND` sends
  one command per target node and waits on the command store's writes,
  cancelling at the cutoff under `CANCEL_TASK`; `LAMBDA`, `STEP_FUNCTIONS`
  and `AUTOMATION` invoke the function, start the execution or the
  Automation. Execution, task and invocation reads report what ran, where they
  had reported one SUCCESS execution derived from the window ID;
  `NextExecutionTime`, `DescribeMaintenanceWindowSchedule` and
  `DescribeMaintenanceWindowsForTarget` read the schedule and the registered
  targets, and `SendCommand` resolves `tag:` and `tag-key` targets. The tests
  schedule an at() window seconds ahead and wait for its run. Each invocation
  replaces the pseudo parameters the vendored
  `ssm-maintenance-window-pseudo-parameters.md.gz` page lists — the window,
  task, target, execution, task execution and invocation IDs, `TARGET_TYPE`,
  and for every task type but Run Command `TARGET_ID` and `RESOURCE_ID` — in
  its Run Command parameters and comment, Automation parameters, Step
  Functions input and name, and Lambda qualifier and decoded payload, and
  records the parameters it sent.
- **AWS Systems Manager Automation.** `StartAutomationExecution` had
  recorded one settled `aws:runShellScript` step with status Success, so an
  execution and an `AUTOMATION` maintenance window task reported work nothing
  did. The execution became a run of the runbook, an Automation document of
  schema version 0.3 in YAML or JSON, taken from the version the request
  named. The start types each declared parameter from the request or its
  default (a `{{ssm:name}}` default read from Parameter Store as the caller)
  and refuses an undeclared, missing or disallowed value with
  `InvalidAutomationExecutionParametersException`; a document that is no
  Automation runbook answers `AutomationDefinitionNotFoundException`. A
  background runner lays every step out Pending and runs them in order, each
  moving InProgress → Success, Failed, TimedOut or Cancelled as the work
  settles, honouring `maxAttempts`, `timeoutSeconds`, `onFailure` (`Abort`,
  `Continue`, `step:`), `onCancel`, `nextStep`, `isEnd` and `isCritical`, and
  resolving `{{ }}` references to parameters, earlier steps' outputs and the
  `global:` and `automation:` variables. Steps call services through their
  APIs, as the runbook's `assumeRole` when it names one (Automation fails the
  execution with "The defined assume role is unable to be assumed." when it
  cannot) and otherwise with the starting caller's own credential:
  `aws:executeAwsApi`, `aws:assertAwsResourceProperty` and
  `aws:waitForAwsResourceProperty` reach any served operation by its Boto3
  namespace, `aws:runCommand` goes through `SendCommand`,
  `aws:invokeLambdaFunction` through `Invoke` and `aws:executeAutomation`
  through a child execution; `aws:sleep`, `aws:branch` and `aws:pause`
  (resumed by `SendAutomationSignal`) run in the runner. Any other action
  fails its step. Outputs come from each output's JSONPath selector over the
  response, converted to its declared type. `StopAutomationExecution` cancels
  the running step through the store, Interactive mode waits for `StartStep`,
  `Targets` with `ParameterValues` and `TargetMaps` run rate-controlled child
  automations, and `StartChangeRequestExecution` runs an
  `Automation.ChangeTemplate` and then its runbooks. Executions an earlier
  process left running resume from their step. `CreateDocument` and
  `UpdateDocument` read `schemaVersion` from JSON and YAML content, where
  every document had reported 2.2, and a missing document's `InvalidDocument`
  says "Document with name … does not exist.", the words terraform-provider-aws
  matches to see a deleted `aws_ssm_document` gone. The source is the vendored Automation
  actions reference and its per-action pages (`ssm-automation-*.md.gz`).
  `aws:waitForAwsResourceProperty` carries 26 letters, which the model's
  `AutomationActionName` pattern `{3,25}` refused until upstream widened it
  to `{3,40}`; a supplement had widened it until then.
- **Amazon RDS global databases.** A DB cluster lives in the Region its
  request is signed for, as a DB instance does, so its ARN, endpoints and
  lookups name that Region. `CreateDBCluster` with `GlobalClusterIdentifier`
  joins the global database, as its primary when it has no member and
  otherwise as a read-only secondary in a Region no member uses, up to ten.
  `SwitchoverGlobalCluster` and `FailoverGlobalCluster` refuse a target that
  is no cluster or no member, or already the primary, and promote the
  secondary while the old primary becomes a secondary that the writer lists
  among its `Readers`; `RemoveFromGlobalCluster` detaches a secondary. The
  tests join a secondary from us-west-2 and switch over to it, where they had
  switched over to the cluster that already wrote.
- **AWS Step Functions events.** A standard workflow execution sends every
  status change to the default event bus as a "Step Functions Execution Status
  Change" event, as the Step Functions Developer Guide describes; express
  workflows send none. The CLI tests route their state machine's events to an
  Amazon SQS queue and long-poll it, where they had run the Python CLI's
  `describe-execution` every 100 ms.
- **AWS KMS signing key specs.** `ECC_NIST_EDWARDS25519` keys sign with
  `ED25519_SHA_512` over a RAW message and `ED25519_PH_SHA_512` over a SHA-512
  digest that KMS prehashes once more; `ML_DSA_44`, `ML_DSA_65` and
  `ML_DSA_87` keys sign with `ML_DSA_SHAKE_256` through circl, and
  `GetPublicKey` exports their SubjectPublicKeyInfo without a
  `CustomerMasterKeySpec`. `GenerateDataKeyPair` returns Ed25519 pairs and
  ML-KEM pairs whose PKCS#8 private key holds the seed. `Sign` and `Verify`
  take a DIGEST message as the digest, refusing one of the wrong length,
  where they had hashed it again.

- **Amazon VPC network ACLs.** Every VPC came with a default network ACL
  that allowed all traffic in and out ahead of the deny-all rules, IPv6 too
  when the VPC had an IPv6 block, as the vendored
  `vpc-default-network-acl.md.gz` lists, and every new subnet started
  associated with it. `ReplaceNetworkAclAssociation` refused an unknown
  association with `InvalidAssociationID.NotFound` where it had accepted a
  made-up one; `DeleteNetworkAcl` refused the default ACL and an ACL still
  associated with a subnet; deleting a subnet ended its association.
  `DescribeNetworkAcls` applied the association, entry and `owner-id`
  filters the API reference lists, which terraform-provider-aws needs to
  read one association by `association.association-id`; it had ignored
  them and answered every ACL once each VPC carried a default one.
- **Amazon EC2 security group rules and VPN tunnels.** `ReferencedGroupInfo`
  named the referenced group's owner as `UserId`; Terraform keeps the bare
  group ID because the owner is the caller's account, which the
  idempotency fixture's provider now requests from STS rather than skipping.
  `ModifyVpnTunnelCertificate` kept the tunnel's status where it had left the
  tunnel `DOWN`, and refused an outside address the connection does not have.
- **Amazon EC2 Capacity Reservations.** `RunInstances` claimed a reservation
  with matching instance type, platform, Availability Zone and tenancy that
  was active and had room, per `ec2-capacity-reservations-launch.md.gz`: an
  `open` preference (the default) took any open reservation and fell back to
  On-Demand capacity, a target took that reservation or failed with
  `ReservationCapacityExceeded`, and `capacity-reservations-only` failed
  without one. An instance held its slot until it terminated, so
  `AvailableInstanceCount` and `GetCapacityReservationUsage` counted live
  instances, and `DescribeInstances` returned the reservation and the
  launch's targeting. Tests that assert a reservation's counts make it
  targeted, because the suite's parallel launches claim open ones as AWS
  would.
- **Amazon CloudFront.** Origins carried `VpcOriginConfig` and distributions
  `ViewerMtlsConfig` and `ConnectionFunctionAssociation`, so
  `ListDistributionsByVpcOriginId`, `ListDistributionsByTrustStore` and
  `ListDistributionsByConnectionFunction` listed the distributions that
  reference the resource; the latter two resolved the identifier and refused
  an unknown one with `EntityNotFound`. Distribution tenants carried
  `Customizations`; `AssociateDistributionTenantWebACL` set a web ACL
  override that `DisassociateDistributionTenantWebACL` removed, and
  `ListDistributionTenantsByCustomization` matched the web ACL and
  certificate ARNs. `GetFunctionResult` binds no summary header, so
  `GetFunction` returns the code and ETag alone.
- **AWS CloudTrail Lake.** `StartQuery` parsed the statement and evaluated the
  SQL the vendored constraints page lists over one event data store, named by
  its ID in `FROM`: `SELECT [DISTINCT]` with aliases, `WHERE` with `AND`,
  `OR`, `NOT`, `IN`, `LIKE`, `BETWEEN`, `IS [NOT] NULL`,
  `IS [NOT] DISTINCT FROM` and the comparisons, `GROUP BY` with `COUNT`,
  `MIN`, `MAX`, `SUM` and `AVG`, `HAVING`, `ORDER BY` and `LIMIT`. Results
  keep the projection's column order, and a statement other than `SELECT`
  fails with `InvalidQueryStatementException`. Tests scope their rows with a
  dedicated access key, because the store records the whole parallel suite.
- **Amazon API Gateway and Amazon ElastiCache.** A new method setting
  override starts with the 300-second cache TTL the vendored caching guide
  gives. A Global Datastore ID takes its Region's prefix, `dsdfu` in
  US-West-1 as the API reference names.

## Continuous integration and dependencies

Jobs are held to fifteen minutes; a timeout kill reports as "cancelled", which
reads as infrastructure noise. A job starts loading its base images and
building its engine images before it compiles anything, so the loads overlap
the compile steps; the AWS SDK job once started them after, and its shard
that also runs the module unit tests ran out of budget in setup. Suites are sharded on measured cost with each
test in exactly one shard; a matrix entry with a `placement:` is a deliberate
second run. A push to `main` whose tree passed on its pull request skips the
suites, because re-running every job per merge starved the account's runners.
Lint runs one shard per simulator, because linting all three on one runner
took ten minutes on a cold cache; the job `lint (simulators)` keeps the
required check's name and passes when the three shards do.

Nothing CI builds or runs pulls from Docker Hub: Docker's official images come
from `mirror.gcr.io`, which serves them anonymously without Docker Hub's rate
limit. The ECR Public Gallery's copy failed every container test with `Data
limit exceeded` under load, and a copy in a registry the project owns would
have made every pin update a refresh; the gallery still serves what AWS itself
publishes there (Lambda base images, DynamoDB Local, CodeBuild images). Base
images are read out of the source and fetched once per run by one job,
because a cache miss in every job at once tripped per-minute throttles.
`docker load` restores no repository digest, so a digest-pinned image is saved
under the tag that spells its digest and found there.
Every Go module fetch CI makes goes through bounded, retried attempts,
because the module proxy resets streams under load: `scripts/ci-go-mod-download.sh`
warms a module directory, or a `module@version` a document installs, and the
engine builds of the sidecar and the node agent run `go mod download` in the
same retried loop before `go build`.
The Go toolchain comes from the Actions cache, keyed on the version the
module proxy lists as newest, so a slow proxy costs a job only the listing;
`install-go` logs how long the listing and a download took, because one job
once spent 3m44s in a single step that did both and the log could not say
which.
The browser jobs load their cloud's base images like the simulator jobs: the
Google Cloud console's first VM pulled `golang` and `debian` to build the
network sidecar inside the test's one-minute wait for the instance page, and
the create once outlasted it.
`install-terraform` restores the providers `terraform init` installs from the
Actions cache too, one entry per cloud, through `TF_PLUGIN_CACHE_DIR`: an
Amazon RDS suite once spent five minutes of its fifteen downloading the AWS
provider before its first request. The suites keep no lock file, so the job
sets `TF_PLUGIN_CACHE_MAY_BREAK_DEPENDENCY_LOCK_FILE` for Terraform to use a
cached provider at all.
Terraform documents that cache as unsafe for concurrent inits, and on a cold
cache two parallel Azure round trips once failed init when one linked the
azurerm provider the other was still unpacking. Every suite's `runTimed`
takes `testutil/tfplugincache`'s exclusive file lock on the cache for the
length of an init, across goroutines and processes alike.
The node agent's image build downloads Firecracker and its kernel with
twelve retries fifteen seconds apart on any error, because GitHub's release
host answered 504 past five quick retries and failed a cold build.
A cold build hung for a test's whole twelve minutes, twice. Once the build
printed each step's output, the log named the step: apt fetching from Ubuntu's
archive, which stalled every attempt on GitHub's runners. The agent and
Firecracker are static binaries, so the runtime stage moved to Alpine, whose
CDN serves the same tools (`debugfs` from `e2fsprogs-extra`, GNU `tar` for
`--numeric-owner`), in bounded attempts.
The docs jobs restore the pre-commit hook environments from the Actions
cache, keyed on `.pre-commit-config.yaml`: building shellcheck-py's
downloads shellcheck from GitHub releases, which answered 504 and failed the
maintaining guide.
The specification freshness check fetches each upstream page with curl's
bounded retries, because a documentation host dropping one request failed
the whole check.
A microVM job restores the node agent image built from the same sources, keyed
by them, and loads it; the agent's build finds it by its tag and skips the
apt, Firecracker and kernel downloads that once took a whole step's budget.
A simulator job loads its base images in the background
(`scripts/ci-base-images.sh`) while it compiles, and the engine-image builds
and the tests wait on that load's lock: in the foreground, restoring and
loading the set took thirteen of a shard's fifteen minutes on a slow runner and
cancelled the job before a test ran.

Release pull requests run no CI and the owner merges them. release-please tags
the release pull request's merge commit; the Actions token cannot create a
ref at a commit whose workflow files differ from the branch heads, so a
workflow-changing merge landing before the release run stranded 2.4.1
(BUG-3465). A merged release pull request left labelled `autorelease: pending`
holds release-please on it for every later run; removing the label freed it,
and release-please computed v3.0.0 from main's own history although the v2.4.0
tag's commit is not on main. The release builds for darwin and from the
Dockerfiles, which no pull request job did, so `check-installable-build.sh`
builds the platforms it is given and checks each Dockerfile's workspace;
`build-gates` builds the runner's platform and one `release platform build`
job each of the other three, since a cold cross-compile of the three
simulators outruns the build gates' budget. `check-installable-build.sh`
builds the three simulators concurrently, because each one's main package is a
single compile unit that leaves most cores idle; built in turn they ran the
build gates past their eight minutes on a slow runner. The four shard-coverage
gates match every test against every shard regex in one `awk` pass, which reads
the same extended regular expressions `grep -E` does, where a `grep` per test
and shard had taken a minute for the AWS CLI suite alone. Every login to ghcr.io goes through
`.github/actions/ghcr-login`, which retries a login the registry does not
answer: docker/login-action tries once, and one timeout on the Azure arm64
runner skipped every manifest of v3.3.10, so its README image did not exist.
Publishes are keyed per commit and never cancelled; retention
spares anything under two hours old, because a publish between its two
per-architecture pushes looks abandoned. `actions/setup-go` went because the
runner fetched it once per job from codeload with no retry; a local action
downloads Go from the module proxy with retries.

A CI cache needs a fallback key. The lint shards restored only an exact
match, so every pin or dependency move linted `simulator-aws` cold, and a
runner lost mid-lint saved nothing; each shard now keeps its own Go and
golangci-lint cache and restores the newest older entry. On a cold cache,
`go vet` and golangci-lint's package loading compile `simulator-aws`'s one
package and its test variant, each near 7 GB, and the Go command runs them
side by side: 14 GB, and the 16 GB runner went down mid-lint, which GitHub
reports as a runner shutdown. `simulator-aws/Makefile` lints with
`GOFLAGS=-p=1`, one compile at a time, which peaks under 10 GB, and the
pre-commit lint hook reads the same `LINT_ENV`; a soft `GOMEMLIMIT` held
12 GB and ran slower. A document part that needs a few containers names them with
`base_images_match` in both the docs and warm-base-images matrices: the
contributing tutorial loads 2 of `simulator-aws`'s 37 images, since loading
all of them left its tests no room in the job's 15 minutes. The browser jobs
install `passt` from the Ubuntu archive pool, checked against the signed
index's SHA-256, and lift Ubuntu 24.04's AppArmor restriction on
unprivileged user namespaces, which the runner image leaves in force.
A job that only restores the base-image cache loads it with `--load-only`:
the race job had spent three of its fifteen minutes writing a tarball it
never saves, after a changed image set left it the nearest earlier archive.
A Terraform job compiles its simulator and its stacks' test binary in a step
of its own while the base images load, so the timed test step holds only the
tests: the Amazon RDS parameter group stack, whose provider waits first poll a
minute after each modification, had run out the job's 15 minutes compiling.
Caddy, Terraform and Bun come from their release archives through the
`install-caddy`, `install-terraform` and `install-bun` composite actions, which keep the
verified archive in the Actions cache keyed on the pin. GitHub release
downloads had answered 504 through all eight of curl's retries and failed two
Terraform jobs before a test ran; with the cache, only the first job after a
pin moves downloads.

Dependencies of every class are held to their newest release past a 24-hour
quarantine; `ui/bunfig.toml` sets the same minimum release age, because caret
ranges let the resolver pick what the quarantine refuses. The check fails when
the proxy refuses a version listing: it once skipped such a module as current
and, on a full disk, reported everything current. Its self-test serves every
registry from fixtures, and reading `GOPROXY` runs with `GOTOOLCHAIN=local`.
The Terraform check retries incomplete or failed registry responses for up to
a minute and reuses each verified index and timestamp within a run, because the
registry answers 502 in bursts that outlasted a few seconds of retries. It still
fails when the registry cannot confirm publication, since a version of unknown
age is never adopted.
An npm release is as young as the youngest release it pins exactly, followed
through those pins: the check had called `@playwright/test` 1.65.0 adoptable
while bun refused it for the hour-old `playwright-core` 1.65.0 it pins.
The quarantine hook's fixtures declare `go 1.21` and run with
`GOTOOLCHAIN=local`: under `go 1.25`, a host with an older Go fetched a
toolchain of about 250 MB into each fresh module cache on every commit.
`scripts/check-repo-config-sane.sh` exists because a `git config` run without
`-C` in a linked worktree wrote a test fixture's identity into the shared
`.git/config`.
A document job warms, through the retrying downloader, every repository module
the document names in a `go install` or `go run`, not only its own cloud's: the
README job installed `simulator-gcp@main` and `simulator-azure@main` from a
cache warmed for Amazon Web Services alone, so one stream the checksum database
reset failed the document.
