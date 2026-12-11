package main

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/e6qu/sockerless-cloud/sim"
)

const ecrLifecycleExamplesDoc = "../specs/cloud-api/aws/ecr-lifecycle-policy-examples.md.gz"

var ecrDocPolicyBlock = regexp.MustCompile("(?s)```\n(\\{.*?)```")

func ecrLifecycleExamples(t *testing.T) string {
	t.Helper()
	f, err := os.Open(ecrLifecycleExamplesDoc)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := io.ReadAll(z)
	if err != nil {
		t.Fatal(err)
	}
	return string(doc)
}

// ecrExamplePolicy returns the first policy the examples page gives under the
// section and subsection headings named.
func ecrExamplePolicy(t *testing.T, section, subsection string) string {
	t.Helper()
	doc := ecrLifecycleExamples(t)
	_, rest, ok := strings.Cut(doc, "\n## "+section+"\n")
	if !ok {
		t.Fatalf("the examples page has no section %q", section)
	}
	if subsection != "" {
		if _, rest, ok = strings.Cut(rest, "\n### "+subsection+"\n"); !ok {
			t.Fatalf("section %q has no subsection %q", section, subsection)
		}
	}
	block := ecrDocPolicyBlock.FindStringSubmatch(rest)
	if block == nil {
		t.Fatalf("no policy under %q / %q", section, subsection)
	}
	return block[1]
}

// Every policy the examples page gives passes validation; the page's syntax
// template, which is not JSON, does not.
func TestECRLifecycleAcceptsTheDocumentedExamples(t *testing.T) {
	blocks := ecrDocPolicyBlock.FindAllStringSubmatch(ecrLifecycleExamples(t), -1)
	if len(blocks) < 10 {
		t.Fatalf("the examples page gave %d policies", len(blocks))
	}
	for i, block := range blocks {
		_, err := ecrParseLifecyclePolicy(block[1])
		if template := !json.Valid([]byte(block[1])); template {
			if err == nil {
				t.Errorf("the syntax template %d passed validation", i)
			}
			continue
		}
		if err != nil {
			t.Errorf("example %d refused: %v\n%s", i, err, block[1])
		}
	}
}

func TestECRLifecycleRefusesInvalidPolicies(t *testing.T) {
	cases := map[string]string{
		"both lists":           `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"tagged","tagPatternList":["a*"],"tagPrefixList":["a"],"countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}}]}`,
		"any below another":    `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"any","countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}},{"rulePriority":2,"selection":{"tagStatus":"untagged","countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}}]}`,
		"duplicate priority":   `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"untagged","countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}},{"rulePriority":1,"selection":{"tagStatus":"tagged","tagPrefixList":["a"],"countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}}]}`,
		"two untagged rules":   `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"untagged","countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}},{"rulePriority":2,"selection":{"tagStatus":"untagged","countType":"sinceImagePushed","countUnit":"days","countNumber":1},"action":{"type":"expire"}}]}`,
		"same prefixes":        `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"tagged","tagPrefixList":["a","b"],"countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}},{"rulePriority":2,"selection":{"tagStatus":"tagged","tagPrefixList":["b","a"],"countType":"imageCountMoreThan","countNumber":2},"action":{"type":"expire"}}]}`,
		"archive under 90":     `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"any","storageClass":"archive","countType":"sinceImageTransitioned","countUnit":"days","countNumber":30},"action":{"type":"expire"}}]}`,
		"five wildcards":       `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"tagged","tagPatternList":["test*1*2*3*4*5*6"],"countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}}]}`,
		"unit on a count":      `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"untagged","countType":"imageCountMoreThan","countUnit":"days","countNumber":1},"action":{"type":"expire"}}]}`,
		"no unit on an age":    `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"untagged","countType":"sinceImagePushed","countNumber":1},"action":{"type":"expire"}}]}`,
		"tags on untagged":     `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"untagged","tagPrefixList":["a"],"countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}}]}`,
		"tagged without tags":  `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"tagged","countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}}]}`,
		"transition no target": `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"any","countType":"sinceImagePushed","countUnit":"days","countNumber":1},"action":{"type":"transition"}}]}`,
		"unknown property":     `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"any","countType":"imageCountMoreThan","countNumber":1,"colour":"red"},"action":{"type":"expire"}}]}`,
		"no rules":             `{"rules":[]}`,
	}
	for name, policy := range cases {
		if _, err := ecrParseLifecyclePolicy(policy); err == nil {
			t.Errorf("%s: the policy passed validation", name)
		}
	}
}

// ecrTestImage is an image pushed the given number of hours before now.
func ecrTestImage(name string, hoursAgo float64, now time.Time, tags ...string) ECRImageDetail {
	pushed := now.Add(-time.Duration(hoursAgo * float64(time.Hour)))
	return ECRImageDetail{ImageDigest: "sha256:" + name, ImageTags: tags, PushedAt: ecrTime(pushed)}
}

