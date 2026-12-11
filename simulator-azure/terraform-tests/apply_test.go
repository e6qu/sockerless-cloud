package azure_tf_test

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestTerraformApplyDestroy provisions the shared stack through azurerm, which
// bootstraps from the simulator's /metadata/endpoints, token endpoint and JWKS,
// asserts the canonical resource ID paths, and destroys it. The
// Microsoft.Subscription alias slice runs in TestTerraformSubscriptionApplyDestroy:
// each azurerm_subscription create and cancel sits through the provider's fixed
// StateChangeConf settle delays, too slow for this stack's budget.
func TestTerraformApplyDestroy(t *testing.T) {
	dir := tfStackWorkspace(t)
	nodeAppPackageURL = serveZipPackage(t, map[string]string{
		"server.js": `require("http").createServer((req, res) => res.end("node " + process.version + " " + req.url)).listen(process.env.PORT)`,
	})
	nodeFunctionPackageURL = serveZipPackage(t, map[string]string{
		"host.json": `{"version":"2.0"}`,
		"hello/function.json": `{"bindings":[` +
			`{"type":"httpTrigger","direction":"in","name":"req","authLevel":"function","methods":["get"]},` +
			`{"type":"http","direction":"out","name":"res"}]}`,
		"hello/index.js": `module.exports = async function (context, req) {` +
			` context.res = { body: "hello from " + process.env.WEBSITE_SITE_NAME + " on node " + process.version }; };`,
	})
	appGatewayEchoIP, appGatewayEchoPort = serveHeaderEcho(t)
	zipAppPackagePath = writeZipPackage(t, map[string]string{
		"server.js": `require("http").createServer((req, res) => res.end("zip deployed on node " + process.version + " " + req.url)).listen(process.env.PORT)`,
	})
	out, err := runTimed(t, "terraform init", terraformCmd(dir, "init"))
	require.NoError(t, err, "terraform init failed:\n%s", out)

	out, err = runTimed(t, "terraform apply", terraformCmd(dir, "apply", "-auto-approve"))
	require.NoError(t, err, "terraform apply failed:\n%s", out)

	// A second plan must show no drift: -detailed-exitcode exits 2 on drift, which
	// runTimed surfaces as an error.
	out, err = runTimed(t, "terraform plan", terraformCmd(dir, "plan", "-detailed-exitcode"))
	require.NoError(t, err, "terraform plan showed drift after apply (not idempotent):\n%s", out)

	outputs := readOutputs(t, dir)

	rgID := outputs.must(t, "resource_group_id")
	require.True(t, strings.HasSuffix(rgID, "/resourceGroups/tf-test-rg"),
		"resource group id must end with /resourceGroups/{name}; got %s", rgID)

	vnetID := outputs.must(t, "vnet_id")
	require.Contains(t, vnetID, "/resourceGroups/tf-test-rg/providers/Microsoft.Network/virtualNetworks/tf-test-vnet",
		"vnet id must include the canonical ARM path; got %s", vnetID)

	subnetID := outputs.must(t, "subnet_id")
	require.Equal(t, "false", outputs.must(t, "subnet_private_default_outbound_access"))
	require.Contains(t, subnetID, "/virtualNetworks/tf-test-vnet/subnets/tf-test-subnet",
		"subnet id must include the canonical ARM path; got %s", subnetID)

	nsgID := outputs.must(t, "nsg_id")
	require.Contains(t, nsgID, "/networkSecurityGroups/tf-test-nsg",
		"nsg id must include the canonical ARM path; got %s", nsgID)

	nsgRuleID := outputs.must(t, "nsg_rule_id")
	require.Contains(t, nsgRuleID, "/networkSecurityGroups/tf-test-nsg/securityRules/allow-ssh",
		"nsg rule id must include the canonical ARM path; got %s", nsgRuleID)

	storageID := outputs.must(t, "storage_account_id")
	require.Contains(t, storageID, "/providers/Microsoft.Storage/storageAccounts/tftestsa12345",
		"storage account id must include the canonical ARM path; got %s", storageID)

	blobEndpoint := outputs.must(t, "storage_account_blob_endpoint")
	require.True(t, strings.Contains(blobEndpoint, "tftestsa12345.blob."),
		"blob endpoint must include account subdomain (azurerm storage SDK parses URLs this way); got %s", blobEndpoint)

	assertBlobCORSPreflight(t, blobEndpoint)
	require.Equal(t, "true", outputs.must(t, "storage_account_versioning_enabled"))
	require.Equal(t, "true", outputs.must(t, "storage_account_last_access_time_enabled"))
	require.Equal(t, "cool-idle", outputs.must(t, "storage_management_policy_rule"))
	require.Equal(t, "Archive", outputs.must(t, "storage_blob_archived_tier"))
	assertBlobListedAsCurrentVersion(t, blobEndpoint, outputs.must(t, "storage_account_versioned_listing_sas"))
	assertContainerHasImmutabilityPolicy(t, blobEndpoint, outputs.must(t, "storage_account_versioned_listing_sas"))
	require.Equal(t, "Unlocked/1", outputs.must(t, "storage_account_worm_policy"))
	assertContainerSupportsVersionLevelWorm(t, outputs.must(t, "storage_account_worm_blob_endpoint"), outputs.must(t, "storage_account_worm_sas"))

	kvID := outputs.must(t, "key_vault_id")
	require.Contains(t, kvID, "/providers/Microsoft.KeyVault/vaults/tf-test-kv",
		"key vault id must include the canonical ARM path; got %s", kvID)

	kvURI := outputs.must(t, "key_vault_uri")
	require.True(t, strings.Contains(kvURI, "tf-test-kv.vault."),
		"vault uri must include vault subdomain (azurerm/keyvault SDK parses URLs this way); got %s", kvURI)

	// Assert each canonical ARM path, so a provider or SDK upgrade that mangles a
	// URL fails here.
	azrmRG := outputs.must(t, "azrm_resource_group_id")
	require.True(t, strings.HasSuffix(azrmRG, "/resourceGroups/tf-azrm-rg"),
		"azurerm RG id must end with /resourceGroups/{name}; got %s", azrmRG)

	azrmPG := outputs.must(t, "azrm_postgresql_flexible_server_id")
	require.Contains(t, azrmPG, "/providers/Microsoft.DBforPostgreSQL/flexibleServers/tf-azrm-pg",
		"Azure Database for PostgreSQL flexible server id must include canonical ARM path; got %s", azrmPG)
	azrmPGDatabase := outputs.must(t, "azrm_postgresql_flexible_server_database_id")
	require.Contains(t, azrmPGDatabase, "/flexibleServers/tf-azrm-pg/databases/tfapp",
		"Azure Database for PostgreSQL database id must include canonical ARM path; got %s", azrmPGDatabase)
	azrmPGFirewallRule := outputs.must(t, "azrm_postgresql_flexible_server_firewall_rule_id")
	require.Contains(t, azrmPGFirewallRule, "/flexibleServers/tf-azrm-pg/firewallRules/allow-ci",
		"Azure Database for PostgreSQL firewall rule id must include canonical ARM path; got %s", azrmPGFirewallRule)

	// Network Watcher names the file it will write under the account's
	// network-watcher-logs container.
	capturePath := outputs.must(t, "azrm_vm_capture_storage_path")
	require.Contains(t, capturePath, "/network-watcher-logs/subscriptions/",
		"a capture into a storage account reports the blob it writes; got %s", capturePath)
	require.True(t, strings.HasSuffix(capturePath, ".cap"), "a capture file is a .cap file; got %s", capturePath)

	azrmACR := outputs.must(t, "azrm_acr_id")
	require.Contains(t, azrmACR, "/providers/Microsoft.ContainerRegistry/registries/tfazrmacr",
		"azurerm ACR id must include canonical ARM path; got %s", azrmACR)

	// The registry's data plane refuses an unauthenticated read with the Docker
	// Registry v2 Bearer challenge naming its token service, and accepts the
	// admin_username/admin_password the provider surfaces.
	assertACRDataPlaneAuthenticates(t,
		outputs.must(t, "azrm_acr_login_server"),
		outputs.must(t, "azrm_acr_admin_username"),
		outputs.must(t, "azrm_acr_admin_password"))

	// The run-now resource exists only once its TaskRunRequest run reached
	// Succeeded.
	azrmTask := outputs.must(t, "azrm_acr_task_id")
	require.Contains(t, azrmTask, "/registries/tfazrmacr/tasks/tfazrmtask",
		"azurerm ACR task id must include canonical ARM path; got %s", azrmTask)
	azrmTaskRun := outputs.must(t, "azrm_acr_task_run_now_id")
	require.Contains(t, azrmTaskRun, "/registries/tfazrmacr/tasks/tfazrmtask",
		"azurerm ACR task run-now id names the task it ran; got %s", azrmTaskRun)

	azrmRedisHost := outputs.must(t, "azrm_redis_cache_hostname")
	require.Contains(t, azrmRedisHost, "tfazrmredis.redis.cache.",
		"azurerm Redis hostname must include Azure Cache for Redis host shape; got %s", azrmRedisHost)

	azrmRedisFW := outputs.must(t, "azrm_redis_firewall_rule_id")
	require.Contains(t, strings.ToLower(azrmRedisFW), "/providers/microsoft.cache/redis/tfazrmredis/firewallrules/allow_ci",
		"azurerm Redis firewall rule id must include canonical ARM path; got %s", azrmRedisFW)

	azrmUAI := outputs.must(t, "azrm_uai_id")
	require.Contains(t, azrmUAI, "/providers/Microsoft.ManagedIdentity/userAssignedIdentities/tf-azrm-uai",
		"azurerm managed identity id must include canonical ARM path; got %s", azrmUAI)

	azrmVMPrincipal := outputs.must(t, "azrm_vm_principal_id")
	require.Regexp(t, `^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`, azrmVMPrincipal,
		"the machine's system-assigned identity reads back with its principal; got %q", azrmVMPrincipal)

	azrmLB := outputs.must(t, "azrm_lb_id")
	require.Contains(t, azrmLB, "/providers/Microsoft.Network/loadBalancers/tf-azrm-lb",
		"azurerm Load Balancer id must include canonical ARM path; got %s", azrmLB)

	azrmLBBackend := outputs.must(t, "azrm_lb_backend_pool_id")
	require.Contains(t, azrmLBBackend, "/loadBalancers/tf-azrm-lb/backendAddressPools/backend",
		"azurerm Load Balancer backend pool id must include child ARM path; got %s", azrmLBBackend)

	azrmLBProbe := outputs.must(t, "azrm_lb_probe_id")
	require.Contains(t, azrmLBProbe, "/loadBalancers/tf-azrm-lb/probes/tcp-probe",
		"azurerm Load Balancer probe id must include child ARM path; got %s", azrmLBProbe)

	azrmLBRule := outputs.must(t, "azrm_lb_rule_id")
	require.Contains(t, azrmLBRule, "/loadBalancers/tf-azrm-lb/loadBalancingRules/http-rule",
		"azurerm Load Balancer rule id must include child ARM path; got %s", azrmLBRule)

	azrmNAT := outputs.must(t, "azrm_nat_gateway_id")
	require.Contains(t, azrmNAT, "/providers/Microsoft.Network/natGateways/tf-azrm-nat",
		"azurerm NAT Gateway id must include canonical ARM path; got %s", azrmNAT)

	azrmNATPrefix := outputs.must(t, "azrm_nat_public_ip_prefix_id")
	require.Contains(t, azrmNATPrefix, "/providers/Microsoft.Network/publicIPPrefixes/tf-azrm-nat-prefix",
		"azurerm Public IP Prefix id must include canonical ARM path; got %s", azrmNATPrefix)

	azrmNATSubnet := outputs.must(t, "azrm_nat_subnet_id")
	require.Contains(t, azrmNATSubnet, "/virtualNetworks/tf-azrm-nat-vnet/subnets/tf-azrm-nat-subnet",
		"azurerm subnet NAT association must keep the associated subnet id; got %s", azrmNATSubnet)

	azrmDNS := outputs.must(t, "azrm_private_dns_zone_id")
	require.Contains(t, azrmDNS, "/providers/Microsoft.Network/privateDnsZones/tf-azrm.internal",
		"azurerm private DNS zone id must include canonical ARM path; got %s", azrmDNS)

	azrmPublicDNS := outputs.must(t, "azrm_public_dns_zone_id")
	require.Contains(t, azrmPublicDNS, "/providers/Microsoft.Network/dnsZones/tf-azrm.example.com",
		"azurerm public DNS zone id must include canonical ARM path; got %s", azrmPublicDNS)

	azrmPublicDNSA := outputs.must(t, "azrm_public_dns_a_record_id")
	require.Contains(t, azrmPublicDNSA, "/providers/Microsoft.Network/dnsZones/tf-azrm.example.com/A/www",
		"azurerm public DNS A record id must include canonical ARM path; got %s", azrmPublicDNSA)

	azrmServiceBusNamespace := outputs.must(t, "azrm_servicebus_namespace_id")
	require.Contains(t, azrmServiceBusNamespace, "/providers/Microsoft.ServiceBus/namespaces/tfazrmsbns",
		"azurerm Service Bus namespace id must include canonical ARM path; got %s", azrmServiceBusNamespace)

	azrmServiceBusQueue := outputs.must(t, "azrm_servicebus_queue_id")
	require.Contains(t, azrmServiceBusQueue, "/providers/Microsoft.ServiceBus/namespaces/tfazrmsbns/queues/tfazrmsbqueue",
		"azurerm Service Bus queue id must include canonical ARM path; got %s", azrmServiceBusQueue)

	azrmEventGridEndpoint := outputs.must(t, "azrm_eventgrid_topic_endpoint")
	require.Contains(t, azrmEventGridEndpoint, "/api/events",
		"azurerm Event Grid topic endpoint must be a publish endpoint; got %s", azrmEventGridEndpoint)

	azrmCosmosEndpoint := outputs.must(t, "azrm_cosmosdb_account_endpoint")
	require.Contains(t, azrmCosmosEndpoint, "tfazrmcosmos.documents.",
		"azurerm Cosmos DB endpoint must include account documents host; got %s", azrmCosmosEndpoint)

	azrmCosmosContainer := outputs.must(t, "azrm_cosmosdb_sql_container_id")
	require.Contains(t, azrmCosmosContainer, "/providers/Microsoft.DocumentDB/databaseAccounts/tfazrmcosmos/sqlDatabases/tfappdb/containers/users",
		"azurerm Cosmos SQL container id must include canonical ARM path; got %s", azrmCosmosContainer)

	azrmCosmosTable := outputs.must(t, "azrm_cosmosdb_table_id")
	require.Contains(t, azrmCosmosTable, "/providers/Microsoft.DocumentDB/databaseAccounts/tfazrmcosmos/tables/tfcosmostable",
		"azurerm Cosmos table id must include canonical ARM path; got %s", azrmCosmosTable)

	azrmKVPolicy := outputs.must(t, "azrm_key_vault_access_policy_id")
	require.Contains(t, strings.ToLower(azrmKVPolicy), "/providers/microsoft.keyvault/vaults/tf-azrm-kv",
		"azurerm Key Vault access policy id must include vault ARM path; got %s", azrmKVPolicy)

	azrmKVKey := outputs.must(t, "azrm_key_vault_key_id")
	require.Contains(t, azrmKVKey, "tf-azrm-kv.vault.",
		"azurerm Key Vault key id must be data-plane URL-shaped; got %s", azrmKVKey)
	require.Contains(t, azrmKVKey, "/keys/tf-azrm-key/",
		"azurerm Key Vault key id must include key name and version; got %s", azrmKVKey)

	require.Equal(t, "P-256K", outputs.must(t, "azrm_key_vault_ec_key_curve"))
	ecX, err := base64.RawURLEncoding.DecodeString(outputs.must(t, "azrm_key_vault_ec_key_x"))
	require.NoError(t, err, "azurerm reports the JWK x coordinate base64url-encoded")
	require.Len(t, ecX, 32, "a P-256K key's x spans the curve's 32-byte field")

	azrmKVCert := outputs.must(t, "azrm_key_vault_certificate_id")
	require.Contains(t, azrmKVCert, "tf-azrm-kv.vault.",
		"azurerm Key Vault certificate id must be data-plane URL-shaped; got %s", azrmKVCert)
	require.Contains(t, azrmKVCert, "/certificates/tf-azrm-cert/",
		"azurerm Key Vault certificate id must include certificate name and version; got %s", azrmKVCert)

	azrmLAW := outputs.must(t, "azrm_law_id")
	require.Contains(t, azrmLAW, "/providers/Microsoft.OperationalInsights/workspaces/tf-azrm-law",
		"azurerm Log Analytics workspace id must include canonical ARM path; got %s", azrmLAW)
	require.Contains(t, outputs.must(t, "azrm_node_app_diagnostic_setting_id"),
		"/providers/Microsoft.Web/sites/tf-azrm-node-app|tf-azrm-node-app-logs",
		"the diagnostic setting's id names the site it is on and the setting")

	azrmTable := outputs.must(t, "azrm_law_table_id")
	require.Contains(t, azrmTable, "/workspaces/tf-azrm-law/tables/TfEvents_CL",
		"azurerm custom log table id must name its workspace; got %s", azrmTable)
	require.NotEmpty(t, outputs.must(t, "azrm_dce_logs_ingestion_endpoint"),
		"a data collection endpoint reports its logs ingestion endpoint")
	require.Regexp(t, `^dcr-[0-9a-f]{32}$`, outputs.must(t, "azrm_dcr_immutable_id"),
		"a data collection rule reports the immutable id uploads name it by")

	azrmAI := outputs.must(t, "azrm_appins_id")
	require.Contains(t, azrmAI, "/providers/Microsoft.Insights/components/tf-azrm-ai",
		"azurerm Application Insights id must include canonical ARM path; got %s", azrmAI)

	azrmCAE := outputs.must(t, "azrm_container_app_env_id")
	require.Contains(t, azrmCAE, "/providers/Microsoft.App/managedEnvironments/tf-azrm-cae",
		"azurerm Container App Environment id must include canonical ARM path; got %s", azrmCAE)

	azrmCA := outputs.must(t, "azrm_container_app_id")
	require.Contains(t, azrmCA, "/providers/Microsoft.App/containerApps/tf-azrm-ca",
		"azurerm Container App id must include canonical ARM path; got %s", azrmCA)

	multiRevision := outputs.must(t, "azrm_container_app_multi_latest_revision_name")
	require.Regexp(t, `^tf-azrm-ca-multi--[a-z0-9]{7}$`, multiRevision,
		"a container app's first revision is named after the app with a random suffix")
	multiIngress := outputs.must(t, "azrm_container_app_multi_ingress_fqdn")
	require.True(t, strings.HasPrefix(multiIngress, "tf-azrm-ca-multi."),
		"a container app's ingress answers on the app's own FQDN; got %s", multiIngress)
	require.Equal(t, multiRevision+strings.TrimPrefix(multiIngress, "tf-azrm-ca-multi"),
		outputs.must(t, "azrm_container_app_multi_latest_revision_fqdn"),
		"the latest revision answers on its own FQDN beside the app's")

	azrmCAJ := outputs.must(t, "azrm_container_app_job_id")
	require.Contains(t, azrmCAJ, "/providers/Microsoft.App/jobs/tf-azrm-caj",
		"azurerm Container App Job id must include canonical ARM path; got %s", azrmCAJ)
	var eventScale struct {
		MaxExecutions   int `json:"max_executions"`
		PollingInterval int `json:"polling_interval_in_seconds"`
		Rules           []struct {
			Type     string            `json:"custom_rule_type"`
			Metadata map[string]string `json:"metadata"`
		} `json:"rules"`
	}
	require.NoError(t, json.Unmarshal([]byte(outputs.must(t, "azrm_container_app_event_job_scale")), &eventScale))
	require.Equal(t, 5, eventScale.MaxExecutions)
	require.Equal(t, 10, eventScale.PollingInterval)
	require.Len(t, eventScale.Rules, 1, "the event-driven job's scale rule reads back")
	require.Equal(t, "azure-queue", eventScale.Rules[0].Type)
	require.Equal(t, "1", eventScale.Rules[0].Metadata["queueLength"])

	azrmCAEStorage := outputs.must(t, "azrm_container_app_env_storage_id")
	require.Contains(t, azrmCAEStorage,
		"/providers/Microsoft.App/managedEnvironments/tf-azrm-cae/storages/tfazrmcaestorage",
		"azurerm Container App Environment storage id must include canonical ARM path; got %s", azrmCAEStorage)

	azrmLogic := outputs.must(t, "azrm_logic_app_workflow_id")
	require.Contains(t, azrmLogic, "/providers/Microsoft.Logic/workflows/tf-azrm-logic",
		"azurerm Logic App workflow id must include canonical ARM path; got %s", azrmLogic)

	azrmACI := outputs.must(t, "azrm_container_group_id")
	require.Contains(t, azrmACI, "/providers/Microsoft.ContainerInstance/containerGroups/tf-azrm-aci",
		"azurerm container group id must include canonical ARM path; got %s", azrmACI)

	azrmSP := outputs.must(t, "azrm_service_plan_id")
	// terraform-provider-azurerm stores Microsoft.Web/serverfarms as `serverFarms`
	// in state while the simulator answers lowercase, so compare case-insensitively.
	require.Contains(t, strings.ToLower(azrmSP), "/providers/microsoft.web/serverfarms/tf-azrm-sp",
		"azurerm Service Plan id must include canonical ARM path (case-insensitive); got %s", azrmSP)

	azrmST := outputs.must(t, "azrm_storage_account_id")
	require.Contains(t, azrmST, "/providers/Microsoft.Storage/storageAccounts/tfazrmst12345",
		"azurerm storage account id must include canonical ARM path; got %s", azrmST)

	azrmStorageContainer := outputs.must(t, "azrm_storage_container_id")
	require.Contains(t, azrmStorageContainer,
		"/providers/Microsoft.Storage/storageAccounts/tfazrmst12345/blobServices/default/containers/tfazrmcontainer",
		"azurerm storage container id must include the canonical ARM path; got %s", azrmStorageContainer)

	azrmStorageTable := outputs.must(t, "azrm_storage_table_id")
	require.Contains(t, azrmStorageTable,
		"/providers/Microsoft.Storage/storageAccounts/tfazrmst12345/tableServices/default/tables/tfazrmstable",
		"azurerm storage table id must include the canonical ARM path; got %s", azrmStorageTable)

	azrmStorageShare := outputs.must(t, "azrm_storage_share_id")
	require.Contains(t, azrmStorageShare,
		"/providers/Microsoft.Storage/storageAccounts/tfazrmst12345/fileServices/default/shares/tfazrmshare",
		"azurerm storage share id must include the canonical ARM path; got %s", azrmStorageShare)

	// The provider reads the nested directory back inside its share on every
	// refresh, so the clean plan above also proves Get Directory Properties
	// answers below the share root.
	azrmShareDirectory := outputs.must(t, "azrm_storage_share_directory_id")
	require.Contains(t, azrmShareDirectory, "tfazrmshare",
		"azurerm storage share directory id must address the share it lives in; got %s", azrmShareDirectory)
	require.Contains(t, azrmShareDirectory, "artifacts",
		"azurerm storage share directory id must name the nested directory; got %s", azrmShareDirectory)
	require.Equal(t, "build/artifacts", outputs.must(t, "azrm_storage_share_directory_name"),
		"the nested directory must be created below the share root, not at it")

	azrmFA := outputs.must(t, "azrm_function_app_id")
	require.Contains(t, azrmFA, "/providers/Microsoft.Web/sites/tf-azrm-fa",
		"azurerm Function App id must include canonical ARM path; got %s", azrmFA)

	azrmSwiftSubnet := outputs.must(t, "azrm_swift_subnet_id")
	require.Contains(t, azrmSwiftSubnet, "/virtualNetworks/tf-azrm-swift-vnet/subnets/tf-azrm-swift-subnet",
		"azurerm App Service swift subnet id must include the canonical ARM path; got %s", azrmSwiftSubnet)

	// The site reports its regional integration as virtual_network_subnet_id,
	// which keeps the modern spelling idempotent.
	azrmSwiftIntegration := outputs.must(t, "azrm_swift_integration_subnet_id")
	require.Equal(t, azrmSwiftSubnet, azrmSwiftIntegration,
		"the site must report the subnet its regional integration uses; got %s", azrmSwiftIntegration)

	azrmAPIM := outputs.must(t, "azrm_apim_id")
	require.Contains(t, azrmAPIM, "/providers/Microsoft.ApiManagement/service/tf-azrm-apim",
		"azurerm API Management id must include canonical ARM path; got %s", azrmAPIM)

	azrmAPIMGateway := outputs.must(t, "azrm_apim_gateway_url")
	require.Contains(t, azrmAPIMGateway, "tf-azrm-apim",
		"APIM gateway_url must reference the service name (round-trips properties.gatewayUrl); got %s", azrmAPIMGateway)

	azrmAPIMApi := outputs.must(t, "azrm_apim_api_id")
	require.Contains(t, azrmAPIMApi, "/service/tf-azrm-apim/apis/tf-azrm-api",
		"APIM API id must include the service+api path; got %s", azrmAPIMApi)

	azrmAPIMProduct := outputs.must(t, "azrm_apim_product_id")
	require.Contains(t, azrmAPIMProduct, "/service/tf-azrm-apim/products/tf-azrm-product",
		"APIM product id must include the service+product path; got %s", azrmAPIMProduct)

	azrmAPIMSub := outputs.must(t, "azrm_apim_subscription_id")
	require.Contains(t, azrmAPIMSub, "/service/tf-azrm-apim/subscriptions/",
		"APIM subscription id must include the service+subscription path; got %s", azrmAPIMSub)

	azrmASG := outputs.must(t, "azrm_application_security_group_id")
	require.Contains(t, azrmASG, "/providers/Microsoft.Network/applicationSecurityGroups/tf-azrm-asg",
		"application security group id must include canonical ARM path; got %s", azrmASG)

	azrmPLS := outputs.must(t, "azrm_private_link_service_id")
	require.Contains(t, azrmPLS, "/providers/Microsoft.Network/privateLinkServices/tf-azrm-pls",
		"private link service id must include canonical ARM path; got %s", azrmPLS)

	azrmPLSAlias := outputs.must(t, "azrm_private_link_service_alias")
	require.Contains(t, azrmPLSAlias, "tf-azrm-pls.",
		"private link service alias must be minted from the service name; got %s", azrmPLSAlias)

	azrmPE := outputs.must(t, "azrm_private_endpoint_id")
	require.Contains(t, azrmPE, "/providers/Microsoft.Network/privateEndpoints/tf-azrm-pe",
		"private endpoint id must include canonical ARM path; got %s", azrmPE)

	// The endpoint's address comes from its subnet's prefix.
	azrmPEIP := outputs.must(t, "azrm_private_endpoint_private_ip")
	require.True(t, strings.HasPrefix(azrmPEIP, "10.95.2."),
		"private endpoint address must come from its own subnet 10.95.2.0/24; got %s", azrmPEIP)

	azrmPENIC := outputs.must(t, "azrm_private_endpoint_nic_id")
	require.Contains(t, azrmPENIC, "/providers/Microsoft.Network/networkInterfaces/",
		"private endpoint must own an ordinary network interface; got %s", azrmPENIC)

	azrmKVPE := outputs.must(t, "azrm_kv_private_endpoint_id")
	require.Contains(t, azrmKVPE, "/providers/Microsoft.Network/privateEndpoints/tf-azrm-kv-pe",
		"Key Vault private endpoint id must include canonical ARM path; got %s", azrmKVPE)

	azrmKVPEFqdn := outputs.must(t, "azrm_kv_private_endpoint_custom_dns_fqdn")
	require.Equal(t, "tf-azrm-kv.vault.azure.net", azrmKVPEFqdn,
		"the endpoint must publish the vault's own fully-qualified name; got %s", azrmKVPEFqdn)

	azrmKVPEZoneGroup := outputs.must(t, "azrm_kv_private_endpoint_dns_zone_group_id")
	require.Contains(t, azrmKVPEZoneGroup, "/privateEndpoints/tf-azrm-kv-pe/privateDnsZoneGroups/default",
		"private DNS zone group id must include the child ARM path; got %s", azrmKVPEZoneGroup)

	azrmNetworkProfile := outputs.must(t, "azrm_network_profile_id")
	require.Contains(t, azrmNetworkProfile, "/providers/Microsoft.Network/networkProfiles/tf-azrm-np",
		"network profile id must include canonical ARM path; got %s", azrmNetworkProfile)

	azrmSEP := outputs.must(t, "azrm_subnet_service_endpoint_storage_policy_id")
	require.Contains(t, azrmSEP, "/providers/Microsoft.Network/serviceEndpointPolicies/tf-azrm-sep",
		"service endpoint policy id must include canonical ARM path; got %s", azrmSEP)

	assertApplicationGatewayForwardedHeaders(t, outputs.must(t, "azrm_application_gateway_frontend_ip"))

	azrmAppGateway := outputs.must(t, "azrm_application_gateway_id")
	require.Contains(t, azrmAppGateway, "/providers/Microsoft.Network/applicationGateways/tf-azrm-appgw",
		"application gateway id must include canonical ARM path; got %s", azrmAppGateway)
	// The provider reads the gateway's child IDs, addressed under the gateway,
	// straight from the create; the whole declared set must come back, since a
	// per-element shape check would pass a gateway that dropped a pool.
	require.ElementsMatch(t,
		[]string{
			azrmAppGateway + "/backendAddressPools/web",
			azrmAppGateway + "/backendAddressPools/api",
		},
		outputs.mustList(t, "azrm_application_gateway_backend_pool_ids"),
		"the gateway must report both declared backend pools, addressed under itself")
	require.ElementsMatch(t,
		[]string{azrmAppGateway + "/httpListeners/listener"},
		outputs.mustList(t, "azrm_application_gateway_listener_ids"),
		"the gateway must report its declared listener, addressed under itself")

	require.ElementsMatch(t, []string{"10.0.0.0/16", "10.111.0.0/16"}, outputs.mustList(t, "azrm_vnet_address_space"),
		"the virtual network reports both address prefixes")
	require.True(t, strings.HasPrefix(outputs.must(t, "azrm_vm_nic_private_ip_address"), "10.111.1."),
		"the machine's interface in the second prefix's subnet takes an address there; got %s", outputs.must(t, "azrm_vm_nic_private_ip_address"))

	multiIPPrimary := outputs.must(t, "azrm_multi_ip_nic_primary_private_ip_address")
	multiIPAddresses := outputs.mustList(t, "azrm_multi_ip_nic_private_ip_addresses")
	require.Len(t, multiIPAddresses, 2, "the interface reports an address per IP configuration")
	require.Contains(t, multiIPAddresses, multiIPPrimary)
	require.Contains(t, multiIPAddresses, "10.0.1.40", "the static secondary holds the address it asked for")
	require.NotEqual(t, multiIPAddresses[0], multiIPAddresses[1], "each IP configuration holds an address of its own")

	require.NotEmpty(t, outputs.must(t, "azrm_platform_image_version"),
		"the platform image data source must resolve a version from the catalog")

	azrmNetworkWatcher := outputs.must(t, "azrm_network_watcher_id")
	require.Contains(t, azrmNetworkWatcher, "/providers/Microsoft.Network/networkWatchers/tf-azrm-network-watcher",
		"network watcher id must include canonical ARM path; got %s", azrmNetworkWatcher)

	azrmNetworkManager := outputs.must(t, "azrm_network_manager_id")
	require.Contains(t, azrmNetworkManager, "/providers/Microsoft.Network/networkManagers/tf-azrm-network-manager",
		"network manager id must include canonical ARM path; got %s", azrmNetworkManager)
	require.ElementsMatch(t, []string{"Connectivity", "SecurityAdmin"},
		outputs.mustList(t, "azrm_network_manager_scope_accesses"),
		"the manager must report the configuration kinds it was given access to")

	azrmASE := outputs.must(t, "azrm_app_service_environment_id")
	require.Contains(t, azrmASE, "/providers/Microsoft.Web/hostingEnvironments/tf-azrm-ase",
		"App Service Environment id must include canonical ARM path; got %s", azrmASE)
	require.Equal(t, "tf-azrm-ase.appserviceenvironment.net",
		outputs.must(t, "azrm_app_service_environment_dns_suffix"),
		"an internally load-balanced environment publishes the internal domain suffix")
	require.Equal(t, []string{"10.95.1.4"},
		outputs.mustList(t, "azrm_app_service_environment_internal_inbound_ip_addresses"),
		"the environment answers on an address out of its own subnet")

	assertContainerFunctionAppServes(t,
		outputs.must(t, "azrm_container_function_app_hostname"),
		outputs.must(t, "azrm_container_function_app_command_line"))

	assertStackWebAppsServe(t,
		outputs.must(t, "azrm_node_web_app_hostname"),
		outputs.must(t, "azrm_python_web_app_hostname"))
	assertZipDeployedWebAppServes(t, outputs.must(t, "azrm_zip_web_app_hostname"))
	assertNodeFunctionAppServes(t,
		outputs.must(t, "azrm_node_function_app_hostname"),
		outputs.must(t, "azrm_node_function_app_default_key"))
	require.Regexp(t, `^[A-Za-z0-9_-]{44}AzFu[A-Za-z0-9_-]{6}==$`,
		outputs.must(t, "azrm_node_blob_function_app_master_key"),
		"the host key data source reads the master key the host keeps in its blob secret store")

	out, err = runTimed(t, "terraform destroy", terraformCmd(dir, "destroy", "-auto-approve"))
	require.NoError(t, err, "terraform destroy failed:\n%s", out)
}

