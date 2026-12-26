# Sim surface — aws-lambda

Surface registered in `simulator-aws/lambda.go` (and related files grouped under this table). Rows below are the ops the sim currently registers — extracted by `scripts/seed-surface-tables.sh` from `mux.HandleFunc(...)` calls. ✗ rows for ops not handled by the sim are added when a community-filed issue or audit surfaces them.

The extractor reads the route out of a single string literal, so a registration that composes its path from a variable (`"GET "+prefix+"/…"`) produces no row here. Absence from this table is therefore not evidence that an op is unserved — check the source before concluding a gap. The status marker comes from `scripts/classify-sim-handlers.go`, which reads what the handler behind each route actually does.

## Status legend

- ✓ — implemented: the handler reads or writes simulator state, so the operation remembers what it did. It does not follow that the answer is built from what it read: a handler that looks its parent up and then answers a fixed body reaches state and is marked ✓
- ○ — answers without reaching state. Correct for a published catalog or a computed echo, and the shape a stub has too — read the handler before trusting it
- ? — the handler is not declared in this package, so the generator cannot say
- ✗ — missing (paired with an open BUG or issue; never silent)
- 501 — NotImplemented on the wire (a declared gap)
- n/a — no meaningful client/provider surface for this op

## Implemented ops (extracted from HandleFunc registrations)