func ecrMarked(t *testing.T, policy string, images []ECRImageDetail, at time.Time) []string {
	t.Helper()
	rules, err := ecrParseLifecyclePolicy(policy)
	if err != nil {
		t.Fatal(err)
	}
	var marked []string
	for _, mark := range ecrEvaluateLifecycle(images, rules, at) {
		marked = append(marked, strings.TrimPrefix(mark.image.ImageDigest, "sha256:")+":"+mark.action)
	}
	return marked
}

// The examples page's repositories, run through its policies, leave the
// outcome the page states.
func TestECRLifecycleEvaluatesTheDocumentedExamples(t *testing.T) {
	now := time.Now()
	day := 24.0
	cases := []struct {
		section, subsection string
		images              []ECRImageDetail
		want                []string
	}{
		{"Filtering on multiple rules", "Example A", []ECRImageDetail{
			ecrTestImage("A", 10*day, now, "beta-1", "prod-1"),
			ecrTestImage("B", 9*day, now, "beta-2", "prod-2"),
			ecrTestImage("C", 8*day, now, "beta-3"),
		}, []string{"A:EXPIRE"}},
		{"Filtering on multiple rules", "Example B", []ECRImageDetail{
			ecrTestImage("A", 10*day, now, "beta-1", "prod-1"),
			ecrTestImage("B", 9*day, now, "beta-2", "prod-2"),
			ecrTestImage("C", 8*day, now, "beta-3"),
		}, []string{"A:EXPIRE", "B:EXPIRE"}},
		{"Filtering on multiple tags in a single rule", "Example A", []ECRImageDetail{
			ecrTestImage("A", 12*day, now, "alpha-1"),
			ecrTestImage("B", 11*day, now, "beta-1"),
			ecrTestImage("C", 10*day, now, "alpha-2", "beta-2"),
			ecrTestImage("D", 4*day, now, "alpha-3"),
			ecrTestImage("E", 3*day, now, "beta-3"),
			ecrTestImage("F", 2*day, now, "alpha-4", "beta-4"),
		}, []string{"C:EXPIRE"}},
		{"Filtering on multiple tags in a single rule", "Example B", []ECRImageDetail{
			ecrTestImage("A", 10*day, now, "alpha-1", "beta-1", "gamma-1"),
			ecrTestImage("B", 9*day, now, "alpha-2", "beta-2"),
			ecrTestImage("C", 8*day, now, "alpha-3", "beta-3", "gamma-2"),
		}, []string{"A:EXPIRE", "B:EXPIRE"}},
		{"Filtering on all images", "Example A", []ECRImageDetail{
			ecrTestImage("A", 4*day, now, "alpha-1"),
			ecrTestImage("B", 3*day, now, "beta-1"),
			ecrTestImage("C", 2*day, now),
			ecrTestImage("D", 1*day, now, "alpha-2"),
		}, []string{"A:EXPIRE", "B:EXPIRE", "C:EXPIRE"}},
		// D and E are both a day old; E, pushed after D, is the newest.
		{"Filtering on all images", "Example B", []ECRImageDetail{
			ecrTestImage("A", 4*day, now, "alpha-1", "beta-1"),
			ecrTestImage("B", 3*day, now),
			ecrTestImage("C", 2*day, now, "alpha-2"),
			ecrTestImage("D", day+0.1, now, "git hash"),
			ecrTestImage("E", day-0.1, now),
		}, []string{"A:EXPIRE", "B:EXPIRE", "D:EXPIRE"}},
	}
	for _, c := range cases {
		policy := ecrExamplePolicy(t, c.section, c.subsection)
		if got := ecrMarked(t, policy, c.images, now); !slices.Equal(got, c.want) {
			t.Errorf("%s / %s: marked %v, the page says %v", c.section, c.subsection, got, c.want)
		}
	}
}