// assertContainerFunctionAppServes requests the container function app's
// hostname: the startup command ran on the image's entrypoint, on
// WEBSITES_PORT.
func assertContainerFunctionAppServes(t *testing.T, hostname, commandLine string) {
	t.Helper()
	require.Equal(t, "tf-azrm-container-fa.azurewebsites.net", hostname)
	require.Contains(t, commandLine, "from-the-terraform-startup-command",
		"the provider reads the startup command back")
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/", simPort), nil)
	require.NoError(t, err)
	req.Host = hostname
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, "body: %s", body)
	require.Equal(t, "from-the-terraform-startup-command", strings.TrimSpace(string(body)))
}

// zipAppPackagePath is the local package the zip-deployed web app's
// zip_deploy_file names, passed as the zip_app_package_path variable.
var zipAppPackagePath string

func writeZipPackage(t *testing.T, files map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		f, err := zw.Create(name)
		require.NoError(t, err)
		_, err = f.Write([]byte(content))
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	p := filepath.Join(t.TempDir(), "zip-app.zip")
	require.NoError(t, os.WriteFile(p, buf.Bytes(), 0o644))
	return p
}

// assertZipDeployedWebAppServes: the web app answers from the package the
// provider published through its SCM site, on the platform's Node 20 image.
func assertZipDeployedWebAppServes(t *testing.T, host string) {
	t.Helper()
	require.Equal(t, "tf-azrm-zip-app.azurewebsites.net", host)
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/from-zip-deploy", simPort), nil)
	require.NoError(t, err)
	req.Host = host
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode, "body: %s", body)
	require.Regexp(t, `^zip deployed on node v20\.\d+\.\d+ /from-zip-deploy$`, string(body))
}

