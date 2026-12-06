package aws_cli_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func cliECRManifest(n int) string {
	return fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.docker.distribution.manifest.v2+json","config":{"mediaType":"application/vnd.docker.container.image.v1+json","size":2,"digest":"sha256:%064x"},"layers":[]}`, n)
}

// The preview marks every release image but the newest for expiry and leaves
// the untagged image a tagged rule does not select.
func TestECRCLI_LifecyclePolicyPreviewMarksTheImagesThePolicySelects(t *testing.T) {
	t.Parallel()
	repo := "cli-ecr-lifecycle-marks"
	runCLI(t, awsCLI("ecr", "create-repository", "--repository-name", repo))
	defer runCLI(t, awsCLI("ecr", "delete-repository", "--repository-name", repo, "--force"))
	for i, tag := range []string{"rel-1", "rel-2", "rel-3"} {
		runCLI(t, awsCLI("ecr", "put-image", "--repository-name", repo,
			"--image-tag", tag, "--image-manifest", cliECRManifest(100+i)))
	}
	runCLI(t, awsCLI("ecr", "put-image", "--repository-name", repo, "--image-manifest", cliECRManifest(200)))

	policy := `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"tagged","tagPrefixList":["rel"],"countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}}]}`
	runCLI(t, awsCLI("ecr", "start-lifecycle-policy-preview", "--repository-name", repo,
		"--lifecycle-policy-text", policy))

	out := runCLI(t, awsCLI("ecr", "get-lifecycle-policy-preview", "--repository-name", repo))
	var preview struct {
		Status         string `json:"status"`
		PreviewResults []struct {
			ImageTags           []string `json:"imageTags"`
			AppliedRulePriority int      `json:"appliedRulePriority"`
			Action              struct {
				Type string `json:"type"`
			} `json:"action"`
		} `json:"previewResults"`
		Summary struct {
			ExpiringImageTotalCount int `json:"expiringImageTotalCount"`
		} `json:"summary"`
	}
	parseJSON(t, out, &preview)
	assert.Equal(t, "COMPLETE", preview.Status)
	assert.Equal(t, 2, preview.Summary.ExpiringImageTotalCount)
	require.Len(t, preview.PreviewResults, 2)
	for _, result := range preview.PreviewResults {
		assert.Equal(t, "EXPIRE", result.Action.Type)
		assert.Equal(t, 1, result.AppliedRulePriority)
		require.Len(t, result.ImageTags, 1)
		assert.True(t, strings.HasPrefix(result.ImageTags[0], "rel-"), result.ImageTags)
	}
}

func TestECRCLI_PutLifecyclePolicyRefusesAnInvalidPolicy(t *testing.T) {
	t.Parallel()
	repo := "cli-ecr-lifecycle-invalid"
	runCLI(t, awsCLI("ecr", "create-repository", "--repository-name", repo))
	defer runCLI(t, awsCLI("ecr", "delete-repository", "--repository-name", repo, "--force"))
	both := `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"tagged","tagPatternList":["a*"],"tagPrefixList":["a"],"countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}}]}`
	out := runCLIExpectError(t, awsCLI("ecr", "put-lifecycle-policy", "--repository-name", repo,
		"--lifecycle-policy-text", both))
	assert.Contains(t, out, "InvalidParameterException")
}

// An archived image leaves the default listing and is listed under the
// ARCHIVED filter until it is restored.
func TestECRCLI_ArchivedImagesListUnderTheirStatus(t *testing.T) {
	t.Parallel()
	repo := "cli-ecr-archive-status"
	runCLI(t, awsCLI("ecr", "create-repository", "--repository-name", repo))
	defer runCLI(t, awsCLI("ecr", "delete-repository", "--repository-name", repo, "--force"))
	runCLI(t, awsCLI("ecr", "put-image", "--repository-name", repo,
		"--image-tag", "v1", "--image-manifest", cliECRManifest(300)))

	runCLI(t, awsCLI("ecr", "update-image-storage-class", "--repository-name", repo,
		"--image-id", "imageTag=v1", "--target-storage-class", "ARCHIVE"))
	active := strings.TrimSpace(runCLI(t, awsCLI("ecr", "list-images", "--repository-name", repo,
		"--query", "length(imageIds)", "--output", "text")))
	assert.Equal(t, "0", active)
	status := strings.TrimSpace(runCLI(t, awsCLI("ecr", "describe-images", "--repository-name", repo,
		"--filter", "imageStatus=ARCHIVED", "--query", "imageDetails[0].imageStatus", "--output", "text")))
	assert.Equal(t, "ARCHIVED", status)

	runCLI(t, awsCLI("ecr", "update-image-storage-class", "--repository-name", repo,
		"--image-id", "imageTag=v1", "--target-storage-class", "STANDARD"))
	status = strings.TrimSpace(runCLI(t, awsCLI("ecr", "describe-images", "--repository-name", repo,
		"--image-ids", "imageTag=v1", "--query", "imageDetails[0].imageStatus", "--output", "text")))
	assert.Equal(t, "ACTIVE", status)
}
