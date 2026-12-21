package aws_cli_test

import (
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// apigwCLINewAPIWithStage creates a REST API with a GET method on the root and
// a deployed "prod" stage.
func apigwCLINewAPIWithStage(t *testing.T, name string) (string, string) {
	t.Helper()
	out := runCLI(t, awsCLI("apigateway", "create-rest-api", "--name", name))
	var created struct {
		ID             string `json:"id"`
		RootResourceID string `json:"rootResourceId"`
	}
	require.NoError(t, json.Unmarshal([]byte(out), &created))
	require.NotEmpty(t, created.ID)
	t.Cleanup(func() {
		runCLIIgnore(awsCLI("apigateway", "delete-rest-api", "--rest-api-id", created.ID))
	})
	runCLI(t, awsCLI("apigateway", "put-method",
		"--rest-api-id", created.ID,
		"--resource-id", created.RootResourceID,
		"--http-method", "GET",
		"--authorization-type", "NONE",
	))
	runCLI(t, awsCLI("apigateway", "put-integration",
		"--rest-api-id", created.ID,
		"--resource-id", created.RootResourceID,
		"--http-method", "GET",
		"--type", "MOCK",
	))
	depOut := runCLI(t, awsCLI("apigateway", "create-deployment", "--rest-api-id", created.ID))
	var dep struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(depOut), &dep))
	runCLI(t, awsCLI("apigateway", "create-stage",
		"--rest-api-id", created.ID,
		"--stage-name", "prod",
		"--deployment-id", dep.ID,
	))
	return created.ID, "prod"
}

func TestAPIGatewayCLI_BasePathMappings(t *testing.T) {
	t.Parallel()
	apiID, stage := apigwCLINewAPIWithStage(t, "cli-bpm-api")
	domain := "cli-bpm.example.com"
	bpmArgs := []string{"apigateway", "create-base-path-mapping", "--domain-name", domain,
		"--rest-api-id", apiID, "--base-path", "v1", "--stage", stage}
	assert.Contains(t, runCLIExpectError(t, awsCLI(bpmArgs...)), "NotFoundException")
	runCLI(t, awsCLI("apigateway", "create-domain-name", "--domain-name", domain,
		"--regional-certificate-arn", importELBv2CertificateCLI(t, domain),
		"--endpoint-configuration", "types=REGIONAL"))
	t.Cleanup(func() { runCLIIgnore(awsCLI("apigateway", "delete-domain-name", "--domain-name", domain)) })

	createOut := runCLI(t, awsCLI("apigateway", "create-base-path-mapping",
		"--domain-name", domain,
		"--rest-api-id", apiID,
		"--base-path", "v1",
		"--stage", stage,
	))
	var bpm struct {
		BasePath  string `json:"basePath"`
		RestApiID string `json:"restApiId"`
	}
	require.NoError(t, json.Unmarshal([]byte(createOut), &bpm))
	assert.Equal(t, "v1", bpm.BasePath)

	listOut := runCLI(t, awsCLI("apigateway", "get-base-path-mappings", "--domain-name", domain))
	assert.Contains(t, listOut, "v1")

	getOut := runCLI(t, awsCLI("apigateway", "get-base-path-mapping", "--domain-name", domain, "--base-path", "v1"))
	assert.Contains(t, getOut, apiID)

	runCLI(t, awsCLI("apigateway", "update-base-path-mapping",
		"--domain-name", domain, "--base-path", "v1",
		"--patch-operations", "op=replace,path=/stage,value=prod",
	))

	runCLI(t, awsCLI("apigateway", "delete-base-path-mapping", "--domain-name", domain, "--base-path", "v1"))
}

