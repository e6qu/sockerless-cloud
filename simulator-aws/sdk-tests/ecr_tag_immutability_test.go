package aws_sdk_test

import (
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	ecrtypes "github.com/aws/aws-sdk-go-v2/service/ecr/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An immutable tag stays on its image: PutImage and a registry push under it
// are refused, a tag the exclusion filters match moves, and turning the
// repository mutable lets the tag move.
func TestECR_ImmutableTagsRefuseAMove(t *testing.T) {
	t.Parallel()
	c := ecrClient()
	repo := uniquename.New("ecr-immutable")
	_, err := c.CreateRepository(ctx, &ecr.CreateRepositoryInput{
		RepositoryName:     aws.String(repo),
		ImageTagMutability: ecrtypes.ImageTagMutabilityImmutableWithExclusion,
		ImageTagMutabilityExclusionFilters: []ecrtypes.ImageTagMutabilityExclusionFilter{{
			FilterType: ecrtypes.ImageTagMutabilityExclusionFilterTypeWildcard, Filter: aws.String("latest*"),
		}},
	})
	require.NoError(t, err)

	first := ecrPut(t, c, repo, ecrDistinctManifest(21), "v1")
	_, err = c.PutImage(ctx, &ecr.PutImageInput{
		RepositoryName: aws.String(repo), ImageTag: aws.String("v1"), ImageManifest: aws.String(ecrDistinctManifest(22)),
	})
	var tagExists *ecrtypes.ImageTagAlreadyExistsException
	require.ErrorAs(t, err, &tagExists)
	assert.Contains(t, err.Error(), "cannot be overwritten because the repository is immutable")
	assert.Equal(t, []string{"v1"}, ecrDescribeByDigest(t, c, repo, first).ImageTags)

	_, err = c.PutImage(ctx, &ecr.PutImageInput{
		RepositoryName: aws.String(repo), ImageTag: aws.String("v1"), ImageManifest: aws.String(ecrDistinctManifest(21)),
	})
	var imageExists *ecrtypes.ImageAlreadyExistsException
	require.ErrorAs(t, err, &imageExists, "the same image under the same tag changes nothing")

	ecrPut(t, c, repo, ecrDistinctManifest(21), "latest")
	moved := ecrPut(t, c, repo, ecrDistinctManifest(22), "latest")
	assert.Equal(t, []string{"latest"}, ecrDescribeByDigest(t, c, repo, moved).ImageTags, "an excluded tag moves")

	image, err := random.Image(256, 1)
	require.NoError(t, err)
	err = remote.Write(ecrRegistryTag(t, repo, "v1"), image, remote.WithContext(ctx), remote.WithAuth(ecrRegistryAuthenticator(t)))
	require.Error(t, err, "a push may not move an immutable tag")
	assert.Contains(t, err.Error(), "TAG_INVALID")
	assert.Contains(t, err.Error(), "cannot be overwritten because the repository is immutable")

	_, err = c.PutImageTagMutability(ctx, &ecr.PutImageTagMutabilityInput{
		RepositoryName: aws.String(repo), ImageTagMutability: ecrtypes.ImageTagMutabilityMutable,
	})
	require.NoError(t, err)
	require.NoError(t, remote.Write(ecrRegistryTag(t, repo, "v1"), image, remote.WithContext(ctx), remote.WithAuth(ecrRegistryAuthenticator(t))))
	assert.Empty(t, ecrDescribeByDigest(t, c, repo, first).ImageTags, "a mutable tag moved to the pushed image")
}

func TestECR_PutImageRefusesADigestThatDoesNotMatch(t *testing.T) {
	t.Parallel()
	c := ecrClient()
	repo := uniquename.New("ecr-digest-mismatch")
	ecrCreateRepository(t, repo)
	_, err := c.PutImage(ctx, &ecr.PutImageInput{
		RepositoryName: aws.String(repo),
		ImageManifest:  aws.String(ecrDistinctManifest(23)),
		ImageDigest:    aws.String("sha256:" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
	})
	var mismatch *ecrtypes.ImageDigestDoesNotMatchException
	require.ErrorAs(t, err, &mismatch)
}
