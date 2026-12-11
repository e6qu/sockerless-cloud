package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
)

// awsFileResponse takes a GetObject response's body into w, so an object of
// any size passes through without being held in memory.
type awsFileResponse struct {
	w       io.Writer
	header  http.Header
	status  int
	size    int64
	err     error
	refusal bytes.Buffer
}

func (f *awsFileResponse) Header() http.Header { return f.header }

func (f *awsFileResponse) WriteHeader(status int) {
	if f.status == 0 {
		f.status = status
	}
}

func (f *awsFileResponse) Write(p []byte) (int, error) {
	f.WriteHeader(http.StatusOK)
	if f.status >= http.StatusMultipleChoices {
		return f.refusal.Write(p)
	}
	n, err := f.w.Write(p)
	f.size += int64(n)
	if err != nil && f.err == nil {
		f.err = err
	}
	return n, err
}

// awsGetObjectTo reads an object through GetObject as actor into w and
// returns its size; a refusal returns Amazon S3's error code and message.
func awsGetObjectTo(ctx context.Context, actor awsActor, bucket, key string, w io.Writer) (int64, error) {
	size, _, err := awsGetObjectHeaderTo(ctx, actor, bucket, key, w)
	return size, err
}

// awsGetObjectHeaderTo is awsGetObjectTo that also returns the response's
// headers, Content-Type among them.
func awsGetObjectHeaderTo(ctx context.Context, actor awsActor, bucket, key string, w io.Writer) (int64, http.Header, error) {
	response := &awsFileResponse{w: w, header: http.Header{}}
	if err := awsCallStream(ctx, actor, "s3", http.MethodGet,
		"/"+bucket+"/"+(&url.URL{Path: key}).EscapedPath(), nil, nil, response); err != nil {
		return 0, nil, err
	}
	if response.status >= http.StatusMultipleChoices {
		code, message := awsXMLError(response.refusal.Bytes())
		return 0, nil, fmt.Errorf("%s: %s", code, message)
	}
	return response.size, response.header, response.err
}

// awsListObjectKeys lists the keys under prefix through ListObjectsV2 as
// actor, following each continuation token.
func awsListObjectKeys(ctx context.Context, actor awsActor, bucket, prefix string) ([]string, error) {
	var keys []string
	token := ""
	for {
		query := url.Values{"list-type": {"2"}, "prefix": {prefix}}
		if token != "" {
			query.Set("continuation-token", token)
		}
		status, _, body, err := awsCall(ctx, actor, "s3", http.MethodGet, "/"+bucket+"?"+query.Encode(), nil, nil)
		if err != nil {
			return nil, err
		}
		if status >= http.StatusMultipleChoices {
			code, message := awsXMLError(body)
			return nil, fmt.Errorf("%s: %s", code, message)
		}
		var page struct {
			Contents []struct {
				Key string `xml:"Key"`
			} `xml:"Contents"`
			IsTruncated           bool   `xml:"IsTruncated"`
			NextContinuationToken string `xml:"NextContinuationToken"`
		}
		if err := xml.Unmarshal(body, &page); err != nil {
			return nil, fmt.Errorf("read the ListObjectsV2 response: %w", err)
		}
		for _, object := range page.Contents {
			keys = append(keys, object.Key)
		}
		if !page.IsTruncated || page.NextContinuationToken == "" {
			return keys, nil
		}
		token = page.NextContinuationToken
	}
}
