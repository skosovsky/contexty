package tooling_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMakeDiscoversModulesOutsideAdaptersAndExcludesHiddenVendor(t *testing.T) {
	// Arrange: nested modules alongside excluded directory trees.
	dir := t.TempDir()
	write(t, filepath.Join(dir, "Makefile"), read(t, filepath.Join(repoRoot(t), "Makefile")))
	for _, module := range []string{".", "adapters/store", "integration/chat", ".peer/module", "vendor/module", "nested/.hidden/module", "nested/vendor/module"} {
		write(t, filepath.Join(dir, module, "go.mod"), []byte("module example.invalid/fixture\n\ngo 1.27.1\n"))
	}
	// Act.
	modules := command(t, dir, "make", "--no-print-directory", "-s", "modules")
	// Assert: one shared dynamic inventory, without directory-specific exclusions.
	if modules != ".\nadapters/store\nintegration/chat" {
		t.Fatalf("unexpected inventory: %s", modules)
	}
}

func TestMakeReleaseEntry(t *testing.T) {
	// Arrange an isolated shell recorder with no Git remote.
	dir := t.TempDir()
	write(t, filepath.Join(dir, "Makefile"), read(t, filepath.Join(repoRoot(t), "Makefile")))
	script := filepath.Join(dir, "scripts/release.sh")
	write(t, script, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\"\n"))
	if err := os.Chmod(script, 0700); err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("a", 40)
	// Act.
	got := command(t, dir, "make", "--no-print-directory", "release", "RELEASE_SOURCE="+sha)
	// Assert.
	if got != "break\n"+sha {
		t.Fatalf("unexpected release arguments %q", got)
	}
}