func TestAPIGatewayCLI_ClientCertificates(t *testing.T) {
	t.Parallel()
	genOut := runCLI(t, awsCLI("apigateway", "generate-client-certificate", "--description", "cli cert"))
	var cert struct {
		ID  string `json:"clientCertificateId"`
		PEM string `json:"pemEncodedCertificate"`
	}
	require.NoError(t, json.Unmarshal([]byte(genOut), &cert))
	require.NotEmpty(t, cert.ID)
	block, _ := pem.Decode([]byte(cert.PEM))
	require.NotNil(t, block, "pemEncodedCertificate is PEM")
	parsed, err := x509.ParseCertificate(block.Bytes)
	require.NoError(t, err, "pemEncodedCertificate is an X.509 certificate")
	assert.Equal(t, cert.ID, parsed.Subject.CommonName)
	require.NoError(t, parsed.CheckSignature(parsed.SignatureAlgorithm, parsed.RawTBSCertificate, parsed.Signature), "the certificate is self-signed")
	t.Cleanup(func() {
		runCLIIgnore(awsCLI("apigateway", "delete-client-certificate", "--client-certificate-id", cert.ID))
	})

	listOut := runCLI(t, awsCLI("apigateway", "get-client-certificates"))
	assert.Contains(t, listOut, cert.ID)

	getOut := runCLI(t, awsCLI("apigateway", "get-client-certificate", "--client-certificate-id", cert.ID))
	assert.Contains(t, getOut, "cli cert")

	updOut := runCLI(t, awsCLI("apigateway", "update-client-certificate",
		"--client-certificate-id", cert.ID,
		"--patch-operations", "op=replace,path=/description,value=updated",
	))
	assert.Contains(t, updOut, "updated")

	runCLI(t, awsCLI("apigateway", "delete-client-certificate", "--client-certificate-id", cert.ID))
}

func TestAPIGatewayCLI_Documentation(t *testing.T) {
	t.Parallel()
	apiID, stage := apigwCLINewAPIWithStage(t, "cli-doc-api")

	partOut := runCLI(t, awsCLI("apigateway", "create-documentation-part",
		"--rest-api-id", apiID,
		"--location", "type=API",
		"--properties", `{"description":"My API"}`,
	))
	var part struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(partOut), &part))
	require.NotEmpty(t, part.ID)

	runCLI(t, awsCLI("apigateway", "get-documentation-parts", "--rest-api-id", apiID))
	runCLI(t, awsCLI("apigateway", "get-documentation-part", "--rest-api-id", apiID, "--documentation-part-id", part.ID))
	runCLI(t, awsCLI("apigateway", "update-documentation-part",
		"--rest-api-id", apiID, "--documentation-part-id", part.ID,
		"--patch-operations", "op=replace,path=/properties,value=updated-properties",
	))
	// --body is a blob: a file makes the CLI pass the OpenAPI document verbatim
	// rather than base64-decoding the argument.
	bodyFile := filepath.Join(t.TempDir(), "doc.json")
	require.NoError(t, os.WriteFile(bodyFile, []byte(`{"openapi":"3.0.1","info":{"title":"x"},"x-amazon-apigateway-documentation":{"documentationParts":[`+
		`{"location":{"type":"METHOD","method":"GET"},"properties":{"description":"Method description."}}]}}`), 0o644))
	impOut := runCLI(t, awsCLI("apigateway", "import-documentation-parts",
		"--rest-api-id", apiID, "--mode", "merge",
		"--body", "fileb://"+bodyFile,
	))
	var imp struct {
		IDs []string `json:"ids"`
	}
	require.NoError(t, json.Unmarshal([]byte(impOut), &imp))
	require.Len(t, imp.IDs, 1)
	var method struct {
		Location struct{ Path, Method string } `json:"location"`
	}
	parseJSON(t, runCLI(t, awsCLI("apigateway", "get-documentation-part", "--rest-api-id", apiID, "--documentation-part-id", imp.IDs[0])), &method)
	assert.Equal(t, "/", method.Location.Path, "an omitted path defaults to the root resource")
	assert.Equal(t, "GET", method.Location.Method)

	verOut := runCLI(t, awsCLI("apigateway", "create-documentation-version",
		"--rest-api-id", apiID,
		"--documentation-version", "1.0.0",
		"--stage-name", stage,
		"--description", "first cut",
	))
	assert.Contains(t, verOut, "1.0.0")
	exportFile := filepath.Join(t.TempDir(), "export.json")
	runCLI(t, awsCLI("apigateway", "get-export",
		"--rest-api-id", apiID, "--stage-name", stage, "--export-type", "swagger", exportFile))
	var exported struct {
		Documentation struct {
			Version            string `json:"version"`
			DocumentationParts []struct {
				Location struct{ Type string } `json:"location"`
			} `json:"documentationParts"`
		} `json:"x-amazon-apigateway-documentation"`
	}
	exportBody, err := os.ReadFile(exportFile)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(exportBody, &exported))
	assert.Equal(t, "1.0.0", exported.Documentation.Version, "the stage's export carries its documentation version")
	assert.Len(t, exported.Documentation.DocumentationParts, 2)
	runCLI(t, awsCLI("apigateway", "get-documentation-versions", "--rest-api-id", apiID))
	runCLI(t, awsCLI("apigateway", "get-documentation-version", "--rest-api-id", apiID, "--documentation-version", "1.0.0"))
	runCLI(t, awsCLI("apigateway", "update-documentation-version",
		"--rest-api-id", apiID, "--documentation-version", "1.0.0",
		"--patch-operations", "op=replace,path=/description,value=released",
	))
	runCLI(t, awsCLI("apigateway", "delete-documentation-version", "--rest-api-id", apiID, "--documentation-version", "1.0.0"))
	runCLI(t, awsCLI("apigateway", "delete-documentation-part", "--rest-api-id", apiID, "--documentation-part-id", part.ID))
}

