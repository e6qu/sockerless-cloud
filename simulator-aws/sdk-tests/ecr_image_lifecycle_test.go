package aws_sdk_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	ecrtypes "github.com/aws/aws-sdk-go-v2/service/ecr/types"
	"github.com/e6qu/sockerless-cloud/testutil/uniquename"
	"github.com/google/go-containerregistry/pkg/v1/random"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// ecrDistinctManifest is a manifest whose digest is its own, for a test that
// needs several images in one repository.
func ecrDistinctManifest(n int) string {
	return fmt.Sprintf(`{"schemaVersion":2,"mediaType":"application/vnd.docker.distribution.manifest.v2+json","config":{"mediaType":"application/vnd.docker.container.image.v1+json","size":7,"digest":"sha256:%064x"},"layers":[]}`, n)
}

func ecrPut(t *testing.T, c *ecr.Client, repo, manifest, tag string) string {
	t.Helper()
	in := &ecr.PutImageInput{RepositoryName: aws.String(repo), ImageManifest: aws.String(manifest)}
	if tag != "" {
		in.ImageTag = aws.String(tag)
	}
	out, err := c.PutImage(ctx, in)
	require.NoError(t, err)
	return aws.ToString(out.Image.ImageId.ImageDigest)
}

func ecrDescribeByDigest(t *testing.T, c *ecr.Client, repo, digest string) ecrtypes.ImageDetail {
	t.Helper()
	out, err := c.DescribeImages(ctx, &ecr.DescribeImagesInput{
		RepositoryName: aws.String(repo),
		ImageIds:       []ecrtypes.ImageIdentifier{{ImageDigest: aws.String(digest)}},
	})
	require.NoError(t, err)
	require.Len(t, out.ImageDetails, 1)
	return out.ImageDetails[0]
}

// A tag names one image: pushing another image under it moves it there, and
// the image it left is untagged.
func TestECR_TagMovesToTheImagePushedUnderIt(t *testing.T) {
	t.Parallel()
	c := ecrClient()
	repo := uniquename.New("ecr-tag-move")
	ecrCreateRepository(t, repo)
	first := ecrPut(t, c, repo, ecrDistinctManifest(1), "latest")
	second := ecrPut(t, c, repo, ecrDistinctManifest(2), "latest")

	assert.Empty(t, ecrDescribeByDigest(t, c, repo, first).ImageTags)
	assert.Equal(t, []string{"latest"}, ecrDescribeByDigest(t, c, repo, second).ImageTags)

	untagged, err := c.ListImages(ctx, &ecr.ListImagesInput{
		RepositoryName: aws.String(repo),
		Filter:         &ecrtypes.ListImagesFilter{TagStatus: ecrtypes.TagStatusUntagged},
	})
	require.NoError(t, err)
	require.Len(t, untagged.ImageIds, 1)
	assert.Equal(t, first, aws.ToString(untagged.ImageIds[0].ImageDigest))

	got, err := c.BatchGetImage(ctx, &ecr.BatchGetImageInput{
		RepositoryName: aws.String(repo),
		ImageIds:       []ecrtypes.ImageIdentifier{{ImageTag: aws.String("latest")}},
	})
	require.NoError(t, err)
	require.Len(t, got.Images, 1)
	assert.Equal(t, second, aws.ToString(got.Images[0].ImageId.ImageDigest))
}

// Deleting one of an image's tags leaves the image under its others; deleting
// by digest takes the image and every tag.
func TestECR_BatchDeleteImageByTagKeepsTheImageUnderItsOtherTags(t *testing.T) {
	t.Parallel()
	c := ecrClient()
	repo := uniquename.New("ecr-untag")
	ecrCreateRepository(t, repo)
	digest := ecrPut(t, c, repo, ecrDistinctManifest(3), "v1")
	require.Equal(t, digest, ecrPut(t, c, repo, ecrDistinctManifest(3), "stable"))
	detail := ecrDescribeByDigest(t, c, repo, digest)
	assert.ElementsMatch(t, []string{"v1", "stable"}, detail.ImageTags)

	_, err := c.BatchDeleteImage(ctx, &ecr.BatchDeleteImageInput{
		RepositoryName: aws.String(repo),
		ImageIds:       []ecrtypes.ImageIdentifier{{ImageTag: aws.String("v1")}},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"stable"}, ecrDescribeByDigest(t, c, repo, digest).ImageTags)
	gone, err := c.BatchGetImage(ctx, &ecr.BatchGetImageInput{
		RepositoryName: aws.String(repo),
		ImageIds:       []ecrtypes.ImageIdentifier{{ImageTag: aws.String("v1")}},
	})
	require.NoError(t, err)
	assert.Empty(t, gone.Images)
	require.Len(t, gone.Failures, 1)

	_, err = c.BatchDeleteImage(ctx, &ecr.BatchDeleteImageInput{
		RepositoryName: aws.String(repo),
		ImageIds:       []ecrtypes.ImageIdentifier{{ImageDigest: aws.String(digest)}},
	})
	require.NoError(t, err)
	_, err = c.DescribeImages(ctx, &ecr.DescribeImagesInput{
		RepositoryName: aws.String(repo),
		ImageIds:       []ecrtypes.ImageIdentifier{{ImageDigest: aws.String(digest)}},
	})
	var notFound *ecrtypes.ImageNotFoundException
	require.ErrorAs(t, err, &notFound)
}