// nodeFunctionPackageURL is the package the Node function app's
// WEBSITE_RUN_FROM_PACKAGE names, passed as the node_function_package_url
// variable.
var nodeFunctionPackageURL string

// assertNodeFunctionAppServes: the Azure Functions host refuses the function
// without a key and runs it, on Node 22, with the default host key the
// provider's data source read.
func assertNodeFunctionAppServes(t *testing.T, host, defaultKey string) {
	t.Helper()
	require.Equal(t, "tf-azrm-node-fa.azurewebsites.net", host)
	get := func(path string) (int, string) {
		req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", simPort, path), nil)
		require.NoError(t, err)
		req.Host = host
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(body)
	}
	status, body := get("/api/hello")
	require.Equal(t, http.StatusUnauthorized, status, "body: %s", body)
	status, body = get("/api/hello?code=" + url.QueryEscape(defaultKey))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	require.Regexp(t, `^hello from tf-azrm-node-fa on node v22\.\d+\.\d+$`, body)
}

// appGatewayEchoIP and appGatewayEchoPort address the server behind the
// application gateway's web pool, passed as the appgw_echo_ip and
// appgw_echo_port variables.
var appGatewayEchoIP, appGatewayEchoPort string

// serveHeaderEcho serves the request headers it receives as JSON, and its
// health path with 200.
func serveHeaderEcho(t *testing.T) (string, string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(r.Header)
	}))
	t.Cleanup(srv.Close)
	ip, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	require.NoError(t, err)
	return ip, port
}