func TestAPIGatewayCLI_GatewayResponses(t *testing.T) {
	t.Parallel()
	apiID, _ := apigwCLINewAPIWithStage(t, "cli-gr-api")

	listOut := runCLI(t, awsCLI("apigateway", "get-gateway-responses", "--rest-api-id", apiID))
	assert.Contains(t, listOut, "DEFAULT_4XX")

	putOut := runCLI(t, awsCLI("apigateway", "put-gateway-response",
		"--rest-api-id", apiID,
		"--response-type", "DEFAULT_4XX",
		"--status-code", "444",
	))
	assert.Contains(t, putOut, "444")

	runCLI(t, awsCLI("apigateway", "get-gateway-response", "--rest-api-id", apiID, "--response-type", "DEFAULT_4XX"))
	runCLI(t, awsCLI("apigateway", "update-gateway-response",
		"--rest-api-id", apiID, "--response-type", "DEFAULT_4XX",
		"--patch-operations", "op=replace,path=/statusCode,value=455",
	))
	runCLI(t, awsCLI("apigateway", "delete-gateway-response", "--rest-api-id", apiID, "--response-type", "DEFAULT_4XX"))
}

func TestAPIGatewayCLI_AccountExportSdkUsageTags(t *testing.T) {
	apiID, stage := apigwCLINewAPIWithStage(t, "cli-export-api")

	acctOut := runCLI(t, awsCLI("apigateway", "get-account"))
	assert.Contains(t, acctOut, "UsagePlans")
	runCLI(t, awsCLI("apigateway", "update-account",
		"--patch-operations", "op=replace,path=/cloudwatchRoleArn,value=arn:aws:iam::123456789012:role/apigateway-cloudwatch",
	))

	sdkTypesOut := runCLI(t, awsCLI("apigateway", "get-sdk-types"))
	assert.Contains(t, sdkTypesOut, "java")
	runCLI(t, awsCLI("apigateway", "get-sdk-type", "--id", "java"))

	rvOut := runCLI(t, awsCLI("apigateway", "create-request-validator",
		"--rest-api-id", apiID, "--name", "validate-body", "--validate-request-body",
	))
	var rv struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(rvOut), &rv))
	runCLI(t, awsCLI("apigateway", "get-request-validator", "--rest-api-id", apiID, "--request-validator-id", rv.ID))

	runCLI(t, awsCLI("apigateway", "create-model",
		"--rest-api-id", apiID, "--name", "Pet",
		"--content-type", "application/json", "--schema", `{"type":"object"}`,
	))
	runCLI(t, awsCLI("apigateway", "get-model-template", "--rest-api-id", apiID, "--model-name", "Pet"))

	// The CLI writes the exported blob to the output file argument.
	exportFile := t.TempDir() + "/export.json"
	runCLI(t, awsCLI("apigateway", "get-export",
		"--rest-api-id", apiID, "--stage-name", stage, "--export-type", "oas30", exportFile,
	))
	sdkFile := t.TempDir() + "/sdk.zip"
	runCLI(t, awsCLI("apigateway", "get-sdk",
		"--rest-api-id", apiID, "--stage-name", stage, "--sdk-type", "java", sdkFile,
	))

	upOut := runCLI(t, awsCLI("apigateway", "create-usage-plan",
		"--name", "cli-export-plan",
		"--api-stages", "apiId="+apiID+",stage="+stage,
		"--quota", "limit=1000,period=MONTH",
	))
	var up struct {
		ID string `json:"id"`
	}
	require.NoError(t, json.Unmarshal([]byte(upOut), &up))
	t.Cleanup(func() {
		runCLIIgnore(awsCLI("apigateway", "delete-usage-plan", "--usage-plan-id", up.ID))
	})
	runCLI(t, awsCLI("apigateway", "get-usage",
		"--usage-plan-id", up.ID, "--start-date", "2024-01-01", "--end-date", "2024-01-02",
	))

	arn := "arn:aws:apigateway:us-east-1::/restapis/" + apiID
	runCLI(t, awsCLI("apigateway", "get-tags", "--resource-arn", arn))
}