func TestECRLifecycleArchivesAndExpiresArchivedImages(t *testing.T) {
	now := time.Now()
	const transition = `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"tagged","tagPatternList":["prod*"],"countType":"sinceImagePushed","countUnit":"days","countNumber":30},"action":{"type":"transition","targetStorageClass":"archive"}}]}`
	old := ecrTestImage("old", 40*24, now, "prod-1")
	recent := ecrTestImage("recent", 20*24, now, "prod-2")
	restored := ecrTestImage("restored", 60*24, now, "prod-3")
	restored.LastActivatedAt = ecrTime(now.Add(-24 * time.Hour))
	if got := ecrMarked(t, transition, []ECRImageDetail{old, recent, restored}, now); !slices.Equal(got, []string{"old:TRANSITION"}) {
		t.Fatalf("transition marked %v; a restore counts as a push", got)
	}

	const expireArchived = `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"any","storageClass":"archive","countType":"sinceImageTransitioned","countUnit":"days","countNumber":90},"action":{"type":"expire"}}]}`
	long := ecrTestImage("long", 400*24, now)
	long.ImageStatus, long.LastArchivedAt = ecrImageArchived, ecrTime(now.Add(-100*24*time.Hour))
	short := ecrTestImage("short", 400*24, now)
	short.ImageStatus, short.LastArchivedAt = ecrImageArchived, ecrTime(now.Add(-10*24*time.Hour))
	active := ecrTestImage("active", 400*24, now)
	if got := ecrMarked(t, expireArchived, []ECRImageDetail{long, short, active}, now); !slices.Equal(got, []string{"long:EXPIRE"}) {
		t.Fatalf("archive expiry marked %v", got)
	}
}

func TestECRLifecycleSparesImagesAManifestListReferences(t *testing.T) {
	now := time.Now()
	const policy = `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"untagged","countType":"sinceImagePushed","countUnit":"days","countNumber":1},"action":{"type":"expire"}}]}`
	child := ecrTestImage("child", 48, now)
	loose := ecrTestImage("loose", 48, now)
	index := ecrTestImage("index", 48, now, "v1")
	index.ImageManifest = `{"schemaVersion":2,"mediaType":"application/vnd.oci.image.index.v1+json","manifests":[{"digest":"sha256:child"}]}`
	if got := ecrMarked(t, policy, []ECRImageDetail{child, loose, index}, now); !slices.Equal(got, []string{"loose:EXPIRE"}) {
		t.Fatalf("marked %v; a listed image stays while its list does", got)
	}
}

func TestECRLifecycleFollowsAReferrersSubject(t *testing.T) {
	subject := ECRImageDetail{ImageDigest: "sha256:subject", ImageStatus: ecrImageArchived}
	following := ECRImageDetail{ImageDigest: "sha256:sig", ImageManifest: `{"subject":{"digest":"sha256:subject"}}`}
	orphan := ECRImageDetail{ImageDigest: "sha256:sbom", ImageManifest: `{"subject":{"digest":"sha256:gone"}}`}
	plain := ECRImageDetail{ImageDigest: "sha256:plain", ImageManifest: `{"schemaVersion":2}`}
	expire, archive := ecrLifecycleReferrerActions([]ECRImageDetail{subject, following, orphan, plain})
	if !slices.Equal(expire, []string{"sha256:sbom"}) || !slices.Equal(archive, []string{"sha256:sig"}) {
		t.Fatalf("expire %v, archive %v", expire, archive)
	}
}

// An earlier build stored each image under its digest and again under each
// tag; the migration leaves one record per digest carrying every tag.
func TestECRMigratesImagesByDigest(t *testing.T) {
	db := migrateTestDB(t)
	legacy := legacyStore[ECRImageDetail](t, db, "ecr_images")
	img := ECRImageDetail{RepositoryName: "app", ImageDigest: "sha256:aa", PushedAt: 100}
	legacy.Put("app:sha256:aa", img)
	v1, v2 := img, img
	v1.ImageTags, v2.ImageTags = []string{"v1"}, []string{"v2"}
	legacy.Put("app:v1", v1)
	legacy.Put("app:v2", v2)
	other := ECRImageDetail{RepositoryName: "app", ImageDigest: "sha256:bb", ImageTags: []string{"old"}, PushedAt: 50}
	legacy.Put("app:old", other)

	if err := ecrMigrateImagesByDigest(db); err != nil {
		t.Fatal(err)
	}
	_, rows, err := sim.LegacyRows[ECRImageDetail](db, "ecr_images")
	if err != nil {
		t.Fatal(err)
	}
	got := map[string][]string{}
	for _, row := range rows {
		tags := slices.Clone(row.Item.ImageTags)
		slices.Sort(tags)
		got[row.ID] = tags
	}
	if len(got) != 2 || !slices.Equal(got["app:sha256:aa"], []string{"v1", "v2"}) || !slices.Equal(got["app:sha256:bb"], []string{"old"}) {
		t.Fatalf("migrated rows %v", got)
	}
}

