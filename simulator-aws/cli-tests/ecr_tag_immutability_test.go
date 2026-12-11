package aws_cli_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestECRCLI_ImmutableRepositoryRefusesATagMove(t *testing.T) {
	t.Parallel()
	repo := "cli-ecr-immutable"
	runCLI(t, awsCLI("ecr", "create-repository", "--repository-name", repo, "--image-tag-mutability", "IMMUTABLE"))
	defer runCLI(t, awsCLI("ecr", "delete-repository", "--repository-name", repo, "--force"))
	runCLI(t, awsCLI("ecr", "put-image", "--repository-name", repo,
		"--image-tag", "v1", "--image-manifest", cliECRManifest(400)))

	out := runCLIExpectError(t, awsCLI("ecr", "put-image", "--repository-name", repo,
		"--image-tag", "v1", "--image-manifest", cliECRManifest(401)))
	assert.Contains(t, out, "ImageTagAlreadyExistsException")

	out = runCLIExpectError(t, awsCLI("ecr", "put-image", "--repository-name", repo,
		"--image-tag", "v1", "--image-manifest", cliECRManifest(400)))
	assert.Contains(t, out, "ImageAlreadyExistsException")
}