// assertApplicationGatewayForwardedHeaders: the header-echoing server behind
// the gateway sees the six headers the gateway inserts.
func assertApplicationGatewayForwardedHeaders(t *testing.T, frontendIP string) {
	t.Helper()
	require.NotEmpty(t, frontendIP)
	request := func() *http.Response {
		req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/orders?page=2", simPort), nil)
		require.NoError(t, err)
		req.Host = frontendIP
		req.Header.Set("X-Forwarded-For", "203.0.113.9")
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		return resp
	}
	// The gateway forwards only once its probe found the server Up.
	var resp *http.Response
	require.Eventually(t, func() bool {
		resp = request()
		if resp.StatusCode == http.StatusOK {
			return true
		}
		resp.Body.Close()
		return false
	}, 90*time.Second, time.Second, "the application gateway never forwarded to its web pool")
	defer resp.Body.Close()
	var seen http.Header
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&seen))
	require.Regexp(t, `^203\.0\.113\.9, 127\.0\.0\.1:\d+$`, seen.Get("X-Forwarded-For"))
	require.Equal(t, "http", seen.Get("X-Forwarded-Proto"))
	require.Equal(t, "80", seen.Get("X-Forwarded-Port"))
	require.Equal(t, frontendIP, seen.Get("X-Original-Host"))
	require.Equal(t, "/orders?page=2", seen.Get("X-Original-URL"))
	require.Regexp(t, `^[0-9a-f]{32}$`, seen.Get("X-AppGW-Trace-Id"))
}

