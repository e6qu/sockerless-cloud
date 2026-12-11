package gcp_sdk_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	compute "google.golang.org/api/compute/v1"
	"google.golang.org/api/googleapi"
	redis "google.golang.org/api/redis/v1"
)

func TestCompute_RequestIDAnswersARetryWithTheOriginalOperation(t *testing.T) {
	t.Parallel()
	svc := computeService(t)
	const project = "request-id"
	const id = "5f0c1e5a-8d3b-4c1e-9a27-3b6f0e1d2c4a"

	first, err := svc.GlobalAddresses.Insert(project, &compute.Address{Name: "kept"}).RequestId(id).Do()
	require.NoError(t, err)
	retry, err := svc.GlobalAddresses.Insert(project, &compute.Address{Name: "kept"}).RequestId(id).Do()
	require.NoError(t, err, "a retry under the same requestId must not fail as a duplicate")
	assert.Equal(t, first.Name, retry.Name)
	assert.Equal(t, first.Id, retry.Id)

	other, err := svc.GlobalAddresses.Insert(project, &compute.Address{Name: "ignored"}).RequestId(id).Do()
	require.NoError(t, err)
	assert.Equal(t, first.Name, other.Name)
	_, err = svc.GlobalAddresses.Get(project, "ignored").Do()
	var gerr *googleapi.Error
	require.True(t, errors.As(err, &gerr), "the retry ran: %v", err)
	assert.Equal(t, http.StatusNotFound, gerr.Code)

	_, err = svc.GlobalAddresses.Insert(project, &compute.Address{Name: "kept"}).RequestId("5f0c1e5a-8d3b-4c1e-9a27-000000000001").Do()
	require.True(t, errors.As(err, &gerr))
	assert.Equal(t, http.StatusConflict, gerr.Code, "a new requestId runs the request again")

	for _, bad := range []string{"not-a-uuid", "00000000-0000-0000-0000-000000000000"} {
		_, err = svc.GlobalAddresses.Insert(project, &compute.Address{Name: "refused"}).RequestId(bad).Do()
		require.True(t, errors.As(err, &gerr), "requestId %q was admitted", bad)
		assert.Equal(t, http.StatusBadRequest, gerr.Code)
	}
}

func TestCompute_RequestIDOfAFailedRequestRunsAgain(t *testing.T) {
	t.Parallel()
	svc := computeService(t)
	const project = "request-id-failed"
	const id = "0b7e3c2d-1f4a-4e6b-8c9d-2a1b3c4d5e6f"

	_, err := svc.GlobalAddresses.Insert(project, &compute.Address{Name: "Not_A_Name"}).RequestId(id).Do()
	var gerr *googleapi.Error
	require.True(t, errors.As(err, &gerr), "an invalid name was admitted: %v", err)
	assert.Equal(t, http.StatusBadRequest, gerr.Code)
	_, err = svc.GlobalAddresses.Insert(project, &compute.Address{Name: "after-failure"}).RequestId(id).Do()
	require.NoError(t, err)
	_, err = svc.GlobalAddresses.Get(project, "after-failure").Do()
	require.NoError(t, err)
}

func TestMemorystoreRedis_RequestIDAnswersARetryWithTheOriginalOperation(t *testing.T) {
	t.Parallel()
	svc := redisService(t)
	parent := "projects/test-project/locations/us-central1"
	const id = "2c9d4e1f-6a3b-4d7e-8f01-9a2b3c4d5e6f"
	cluster := &redis.Cluster{ShardCount: 1}

	first, err := svc.Projects.Locations.Clusters.Create(parent, cluster).ClusterId("request-id-kept").RequestId(id).Do()
	require.NoError(t, err)
	awaitRedisLRO(t, svc, first)
	retry, err := svc.Projects.Locations.Clusters.Create(parent, cluster).ClusterId("request-id-kept").RequestId(id).Do()
	require.NoError(t, err, "a retry under the same requestId must not fail as a duplicate")
	assert.Equal(t, first.Name, retry.Name)

	name := parent + "/clusters/request-id-kept"
	const deleteID = "2c9d4e1f-6a3b-4d7e-8f01-000000000002"
	deleted, err := svc.Projects.Locations.Clusters.Delete(name).RequestId(deleteID).Do()
	require.NoError(t, err)
	awaitRedisLRO(t, svc, deleted)
	again, err := svc.Projects.Locations.Clusters.Delete(name).RequestId(deleteID).Do()
	require.NoError(t, err, "a retried delete must answer the original operation, not a missing cluster")
	assert.Equal(t, deleted.Name, again.Name)

	_, err = svc.Projects.Locations.Clusters.Delete(name).RequestId("2c9d4e1f-6a3b-4d7e-8f01-000000000003").Do()
	var gerr *googleapi.Error
	require.True(t, errors.As(err, &gerr), "a new requestId runs the delete again: %v", err)
	assert.Equal(t, http.StatusNotFound, gerr.Code)
}