| Op (verb + path) | sim handler | sdk-test | tf-test | paged-shape verified | notes |
|---|---|---|---|---|---|
| `POST /2015-03-31/functions` | ✓ `simulator-aws/lambda.go:420::handleLambdaCreateFunction` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2015-03-31/functions/{name}` | ✓ `simulator-aws/lambda.go:421::handleLambdaGetFunction` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /2015-03-31/functions/{name}` | ✓ `simulator-aws/lambda.go:422::handleLambdaDeleteFunction` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /2015-03-31/functions/{name}/configuration` | ✓ `simulator-aws/lambda.go:423::handleLambdaUpdateFunctionConfiguration` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /2015-03-31/functions/{name}/invocations` | ✓ `simulator-aws/lambda.go:424::handleLambdaInvoke` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2015-03-31/functions` | ✓ `simulator-aws/lambda.go:425::handleLambdaListFunctions` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2015-03-31/functions/` | ✓ `simulator-aws/lambda.go:426::handleLambdaListFunctions` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2017-03-31/tags/{arn...}` | ✓ `simulator-aws/lambda.go:427::handleLambdaListTags` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /2017-03-31/tags/{arn...}` | ✓ `simulator-aws/lambda.go:428::handleLambdaTagResource` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /2017-03-31/tags/{arn...}` | ✓ `simulator-aws/lambda.go:429::handleLambdaUntagResource` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /2015-03-31/functions/{name}/versions` | ✓ `simulator-aws/lambda.go:431::handleLambdaPublishVersion` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2015-03-31/functions/{name}/versions` | ✓ `simulator-aws/lambda.go:432::handleLambdaListVersions` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /2015-03-31/functions/{name}/aliases` | ✓ `simulator-aws/lambda.go:433::handleLambdaCreateAlias` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2015-03-31/functions/{name}/aliases` | ✓ `simulator-aws/lambda.go:434::handleLambdaListAliases` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2015-03-31/functions/{name}/aliases/{alias}` | ✓ `simulator-aws/lambda.go:435::handleLambdaGetAlias` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /2015-03-31/functions/{name}/aliases/{alias}` | ✓ `simulator-aws/lambda.go:436::handleLambdaUpdateAlias` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /2015-03-31/functions/{name}/aliases/{alias}` | ✓ `simulator-aws/lambda.go:437::handleLambdaDeleteAlias` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /2015-03-31/functions/{name}/policy` | ✓ `simulator-aws/lambda.go:438::handleLambdaAddPermission` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2015-03-31/functions/{name}/policy` | ✓ `simulator-aws/lambda.go:439::handleLambdaGetPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /2015-03-31/functions/{name}/policy/{statement}` | ✓ `simulator-aws/lambda.go:440::handleLambdaRemovePermission` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /2021-10-31/functions/{name}/url` | ✓ `simulator-aws/lambda.go:441::handleLambdaCreateFunctionUrlConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2021-10-31/functions/{name}/url` | ✓ `simulator-aws/lambda.go:442::handleLambdaGetFunctionUrlConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /2021-10-31/functions/{name}/url` | ✓ `simulator-aws/lambda.go:443::handleLambdaUpdateFunctionUrlConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /2021-10-31/functions/{name}/url` | ✓ `simulator-aws/lambda.go:444::handleLambdaDeleteFunctionUrlConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2021-10-31/functions/{name}/urls` | ✓ `simulator-aws/lambda.go:445::handleLambdaListFunctionUrlConfigs` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /2015-03-31/event-source-mappings` | ✓ `simulator-aws/lambda.go:447::handleLambdaCreateEventSourceMapping` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2015-03-31/event-source-mappings` | ✓ `simulator-aws/lambda.go:448::handleLambdaListEventSourceMappings` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2015-03-31/event-source-mappings/{uuid}` | ✓ `simulator-aws/lambda.go:449::handleLambdaGetEventSourceMapping` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /2015-03-31/event-source-mappings/{uuid}` | ✓ `simulator-aws/lambda.go:450::handleLambdaUpdateEventSourceMapping` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /2015-03-31/event-source-mappings/{uuid}` | ✓ `simulator-aws/lambda.go:451::handleLambdaDeleteEventSourceMapping` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /2018-10-31/layers/{layer}/versions` | ✓ `simulator-aws/lambda.go:456::handleLambdaPublishLayerVersion` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2018-10-31/layers/{layer}/versions` | ✓ `simulator-aws/lambda.go:457::handleLambdaListLayerVersions` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2018-10-31/layers/{layer}/versions/{version}` | ✓ `simulator-aws/lambda.go:458::handleLambdaGetLayerVersion` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /2018-10-31/layers/{layer}/versions/{version}` | ✓ `simulator-aws/lambda.go:459::handleLambdaDeleteLayerVersion` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2018-10-31/layers` | ✓ `simulator-aws/lambda.go:464::handleLambdaListLayers` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /2017-10-31/functions/{name}/concurrency` | ✓ `simulator-aws/lambda.go:466::handleLambdaPutFunctionConcurrency` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2019-09-30/functions/{name}/concurrency` | ✓ `simulator-aws/lambda.go:467::handleLambdaGetFunctionConcurrency` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /2017-10-31/functions/{name}/concurrency` | ✓ `simulator-aws/lambda.go:468::handleLambdaDeleteFunctionConcurrency` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /2019-09-25/functions/{name}/event-invoke-config` | ✓ `simulator-aws/lambda_extras2.go:26::handleLambdaPutFunctionEventInvokeConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2019-09-25/functions/{name}/event-invoke-config` | ✓ `simulator-aws/lambda_extras2.go:27::handleLambdaGetFunctionEventInvokeConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /2019-09-25/functions/{name}/event-invoke-config` | ✓ `simulator-aws/lambda_extras2.go:28::handleLambdaUpdateFunctionEventInvokeConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /2019-09-25/functions/{name}/event-invoke-config` | ✓ `simulator-aws/lambda_extras2.go:29::handleLambdaDeleteFunctionEventInvokeConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2019-09-25/functions/{name}/event-invoke-config/list` | ✓ `simulator-aws/lambda_extras2.go:30::handleLambdaListFunctionEventInvokeConfigs` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /2019-09-30/functions/{name}/provisioned-concurrency` | ✓ `simulator-aws/lambda_extras2.go:32::handleLambdaPutProvisionedConcurrencyConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2019-09-30/functions/{name}/provisioned-concurrency` | ✓ `simulator-aws/lambda_extras2.go:33::handleLambdaGetProvisionedConcurrencyConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /2019-09-30/functions/{name}/provisioned-concurrency` | ✓ `simulator-aws/lambda_extras2.go:34::handleLambdaDeleteProvisionedConcurrencyConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /2020-04-22/code-signing-configs` | ✓ `simulator-aws/lambda_extras2.go:41::handleLambdaCreateCodeSigningConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2020-04-22/code-signing-configs` | ✓ `simulator-aws/lambda_extras2.go:42::handleLambdaListCodeSigningConfigs` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2020-04-22/code-signing-configs/{arn...}` | ✓ `simulator-aws/lambda_extras2.go:43::handleLambdaGetCodeSigningConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /2020-04-22/code-signing-configs/{arn...}` | ✓ `simulator-aws/lambda_extras2.go:44::handleLambdaUpdateCodeSigningConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /2020-04-22/code-signing-configs/{arn...}` | ✓ `simulator-aws/lambda_extras2.go:45::handleLambdaDeleteCodeSigningConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /2020-06-30/functions/{name}/code-signing-config` | ✓ `simulator-aws/lambda_extras2.go:47::handleLambdaPutFunctionCodeSigningConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2020-06-30/functions/{name}/code-signing-config` | ✓ `simulator-aws/lambda_extras2.go:48::handleLambdaGetFunctionCodeSigningConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /2020-06-30/functions/{name}/code-signing-config` | ✓ `simulator-aws/lambda_extras2.go:49::handleLambdaDeleteFunctionCodeSigningConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2021-07-20/functions/{name}/runtime-management-config` | ✓ `simulator-aws/lambda_extras2.go:51::handleLambdaGetRuntimeManagementConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /2021-07-20/functions/{name}/runtime-management-config` | ✓ `simulator-aws/lambda_extras2.go:52::handleLambdaPutRuntimeManagementConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2016-08-19/account-settings` | ✓ `simulator-aws/lambda_extras2.go:54::handleLambdaGetAccountSettings` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2016-08-19/account-settings/` | ✓ `simulator-aws/lambda_extras2.go:55::handleLambdaGetAccountSettings` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2024-08-31/functions/{name}/recursion-config` | ✓ `simulator-aws/lambda_extras2.go:57::handleLambdaGetFunctionRecursionConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /2024-08-31/functions/{name}/recursion-config` | ✓ `simulator-aws/lambda_extras2.go:58::handleLambdaPutFunctionRecursionConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /2018-10-31/layers/{layer}/versions/{version}/policy` | ✓ `simulator-aws/lambda_extras2.go:60::handleLambdaAddLayerVersionPermission` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2018-10-31/layers/{layer}/versions/{version}/policy` | ✓ `simulator-aws/lambda_extras2.go:61::handleLambdaGetLayerVersionPolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /2018-10-31/layers/{layer}/versions/{version}/policy/{statement}` | ✓ `simulator-aws/lambda_extras2.go:62::handleLambdaRemoveLayerVersionPermission` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2015-03-31/functions/{name}/configuration` | ✓ `simulator-aws/lambda_extras3.go:42::handleLambdaGetFunctionConfiguration` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /2015-03-31/functions/{name}/code` | ✓ `simulator-aws/lambda_extras3.go:43::handleLambdaUpdateFunctionCode` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2025-11-30/functions/{name}/function-scaling-config` | ✓ `simulator-aws/lambda_extras3.go:45::handleLambdaGetFunctionScalingConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /2025-11-30/functions/{name}/function-scaling-config` | ✓ `simulator-aws/lambda_extras3.go:46::handleLambdaPutFunctionScalingConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2020-04-22/code-signing-configs/{arn}/functions` | ✓ `simulator-aws/lambda_extras3.go:50::handleLambdaListFunctionsByCodeSigningConfig` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /2025-11-30/capacity-providers` | ✓ `simulator-aws/lambda_extras3.go:52::handleLambdaCreateCapacityProvider` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2025-11-30/capacity-providers` | ✓ `simulator-aws/lambda_extras3.go:53::handleLambdaListCapacityProviders` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2025-11-30/capacity-providers/{cpname}` | ✓ `simulator-aws/lambda_extras3.go:54::handleLambdaGetCapacityProvider` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /2025-11-30/capacity-providers/{cpname}` | ✓ `simulator-aws/lambda_extras3.go:55::handleLambdaUpdateCapacityProvider` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /2025-11-30/capacity-providers/{cpname}` | ✓ `simulator-aws/lambda_extras3.go:56::handleLambdaDeleteCapacityProvider` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2025-11-30/capacity-providers/{cpname}/function-versions` | ✓ `simulator-aws/lambda_extras3.go:57::handleLambdaListFunctionVersionsByCapacityProvider` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /2014-11-13/functions/{name}/invoke-async` | ✓ `simulator-aws/lambda_extras3.go:59::handleLambdaInvokeAsync` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /2021-11-15/functions/{name}/response-streaming-invocations` | ✓ `simulator-aws/lambda_extras3.go:60::handleLambdaInvokeWithResponseStream` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2025-12-01/functions/{name}/durable-executions` | ✓ `simulator-aws/lambda_extras3.go:65::handleLambdaListDurableExecutionsByFunction` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2025-12-01/durable-executions/{arn}` | ✓ `simulator-aws/lambda_extras3.go:66::handleLambdaGetDurableExecution` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /2025-12-01/durable-executions/{arn}/checkpoint` | ✓ `simulator-aws/lambda_extras3.go:67::handleLambdaCheckpointDurableExecution` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2025-12-01/durable-executions/{arn}/history` | ✓ `simulator-aws/lambda_extras3.go:68::handleLambdaGetDurableExecutionHistory` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /2025-12-01/durable-executions/{arn}/state` | ✓ `simulator-aws/lambda_extras3.go:69::handleLambdaGetDurableExecutionState` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /2025-12-01/durable-executions/{arn}/stop` | ✓ `simulator-aws/lambda_extras3.go:70::handleLambdaStopDurableExecution` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /2025-12-01/durable-execution-callbacks/{cbid}/succeed` | ✓ `simulator-aws/lambda_extras3.go:71::handleLambdaSendDurableCallbackSuccess` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /2025-12-01/durable-execution-callbacks/{cbid}/fail` | ✓ `simulator-aws/lambda_extras3.go:72::handleLambdaSendDurableCallbackFailure` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /2025-12-01/durable-execution-callbacks/{cbid}/heartbeat` | ✓ `simulator-aws/lambda_extras3.go:73::handleLambdaSendDurableCallbackHeartbeat` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |

## Coverage status

- Row-level SDK/Terraform cells summarize the maintained coverage matrix in `specs/SIM_TEST_COVERAGE_MATRIX.md`; detailed client files and client-family `n/a` decisions live there.
- Missing public-cloud operations that are not registered by the simulator still require a concrete BUG and a row here when discovered by a community issue or periodic audit.

<!-- HAND-WRITTEN BEGIN -->
<!-- HAND-WRITTEN END -->
