package main

import (
	"archive/zip"
	"bytes"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// Each write that adds Lambda-managed storage is refused once it would take
// the account past the 300 GB lambda-quotas gives; a code update that only
// replaces $LATEST's package, a container image and a delete stay admitted.
func TestLambdaCodeStorageQuotaRefusesWrites(t *testing.T) {
	srv := buildResourcePolicySim(t)
	var archive bytes.Buffer
	zipWriter := zip.NewWriter(&archive)
	entry, err := zipWriter.Create("bootstrap")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte("#!/bin/sh\necho quota\n")); err != nil {
		t.Fatal(err)
	}
	if err := zipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	size := int64(archive.Len())
	zipFile := base64.StdEncoding.EncodeToString(archive.Bytes())

	roleForm := url.Values{}
	roleForm.Set("Version", "2010-05-08")
	roleForm.Set("RoleName", "quota-fn-role")
	roleForm.Set("AssumeRolePolicyDocument",
		`{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"lambda.amazonaws.com"},"Action":"sts:AssumeRole"}]}`)
	rr := doReq(t, srv, queryReq("CreateRole", roleForm))
	roleArn := regexp.MustCompile(`<Arn>([^<]+)</Arn>`).FindStringSubmatch(rr.Body.String())
	if rr.Code != http.StatusOK || roleArn == nil {
		t.Fatalf("CreateRole: %d %s", rr.Code, rr.Body.String())
	}

	// A layer version holds the account's storage but for one and a half
	// packages of headroom.
	lambdaLayers.Put("bulk", []LambdaLayerVersion{{
		LayerName: "bulk", Version: 1, CodeSize: lambdaCodeStorageQuota - lambdaManagedCodeSize() - size - size/2,
	}})

	refused := func(what string, rr *http.Response, body string) {
		t.Helper()
		if rr.StatusCode != http.StatusBadRequest || rr.Header.Get("X-Amzn-Errortype") != "CodeStorageExceededException" {
			t.Fatalf("%s: %d %s %s, want CodeStorageExceededException", what, rr.StatusCode, rr.Header.Get("X-Amzn-Errortype"), body)
		}
	}
	call := func(method, path, body string) (*http.Response, string) {
		t.Helper()
		rec := doReq(t, srv, lambdaReq(method, path, body))
		return rec.Result(), rec.Body.String()
	}
	create := func(name string, publish bool) string {
		return fmt.Sprintf(`{"FunctionName":%q,"Role":%q,"Code":{"ZipFile":%q},"Handler":"bootstrap","Runtime":"provided.al2023","Publish":%t}`,
			name, roleArn[1], zipFile, publish)
	}

	resp, body := call("POST", "/2015-03-31/functions", create("quota-published", true))
	refused("CreateFunction with Publish", resp, body)
	if _, ok := lambdaFunctions.Get("quota-published"); ok {
		t.Fatal("a refused CreateFunction left a function behind")
	}
	if resp, body = call("POST", "/2015-03-31/functions", create("quota-fn", false)); resp.StatusCode != http.StatusCreated {
		t.Fatalf("CreateFunction within the quota: %d %s", resp.StatusCode, body)
	}
	resp, body = call("POST", "/2015-03-31/functions/quota-fn/versions", "")
	refused("PublishVersion", resp, body)
	resp, body = call("POST", "/2018-10-31/layers/quota-layer/versions", fmt.Sprintf(`{"Content":{"ZipFile":%q}}`, zipFile))
	refused("PublishLayerVersion", resp, body)
	if resp, body = call("PUT", "/2015-03-31/functions/quota-fn/code", fmt.Sprintf(`{"ZipFile":%q}`, zipFile)); resp.StatusCode != http.StatusOK {
		t.Fatalf("UpdateFunctionCode that replaces $LATEST's package: %d %s", resp.StatusCode, body)
	}
	resp, body = call("PUT", "/2015-03-31/functions/quota-fn/code", fmt.Sprintf(`{"ZipFile":%q,"Publish":true}`, zipFile))
	refused("UpdateFunctionCode with Publish", resp, body)
	if versions, _ := lambdaVersions.Get("quota-fn"); len(versions) != 0 {
		t.Fatalf("refused writes published %d versions", len(versions))
	}

	if resp, body = call("DELETE", "/2018-10-31/layers/bulk/versions/1", ""); resp.StatusCode != http.StatusNoContent {
		t.Fatalf("DeleteLayerVersion: %d %s", resp.StatusCode, body)
	}
	if resp, body = call("POST", "/2015-03-31/functions/quota-fn/versions", ""); resp.StatusCode != http.StatusCreated || !strings.Contains(body, `"Version":"1"`) {
		t.Fatalf("PublishVersion after the delete freed storage: %d %s", resp.StatusCode, body)
	}
}