// The preview evaluates the policy against the repository's images: the
// tagged rule expires every prod image but the newest, the untagged rule
// archives every untagged image but the newest, and the summary counts both.
func TestECR_LifecyclePolicyPreviewMarksTheImagesThePolicySelects(t *testing.T) {
	t.Parallel()
	c := ecrClient()
	repo := uniquename.New("ecr-preview-marks")
	ecrCreateRepository(t, repo)
	prod := []string{
		ecrPut(t, c, repo, ecrDistinctManifest(11), "prod-1"),
		ecrPut(t, c, repo, ecrDistinctManifest(12), "prod-2"),
	}
	dev := ecrPut(t, c, repo, ecrDistinctManifest(13), "dev-1")
	untagged := []string{
		ecrPut(t, c, repo, ecrDistinctManifest(14), ""),
		ecrPut(t, c, repo, ecrDistinctManifest(15), ""),
	}
	const policy = `{"rules":[
		{"rulePriority":1,"selection":{"tagStatus":"tagged","tagPatternList":["prod*"],"countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}},
		{"rulePriority":2,"selection":{"tagStatus":"untagged","countType":"imageCountMoreThan","countNumber":1},"action":{"type":"transition","targetStorageClass":"archive"}}]}`

	start, err := c.StartLifecyclePolicyPreview(ctx, &ecr.StartLifecyclePolicyPreviewInput{
		RepositoryName: aws.String(repo), LifecyclePolicyText: aws.String(policy),
	})
	require.NoError(t, err)
	require.Equal(t, policy, aws.ToString(start.LifecyclePolicyText))

	preview, err := c.GetLifecyclePolicyPreview(ctx, &ecr.GetLifecyclePolicyPreviewInput{RepositoryName: aws.String(repo)})
	require.NoError(t, err)
	assert.Equal(t, ecrtypes.LifecyclePolicyPreviewStatusComplete, preview.Status)
	require.Len(t, preview.PreviewResults, 2)
	byAction := map[ecrtypes.ImageActionType]ecrtypes.LifecyclePolicyPreviewResult{}
	for _, result := range preview.PreviewResults {
		byAction[result.Action.Type] = result
		assert.Equal(t, ecrtypes.LifecyclePolicyStorageClassStandard, result.StorageClass)
		assert.NotNil(t, result.ImagePushedAt)
	}
	expired := byAction[ecrtypes.ImageActionTypeExpire]
	assert.Contains(t, prod, aws.ToString(expired.ImageDigest))
	assert.Equal(t, int32(1), aws.ToInt32(expired.AppliedRulePriority))
	archived := byAction[ecrtypes.ImageActionTypeTransition]
	assert.Contains(t, untagged, aws.ToString(archived.ImageDigest))
	assert.Empty(t, archived.ImageTags)
	assert.Equal(t, int32(2), aws.ToInt32(archived.AppliedRulePriority))
	assert.Equal(t, ecrtypes.LifecyclePolicyTargetStorageClassArchive, archived.Action.TargetStorageClass)
	assert.NotContains(t, []string{aws.ToString(expired.ImageDigest), aws.ToString(archived.ImageDigest)}, dev)

	require.NotNil(t, preview.Summary)
	assert.Equal(t, int32(1), aws.ToInt32(preview.Summary.ExpiringImageTotalCount))
	require.Len(t, preview.Summary.TransitioningImageTotalCounts, 1)
	assert.Equal(t, int32(1), aws.ToInt32(preview.Summary.TransitioningImageTotalCounts[0].ImageTotalCount))

	tagged, err := c.GetLifecyclePolicyPreview(ctx, &ecr.GetLifecyclePolicyPreviewInput{
		RepositoryName: aws.String(repo),
		Filter:         &ecrtypes.LifecyclePolicyPreviewFilter{TagStatus: ecrtypes.TagStatusTagged},
	})
	require.NoError(t, err)
	require.Len(t, tagged.PreviewResults, 1)
	assert.Equal(t, expired.ImageDigest, tagged.PreviewResults[0].ImageDigest)

	// The preview changes nothing: the images are all still active.
	for _, digest := range append(append(slices.Clone(prod), dev), untagged...) {
		assert.Equal(t, ecrtypes.ImageStatusActive, ecrDescribeByDigest(t, c, repo, digest).ImageStatus)
	}
}