// nodeAppPackageURL is the package the Node web app's WEBSITE_RUN_FROM_PACKAGE
// names, passed as the node_app_package_url variable.
var nodeAppPackageURL string

// serveZipPackage serves a zip for a WEBSITE_RUN_FROM_PACKAGE URL.
func serveZipPackage(t *testing.T, files map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		f, err := zw.Create(name)
		require.NoError(t, err)
		_, err = f.Write([]byte(content))
		require.NoError(t, err)
	}
	require.NoError(t, zw.Close())
	pkg := buf.Bytes()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/zip")
		_, _ = w.Write(pkg)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/node-app.zip"
}

// assertStackWebAppsServe: the Node app answers from its package on the
// platform's Node 20 image, and the Python app, with no content, serves the
// platform's default page.
func assertStackWebAppsServe(t *testing.T, nodeHost, pythonHost string) {
	t.Helper()
	get := func(host, path string) (int, string) {
		req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d%s", simPort, path), nil)
		require.NoError(t, err)
		req.Host = host
		resp, err := http.DefaultClient.Do(req)
		require.NoError(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		return resp.StatusCode, string(body)
	}
	require.Equal(t, "tf-azrm-node-app.azurewebsites.net", nodeHost)
	status, body := get(nodeHost, "/from-terraform")
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	require.Regexp(t, `^node v20\.\d+\.\d+ /from-terraform$`, body)

	require.Equal(t, "tf-azrm-python-app.azurewebsites.net", pythonHost)
	status, body = get(pythonHost, "/")
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	require.Contains(t, body, "waiting for your content")
}

// assertACRDataPlaneAuthenticates: the registry at the provider's login server
// answers an unauthenticated request with the Docker Registry v2 Bearer
// challenge, and serves it with the admin credential.
func assertACRDataPlaneAuthenticates(t *testing.T, loginServer, username, password string) {
	t.Helper()
	require.Equal(t, "tfazrmacr", username, "the admin username is the registry name")
	client, err := trustedHTTPClient(caCertFile)
	require.NoError(t, err)

	get := func(authorization string) *http.Response {
		req, err := http.NewRequest(http.MethodGet, "https://"+loginServer+"/v2/", nil)
		require.NoError(t, err)
		if authorization != "" {
			req.Header.Set("Authorization", authorization)
		}
		resp, err := client.Do(req)
		require.NoError(t, err, "GET the registry data plane at %s", loginServer)
		return resp
	}

	unauthenticated := get("")
	body, _ := io.ReadAll(unauthenticated.Body)
	unauthenticated.Body.Close()
	require.Equal(t, http.StatusUnauthorized, unauthenticated.StatusCode,
		"an unauthenticated registry read must be refused; body: %s", body)
	require.Contains(t, unauthenticated.Header.Get("Www-Authenticate"),
		`service="`+loginServer+`"`, "the challenge must name this registry")

	authenticated := get("Basic " + base64.StdEncoding.EncodeToString([]byte(username+":"+password)))
	authenticated.Body.Close()
	require.Equal(t, http.StatusOK, authenticated.StatusCode,
		"the admin credential the provider surfaced must authenticate the data plane")

	wrong := get("Basic " + base64.StdEncoding.EncodeToString([]byte(username+":not-the-password")))
	wrong.Body.Close()
	require.Equal(t, http.StatusUnauthorized, wrong.StatusCode,
		"a wrong password must be refused")
}

// tfStackWorkspace copies the stack configuration into a per-test directory,
// so concurrent runs do not share a state file and provider lock, and the tree
// stays free of state and crash artifacts.
func tfStackWorkspace(t *testing.T) string {
	t.Helper()
	src := tfStackDir()
	dst := t.TempDir()
	entries, err := os.ReadDir(src)
	require.NoError(t, err, "read the stack configuration at %s", src)
	copied := 0
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".tf" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(src, entry.Name()))
		require.NoError(t, err, "read %s", entry.Name())
		require.NoError(t, os.WriteFile(filepath.Join(dst, entry.Name()), data, 0o600), "write %s", entry.Name())
		copied++
	}
	require.NotZero(t, copied, "no .tf files found in the stack configuration at %s", src)
	return dst
}

