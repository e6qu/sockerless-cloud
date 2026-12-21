// lambda-runtime-handler is a minimal test handler for the AWS Lambda
// Runtime API. It polls /next in a loop, as every runtime's bootstrap does,
// echoes each payload back via /response, or emits /error when the payload
// contains `"cause":"error"`. A count it keeps in a global variable lasts as
// long as its runtime process, which `"action":"count"` reports;
// `"action":"crash"` leaves a note in /tmp and exits, and `"action":"recall"`
// reads the note back.
//
// Implements the real AWS Lambda Runtime API contract
// (docs.aws.amazon.com/lambda/latest/dg/runtimes-api.html), so it
// works against both real Lambda and the simulator's Runtime API slice.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

func main() {
	api := os.Getenv("AWS_LAMBDA_RUNTIME_API")
	if api == "" {
		fmt.Fprintln(os.Stderr, "AWS_LAMBDA_RUNTIME_API not set")
		os.Exit(1)
	}

	base := "http://" + api
	fmt.Fprintf(os.Stderr, "lambda-runtime-handler: polling %s/2018-06-01/runtime/invocation/next\n", base)
	client := &http.Client{Timeout: 0}
	for {
		serve(client, base)
	}
}

// forward posts the event to url carrying the invocation's trace header on,
// as an instrumented function's outgoing call does.
func forward(client *http.Client, url, traceHeader string, payload []byte) (*http.Response, error) {
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if traceHeader != "" {
		req.Header.Set("X-Amzn-Trace-Id", traceHeader)
	}
	return client.Do(req)
}

// invocations counts the invocations this execution environment served.
var invocations int

