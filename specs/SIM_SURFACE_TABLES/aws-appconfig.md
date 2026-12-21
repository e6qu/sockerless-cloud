# Sim surface — aws-appconfig

Surface registered in `simulator-aws/appconfig.go` (and related files grouped under this table). Rows below are the ops the sim currently registers — extracted by `scripts/seed-surface-tables.sh` from `mux.HandleFunc(...)` calls. ✗ rows for ops not handled by the sim are added when a community-filed issue or audit surfaces them.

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
| `POST /applications` | ✓ `simulator-aws/appconfig.go:154::handleAppConfigCreateApplication` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /applications` | ✓ `simulator-aws/appconfig.go:155::handleAppConfigListApplications` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /applications/{ApplicationId}` | ✓ `simulator-aws/appconfig.go:156::handleAppConfigGetApplication` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /applications/{ApplicationId}` | ✓ `simulator-aws/appconfig.go:157::handleAppConfigUpdateApplication` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /applications/{ApplicationId}` | ✓ `simulator-aws/appconfig.go:158::handleAppConfigDeleteApplication` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /applications/{ApplicationId}/environments` | ✓ `simulator-aws/appconfig.go:160::handleAppConfigCreateEnvironment` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /applications/{ApplicationId}/environments` | ✓ `simulator-aws/appconfig.go:161::handleAppConfigListEnvironments` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /applications/{ApplicationId}/environments/{EnvironmentId}` | ✓ `simulator-aws/appconfig.go:162::handleAppConfigGetEnvironment` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /applications/{ApplicationId}/environments/{EnvironmentId}` | ✓ `simulator-aws/appconfig.go:163::handleAppConfigUpdateEnvironment` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /applications/{ApplicationId}/environments/{EnvironmentId}` | ✓ `simulator-aws/appconfig.go:164::handleAppConfigDeleteEnvironment` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /applications/{ApplicationId}/configurationprofiles` | ✓ `simulator-aws/appconfig.go:166::handleAppConfigCreateProfile` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /applications/{ApplicationId}/configurationprofiles` | ✓ `simulator-aws/appconfig.go:167::handleAppConfigListProfiles` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}` | ✓ `simulator-aws/appconfig.go:168::handleAppConfigGetProfile` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}` | ✓ `simulator-aws/appconfig.go:169::handleAppConfigUpdateProfile` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}` | ✓ `simulator-aws/appconfig.go:170::handleAppConfigDeleteProfile` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}/validators` | ✓ `simulator-aws/appconfig.go:171::handleAppConfigValidateConfiguration` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}/hostedconfigurationversions` | ✓ `simulator-aws/appconfig.go:173::handleAppConfigCreateHostedVersion` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}/hostedconfigurationversions` | ✓ `simulator-aws/appconfig.go:174::handleAppConfigListHostedVersions` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}/hostedconfigurationversions/{VersionNumber}` | ✓ `simulator-aws/appconfig.go:175::handleAppConfigGetHostedVersion` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /applications/{ApplicationId}/configurationprofiles/{ConfigurationProfileId}/hostedconfigurationversions/{VersionNumber}` | ✓ `simulator-aws/appconfig.go:176::handleAppConfigDeleteHostedVersion` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /deploymentstrategies` | ✓ `simulator-aws/appconfig.go:178::handleAppConfigCreateStrategy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /deploymentstrategies` | ✓ `simulator-aws/appconfig.go:179::handleAppConfigListStrategies` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /deploymentstrategies/{DeploymentStrategyId}` | ✓ `simulator-aws/appconfig.go:180::handleAppConfigGetStrategy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /deploymentstrategies/{DeploymentStrategyId}` | ✓ `simulator-aws/appconfig.go:181::handleAppConfigUpdateStrategy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /deployementstrategies/{DeploymentStrategyId}` | ✓ `simulator-aws/appconfig.go:183::handleAppConfigDeleteStrategy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /applications/{ApplicationId}/environments/{EnvironmentId}/deployments` | ✓ `simulator-aws/appconfig.go:185::handleAppConfigStartDeployment` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /applications/{ApplicationId}/environments/{EnvironmentId}/deployments` | ✓ `simulator-aws/appconfig.go:186::handleAppConfigListDeployments` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /applications/{ApplicationId}/environments/{EnvironmentId}/deployments/{DeploymentNumber}` | ✓ `simulator-aws/appconfig.go:187::handleAppConfigGetDeployment` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /applications/{ApplicationId}/environments/{EnvironmentId}/deployments/{DeploymentNumber}` | ✓ `simulator-aws/appconfig.go:188::handleAppConfigStopDeployment` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /settings` | ✓ `simulator-aws/appconfig.go:190::handleAppConfigGetAccountSettings` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /settings` | ✓ `simulator-aws/appconfig.go:191::handleAppConfigUpdateAccountSettings` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /applications/{Application}/environments/{Environment}/configurations/{Configuration}` | ✓ `simulator-aws/appconfig.go:193::handleAppConfigGetConfiguration` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /extensions` | ✓ `simulator-aws/appconfig.go:198::handleAppConfigCreateExtension` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /extensions` | ✓ `simulator-aws/appconfig.go:199::handleAppConfigListExtensions` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /extensions/{ExtensionIdentifier}` | ✓ `simulator-aws/appconfig.go:200::handleAppConfigGetExtension` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /extensions/{ExtensionIdentifier}` | ✓ `simulator-aws/appconfig.go:201::handleAppConfigUpdateExtension` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /extensions/{ExtensionIdentifier}` | ✓ `simulator-aws/appconfig.go:202::handleAppConfigDeleteExtension` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /extensionassociations` | ✓ `simulator-aws/appconfig.go:203::handleAppConfigCreateAssociation` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /extensionassociations` | ✓ `simulator-aws/appconfig.go:204::handleAppConfigListAssociations` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /extensionassociations/{ExtensionAssociationId}` | ✓ `simulator-aws/appconfig.go:205::handleAppConfigGetAssociation` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /extensionassociations/{ExtensionAssociationId}` | ✓ `simulator-aws/appconfig.go:206::handleAppConfigUpdateAssociation` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /extensionassociations/{ExtensionAssociationId}` | ✓ `simulator-aws/appconfig.go:207::handleAppConfigDeleteAssociation` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |

## Coverage status

- Row-level SDK/Terraform cells summarize the maintained coverage matrix in `specs/SIM_TEST_COVERAGE_MATRIX.md`; detailed client files and client-family `n/a` decisions live there.
- Missing public-cloud operations that are not registered by the simulator still require a concrete BUG and a row here when discovered by a community issue or periodic audit.

<!-- HAND-WRITTEN BEGIN -->
<!-- HAND-WRITTEN END -->