type tfOutputs map[string]struct {
	Sensitive bool        `json:"sensitive"`
	Type      interface{} `json:"type"`
	Value     interface{} `json:"value"`
}

func (o tfOutputs) must(t *testing.T, key string) string {
	t.Helper()
	v, ok := o[key]
	require.True(t, ok, "output %q missing from terraform state", key)
	s, ok := v.Value.(string)
	require.True(t, ok, "output %q is not a string (got %T)", key, v.Value)
	require.NotEmpty(t, s, "output %q is empty", key)
	return s
}

// mustList reads a list-of-strings output.
func (o tfOutputs) mustList(t *testing.T, key string) []string {
	t.Helper()
	v, ok := o[key]
	require.True(t, ok, "output %q missing from terraform state", key)
	raw, ok := v.Value.([]any)
	require.True(t, ok, "output %q is not a list (got %T)", key, v.Value)
	values := make([]string, 0, len(raw))
	for _, entry := range raw {
		s, ok := entry.(string)
		require.True(t, ok, "output %q holds a non-string entry (got %T)", key, entry)
		values = append(values, s)
	}
	require.NotEmpty(t, values, "output %q is empty", key)
	return values
}

func readOutputs(t *testing.T, dir string) tfOutputs {
	t.Helper()
	out, err := terraformCmd(dir, "output", "-json").CombinedOutput()
	require.NoError(t, err, "terraform output failed:\n%s", out)
	var outputs tfOutputs
	require.NoError(t, json.Unmarshal(out, &outputs))
	return outputs
}