func serve(client *http.Client, base string) {
	resp, err := client.Get(base + "/2018-06-01/runtime/invocation/next")
	if err != nil {
		fmt.Fprintf(os.Stderr, "GET /next: %v\n", err)
		if invocations == 0 {
			postInitError(base, err.Error())
		}
		os.Exit(1)
	}
	defer resp.Body.Close()

	requestID := resp.Header.Get("Lambda-Runtime-Aws-Request-Id")
	if requestID == "" {
		fmt.Fprintln(os.Stderr, "no Lambda-Runtime-Aws-Request-Id header")
		os.Exit(1)
	}
	deadline := resp.Header.Get("Lambda-Runtime-Deadline-Ms")
	functionArn := resp.Header.Get("Lambda-Runtime-Invoked-Function-Arn")

	payload, err := io.ReadAll(resp.Body)
	if err != nil {
		fmt.Fprintf(os.Stderr, "read payload: %v\n", err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "invocation %s arn=%s deadline=%s payload=%s\n",
		requestID, functionArn, deadline, string(payload))

	// If payload contains `"cause":"error"`, report as error. Other
	// keywords trigger test-specific branches: "sleep" delays, "echo"
	// round-trips.
	invocations++
	payloadStr := string(payload)
	switch {
	case os.Getenv("INVOCATION_CALLBACK_URL") != "":
		// The function forwards each event to the URL and answers with what
		// it returns: an error status becomes the function's error.
		answer, err := forward(client, os.Getenv("INVOCATION_CALLBACK_URL"), resp.Header.Get("Lambda-Runtime-Trace-Id"), payload)
		if err != nil {
			errorPayload, _ := json.Marshal(map[string]string{"errorMessage": err.Error(), "errorType": "HandlerError"})
			postError(base, requestID, errorPayload)
			break
		}
		body, _ := io.ReadAll(answer.Body)
		answer.Body.Close()
		if answer.StatusCode >= 400 {
			errorPayload, _ := json.Marshal(map[string]string{"errorMessage": string(body), "errorType": "HandlerError"})
			postError(base, requestID, errorPayload)
			break
		}
		postResponse(base, requestID, body)
	case strings.Contains(payloadStr, `"action":"crash"`):
		// Leave a note in /tmp, then die without answering.
		var request struct {
			Note string `json:"note"`
		}
		err := json.Unmarshal(payload, &request)
		if err == nil {
			err = os.WriteFile("/tmp/note", []byte(request.Note), 0o644)
		}
		if err != nil {
			errorPayload, _ := json.Marshal(map[string]string{"errorMessage": err.Error(), "errorType": "HandlerError"})
			postError(base, requestID, errorPayload)
			break
		}
		os.Exit(2)
	case strings.Contains(payloadStr, `"action":"recall"`):
		note, err := os.ReadFile("/tmp/note")
		if err != nil {
			errorPayload, _ := json.Marshal(map[string]string{"errorMessage": err.Error(), "errorType": "HandlerError"})
			postError(base, requestID, errorPayload)
			break
		}
		postResponse(base, requestID, []byte(fmt.Sprintf(`{"note":%q,"invocations":%d}`, note, invocations)))
	case strings.Contains(payloadStr, `"action":"count"`):
		postResponse(base, requestID, []byte(fmt.Sprintf(`{"invocations":%d,"initializationType":%q}`,
			invocations, os.Getenv("AWS_LAMBDA_INITIALIZATION_TYPE"))))
	case strings.Contains(payloadStr, `"action":"hold"`):
		// Hold the invocation until the URL answers, which the caller
		// controls, then report the count.
		var request struct {
			URL string `json:"url"`
		}
		if err := json.Unmarshal(payload, &request); err != nil || request.URL == "" {
			postError(base, requestID, []byte(`{"errorMessage":"hold requires a valid url","errorType":"HandlerError"}`))
			break
		}
		held, err := client.Get(request.URL)
		if err != nil {
			errorPayload, _ := json.Marshal(map[string]string{"errorMessage": err.Error(), "errorType": "HandlerError"})
			postError(base, requestID, errorPayload)
			break
		}
		_, _ = io.Copy(io.Discard, held.Body)
		held.Body.Close()
		postResponse(base, requestID, []byte(fmt.Sprintf(`{"invocations":%d}`, invocations)))
	case strings.Contains(payloadStr, `"action":"http-get"`):
		var request struct {
			URL string `json:"url"`
		}
		if err := json.Unmarshal(payload, &request); err != nil || request.URL == "" {
			postError(base, requestID, []byte(`{"errorMessage":"http-get requires a valid url","errorType":"HandlerError"}`))
			break
		}
		httpClient := &http.Client{Timeout: 2 * time.Second}
		targetResponse, err := httpClient.Get(request.URL)
		if err != nil {
			errorPayload, _ := json.Marshal(map[string]string{
				"errorMessage": err.Error(),
				"errorType":    "HandlerError",
			})
			postError(base, requestID, errorPayload)
			break
		}
		targetBody, readErr := io.ReadAll(targetResponse.Body)
		targetResponse.Body.Close()
		if readErr != nil {
			errorPayload, _ := json.Marshal(map[string]string{
				"errorMessage": readErr.Error(),
				"errorType":    "HandlerError",
			})
			postError(base, requestID, errorPayload)
			break
		}
		responsePayload, _ := json.Marshal(map[string]any{
			"statusCode": targetResponse.StatusCode,
			"body":       string(targetBody),
		})
		postResponse(base, requestID, responsePayload)
	case strings.Contains(payloadStr, `"getObjectContext"`):
		handleObjectLambda(base, requestID, payload)
	case strings.Contains(payloadStr, `"invocationSchemaVersion"`):
		handleBatchOperationsTask(base, requestID, payload)
	case strings.Contains(payloadStr, `"cause":"error"`):
		errPayload := []byte(`{"errorMessage":"test error from handler","errorType":"HandlerError"}`)
		postError(base, requestID, errPayload)
	case strings.Contains(payloadStr, `"action":"sleep"`):
		time.Sleep(2 * time.Second)
		postResponse(base, requestID, payload)
	default:
		postResponse(base, requestID, payload)
	}
}

func postResponse(base, id string, body []byte) {
	resp, err := http.Post(
		fmt.Sprintf("%s/2018-06-01/runtime/invocation/%s/response", base, id),
		"application/json",
		bytes.NewReader(body),
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "POST /response: %v\n", err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		fmt.Fprintf(os.Stderr, "unexpected /response status: %d\n", resp.StatusCode)
	}
}

func postError(base, id string, body []byte) {
	resp, err := http.Post(
		fmt.Sprintf("%s/2018-06-01/runtime/invocation/%s/error", base, id),
		"application/json",
		bytes.NewReader(body),
	)
	if err != nil {
		fmt.Fprintf(os.Stderr, "POST /error: %v\n", err)
		return
	}
	defer resp.Body.Close()
}

func postInitError(base, msg string) {
	body := []byte(fmt.Sprintf(`{"errorMessage":%q,"errorType":"InitError"}`, msg))
	resp, err := http.Post(
		base+"/2018-06-01/runtime/init/error",
		"application/json",
		bytes.NewReader(body),
	)
	if err != nil {
		return
	}
	defer resp.Body.Close()
}

// handleObjectLambda serves an Amazon S3 Object Lambda transformation: read the
// original object from the URL S3 supplied, upper-case it, and post the result
// back on the route S3 routed this read to. The transformed bytes reach the
// caller only through that callback, so a handler that returns without making
// it produces no object at all.
func handleObjectLambda(base, requestID string, payload []byte) {
	var event struct {
		GetObjectContext struct {
			InputS3URL  string `json:"inputS3Url"`
			OutputRoute string `json:"outputRoute"`
			OutputToken string `json:"outputToken"`
		} `json:"getObjectContext"`
	}
	if err := json.Unmarshal(payload, &event); err != nil {
		postError(base, requestID, []byte(`{"errorMessage":"malformed Object Lambda event","errorType":"HandlerError"}`))
		return
	}
	ctx := event.GetObjectContext

	original, err := http.Get(ctx.InputS3URL)
	if err != nil {
		postObjectLambdaHandlerError(base, requestID, "read the original object: "+err.Error())
		return
	}
	body, readErr := io.ReadAll(original.Body)
	original.Body.Close()
	if readErr != nil {
		postObjectLambdaHandlerError(base, requestID, "read the original object: "+readErr.Error())
		return
	}
	if original.StatusCode != http.StatusOK {
		postObjectLambdaHandlerError(base, requestID,
			fmt.Sprintf("the original object returned %d: %s", original.StatusCode, strings.TrimSpace(string(body))))
		return
	}

	transformed := []byte(strings.ToUpper(string(body)))
	if err := writeGetObjectResponse(ctx.OutputRoute, ctx.OutputToken, transformed); err != nil {
		postObjectLambdaHandlerError(base, requestID, err.Error())
		return
	}
	postResponse(base, requestID, []byte(`{"status_code":200}`))
}

// writeGetObjectResponse hands the transformed object back to S3 on the route
// this read was given. The endpoint comes from AWS_ENDPOINT_URL, the same
// coordinate an SDK client in this function would resolve S3 through.
func writeGetObjectResponse(route, token string, body []byte) error {
	endpoint := strings.TrimSuffix(os.Getenv("AWS_ENDPOINT_URL"), "/")
	if endpoint == "" {
		return fmt.Errorf("AWS_ENDPOINT_URL is not set, so there is no S3 endpoint to answer on")
	}
	request, err := http.NewRequest(http.MethodPost, endpoint+"/WriteGetObjectResponse", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build the WriteGetObjectResponse request: %w", err)
	}
	request.Header.Set("x-amz-request-route", route)
	request.Header.Set("x-amz-request-token", token)
	request.Header.Set("x-amz-fwd-status", "200")
	request.Header.Set("x-amz-fwd-header-Content-Type", "text/plain")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return fmt.Errorf("WriteGetObjectResponse: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		detail, _ := io.ReadAll(response.Body)
		return fmt.Errorf("WriteGetObjectResponse returned %d: %s", response.StatusCode, strings.TrimSpace(string(detail)))
	}
	return nil
}

func postObjectLambdaHandlerError(base, requestID, message string) {
	body, _ := json.Marshal(map[string]string{"errorMessage": message, "errorType": "HandlerError"})
	postError(base, requestID, body)
}

// handleBatchOperationsTask answers an Amazon S3 Batch Operations task event
// in either invocation schema: a key naming "permanent" fails permanently, one
// naming "temporary" asks to be redriven, one naming "unanswered" gets no
// result and leaves treatMissingKeysAs unset, and any other succeeds with a
// result string naming the object and the job's "label" user argument.
func handleBatchOperationsTask(base, requestID string, payload []byte) {
	var event struct {
		InvocationSchemaVersion string `json:"invocationSchemaVersion"`
		InvocationID            string `json:"invocationId"`
		Job                     struct {
			UserArguments map[string]string `json:"userArguments"`
		} `json:"job"`
		Tasks []struct {
			TaskID      string `json:"taskId"`
			S3Key       string `json:"s3Key"`
			S3Bucket    string `json:"s3Bucket"`
			S3BucketArn string `json:"s3BucketArn"`
		} `json:"tasks"`
	}
	if err := json.Unmarshal(payload, &event); err != nil {
		postError(base, requestID, []byte(`{"errorMessage":"malformed Batch Operations event","errorType":"HandlerError"}`))
		return
	}
	type result struct {
		TaskID       string `json:"taskId"`
		ResultCode   string `json:"resultCode"`
		ResultString string `json:"resultString"`
	}
	var results []result
	treatMissingKeysAs := "PermanentFailure"
	for _, task := range event.Tasks {
		bucket := task.S3Bucket
		if bucket == "" {
			bucket = strings.TrimPrefix(task.S3BucketArn, "arn:aws:s3:::")
		}
		object := bucket + "/" + task.S3Key
		switch {
		case strings.Contains(task.S3Key, "unanswered"):
			treatMissingKeysAs = ""
		case strings.Contains(task.S3Key, "permanent"):
			results = append(results, result{task.TaskID, "PermanentFailure", "refused " + object})
		case strings.Contains(task.S3Key, "temporary"):
			results = append(results, result{task.TaskID, "TemporaryFailure", "retry " + object})
		default:
			message := "processed " + object
			if label := event.Job.UserArguments["label"]; label != "" {
				message += " for " + label
			}
			results = append(results, result{task.TaskID, "Succeeded", message})
		}
	}
	answer := map[string]any{
		"invocationSchemaVersion": event.InvocationSchemaVersion,
		"invocationId":            event.InvocationID,
		"results":                 results,
	}
	if treatMissingKeysAs != "" {
		answer["treatMissingKeysAs"] = treatMissingKeysAs
	}
	response, _ := json.Marshal(answer)
	postResponse(base, requestID, response)
}
