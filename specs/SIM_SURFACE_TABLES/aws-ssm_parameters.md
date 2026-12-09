# Sim surface — aws-ssm_parameters

Surface registered in `simulator-aws/ssm_associations.go` (and related files grouped under this table). Rows below are the ops the sim currently registers — extracted by `scripts/seed-surface-tables.sh` from `mux.HandleFunc(...)` calls. ✗ rows for ops not handled by the sim are added when a community-filed issue or audit surfaces them.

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
| `Action AmazonSSM.CreateAssociation` | ✓ `simulator-aws/ssm_associations.go:130::handleSSMCreateAssociation` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.CreateAssociationBatch` | ✓ `simulator-aws/ssm_associations.go:131::handleSSMCreateAssociationBatch` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DeleteAssociation` | ✓ `simulator-aws/ssm_associations.go:132::handleSSMDeleteAssociation` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeAssociation` | ✓ `simulator-aws/ssm_associations.go:133::handleSSMDescribeAssociation` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.UpdateAssociation` | ✓ `simulator-aws/ssm_associations.go:134::handleSSMUpdateAssociation` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.UpdateAssociationStatus` | ✓ `simulator-aws/ssm_associations.go:135::handleSSMUpdateAssociationStatus` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ListAssociations` | ✓ `simulator-aws/ssm_associations.go:136::handleSSMListAssociations` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ListAssociationVersions` | ✓ `simulator-aws/ssm_associations.go:137::handleSSMListAssociationVersions` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeAssociationExecutions` | ✓ `simulator-aws/ssm_associations.go:138::handleSSMDescribeAssociationExecutions` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeAssociationExecutionTargets` | ✓ `simulator-aws/ssm_associations.go:139::handleSSMDescribeAssociationExecutionTargets` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeEffectiveInstanceAssociations` | ✓ `simulator-aws/ssm_associations.go:140::handleSSMDescribeEffectiveInstanceAssociations` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeInstanceAssociationsStatus` | ✓ `simulator-aws/ssm_associations.go:141::handleSSMDescribeInstanceAssociationsStatus` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.StartAssociationsOnce` | ✓ `simulator-aws/ssm_associations.go:142::handleSSMStartAssociationsOnce` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.StartAutomationExecution` | ✓ `simulator-aws/ssm_associations.go:143::handleSSMStartAutomationExecution` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.StopAutomationExecution` | ✓ `simulator-aws/ssm_associations.go:144::handleSSMStopAutomationExecution` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetAutomationExecution` | ✓ `simulator-aws/ssm_associations.go:145::handleSSMGetAutomationExecution` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeAutomationExecutions` | ✓ `simulator-aws/ssm_associations.go:146::handleSSMDescribeAutomationExecutions` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeAutomationStepExecutions` | ✓ `simulator-aws/ssm_associations.go:147::handleSSMDescribeAutomationStepExecutions` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.SendAutomationSignal` | ✓ `simulator-aws/ssm_associations.go:148::handleSSMSendAutomationSignal` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.StartChangeRequestExecution` | ✓ `simulator-aws/ssm_associations.go:149::handleSSMStartChangeRequestExecution` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.StartExecutionPreview` | ✓ `simulator-aws/ssm_associations.go:150::handleSSMStartExecutionPreview` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetExecutionPreview` | ✓ `simulator-aws/ssm_associations.go:151::handleSSMGetExecutionPreview` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.SendCommand` | ✓ `simulator-aws/ssm_associations.go:152::handleSSMSendCommand` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.CancelCommand` | ✓ `simulator-aws/ssm_associations.go:153::handleSSMCancelCommand` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ListCommands` | ✓ `simulator-aws/ssm_associations.go:154::handleSSMListCommands` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ListCommandInvocations` | ✓ `simulator-aws/ssm_associations.go:155::handleSSMListCommandInvocations` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetCommandInvocation` | ✓ `simulator-aws/ssm_associations.go:156::handleSSMGetCommandInvocation` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.CreateCloudConnector` | ✓ `simulator-aws/ssm_cloud_connectors.go:55::handleSSMCreateCloudConnector` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetCloudConnector` | ✓ `simulator-aws/ssm_cloud_connectors.go:56::handleSSMGetCloudConnector` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ListCloudConnectors` | ✓ `simulator-aws/ssm_cloud_connectors.go:57::handleSSMListCloudConnectors` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.UpdateCloudConnector` | ✓ `simulator-aws/ssm_cloud_connectors.go:58::handleSSMUpdateCloudConnector` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DeleteCloudConnector` | ✓ `simulator-aws/ssm_cloud_connectors.go:59::handleSSMDeleteCloudConnector` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ValidateCloudConnector` | ✓ `simulator-aws/ssm_cloud_connectors.go:60::handleSSMValidateCloudConnector` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.CreateDocument` | ✓ `simulator-aws/ssm_documents.go:47::handleSSMCreateDocument` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DeleteDocument` | ✓ `simulator-aws/ssm_documents.go:48::handleSSMDeleteDocument` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeDocument` | ✓ `simulator-aws/ssm_documents.go:49::handleSSMDescribeDocument` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetDocument` | ✓ `simulator-aws/ssm_documents.go:50::handleSSMGetDocument` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ListDocuments` | ✓ `simulator-aws/ssm_documents.go:51::handleSSMListDocuments` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ListDocumentVersions` | ✓ `simulator-aws/ssm_documents.go:52::handleSSMListDocumentVersions` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.UpdateDocument` | ✓ `simulator-aws/ssm_documents.go:53::handleSSMUpdateDocument` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.UpdateDocumentDefaultVersion` | ✓ `simulator-aws/ssm_documents.go:54::handleSSMUpdateDocumentDefaultVersion` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.PutInventory` | ✓ `simulator-aws/ssm_inventory.go:119::handleSSMPutInventory` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetInventory` | ✓ `simulator-aws/ssm_inventory.go:120::handleSSMGetInventory` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetInventorySchema` | ✓ `simulator-aws/ssm_inventory.go:121::handleSSMGetInventorySchema` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DeleteInventory` | ✓ `simulator-aws/ssm_inventory.go:122::handleSSMDeleteInventory` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeInventoryDeletions` | ✓ `simulator-aws/ssm_inventory.go:123::handleSSMDescribeInventoryDeletions` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ListInventoryEntries` | ✓ `simulator-aws/ssm_inventory.go:124::handleSSMListInventoryEntries` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.PutComplianceItems` | ✓ `simulator-aws/ssm_inventory.go:125::handleSSMPutComplianceItems` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ListComplianceItems` | ✓ `simulator-aws/ssm_inventory.go:126::handleSSMListComplianceItems` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ListComplianceSummaries` | ✓ `simulator-aws/ssm_inventory.go:127::handleSSMListComplianceSummaries` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ListResourceComplianceSummaries` | ✓ `simulator-aws/ssm_inventory.go:128::handleSSMListResourceComplianceSummaries` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ListNodes` | ✓ `simulator-aws/ssm_inventory.go:129::handleSSMListNodes` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ListNodesSummary` | ✓ `simulator-aws/ssm_inventory.go:130::handleSSMListNodesSummary` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeInstanceInformation` | ✓ `simulator-aws/ssm_inventory.go:131::handleSSMDescribeInstanceInformation` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeInstanceProperties` | ✓ `simulator-aws/ssm_inventory.go:132::handleSSMDescribeInstanceProperties` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DeregisterManagedInstance` | ✓ `simulator-aws/ssm_inventory.go:133::handleSSMDeregisterManagedInstance` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.UpdateManagedInstanceRole` | ✓ `simulator-aws/ssm_inventory.go:134::handleSSMUpdateManagedInstanceRole` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeDocumentPermission` | ✓ `simulator-aws/ssm_inventory.go:135::handleSSMDescribeDocumentPermission` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ModifyDocumentPermission` | ✓ `simulator-aws/ssm_inventory.go:136::handleSSMModifyDocumentPermission` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.UpdateDocumentMetadata` | ✓ `simulator-aws/ssm_inventory.go:137::handleSSMUpdateDocumentMetadata` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ListDocumentMetadataHistory` | ✓ `simulator-aws/ssm_inventory.go:138::handleSSMListDocumentMetadataHistory` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetCalendarState` | ✓ `simulator-aws/ssm_inventory.go:139::handleSSMGetCalendarState` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetAccessToken` | ✓ `simulator-aws/ssm_inventory.go:140::handleSSMGetAccessToken` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.StartAccessRequest` | ✓ `simulator-aws/ssm_inventory.go:141::handleSSMStartAccessRequest` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.CreateMaintenanceWindow` | ✓ `simulator-aws/ssm_maintenance.go:144::handleSSMCreateMaintenanceWindow` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DeleteMaintenanceWindow` | ✓ `simulator-aws/ssm_maintenance.go:145::handleSSMDeleteMaintenanceWindow` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetMaintenanceWindow` | ✓ `simulator-aws/ssm_maintenance.go:146::handleSSMGetMaintenanceWindow` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.UpdateMaintenanceWindow` | ✓ `simulator-aws/ssm_maintenance.go:147::handleSSMUpdateMaintenanceWindow` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeMaintenanceWindows` | ✓ `simulator-aws/ssm_maintenance.go:148::handleSSMDescribeMaintenanceWindows` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.RegisterTargetWithMaintenanceWindow` | ✓ `simulator-aws/ssm_maintenance.go:149::handleSSMRegisterTarget` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.RegisterTaskWithMaintenanceWindow` | ✓ `simulator-aws/ssm_maintenance.go:150::handleSSMRegisterTask` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DeregisterTargetFromMaintenanceWindow` | ✓ `simulator-aws/ssm_maintenance.go:151::handleSSMDeregisterTarget` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DeregisterTaskFromMaintenanceWindow` | ✓ `simulator-aws/ssm_maintenance.go:152::handleSSMDeregisterTask` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeMaintenanceWindowTargets` | ✓ `simulator-aws/ssm_maintenance.go:153::handleSSMDescribeTargets` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeMaintenanceWindowTasks` | ✓ `simulator-aws/ssm_maintenance.go:154::handleSSMDescribeTasks` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.CreateOpsItem` | ✓ `simulator-aws/ssm_opsitems.go:112::handleSSMCreateOpsItem` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DeleteOpsItem` | ✓ `simulator-aws/ssm_opsitems.go:113::handleSSMDeleteOpsItem` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetOpsItem` | ✓ `simulator-aws/ssm_opsitems.go:114::handleSSMGetOpsItem` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.UpdateOpsItem` | ✓ `simulator-aws/ssm_opsitems.go:115::handleSSMUpdateOpsItem` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeOpsItems` | ✓ `simulator-aws/ssm_opsitems.go:116::handleSSMDescribeOpsItems` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.AssociateOpsItemRelatedItem` | ✓ `simulator-aws/ssm_opsitems.go:117::handleSSMAssociateOpsItemRelatedItem` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DisassociateOpsItemRelatedItem` | ✓ `simulator-aws/ssm_opsitems.go:118::handleSSMDisassociateOpsItemRelatedItem` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ListOpsItemEvents` | ✓ `simulator-aws/ssm_opsitems.go:119::handleSSMListOpsItemEvents` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ListOpsItemRelatedItems` | ✓ `simulator-aws/ssm_opsitems.go:120::handleSSMListOpsItemRelatedItems` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.CancelMaintenanceWindowExecution` | ✓ `simulator-aws/ssm_opsitems.go:122::handleSSMCancelMaintenanceWindowExecution` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeMaintenanceWindowExecutions` | ✓ `simulator-aws/ssm_opsitems.go:123::handleSSMDescribeMaintenanceWindowExecutions` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeMaintenanceWindowExecutionTasks` | ✓ `simulator-aws/ssm_opsitems.go:124::handleSSMDescribeMaintenanceWindowExecutionTasks` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeMaintenanceWindowExecutionTaskInvocations` | ✓ `simulator-aws/ssm_opsitems.go:125::handleSSMDescribeMaintenanceWindowExecutionTaskInvocations` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeMaintenanceWindowSchedule` | ✓ `simulator-aws/ssm_opsitems.go:126::handleSSMDescribeMaintenanceWindowSchedule` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeMaintenanceWindowsForTarget` | ✓ `simulator-aws/ssm_opsitems.go:127::handleSSMDescribeMaintenanceWindowsForTarget` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetMaintenanceWindowExecution` | ✓ `simulator-aws/ssm_opsitems.go:128::handleSSMGetMaintenanceWindowExecution` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetMaintenanceWindowExecutionTask` | ✓ `simulator-aws/ssm_opsitems.go:129::handleSSMGetMaintenanceWindowExecutionTask` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetMaintenanceWindowExecutionTaskInvocation` | ✓ `simulator-aws/ssm_opsitems.go:130::handleSSMGetMaintenanceWindowExecutionTaskInvocation` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetMaintenanceWindowTask` | ✓ `simulator-aws/ssm_opsitems.go:131::handleSSMGetMaintenanceWindowTask` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.UpdateMaintenanceWindowTarget` | ✓ `simulator-aws/ssm_opsitems.go:132::handleSSMUpdateMaintenanceWindowTarget` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.UpdateMaintenanceWindowTask` | ✓ `simulator-aws/ssm_opsitems.go:133::handleSSMUpdateMaintenanceWindowTask` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.StartSession` | ✓ `simulator-aws/ssm_opsitems.go:135::handleSSMStartSession` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ResumeSession` | ✓ `simulator-aws/ssm_opsitems.go:136::handleSSMResumeSession` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.TerminateSession` | ✓ `simulator-aws/ssm_opsitems.go:137::handleSSMTerminateSession` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeSessions` | ✓ `simulator-aws/ssm_opsitems.go:138::handleSSMDescribeSessions` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetConnectionStatus` | ✓ `simulator-aws/ssm_opsitems.go:139::handleSSMGetConnectionStatus` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.CreateActivation` | ✓ `simulator-aws/ssm_opsitems.go:141::handleSSMCreateActivation` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DeleteActivation` | ✓ `simulator-aws/ssm_opsitems.go:142::handleSSMDeleteActivation` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeActivations` | ✓ `simulator-aws/ssm_opsitems.go:143::handleSSMDescribeActivations` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.PutParameter` | ✓ `simulator-aws/ssm_parameters.go:167::handleSSMPutParameter` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetParameter` | ✓ `simulator-aws/ssm_parameters.go:168::handleSSMGetParameter` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetParameters` | ✓ `simulator-aws/ssm_parameters.go:169::handleSSMGetParameters` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetParametersByPath` | ✓ `simulator-aws/ssm_parameters.go:170::handleSSMGetParametersByPath` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeParameters` | ✓ `simulator-aws/ssm_parameters.go:171::handleSSMDescribeParameters` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DeleteParameter` | ✓ `simulator-aws/ssm_parameters.go:172::handleSSMDeleteParameter` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DeleteParameters` | ✓ `simulator-aws/ssm_parameters.go:173::handleSSMDeleteParameters` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.AddTagsToResource` | ✓ `simulator-aws/ssm_parameters.go:174::handleSSMAddTagsToResource` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.RemoveTagsFromResource` | ✓ `simulator-aws/ssm_parameters.go:175::handleSSMRemoveTagsFromResource` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ListTagsForResource` | ✓ `simulator-aws/ssm_parameters.go:176::handleSSMListTagsForResource` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetParameterHistory` | ✓ `simulator-aws/ssm_parameters.go:177::handleSSMGetParameterHistory` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.LabelParameterVersion` | ✓ `simulator-aws/ssm_parameters.go:178::handleSSMLabelParameterVersion` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.UnlabelParameterVersion` | ✓ `simulator-aws/ssm_parameters.go:179::handleSSMUnlabelParameterVersion` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.CreatePatchBaseline` | ✓ `simulator-aws/ssm_patch_baselines.go:49::handleSSMCreatePatchBaseline` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DeletePatchBaseline` | ✓ `simulator-aws/ssm_patch_baselines.go:50::handleSSMDeletePatchBaseline` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetPatchBaseline` | ✓ `simulator-aws/ssm_patch_baselines.go:51::handleSSMGetPatchBaseline` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.UpdatePatchBaseline` | ✓ `simulator-aws/ssm_patch_baselines.go:52::handleSSMUpdatePatchBaseline` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribePatchBaselines` | ✓ `simulator-aws/ssm_patch_baselines.go:53::handleSSMDescribePatchBaselines` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetDefaultPatchBaseline` | ✓ `simulator-aws/ssm_patch_baselines.go:54::handleSSMGetDefaultPatchBaseline` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.RegisterDefaultPatchBaseline` | ✓ `simulator-aws/ssm_patch_baselines.go:55::handleSSMRegisterDefaultPatchBaseline` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.RegisterPatchBaselineForPatchGroup` | ✓ `simulator-aws/ssm_patch_ops.go:63::handleSSMRegisterPatchBaselineForPatchGroup` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DeregisterPatchBaselineForPatchGroup` | ✓ `simulator-aws/ssm_patch_ops.go:64::handleSSMDeregisterPatchBaselineForPatchGroup` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetPatchBaselineForPatchGroup` | ✓ `simulator-aws/ssm_patch_ops.go:65::handleSSMGetPatchBaselineForPatchGroup` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribePatchGroups` | ✓ `simulator-aws/ssm_patch_ops.go:66::handleSSMDescribePatchGroups` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribePatchGroupState` | ○ `simulator-aws/ssm_patch_ops.go:67::handleSSMDescribePatchGroupState` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeAvailablePatches` | ○ `simulator-aws/ssm_patch_ops.go:68::handleSSMDescribeAvailablePatches` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeEffectivePatchesForPatchBaseline` | ✓ `simulator-aws/ssm_patch_ops.go:69::handleSSMDescribeEffectivePatchesForPatchBaseline` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeInstancePatches` | ○ `simulator-aws/ssm_patch_ops.go:70::handleSSMDescribeInstancePatches` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeInstancePatchStates` | ○ `simulator-aws/ssm_patch_ops.go:71::handleSSMDescribeInstancePatchStates` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribeInstancePatchStatesForPatchGroup` | ○ `simulator-aws/ssm_patch_ops.go:72::handleSSMDescribeInstancePatchStatesForPatchGroup` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DescribePatchProperties` | ○ `simulator-aws/ssm_patch_ops.go:73::handleSSMDescribePatchProperties` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetDeployablePatchSnapshotForInstance` | ○ `simulator-aws/ssm_patch_ops.go:74::handleSSMGetDeployablePatchSnapshotForInstance` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.CreateOpsMetadata` | ✓ `simulator-aws/ssm_patch_ops.go:75::handleSSMCreateOpsMetadata` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetOpsMetadata` | ✓ `simulator-aws/ssm_patch_ops.go:76::handleSSMGetOpsMetadata` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.UpdateOpsMetadata` | ✓ `simulator-aws/ssm_patch_ops.go:77::handleSSMUpdateOpsMetadata` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DeleteOpsMetadata` | ✓ `simulator-aws/ssm_patch_ops.go:78::handleSSMDeleteOpsMetadata` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ListOpsMetadata` | ✓ `simulator-aws/ssm_patch_ops.go:79::handleSSMListOpsMetadata` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetOpsSummary` | ○ `simulator-aws/ssm_patch_ops.go:80::handleSSMGetOpsSummary` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.PutResourcePolicy` | ✓ `simulator-aws/ssm_patch_ops.go:81::handleSSMPutResourcePolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetResourcePolicies` | ✓ `simulator-aws/ssm_patch_ops.go:82::handleSSMGetResourcePolicies` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DeleteResourcePolicy` | ✓ `simulator-aws/ssm_patch_ops.go:83::handleSSMDeleteResourcePolicy` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.CreateResourceDataSync` | ✓ `simulator-aws/ssm_resource_data_sync.go:32::handleSSMCreateResourceDataSync` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.DeleteResourceDataSync` | ✓ `simulator-aws/ssm_resource_data_sync.go:33::handleSSMDeleteResourceDataSync` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ListResourceDataSync` | ✓ `simulator-aws/ssm_resource_data_sync.go:34::handleSSMListResourceDataSync` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.UpdateResourceDataSync` | ✓ `simulator-aws/ssm_resource_data_sync.go:35::handleSSMUpdateResourceDataSync` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.GetServiceSetting` | ✓ `simulator-aws/ssm_service_settings.go:30::handleSSMGetServiceSetting` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.UpdateServiceSetting` | ✓ `simulator-aws/ssm_service_settings.go:31::handleSSMUpdateServiceSetting` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |
| `Action AmazonSSM.ResetServiceSetting` | ✓ `simulator-aws/ssm_service_settings.go:32::handleSSMResetServiceSetting` | ✓ (direct; see coverage matrix) | ✓ (direct; see coverage matrix) | n/a | |

## Coverage status

- Row-level SDK/Terraform cells summarize the maintained coverage matrix in `specs/SIM_TEST_COVERAGE_MATRIX.md`; detailed client files and client-family `n/a` decisions live there.
- Missing public-cloud operations that are not registered by the simulator still require a concrete BUG and a row here when discovered by a community issue or periodic audit.

<!-- HAND-WRITTEN BEGIN -->
<!-- HAND-WRITTEN END -->