// assertBlobListedAsCurrentVersion lists the versioned container with every
// version included: with blob_properties.versioning_enabled the provider's
// upload is the blob's current version.
func assertBlobListedAsCurrentVersion(t *testing.T, blobEndpoint, sas string) {
	t.Helper()
	client, err := trustedHTTPClient(caCertFile)
	require.NoError(t, err)
	resp, err := client.Get(strings.TrimRight(blobEndpoint, "/") + "/versioned?restype=container&comp=list&include=versions&" +
		strings.TrimPrefix(sas, "?"))
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode, "%s", body)
	var listing struct {
		Blobs []struct {
			Name             string `xml:"Name"`
			VersionID        string `xml:"VersionId"`
			IsCurrentVersion bool   `xml:"IsCurrentVersion"`
		} `xml:"Blobs>Blob"`
	}
	require.NoError(t, xml.Unmarshal(body, &listing))
	require.Len(t, listing.Blobs, 1, "%s", body)
	require.Equal(t, "history.txt", listing.Blobs[0].Name)
	require.NotEmpty(t, listing.Blobs[0].VersionID, "the upload created a version")
	require.True(t, listing.Blobs[0].IsCurrentVersion)
}

// assertContainerHasImmutabilityPolicy reads the worm container's properties
// from the Blob data plane, which reports the policy
// azurerm_storage_container_immutability_policy set through the resource
// provider.
func assertContainerHasImmutabilityPolicy(t *testing.T, blobEndpoint, sas string) {
	t.Helper()
	client, err := trustedHTTPClient(caCertFile)
	require.NoError(t, err)
	resp, err := client.Get(strings.TrimRight(blobEndpoint, "/") + "/worm?restype=container&" + strings.TrimPrefix(sas, "?"))
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode, "%s", body)
	require.Equal(t, "true", resp.Header.Get("x-ms-has-immutability-policy"))
	require.Equal(t, "false", resp.Header.Get("x-ms-has-legal-hold"))
}

