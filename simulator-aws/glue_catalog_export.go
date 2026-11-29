package main

import (
	"net/http"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// One AWS Glue Data Catalog export configuration exists per account. The
// simulator applies a change synchronously, so the status settles straight to
// the chosen setting with no observable ENABLING window.

type GlueDataCatalogExportConfiguration struct {
	ExportSetting           string         `json:"exportSetting"`
	Status                  string         `json:"status"`
	EncryptionConfiguration map[string]any `json:"encryptionConfiguration,omitempty"`
	S3TableBucketArn        string         `json:"s3TableBucketArn,omitempty"`
	CreatedAt               float64        `json:"createdAt"`
	UpdatedAt               float64        `json:"updatedAt"`
}

var glueExportConfigurations sim.Store[GlueDataCatalogExportConfiguration]

const glueExportConfigurationKey = "catalog"

func registerGlueCatalogExport(r *AWSRouter, srv *sim.Server) {
	glueExportConfigurations = sim.MakeStore[GlueDataCatalogExportConfiguration](srv.DB(), "glue_export_configurations")
	r.Register("AWSGlue.PutDataCatalogExportConfiguration", handleGluePutDataCatalogExportConfiguration)
	r.Register("AWSGlue.GetDataCatalogExportConfiguration", handleGlueGetDataCatalogExportConfiguration)
}

func handleGluePutDataCatalogExportConfiguration(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Assets *struct {
			S3TablesExport string `json:"S3TablesExport"`
		} `json:"Assets"`
		S3TablesConfiguration *struct {
			EncryptionConfiguration map[string]any `json:"EncryptionConfiguration"`
		} `json:"S3TablesConfiguration"`
	}
	if err := sim.ReadJSON(r, &req); err != nil {
		AWSError(w, "InvalidInputException", "invalid request body", http.StatusBadRequest)
		return
	}
	if req.Assets != nil && req.Assets.S3TablesExport != "ENABLED" && req.Assets.S3TablesExport != "DISABLED" {
		AWSError(w, "InvalidInputException", "Assets.S3TablesExport must be ENABLED or DISABLED", http.StatusBadRequest)
		return
	}
	now := float64(time.Now().Unix())
	configuration, existed := glueExportConfigurations.Get(glueExportConfigurationKey)
	if !existed {
		configuration = GlueDataCatalogExportConfiguration{ExportSetting: "DISABLED", Status: "DISABLED", CreatedAt: now}
	}
	if req.Assets != nil {
		configuration.ExportSetting = req.Assets.S3TablesExport
		configuration.Status = req.Assets.S3TablesExport
	}
	if req.S3TablesConfiguration != nil {
		configuration.EncryptionConfiguration = req.S3TablesConfiguration.EncryptionConfiguration
	}
	configuration.UpdatedAt = now
	glueExportConfigurations.Put(glueExportConfigurationKey, configuration)
	out := map[string]any{"Assets": map[string]string{"S3TablesExport": configuration.ExportSetting}}
	if configuration.EncryptionConfiguration != nil {
		out["S3TablesConfiguration"] = map[string]any{"EncryptionConfiguration": configuration.EncryptionConfiguration}
	}
	sim.WriteJSON(w, http.StatusOK, out)
}

func handleGlueGetDataCatalogExportConfiguration(w http.ResponseWriter, r *http.Request) {
	configuration, exists := glueExportConfigurations.Get(glueExportConfigurationKey)
	if !exists {
		configuration.ExportSetting = "DISABLED"
		configuration.Status = "DISABLED"
	}
	out := map[string]any{
		"Assets": map[string]any{
			"S3TablesExport":      configuration.ExportSetting,
			"S3TablesExportState": map[string]string{"Status": configuration.Status},
		},
	}
	if exists {
		out["CreatedAt"] = configuration.CreatedAt
		out["UpdatedAt"] = configuration.UpdatedAt
	}
	if configuration.EncryptionConfiguration != nil || configuration.S3TableBucketArn != "" {
		tables := make(map[string]any)
		if configuration.EncryptionConfiguration != nil {
			tables["EncryptionConfiguration"] = configuration.EncryptionConfiguration
		}
		if configuration.S3TableBucketArn != "" {
			tables["TableBucketArn"] = configuration.S3TableBucketArn
		}
		out["S3TablesConfiguration"] = tables
	}
	sim.WriteJSON(w, http.StatusOK, out)
}
