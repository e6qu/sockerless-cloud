package main

import (
	"encoding/base64"
	"fmt"
	"log"
	"net/http"
	"net/url"

	"github.com/e6qu/sockerless-cloud/sim"
)

// The S3ObjectStorageMode values lambda-self-managed-storage describes.
const (
	lambdaStorageCopy      = "COPY"
	lambdaStorageReference = "REFERENCE"
)

type LambdaResolvedS3Object struct {
	S3Bucket        string `json:"S3Bucket"`
	S3Key           string `json:"S3Key"`
	S3ObjectVersion string `json:"S3ObjectVersion"`
}

// lambdaFetchDeploymentPackage reads the deployment package a request names,
// once, and returns the code Lambda keeps: the archive itself and, in
// REFERENCE mode, the object version it resolved. Lambda reads an Amazon S3
// package through GetObject: in COPY mode with the caller's permissions, in
// REFERENCE mode as lambda.amazonaws.com on behalf of source, which the
// bucket policy lambda-self-managed-storage gives admits, from a versioned
// bucket.
func lambdaFetchDeploymentPackage(r *http.Request, code *LambdaFunctionCode, source string) (*LambdaFunctionCode, []byte, error) {
	if code == nil {
		return nil, nil, lambdaDeploymentPackageError("Code is required")
	}
	mode := code.S3ObjectStorageMode
	switch mode {
	case "", lambdaStorageCopy, lambdaStorageReference:
	default:
		return nil, nil, lambdaDeploymentPackageError(fmt.Sprintf(
			"1 validation error detected: Value '%s' at 'code.s3ObjectStorageMode' failed to satisfy constraint: Member must satisfy enum value set: [COPY, REFERENCE]", mode))
	}
	stored := &LambdaFunctionCode{SourceKMSKeyArn: code.SourceKMSKeyArn}
	if code.ZipFile != "" {
		if mode == lambdaStorageReference {
			return nil, nil, lambdaDeploymentPackageError("S3ObjectStorageMode REFERENCE requires S3Bucket and S3Key")
		}
		archive, err := base64.StdEncoding.DecodeString(code.ZipFile)
		if err != nil {
			return nil, nil, fmt.Errorf("ZipFile must be valid base64: %w", err)
		}
		stored.ZipFile = code.ZipFile
		return stored, archive, nil
	}
	if code.S3Bucket == "" && code.S3Key == "" {
		return nil, nil, lambdaDeploymentPackageError("ZipFile or Amazon S3 deployment package coordinates are required")
	}
	if code.S3Bucket == "" || code.S3Key == "" {
		return nil, nil, fmt.Errorf("S3Bucket and S3Key must be supplied together")
	}
	actor := lambdaCallerActor(r)
	if mode == lambdaStorageReference {
		actor = awsActor{Service: "lambda.amazonaws.com", Source: source}
	}
	path := "/" + code.S3Bucket + "/" + (&url.URL{Path: code.S3Key}).EscapedPath()
	if code.S3ObjectVersion != "" {
		path += "?versionId=" + url.QueryEscape(code.S3ObjectVersion)
	}
	status, header, body, err := awsCall(r.Context(), actor, "s3", http.MethodGet, path, nil, nil)
	if err != nil && status == 0 {
		return nil, nil, err
	}
	if err != nil || status >= http.StatusBadRequest {
		s3Code, message := awsXMLError(body)
		if s3Code == "" && err != nil {
			s3Code, message = "AccessDenied", err.Error()
		}
		if s3Code == "AccessDenied" && mode != lambdaStorageReference {
			return nil, nil, lambdaDeploymentPackageError(fmt.Sprintf(
				"Your access has been denied by S3, please make sure your request credentials have permission to GetObject for %s/%s. S3 Error Code: %s. S3 Error Message: %s",
				code.S3Bucket, code.S3Key, s3Code, message))
		}
		return nil, nil, lambdaDeploymentPackageError(fmt.Sprintf(
			"Error occurred while GetObject. S3 Error Code: %s. S3 Error Message: %s", s3Code, message))
	}
	stored.ZipFile = base64.StdEncoding.EncodeToString(body)
	if mode == lambdaStorageReference {
		version := header.Get("x-amz-version-id")
		if version == "" || version == "null" {
			return nil, nil, lambdaDeploymentPackageError(fmt.Sprintf(
				"S3ObjectStorageMode REFERENCE requires S3 Versioning on bucket %s", code.S3Bucket))
		}
		stored.S3ObjectStorageMode = lambdaStorageReference
		stored.Resolved = &LambdaResolvedS3Object{S3Bucket: code.S3Bucket, S3Key: code.S3Key, S3ObjectVersion: version}
	}
	return stored, body, nil
}

// lambdaCallerActor reaches Amazon S3 with the permissions of the principal
// that called Lambda, as a forward access session does.
func lambdaCallerActor(r *http.Request) awsActor {
	if accessKey := iamAccessKeyIDFromRequest(r); accessKey != "" {
		return awsActor{Service: "lambda.amazonaws.com", AccessKeyID: accessKey, SessionToken: sigv4PresentedSessionToken(r)}
	}
	if caller, ok := sim.CallerOf(r.Context()); ok && caller.Service != "" {
		return awsActor{Service: caller.Service, Source: caller.Source}
	}
	return awsActor{}
}

// lambdaStoredDeploymentPackage returns the archive Lambda keeps for a
// function, a version or a layer version.
func lambdaStoredDeploymentPackage(code *LambdaFunctionCode) ([]byte, error) {
	if code == nil {
		return nil, lambdaDeploymentPackageError("Code is required")
	}
	if code.ZipFile == "" {
		return nil, fmt.Errorf("AWS Lambda holds no copy of the deployment package")
	}
	return base64.StdEncoding.DecodeString(code.ZipFile)
}

// lambdaMigrateS3Code copies, once, the Amazon S3 deployment package of a
// function or version an earlier simulator stored by its coordinates alone,
// so the code no longer follows the object.
func lambdaMigrateS3Code() {
	migrate := func(code *LambdaFunctionCode, owner string) {
		if code == nil || code.ZipFile != "" || code.ImageUri != "" || code.S3Bucket == "" {
			return
		}
		storeKey := s3ObjectKey(code.S3Bucket, code.S3Key)
		obj, ok := s3Objects.Get(storeKey)
		if code.S3ObjectVersion != "" {
			version, found := s3LookupVersion(storeKey, s3VersionIDFromLabel(code.S3ObjectVersion))
			obj, ok = version.Object, found && !version.DeleteMarker
		}
		if !ok {
			log.Printf("lambda: %s names s3://%s/%s, which no longer exists; it keeps no code", owner, code.S3Bucket, code.S3Key)
			return
		}
		archive, err := s3ObjectData(obj)
		if err != nil {
			log.Printf("lambda: read the deployment package of %s: %v", owner, err)
			return
		}
		code.ZipFile = base64.StdEncoding.EncodeToString(archive)
		code.S3Bucket, code.S3Key, code.S3ObjectVersion = "", "", ""
	}
	for _, row := range lambdaFunctions.ListPrefix("") {
		if fn := row.Item; fn.Code != nil && fn.Code.ZipFile == "" && fn.Code.S3Bucket != "" {
			lambdaFunctions.Update(row.ID, func(fn *LambdaFunction) { migrate(fn.Code, fn.FunctionArn) })
		}
	}
	for _, row := range lambdaVersions.ListPrefix("") {
		lambdaVersions.Update(row.ID, func(versions *[]LambdaVersion) {
			for i := range *versions {
				migrate((*versions)[i].Code, (*versions)[i].FunctionArn)
			}
		})
	}
}