// A pull of an archived image fails with 404, and a pull of an active one
// records lastRecordedPullTime.
func TestECRServeManifestRefusesArchivedImages(t *testing.T) {
	ecrOCITestStores()
	ecrImages.Put(ecrImageKey("app", "sha256:live"), ECRImageDetail{RepositoryName: "app", ImageDigest: "sha256:live"})
	ecrImages.Put(ecrImageKey("app", "sha256:cold"), ECRImageDetail{RepositoryName: "app", ImageDigest: "sha256:cold", ImageStatus: ecrImageArchived})

	get := httptest.NewRequest(http.MethodGet, "/v2/app/manifests/v1", nil)
	if ecrServeManifest(get, "", "app", "v1", sim.OCIManifest{Digest: "sha256:cold"}) {
		t.Fatal("an archived image was served")
	}
	head := httptest.NewRequest(http.MethodHead, "/v2/app/manifests/v1", nil)
	if !ecrServeManifest(head, "", "app", "v1", sim.OCIManifest{Digest: "sha256:live"}) {
		t.Fatal("an active image was refused")
	}
	if img, _ := ecrImages.Get(ecrImageKey("app", "sha256:live")); img.LastRecordedPullTime != 0 {
		t.Fatal("a HEAD recorded a pull")
	}
	before := ecrTime(time.Now())
	if !ecrServeManifest(get, "", "app", "v1", sim.OCIManifest{Digest: "sha256:live"}) {
		t.Fatal("an active image was refused")
	}
	if img, _ := ecrImages.Get(ecrImageKey("app", "sha256:live")); img.LastRecordedPullTime < before {
		t.Fatalf("lastRecordedPullTime %v, pulled at %v", img.LastRecordedPullTime, before)
	}
}

// A policy first runs a day after it is written, expires what it marks from
// the registry as well as the control plane, expires a referrer whose subject
// went, records lastEvaluatedAt and arms the next day's run.
func TestECRLifecyclePolicyRunsADayAfterItIsWritten(t *testing.T) {
	ecrOCITestStores()
	const mediaType = "application/vnd.oci.image.manifest.v1+json"
	manifest := func(config string, subject string) []byte {
		m := `{"schemaVersion":2,"mediaType":"` + mediaType + `","config":{"mediaType":"application/vnd.oci.image.config.v1+json","digest":"sha256:` + config + `","size":2},"layers":[]`
		if subject != "" {
			m += `,"subject":{"mediaType":"` + mediaType + `","digest":"` + subject + `","size":2}`
		}
		return []byte(m + "}")
	}
	old, current := manifest("01", ""), manifest("02", "")
	ecrRegistry.PutManifest("", "app", "v1", mediaType, old)
	ecrRegistry.PutManifest("", "app", "v2", mediaType, current)
	oldImage, _ := ecrResolveImage("app", "v1", "")
	currentImage, _ := ecrResolveImage("app", "v2", "")
	signature := manifest("03", oldImage.ImageDigest)
	ecrRegistry.PutManifest("", "app", ociDigestOf(signature), mediaType, signature)
	written := time.Now()
	ecrImages.Update(ecrImageKey("app", oldImage.ImageDigest), func(img *ECRImageDetail) { img.PushedAt = ecrTime(written.Add(-time.Hour)) })
	ecrImages.Update(ecrImageKey("app", currentImage.ImageDigest), func(img *ECRImageDetail) { img.PushedAt = ecrTime(written) })

	ecrPutLifecyclePolicyRecord("app", `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"tagged","tagPrefixList":["v"],"countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}}]}`, written)
	due, ok := ecrLifecycleRuns.Due("app")
	if !ok || !due.Equal(written.Add(24*time.Hour).UTC()) {
		t.Fatalf("first run due %v, %v", due, ok)
	}
	ecrLifecycleRuns.Settle(due.Add(-time.Second))
	if _, kept := ecrResolveImage("app", "v1", ""); !kept {
		t.Fatal("the policy ran before its day was up")
	}

	ecrLifecycleRuns.Settle(due)
	if _, kept := ecrResolveImage("app", "v1", ""); kept {
		t.Fatal("the older image outlived its run")
	}
	if _, served := ecrRegistry.GetManifest("", "app", oldImage.ImageDigest); served {
		t.Fatal("the registry still serves the expired image")
	}
	if _, kept := ecrImages.Get(ecrImageKey("app", ociDigestOf(signature))); kept {
		t.Fatal("the referrer outlived its subject")
	}
	if _, kept := ecrResolveImage("app", "v2", ""); !kept {
		t.Fatal("the newest image expired")
	}
	policy, _ := ecrLifecyclePolicies.Get("app")
	if policy.LastEvaluatedAt != ecrTime(due) {
		t.Fatalf("lastEvaluatedAt %v, the run was due %v", policy.LastEvaluatedAt, ecrTime(due))
	}
	if next, ok := ecrLifecycleRuns.Due("app"); !ok || !next.Equal(due.Add(24*time.Hour)) {
		t.Fatalf("next run due %v, %v", next, ok)
	}

	ecrDeleteLifecyclePolicyRecord("app")
	if _, armed := ecrLifecycleRuns.Due("app"); armed {
		t.Fatal("a deleted policy keeps its run")
	}
}

func ociDigestOf(data []byte) string {
	return fmt.Sprintf("sha256:%x", sha256.Sum256(data))
}
