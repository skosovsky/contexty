//go:build integration

package tooling_test

import (
	"testing"
)

func TestIntegrationArchive(t *testing.T) {
	// Arrange.
	root := repoRoot(t)
	// Act. Run the isolated published and current codec processes.
	output := command(t, root, "python3", "-B", "scripts/test_archive.py")
	// Assert.
	t.Log(output)
}
