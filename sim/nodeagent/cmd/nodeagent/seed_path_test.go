package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A seed path follows the links the image keeps as the guest would, an
// absolute target from the guest's root, and no link leads it out of the
// tree.
func TestSeedPathsFollowTheImagesLinksInsideTheTree(t *testing.T) {
	tree := t.TempDir()
	for _, dir := range []string{"usr/share/certs", "etc/pki/java"} {
		if err := os.MkdirAll(filepath.Join(tree, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	links := map[string]string{
		"etc/ssl":            "/usr/share/certs",
		"etc/cacerts":        "pki/java/../java/cacerts",
		"etc/pki/java/out":   "../../../../../../outside",
		"etc/pki/java/abs":   "/../../etc/pki/java/cacerts",
		"usr/share/certs/up": "..",
	}
	for link, target := range links {
		if err := os.Symlink(target, filepath.Join(tree, link)); err != nil {
			t.Fatal(err)
		}
	}
	for guest, want := range map[string]string{
		"/etc/ssl/ca-certificates.crt":     "usr/share/certs/ca-certificates.crt",
		"/etc/cacerts":                     "etc/pki/java/cacerts",
		"/etc/pki/java/out":                "outside",
		"/etc/pki/java/abs":                "etc/pki/java/cacerts",
		"/etc/ssl/up/certs/cert.pem":       "usr/share/certs/cert.pem",
		"/../../etc/pki/java/cacerts":      "etc/pki/java/cacerts",
		"/etc/pki/tls/certs/ca-bundle.crt": "etc/pki/tls/certs/ca-bundle.crt",
	} {
		got, err := pathInTree(tree, guest)
		if err != nil {
			t.Fatalf("%s: %v", guest, err)
		}
		if got != filepath.Join(tree, want) {
			t.Errorf("%s lies at %s, want %s", guest, got, filepath.Join(tree, want))
		}
	}
	if err := os.Symlink("loop", filepath.Join(tree, "loop")); err != nil {
		t.Fatal(err)
	}
	if _, err := pathInTree(tree, "/loop/file"); err == nil {
		t.Error("a link to itself resolved")
	}
}
