package aws_cli_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func requireCountedOnceCLI(t *testing.T, name string, seen []string, want ...string) {
	t.Helper()
	for _, id := range want {
		n := 0
		for _, s := range seen {
			if s == id {
				n++
			}
		}
		assert.Equalf(t, 1, n, "the AWS CLI's walk of %s sees %s once", name, id)
	}
}

// TestCloudFront_ListsPage_CLI has the AWS CLI walk the CloudFront lists one
// item a page: --page-size drives MaxItems on the lists the CLI paginates, and
// --max-items with --marker drives the lists it hands straight to the API.
func TestCloudFront_ListsPage_CLI(t *testing.T) {
	t.Parallel()
	stamp := time.Now().Format("150405000000")

	var stores []string
	for _, suffix := range []string{"a", "b"} {
		name := "clipagingkvs" + stamp + suffix
		out := runCLI(t, awsCLI("cloudfront", "create-key-value-store", "--name", name, "--output", "json"))
		var created struct{ ETag string }
		require.NoError(t, json.Unmarshal([]byte(out), &created))
		stores = append(stores, name)
		t.Cleanup(func() {
			runCLIIgnore(awsCLI("cloudfront", "delete-key-value-store", "--name", name, "--if-match", created.ETag))
		})
	}
	var kvs struct {
		KeyValueStoreList struct{ Items []struct{ Name string } }
	}
	parseJSON(t, runCLI(t, awsCLI("cloudfront", "list-key-value-stores", "--page-size", "1", "--output", "json")), &kvs)
	var names []string
	for _, s := range kvs.KeyValueStoreList.Items {
		names = append(names, s.Name)
	}
	requireCountedOnceCLI(t, "list-key-value-stores", names, stores...)

	var anycast []string
	for _, suffix := range []string{"a", "b"} {
		out := runCLI(t, awsCLI("cloudfront", "create-anycast-ip-list", "--name", "cli-paging-aipl-"+stamp+suffix, "--ip-count", "2", "--output", "json"))
		var created struct{ AnycastIpList cfIDItem }
		require.NoError(t, json.Unmarshal([]byte(out), &created))
		id := created.AnycastIpList.Id
		anycast = append(anycast, id)
		t.Cleanup(func() {
			var got struct{ ETag string }
			if json.Unmarshal([]byte(runCLIIgnoreErr(awsCLI("cloudfront", "get-anycast-ip-list", "--id", id, "--output", "json"))), &got) == nil && got.ETag != "" {
				runCLIIgnore(awsCLI("cloudfront", "delete-anycast-ip-list", "--id", id, "--if-match", got.ETag))
			}
		})
	}
	var walked []string
	marker := ""
	for range 1000 {
		args := []string{"cloudfront", "list-anycast-ip-lists", "--max-items", "1", "--output", "json"}
		if marker != "" {
			args = append(args, "--marker", marker)
		}
		var page struct {
			AnycastIpLists struct {
				Items      []cfIDItem
				Marker     string
				NextMarker string
			}
		}
		parseJSON(t, runCLI(t, awsCLI(args...)), &page)
		require.LessOrEqual(t, len(page.AnycastIpLists.Items), 1, "list-anycast-ip-lists answers at most --max-items items")
		assert.Equal(t, marker, page.AnycastIpLists.Marker, "the page echoes the marker it started at")
		for _, it := range page.AnycastIpLists.Items {
			walked = append(walked, it.Id)
		}
		if marker = page.AnycastIpLists.NextMarker; marker == "" {
			break
		}
	}
	require.Empty(t, marker, "list-anycast-ip-lists stops answering a NextMarker")
	requireCountedOnceCLI(t, "list-anycast-ip-lists", walked, anycast...)

	var groups []string
	for _, suffix := range []string{"a", "b"} {
		out := runCLI(t, awsCLI("cloudfront", "create-connection-group", "--name", "cli-paging-cg-"+stamp+suffix,
			"--no-enabled", "--anycast-ip-list-id", anycast[0], "--output", "json"))
		var created struct{ ConnectionGroup cfIDItem }
		require.NoError(t, json.Unmarshal([]byte(out), &created))
		id := created.ConnectionGroup.Id
		groups = append(groups, id)
		t.Cleanup(func() {
			var got struct{ ETag string }
			if json.Unmarshal([]byte(runCLIIgnoreErr(awsCLI("cloudfront", "get-connection-group", "--identifier", id, "--output", "json"))), &got) == nil && got.ETag != "" {
				runCLIIgnore(awsCLI("cloudfront", "delete-connection-group", "--id", id, "--if-match", got.ETag))
			}
		})
	}
	var listed struct{ ConnectionGroups []cfIDItem }
	parseJSON(t, runCLI(t, awsCLI("cloudfront", "list-connection-groups", "--page-size", "1",
		"--association-filter", "AnycastIpListId="+anycast[0], "--output", "json")), &listed)
	var groupIDs []string
	for _, g := range listed.ConnectionGroups {
		groupIDs = append(groupIDs, g.Id)
	}
	requireCountedOnceCLI(t, "list-connection-groups", groupIDs, groups...)
	assert.Len(t, groupIDs, 2, "the association filter keeps only the groups on the Anycast IP list")

	distID := cfCreateReferencingDistributionCLI(t, cfCustomOriginCLI, "")
	var invalidations []string
	for range 2 {
		var created struct{ Invalidation cfIDItem }
		parseJSON(t, runCLI(t, awsCLI("cloudfront", "create-invalidation", "--distribution-id", distID,
			"--paths", "/index.html", "--output", "json")), &created)
		invalidations = append(invalidations, created.Invalidation.Id)
	}
	var invs struct {
		InvalidationList struct{ Items []cfIDItem }
	}
	parseJSON(t, runCLI(t, awsCLI("cloudfront", "list-invalidations", "--distribution-id", distID,
		"--page-size", "1", "--output", "json")), &invs)
	var invIDs []string
	for _, inv := range invs.InvalidationList.Items {
		invIDs = append(invIDs, inv.Id)
	}
	requireCountedOnceCLI(t, "list-invalidations", invIDs, invalidations...)
	assert.Len(t, invIDs, 2, "the distribution holds the two invalidations")

	out := runCLIExpectError(t, awsCLI("cloudfront", "list-anycast-ip-lists", "--max-items", "0"))
	require.Contains(t, out, "InvalidArgument")
}
