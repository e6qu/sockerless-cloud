# Sim surface — aws-apigateway

Surface registered in `simulator-aws/apigateway.go` (and related files grouped under this table). Rows below are the ops the sim currently registers — extracted by `scripts/seed-surface-tables.sh` from `mux.HandleFunc(...)` calls. ✗ rows for ops not handled by the sim are added when a community-filed issue or audit surfaces them.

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
| `POST /restapis` | ✓ `simulator-aws/apigateway.go:239::handleAPIGWCreateRestApi` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis` | ✓ `simulator-aws/apigateway.go:240::handleAPIGWListRestApis` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}` | ✓ `simulator-aws/apigateway.go:241::handleAPIGWGetRestApi` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /restapis/{restApiId}` | ✓ `simulator-aws/apigateway.go:242::handleAPIGWDeleteRestApi` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /restapis/{restApiId}/resources/{parentId}` | ✓ `simulator-aws/apigateway.go:243::handleAPIGWCreateResource` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/resources` | ✓ `simulator-aws/apigateway.go:244::handleAPIGWListResources` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/resources/{resourceId}` | ✓ `simulator-aws/apigateway.go:245::handleAPIGWGetResource` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /restapis/{restApiId}/resources/{resourceId}` | ✓ `simulator-aws/apigateway.go:246::handleAPIGWDeleteResource` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}` | ✓ `simulator-aws/apigateway.go:247::handleAPIGWPutMethod` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}` | ✓ `simulator-aws/apigateway.go:248::handleAPIGWGetMethod` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}` | ✓ `simulator-aws/apigateway.go:249::handleAPIGWDeleteMethod` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/integration` | ✓ `simulator-aws/apigateway.go:250::handleAPIGWPutIntegration` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/integration` | ✓ `simulator-aws/apigateway.go:251::handleAPIGWGetIntegration` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/integration` | ✓ `simulator-aws/apigateway.go:252::handleAPIGWDeleteIntegration` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /restapis/{restApiId}/deployments` | ✓ `simulator-aws/apigateway.go:253::handleAPIGWCreateDeployment` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/deployments` | ✓ `simulator-aws/apigateway.go:254::handleAPIGWListDeployments` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/deployments/{deploymentId}` | ✓ `simulator-aws/apigateway.go:255::handleAPIGWGetDeployment` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /restapis/{restApiId}/deployments/{deploymentId}` | ✓ `simulator-aws/apigateway.go:256::handleAPIGWDeleteDeployment` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /restapis/{restApiId}/stages` | ✓ `simulator-aws/apigateway.go:257::handleAPIGWCreateStage` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/stages` | ✓ `simulator-aws/apigateway.go:258::handleAPIGWListStages` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/stages/{stageName}` | ✓ `simulator-aws/apigateway.go:259::handleAPIGWGetStage` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /restapis/{restApiId}/stages/{stageName}` | ✓ `simulator-aws/apigateway.go:260::handleAPIGWDeleteStage` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/responses/{statusCode}` | ✓ `simulator-aws/apigateway.go:264::handleAPIGWPutMethodResponse` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/responses/{statusCode}` | ✓ `simulator-aws/apigateway.go:265::handleAPIGWGetMethodResponse` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/responses/{statusCode}` | ✓ `simulator-aws/apigateway.go:266::handleAPIGWDeleteMethodResponse` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/integration/responses/{statusCode}` | ✓ `simulator-aws/apigateway.go:267::handleAPIGWPutIntegrationResponse` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/integration/responses/{statusCode}` | ✓ `simulator-aws/apigateway.go:268::handleAPIGWGetIntegrationResponse` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/integration/responses/{statusCode}` | ✓ `simulator-aws/apigateway.go:269::handleAPIGWDeleteIntegrationResponse` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /apikeys` | ✓ `simulator-aws/apigateway.go:272::handleAPIGWCreateApiKey` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /apikeys` | ✓ `simulator-aws/apigateway.go:273::handleAPIGWListApiKeys` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /apikeys/{apiKey}` | ✓ `simulator-aws/apigateway.go:274::handleAPIGWGetApiKey` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /apikeys/{apiKey}` | ✓ `simulator-aws/apigateway.go:275::handleAPIGWUpdateApiKey` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /apikeys/{apiKey}` | ✓ `simulator-aws/apigateway.go:276::handleAPIGWDeleteApiKey` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /usageplans` | ✓ `simulator-aws/apigateway.go:279::handleAPIGWCreateUsagePlan` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /usageplans` | ✓ `simulator-aws/apigateway.go:280::handleAPIGWListUsagePlans` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /usageplans/{usagePlanId}` | ✓ `simulator-aws/apigateway.go:281::handleAPIGWGetUsagePlan` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /usageplans/{usagePlanId}` | ✓ `simulator-aws/apigateway.go:282::handleAPIGWUpdateUsagePlan` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /usageplans/{usagePlanId}` | ✓ `simulator-aws/apigateway.go:283::handleAPIGWDeleteUsagePlan` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /usageplans/{usagePlanId}/keys` | ✓ `simulator-aws/apigateway.go:284::handleAPIGWCreateUsagePlanKey` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /usageplans/{usagePlanId}/keys` | ✓ `simulator-aws/apigateway.go:285::handleAPIGWListUsagePlanKeys` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /usageplans/{usagePlanId}/keys/{keyId}` | ✓ `simulator-aws/apigateway.go:286::handleAPIGWGetUsagePlanKey` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /usageplans/{usagePlanId}/keys/{keyId}` | ✓ `simulator-aws/apigateway.go:287::handleAPIGWDeleteUsagePlanKey` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /restapis/{restApiId}/models` | ✓ `simulator-aws/apigateway.go:289::handleAPIGWCreateModel` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/models` | ✓ `simulator-aws/apigateway.go:290::handleAPIGWListModels` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/models/{modelName}` | ✓ `simulator-aws/apigateway.go:291::handleAPIGWGetModel` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /restapis/{restApiId}/models/{modelName}` | ✓ `simulator-aws/apigateway.go:292::handleAPIGWDeleteModel` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /restapis/{restApiId}/requestvalidators` | ✓ `simulator-aws/apigateway.go:293::handleAPIGWCreateRequestValidator` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/requestvalidators` | ✓ `simulator-aws/apigateway.go:294::handleAPIGWListRequestValidators` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /restapis/{restApiId}/requestvalidators/{requestValidatorId}` | ✓ `simulator-aws/apigateway.go:295::handleAPIGWDeleteRequestValidator` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /restapis/{restApiId}/authorizers` | ✓ `simulator-aws/apigateway.go:296::handleAPIGWCreateAuthorizer` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/authorizers` | ✓ `simulator-aws/apigateway.go:297::handleAPIGWListAuthorizers` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/authorizers/{authorizerId}` | ✓ `simulator-aws/apigateway.go:298::handleAPIGWGetAuthorizer` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /restapis/{restApiId}/authorizers/{authorizerId}` | ✓ `simulator-aws/apigateway.go:299::handleAPIGWDeleteAuthorizer` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /tags/{resourceArn}` | ✓ `simulator-aws/apigateway_complete.go:101::handleAPIGWTagResource` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /tags/{resourceArn}` | ✓ `simulator-aws/apigateway_complete.go:102::handleAPIGWUntagResource` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /restapis/{restApiId}` | ✓ `simulator-aws/apigateway_complete.go:109::handleAPIGWPutRestApi` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /restapis/{restApiId}/stages/{stageName}/cache/data` | ✓ `simulator-aws/apigateway_complete.go:112::handleAPIGWFlushStageCache` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /restapis/{restApiId}/stages/{stageName}/cache/authorizers` | ✓ `simulator-aws/apigateway_complete.go:113::handleAPIGWFlushStageAuthorizersCache` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}` | ✓ `simulator-aws/apigateway_complete.go:115::handleAPIGWTestInvokeMethod` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /restapis/{restApiId}/authorizers/{authorizerId}` | ✓ `simulator-aws/apigateway_complete.go:116::handleAPIGWTestInvokeAuthorizer` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /domainnameaccessassociations` | ✓ `simulator-aws/apigateway_complete.go:119::handleAPIGWCreateDomainNameAccessAssociation` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /domainnameaccessassociations` | ✓ `simulator-aws/apigateway_complete.go:120::handleAPIGWGetDomainNameAccessAssociations` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /domainnameaccessassociations/{domainNameAccessAssociationArn}` | ✓ `simulator-aws/apigateway_complete.go:121::handleAPIGWDeleteDomainNameAccessAssociation` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /rejectdomainnameaccessassociations` | ✓ `simulator-aws/apigateway_complete.go:122::handleAPIGWRejectDomainNameAccessAssociation` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /restapis/{restApiId}` | ✓ `simulator-aws/apigateway_complete.go:85::handleAPIGWUpdateRestApi` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /restapis/{restApiId}/resources/{resourceId}` | ✓ `simulator-aws/apigateway_complete.go:86::handleAPIGWUpdateResource` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}` | ✓ `simulator-aws/apigateway_complete.go:87::handleAPIGWUpdateMethod` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/responses/{statusCode}` | ✓ `simulator-aws/apigateway_complete.go:88::handleAPIGWUpdateMethodResponse` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/integration` | ✓ `simulator-aws/apigateway_complete.go:89::handleAPIGWUpdateIntegration` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /restapis/{restApiId}/resources/{resourceId}/methods/{httpMethod}/integration/responses/{statusCode}` | ✓ `simulator-aws/apigateway_complete.go:90::handleAPIGWUpdateIntegrationResponse` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /restapis/{restApiId}/authorizers/{authorizerId}` | ✓ `simulator-aws/apigateway_complete.go:91::handleAPIGWUpdateAuthorizer` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /restapis/{restApiId}/models/{modelName}` | ✓ `simulator-aws/apigateway_complete.go:92::handleAPIGWUpdateModel` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /restapis/{restApiId}/requestvalidators/{requestValidatorId}` | ✓ `simulator-aws/apigateway_complete.go:93::handleAPIGWUpdateRequestValidator` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /restapis/{restApiId}/stages/{stageName}` | ✓ `simulator-aws/apigateway_complete.go:94::handleAPIGWUpdateStage` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /restapis/{restApiId}/deployments/{deploymentId}` | ✓ `simulator-aws/apigateway_complete.go:95::handleAPIGWUpdateDeployment` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /domainnames/{domainName}` | ✓ `simulator-aws/apigateway_complete.go:96::handleAPIGWUpdateDomainName` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /vpclinks/{vpcLinkId}` | ✓ `simulator-aws/apigateway_complete.go:97::handleAPIGWUpdateVpcLink` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /usageplans/{usagePlanId}/keys/{keyId}/usage` | ✓ `simulator-aws/apigateway_complete.go:98::handleAPIGWUpdateUsage` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /domainnames` | ✓ `simulator-aws/apigateway_domains.go:66::handleAPIGWCreateDomainName` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /domainnames` | ✓ `simulator-aws/apigateway_domains.go:67::handleAPIGWGetDomainNames` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /domainnames/{domainName}` | ✓ `simulator-aws/apigateway_domains.go:68::handleAPIGWGetDomainName` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /domainnames/{domainName}` | ✓ `simulator-aws/apigateway_domains.go:69::handleAPIGWDeleteDomainName` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /vpclinks` | ✓ `simulator-aws/apigateway_domains.go:70::handleAPIGWCreateVpcLink` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /vpclinks` | ✓ `simulator-aws/apigateway_domains.go:71::handleAPIGWGetVpcLinks` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /vpclinks/{vpcLinkId}` | ✓ `simulator-aws/apigateway_domains.go:72::handleAPIGWGetVpcLink` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /vpclinks/{vpcLinkId}` | ✓ `simulator-aws/apigateway_domains.go:73::handleAPIGWDeleteVpcLink` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /domainnames/{domainName}/basepathmappings` | ✓ `simulator-aws/apigateway_extras.go:169::handleAPIGWCreateBasePathMapping` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /domainnames/{domainName}/basepathmappings` | ✓ `simulator-aws/apigateway_extras.go:170::handleAPIGWListBasePathMappings` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /domainnames/{domainName}/basepathmappings/{basePath}` | ✓ `simulator-aws/apigateway_extras.go:171::handleAPIGWGetBasePathMapping` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /domainnames/{domainName}/basepathmappings/{basePath}` | ✓ `simulator-aws/apigateway_extras.go:172::handleAPIGWUpdateBasePathMapping` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /domainnames/{domainName}/basepathmappings/{basePath}` | ✓ `simulator-aws/apigateway_extras.go:173::handleAPIGWDeleteBasePathMapping` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /clientcertificates` | ✓ `simulator-aws/apigateway_extras.go:175::handleAPIGWGenerateClientCertificate` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /clientcertificates` | ✓ `simulator-aws/apigateway_extras.go:176::handleAPIGWListClientCertificates` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /clientcertificates/{clientCertificateId}` | ✓ `simulator-aws/apigateway_extras.go:177::handleAPIGWGetClientCertificate` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /clientcertificates/{clientCertificateId}` | ✓ `simulator-aws/apigateway_extras.go:178::handleAPIGWUpdateClientCertificate` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /clientcertificates/{clientCertificateId}` | ✓ `simulator-aws/apigateway_extras.go:179::handleAPIGWDeleteClientCertificate` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /restapis/{restApiId}/documentation/parts` | ✓ `simulator-aws/apigateway_extras.go:181::handleAPIGWCreateDocumentationPart` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/documentation/parts` | ✓ `simulator-aws/apigateway_extras.go:182::handleAPIGWListDocumentationParts` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /restapis/{restApiId}/documentation/parts` | ✓ `simulator-aws/apigateway_extras.go:183::handleAPIGWImportDocumentationParts` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/documentation/parts/{documentationPartId}` | ✓ `simulator-aws/apigateway_extras.go:184::handleAPIGWGetDocumentationPart` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /restapis/{restApiId}/documentation/parts/{documentationPartId}` | ✓ `simulator-aws/apigateway_extras.go:185::handleAPIGWUpdateDocumentationPart` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /restapis/{restApiId}/documentation/parts/{documentationPartId}` | ✓ `simulator-aws/apigateway_extras.go:186::handleAPIGWDeleteDocumentationPart` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `POST /restapis/{restApiId}/documentation/versions` | ✓ `simulator-aws/apigateway_extras.go:188::handleAPIGWCreateDocumentationVersion` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/documentation/versions` | ✓ `simulator-aws/apigateway_extras.go:189::handleAPIGWListDocumentationVersions` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/documentation/versions/{documentationVersion}` | ✓ `simulator-aws/apigateway_extras.go:190::handleAPIGWGetDocumentationVersion` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /restapis/{restApiId}/documentation/versions/{documentationVersion}` | ✓ `simulator-aws/apigateway_extras.go:191::handleAPIGWUpdateDocumentationVersion` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /restapis/{restApiId}/documentation/versions/{documentationVersion}` | ✓ `simulator-aws/apigateway_extras.go:192::handleAPIGWDeleteDocumentationVersion` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PUT /restapis/{restApiId}/gatewayresponses/{responseType}` | ✓ `simulator-aws/apigateway_extras.go:194::handleAPIGWPutGatewayResponse` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/gatewayresponses` | ✓ `simulator-aws/apigateway_extras.go:195::handleAPIGWListGatewayResponses` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/gatewayresponses/{responseType}` | ✓ `simulator-aws/apigateway_extras.go:196::handleAPIGWGetGatewayResponse` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /restapis/{restApiId}/gatewayresponses/{responseType}` | ✓ `simulator-aws/apigateway_extras.go:197::handleAPIGWUpdateGatewayResponse` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `DELETE /restapis/{restApiId}/gatewayresponses/{responseType}` | ✓ `simulator-aws/apigateway_extras.go:198::handleAPIGWDeleteGatewayResponse` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/requestvalidators/{requestValidatorId}` | ✓ `simulator-aws/apigateway_extras.go:200::handleAPIGWGetRequestValidator` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/models/{modelName}/default_template` | ✓ `simulator-aws/apigateway_extras.go:201::handleAPIGWGetModelTemplate` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /account` | ✓ `simulator-aws/apigateway_extras.go:203::handleAPIGWGetAccount` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `PATCH /account` | ✓ `simulator-aws/apigateway_extras.go:204::handleAPIGWUpdateAccount` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/stages/{stageName}/exports/{exportType}` | ✓ `simulator-aws/apigateway_extras.go:206::handleAPIGWGetExport` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /restapis/{restApiId}/stages/{stageName}/sdks/{sdkType}` | ✓ `simulator-aws/apigateway_extras.go:207::handleAPIGWGetSdk` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /sdktypes` | ✓ `simulator-aws/apigateway_extras.go:209::handleAPIGWListSdkTypes` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /sdktypes/{id}` | ✓ `simulator-aws/apigateway_extras.go:210::handleAPIGWGetSdkType` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /usageplans/{usagePlanId}/usage` | ✓ `simulator-aws/apigateway_extras.go:212::handleAPIGWGetUsage` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `GET /tags/{resourceArn}` | ✓ `simulator-aws/apigateway_extras.go:213::handleAPIGWGetTags` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |

## Coverage status

- Row-level SDK/Terraform cells summarize the maintained coverage matrix in `specs/SIM_TEST_COVERAGE_MATRIX.md`; detailed client files and client-family `n/a` decisions live there.
- Missing public-cloud operations that are not registered by the simulator still require a concrete BUG and a row here when discovered by a community issue or periodic audit.

<!-- HAND-WRITTEN BEGIN -->
<!-- HAND-WRITTEN END -->
