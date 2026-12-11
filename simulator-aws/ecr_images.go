package main

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

// The image statuses ImageDetail reports; a record stores "" for ACTIVE.
const (
	ecrImageActive     = "ACTIVE"
	ecrImageArchived   = "ARCHIVED"
	ecrImageActivating = "ACTIVATING"
)

// ecrImageKey is an image record's id: one record per digest in a repository,
// carrying every tag that points at it. A repository name holds no colon.
func ecrImageKey(repo, digest string) string { return repo + ":" + digest }

// ecrTime is an ImageDetail timestamp: epoch seconds to the millisecond, as
// the awsJson1_1 protocol writes a timestamp.
func ecrTime(t time.Time) float64 { return float64(t.UnixMilli()) / 1e3 }

func ecrIsDigest(ref string) bool { return strings.HasPrefix(ref, "sha256:") }

// ecrImagesMu serializes the read-modify-write of a repository's image
// records, since a tag moving between images rewrites two of them. The
// registry's manifest lock may be held when it is taken, never the reverse:
// a control-plane change calls into the registry before it takes this lock.
var ecrImagesMu sync.Mutex

func (img ECRImageDetail) status() string {
	if img.ImageStatus == "" {
		return ecrImageActive
	}
	return img.ImageStatus
}

// ecrRecordManifest registers what a manifest put stored: the image under its
// digest, and ref as its tag unless ref is the digest. A tag that pointed at
// another image of the repository moves; pushing an archived image again
// restores it, as ecr-archive-image.md.gz says.
func ecrRecordManifest(repo, ref, contentType string, data []byte) {
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256(data))
	now := ecrTime(time.Now())
	ecrImagesMu.Lock()
	defer ecrImagesMu.Unlock()
	if !ecrIsDigest(ref) {
		ecrUntagOthersLocked(repo, ref, digest)
	}
	ecrImages.Upsert(ecrImageKey(repo, digest), func(img *ECRImageDetail) {
		if img.ImageDigest == "" {
			*img = ECRImageDetail{
				RegistryId:     ecrRegistryId(),
				RepositoryName: repo,
				ImageDigest:    digest,
				ImageManifest:  string(data),
				PushedAt:       now,
			}
		}
		img.ImageManifestMediaType = contentType
		if !ecrIsDigest(ref) && !slices.Contains(img.ImageTags, ref) {
			img.ImageTags = append(img.ImageTags, ref)
		}
		if img.status() != ecrImageActive {
			img.ImageStatus = ""
			img.LastActivatedAt = now
		}
	})
}

// ecrUntagOthersLocked drops tag from every image of repo but keep.
func ecrUntagOthersLocked(repo, tag, keep string) {
	for _, row := range ecrImages.ListPrefix(repo + ":") {
		if row.Item.ImageDigest == keep || !slices.Contains(row.Item.ImageTags, tag) {
			continue
		}
		ecrImages.Update(row.ID, func(img *ECRImageDetail) {
			img.ImageTags = slices.DeleteFunc(img.ImageTags, func(t string) bool { return t == tag })
		})
	}
}

// ecrRepoImages lists a repository's images, one per digest.
func ecrRepoImages(repo string) []ECRImageDetail {
	rows := ecrImages.ListPrefix(repo + ":")
	out := make([]ECRImageDetail, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.Item)
	}
	return out
}

// ecrResolveImage finds the image a digest or a tag names; a request naming
// both resolves by digest.
func ecrResolveImage(repo, tag, digest string) (ECRImageDetail, bool) {
	if digest != "" {
		img, ok := ecrImages.Get(ecrImageKey(repo, digest))
		return img, ok && (tag == "" || slices.Contains(img.ImageTags, tag))
	}
	if tag == "" {
		return ECRImageDetail{}, false
	}
	for _, img := range ecrRepoImages(repo) {
		if slices.Contains(img.ImageTags, tag) {
			return img, true
		}
	}
	return ECRImageDetail{}, false
}

// ecrDeleteImage removes an image and every tag pointing at it, from the
// registry and from the control plane.
func ecrDeleteImage(repo, digest string) {
	ecrRegistry.DeleteManifest("", repo, digest)
	ecrImagesMu.Lock()
	defer ecrImagesMu.Unlock()
	ecrImages.Delete(ecrImageKey(repo, digest))
}

// ecrRemoveTag removes one tag; "When you remove the last tag from an image,
// the image is deleted from your repository" (BatchDeleteImage).
func ecrRemoveTag(repo string, img ECRImageDetail, tag string) {
	if len(img.ImageTags) == 1 && img.ImageTags[0] == tag {
		ecrDeleteImage(repo, img.ImageDigest)
		return
	}
	ecrRegistry.DeleteTagOnly("", repo, tag)
	ecrImagesMu.Lock()
	defer ecrImagesMu.Unlock()
	ecrImages.Update(ecrImageKey(repo, img.ImageDigest), func(img *ECRImageDetail) {
		img.ImageTags = slices.DeleteFunc(img.ImageTags, func(t string) bool { return t == tag })
	})
}