func TestECR_PutLifecyclePolicyRefusesAnInvalidPolicy(t *testing.T) {
	t.Parallel()
	c := ecrClient()
	repo := uniquename.New("ecr-invalid-policy")
	ecrCreateRepository(t, repo)
	for _, policy := range []string{
		`{"rules":[{"rulePriority":1,"selection":{"tagStatus":"tagged","countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}}]}`,
		`{"rules":[{"rulePriority":1,"selection":{"tagStatus":"any","storageClass":"archive","countType":"sinceImageTransitioned","countUnit":"days","countNumber":30},"action":{"type":"expire"}}]}`,
	} {
		_, err := c.PutLifecyclePolicy(ctx, &ecr.PutLifecyclePolicyInput{
			RepositoryName: aws.String(repo), LifecyclePolicyText: aws.String(policy),
		})
		var invalid *ecrtypes.InvalidParameterException
		require.ErrorAs(t, err, &invalid, policy)
	}
	_, err := c.GetLifecyclePolicy(ctx, &ecr.GetLifecyclePolicyInput{RepositoryName: aws.String(repo)})
	var none *ecrtypes.LifecyclePolicyNotFoundException
	require.True(t, errors.As(err, &none), "a refused policy is not stored: %v", err)
}

// An archived image is described and listed with its status, filtered out of
// a plain listing, and refused to a pull with 404; restoring it serves it
// again, and a pull records lastRecordedPullTime.
func TestECR_ArchivedImageCannotBePulledUntilItIsRestored(t *testing.T) {
	t.Parallel()
	c := ecrClient()
	repo := uniquename.New("ecr-archive")
	ecrCreateRepository(t, repo)
	image, err := random.Image(512, 1)
	require.NoError(t, err)
	ref := ecrRegistryTag(t, repo, "v1")
	require.NoError(t, remote.Write(ref, image, remote.WithContext(ctx), remote.WithAuth(ecrRegistryAuthenticator(t))))
	digest, err := image.Digest()
	require.NoError(t, err)

	pushed := ecrDescribeByDigest(t, c, repo, digest.String())
	assert.Equal(t, ecrtypes.ImageStatusActive, pushed.ImageStatus)
	assert.Nil(t, pushed.LastRecordedPullTime, "no pull yet")
	assert.NotEmpty(t, aws.ToString(pushed.ImageManifestMediaType))
	assert.NotEmpty(t, aws.ToString(pushed.ArtifactMediaType))

	before := time.Now().Add(-time.Second)
	_, err = remote.Image(ref, remote.WithContext(ctx), remote.WithAuth(ecrRegistryAuthenticator(t)))
	require.NoError(t, err)
	pulled := ecrDescribeByDigest(t, c, repo, digest.String())
	require.NotNil(t, pulled.LastRecordedPullTime)
	assert.True(t, pulled.LastRecordedPullTime.After(before), "lastRecordedPullTime %v", pulled.LastRecordedPullTime)

	out, err := c.UpdateImageStorageClass(ctx, &ecr.UpdateImageStorageClassInput{
		RepositoryName:     aws.String(repo),
		ImageId:            &ecrtypes.ImageIdentifier{ImageTag: aws.String("v1")},
		TargetStorageClass: ecrtypes.TargetStorageClassArchive,
	})
	require.NoError(t, err)
	assert.Equal(t, ecrtypes.ImageStatusArchived, out.ImageStatus)

	archived := ecrDescribeByDigest(t, c, repo, digest.String())
	assert.Equal(t, ecrtypes.ImageStatusArchived, archived.ImageStatus)
	assert.NotNil(t, archived.LastArchivedAt)
	plain, err := c.DescribeImages(ctx, &ecr.DescribeImagesInput{RepositoryName: aws.String(repo)})
	require.NoError(t, err)
	assert.Empty(t, plain.ImageDetails, "an unfiltered listing returns only ACTIVE images")
	filtered, err := c.ListImages(ctx, &ecr.ListImagesInput{
		RepositoryName: aws.String(repo),
		Filter:         &ecrtypes.ListImagesFilter{ImageStatus: ecrtypes.ImageStatusFilterArchived},
	})
	require.NoError(t, err)
	require.Len(t, filtered.ImageIds, 1)

	_, err = remote.Image(ref, remote.WithContext(ctx), remote.WithAuth(ecrRegistryAuthenticator(t)))
	require.Error(t, err, "an archived image cannot be pulled")
	assert.Contains(t, err.Error(), "MANIFEST_UNKNOWN")

	_, err = c.UpdateImageStorageClass(ctx, &ecr.UpdateImageStorageClassInput{
		RepositoryName:     aws.String(repo),
		ImageId:            &ecrtypes.ImageIdentifier{ImageDigest: aws.String(digest.String())},
		TargetStorageClass: ecrtypes.TargetStorageClassStandard,
	})
	require.NoError(t, err)
	restored := ecrDescribeByDigest(t, c, repo, digest.String())
	assert.Equal(t, ecrtypes.ImageStatusActive, restored.ImageStatus)
	assert.NotNil(t, restored.LastActivatedAt)
	_, err = remote.Image(ref, remote.WithContext(ctx), remote.WithAuth(ecrRegistryAuthenticator(t)))
	require.NoError(t, err, "a restored image is served again")
}