// assertContainerSupportsVersionLevelWorm reads the ledger container of the
// account created with version-level immutability, which inherits support.
func assertContainerSupportsVersionLevelWorm(t *testing.T, blobEndpoint, sas string) {
	t.Helper()
	client, err := trustedHTTPClient(caCertFile)
	require.NoError(t, err)
	resp, err := client.Get(strings.TrimRight(blobEndpoint, "/") + "/ledger?restype=container&" + strings.TrimPrefix(sas, "?"))
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	require.Equal(t, http.StatusOK, resp.StatusCode, "%s", body)
	require.Equal(t, "true", resp.Header.Get("x-ms-immutable-storage-with-versioning-enabled"))
}

// assertBlobCORSPreflight sends a browser preflight to the Blob endpoint: the
// origin the cors_rule allows is answered, another is refused.
func assertBlobCORSPreflight(t *testing.T, blobEndpoint string) {
	t.Helper()
	client, err := trustedHTTPClient(caCertFile)
	require.NoError(t, err)
	preflight := func(origin string) *http.Response {
		req, err := http.NewRequest(http.MethodOptions, strings.TrimRight(blobEndpoint, "/")+"/?comp=list", nil)
		require.NoError(t, err)
		req.Header.Set("Origin", origin)
		req.Header.Set("Access-Control-Request-Method", "GET")
		req.Header.Set("Access-Control-Request-Headers", "x-ms-version")
		resp, err := client.Do(req)
		require.NoError(t, err)
		_, _ = io.Copy(io.Discard, resp.Body)
		require.NoError(t, resp.Body.Close())
		return resp
	}
	allowed := preflight("https://console.example.com")
	require.Equal(t, http.StatusOK, allowed.StatusCode, "the cors_rule allows the console origin")
	require.Equal(t, "https://console.example.com", allowed.Header.Get("Access-Control-Allow-Origin"))
	require.Equal(t, http.StatusForbidden, preflight("https://elsewhere.example.com").StatusCode,
		"an origin no rule allows is refused")
}