// ecrServeManifest records a pull of an image and refuses one that is not
// active: "Archived images cannot be pulled. Requests to pull the archived
// image will fail with a 404 error", and a restoring image "remains in the
// archived state and cannot be pulled until the restore completes".
func ecrServeManifest(r *http.Request, _, repo, _ string, m sim.OCIManifest) bool {
	key := ecrImageKey(repo, m.Digest)
	img, ok := ecrImages.Get(key)
	if !ok {
		return true
	}
	if img.status() != ecrImageActive {
		return false
	}
	if r.Method == http.MethodGet {
		ecrImagesMu.Lock()
		ecrImages.Update(key, func(img *ECRImageDetail) { img.LastRecordedPullTime = ecrTime(time.Now()) })
		ecrImagesMu.Unlock()
	}
	return true
}

// ecrSetStorageClass moves an image between the standard and archive storage
// classes. A restore completes when it is requested, within the "up to 20
// minutes" ecr-restore-image.md.gz bounds it by.
func ecrSetStorageClass(repo, digest, target string, at time.Time) {
	ecrImagesMu.Lock()
	defer ecrImagesMu.Unlock()
	ecrImages.Update(ecrImageKey(repo, digest), func(img *ECRImageDetail) {
		switch {
		case target == "ARCHIVE" && img.status() == ecrImageActive:
			img.ImageStatus = ecrImageArchived
			img.LastArchivedAt = ecrTime(at)
		case target == "STANDARD" && img.status() != ecrImageActive:
			img.ImageStatus = ""
			img.LastActivatedAt = ecrTime(at)
		}
	})
}

// An earlier build stored each image once under its digest and once under
// each tag it was pushed with, each copy carrying only the tag of its own
// push. Keep the digest rows and give each the tags whose rows point at it.
func ecrMigrateImagesByDigest(db *sql.DB) error {
	return sim.Migrate(db, "ecr_images/by-digest", func() error {
		legacy, rows, err := sim.LegacyRows[ECRImageDetail](db, "ecr_images")
		if err != nil {
			return err
		}
		images := map[string]ECRImageDetail{}
		tags := map[string][]string{}
		for _, row := range rows {
			img := row.Item
			key := ecrImageKey(img.RepositoryName, img.ImageDigest)
			if _, seen := images[key]; !seen || row.ID == key {
				images[key] = img
			}
			if tag, isTag := strings.CutPrefix(row.ID, img.RepositoryName+":"); isTag && row.ID != key {
				tags[key] = append(tags[key], tag)
			}
		}
		for _, row := range rows {
			legacy.Delete(row.ID)
		}
		for key, img := range images {
			img.ImageTags = tags[key]
			legacy.Put(key, img)
		}
		return nil
	})
}

// ecrTagHeldImmutable reports whether a repository's tag mutability keeps tag
// on the image it names. The exclusion filters make matching tags mutable in
// an IMMUTABLE_WITH_EXCLUSION repository and immutable in a
// MUTABLE_WITH_EXCLUSION one (ecr-image-tag-mutability.md.gz).
func ecrTagHeldImmutable(repo ECRRepository, tag string) bool {
	excluded := slices.ContainsFunc(repo.ImageTagMutabilityExclusionFilters, func(f ECRImageTagMutabilityExclusionFilter) bool {
		return f.FilterType == "WILDCARD" && sim.Wildcard{}.Match(f.Filter, tag)
	})
	switch repo.ImageTagMutability {
	case "IMMUTABLE":
		return true
	case "IMMUTABLE_WITH_EXCLUSION":
		return !excluded
	case "MUTABLE_WITH_EXCLUSION":
		return excluded
	}
	return false
}

// ecrTagMoveRefused reports whether pushing digest under ref would move an
// immutable tag off another image.
func ecrTagMoveRefused(repoName, ref, digest string) bool {
	if ecrIsDigest(ref) {
		return false
	}
	repo, ok := ecrRepositories.Get(repoName)
	if !ok || !ecrTagHeldImmutable(repo, ref) {
		return false
	}
	img, tagged := ecrResolveImage(repoName, ref, "")
	return tagged && img.ImageDigest != digest
}

// The refusal Docker prints as `tag invalid: The image tag 'tag' already exists
// in the 'name' repository and cannot be overwritten because the repository is
// immutable.` (Atlassian BCLOUD-20921).
func ecrImmutableTagMessage(repo, tag string) string {
	return fmt.Sprintf("The image tag '%s' already exists in the '%s' repository and cannot be overwritten because the repository is immutable.", tag, repo)
}

func ecrAdmitManifest(w http.ResponseWriter, _ *http.Request, _, repo, ref, digest string) bool {
	if !ecrTagMoveRefused(repo, ref, digest) {
		return true
	}
	sim.OCIError(w, "TAG_INVALID", ecrImmutableTagMessage(repo, ref), http.StatusBadRequest)
	return false
}
