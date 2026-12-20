//go:build !integration && !e2e

package tooling_test

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (f releaseFixture) save(t *testing.T, path, body string) string {
	t.Helper()
	write(t, filepath.Join(f.repo, path), []byte(body))
	command(t, f.repo, "git", "add", "--", path)
	command(t, f.repo, "git", "commit", "--no-gpg-sign", "-qm", "fixture change")
	return command(t, f.repo, "git", "rev-parse", "HEAD")
}

func (f releaseFixture) unchanged(t *testing.T) {
	t.Helper()
	if got := command(t, f.repo, "git", "ls-remote", "--refs", f.remote); got != f.initialRefs {
		t.Fatalf("unexpected refs %s", got)
	}
}

func TestReleaseUnsignedBreak(t *testing.T) {
	t.Parallel()
	// Arrange a signed-by-default caller with the last released tag.
	f := newReleaseFixture(t)
	command(
		t,
		f.repo,
		"git",
		"--git-dir="+f.remote,
		"update-ref",
		"refs/tags/v0.13.4",
		strings.Fields(f.initialRefs)[0],
	)
	f.initialRefs = command(t, f.repo, "git", "ls-remote", "--refs", f.remote)
	if out, err := f.invoke(t, "break", ""); err == nil || !strings.Contains(out, "requires RELEASE_SOURCE") {
		t.Fatal(out)
	}
	if out, err := f.invoke(t, "break", f.source); err == nil || !strings.Contains(out, "missing tracked") {
		t.Fatal(out)
	}
	f.unchanged(t)
	record := filepath.Join(f.repo, ".git/library-releases/active")
	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Fatal("early active")
	}
	f.source = f.save(t, "docs/releases/v0.14.0/NOTICE.md", "# contexty v0.13.4 → v0.14.0\n")
	for _, key := range []string{"commit.gpgSign", "tag.gpgSign", "push.gpgSign"} {
		command(t, f.repo, "git", "config", key, "true")
	}
	command(t, f.repo, "git", "config", "gpg.program", "/missing/signer")
	command(t, f.repo, "git", "config", "user.signingkey", "fixture-key")
	// Act. Refuse the initial prompt, then resume the verified candidate.
	cmd := exec.CommandContext(t.Context(), "bash", "scripts/release.sh", "break", f.source)
	cmd.Dir = f.repo
	cmd.Stdin = strings.NewReader("n\n")
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "aborted") {
		t.Fatalf("%v %s", err, out)
	}
	f.unchanged(t)
	candidate := strings.TrimSpace(string(read(t, filepath.Join(record, "candidate"))))
	if out, err := f.invoke(t, "resume"); err != nil {
		t.Fatal(out)
	}
	// Assert direct refs, unsigned commit and one live run.
	for _, ref := range []string{"v0.14.0", "packages/test/v0.14.0"} {
		if got := command(
			t,
			f.repo,
			"git",
			"--git-dir="+f.remote,
			"rev-parse",
			ref,
		); got != candidate ||
			got == f.source {
			t.Fatal(got)
		}
	}
	if strings.Contains(command(t, f.repo, "git", "--git-dir="+f.remote, "cat-file", "-p", candidate), "gpgsig") {
		t.Fatal("signed candidate")
	}
	if strings.Contains(string(read(t, filepath.Join(record, "checkout/.git/config"))), "fixture-key") {
		t.Fatal("copied key")
	}
	if strings.Count(string(read(t, filepath.Join(record, "gate-test-live.log"))), "target test-live") != 1 {
		t.Fatal("live repeated")
	}
	write(t, filepath.Join(record, "status"), []byte("unknown\n"))
	for _, op := range []string{"inspect", "resume", "finish"} {
		if out, err := f.invoke(t, op); err != nil {
			t.Fatal(out)
		}
	}
}

func TestReleaseRewrite(t *testing.T) {
	t.Parallel()
	for _, rule := range []string{"insteadOf", "pushInsteadOf"} {
		t.Run(rule, func(t *testing.T) {
			t.Parallel()
			// Arrange an SSH rewrite for the fixture destination.
			f := newReleaseFixture(t)
			command(t, f.repo, "git", "config", "url.git@fixture.invalid:."+rule, f.remote)
			// Act.
			out, err := f.invoke(t, "patch", f.source)
			// Assert.
			if err == nil || !strings.Contains(out, "rewrite") {
				t.Fatal(out)
			}
			command(t, f.repo, "git", "config", "--unset-all", "url.git@fixture.invalid:."+rule)
			f.unchanged(t)
		})
	}
}

func TestReleaseBrokenGraphAndRestart(t *testing.T) {
	t.Parallel()
	// Arrange a broken import only visible during candidate verification.
	f := newReleaseFixture(t)
	file := "packages/test/adapter.go"
	original := string(read(t, filepath.Join(f.repo, file)))
	f.source = f.save(t, file, "package adapter\nimport _ \"example.invalid/fixture/missing\"\n")
	// Act. Neither initial delivery nor resume may proceed.
	for _, op := range []string{"patch", "resume"} {
		if out, err := f.invoke(t, op); err == nil || !strings.Contains(out, "fixture/missing") {
			t.Fatal(out)
		}
		f.unchanged(t)
	}
	if out, err := f.invoke(t, "abandon"); err != nil {
		t.Fatal(out)
	}
	// Assert. Archive preserved and a corrected source can publish.
	history, err := os.ReadDir(filepath.Join(f.repo, ".git/library-releases/history"))
	if err != nil || len(history) != 1 {
		t.Fatal(history, err)
	}
	f.source = f.save(t, file, original)
	if out, err := f.invoke(t, "patch", f.source); err != nil {
		t.Fatal(out)
	}
}

func TestReleaseIncompleteGate(t *testing.T) {
	t.Parallel()
	// Arrange. Only the final step of the candidate matrix fails.
	f := newReleaseFixture(t)
	makefile := string(read(t, filepath.Join(f.repo, "Makefile")))
	f.source = f.save(t, "Makefile", strings.Replace(makefile, "@test ! -f reject-check", "@test '$@' != 'bench'", 1))
	record := filepath.Join(f.repo, ".git/library-releases/active")
	// Act.
	for _, op := range []string{"patch", "resume"} {
		if out, err := f.invoke(t, op); err == nil || !strings.Contains(out, "bench") {
			t.Fatal(out)
		}
		f.unchanged(t)
	}
	// Assert. A partial run is never a receipt.
	if _, err := os.Stat(filepath.Join(record, "verified")); !os.IsNotExist(err) {
		t.Fatal("unexpected verification")
	}
}

func TestReleaseReceiptAndVersion(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"receipt", "version", "file", "module", "local-tag"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			// Arrange a verified but declined transaction.
			f := newReleaseFixture(t)
			cmd := exec.CommandContext(t.Context(), "bash", "scripts/release.sh", "patch", f.source)
			cmd.Dir = f.repo
			if out, err := cmd.CombinedOutput(); err == nil ||
				!strings.Contains(string(out), "Publish") && !strings.Contains(string(out), "Candidate:") {
				t.Fatalf("%v %s", err, out)
			}
			record := filepath.Join(f.repo, ".git/library-releases/active")
			switch mode {
			case "local-tag":
				// Another local operation reserved a nested tag after the prompt.
				command(t, f.repo, "git", "update-ref", "refs/tags/packages/test/v0.0.1", f.source)
			case "receipt":
				write(t, filepath.Join(record, "verified"), []byte("wrong\n"))
			case "version":
				command(
					t,
					f.repo,
					"git",
					"--git-dir="+f.remote,
					"update-ref",
					"refs/tags/v0.13.4",
					strings.Fields(f.initialRefs)[0],
				)
				f.initialRefs = command(t, f.repo, "git", "ls-remote", "--refs", f.remote)
			case "file":
				write(t, filepath.Join(record, "checkout/unrelated"), []byte("untracked"))
			case "module":
				write(t, filepath.Join(record, "modules"), []byte(".\n"))
			}
			// Act.
			out, err := f.invoke(t, "resume")
			// Assert.
			if err == nil || mode == "local-tag" && !strings.Contains(out, "local tag collision") {
				t.Fatal(out)
			}
			f.unchanged(t)
		})
	}
}

func TestReleaseVersionChangesDuringApproval(t *testing.T) {
	t.Parallel()
	// Arrange a local publication that waits for approval of the displayed refs.
	f := newReleaseFixture(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", "scripts/release.sh", "patch", f.source)
	cmd.Dir = f.repo
	input, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Act. The remote version changes after the final nested ref is displayed.
	scanner := bufio.NewScanner(output)
	approved := false
	for scanner.Scan() {
		if strings.HasPrefix(scanner.Text(), "refs/tags/packages/test/v0.0.1 ") {
			command(
				t,
				f.repo,
				"git",
				"--git-dir="+f.remote,
				"update-ref",
				"refs/tags/v0.13.4",
				strings.Fields(f.initialRefs)[0],
			)
			f.initialRefs = command(t, f.repo, "git", "ls-remote", "--refs", f.remote)
			if _, err = input.Write([]byte("y\n")); err != nil {
				t.Fatal(err)
			}
			approved = true
		}
	}
	err = cmd.Wait()
	// Assert. Only the concurrent change remains.
	if err == nil || !approved || ctx.Err() != nil || scanner.Err() != nil {
		t.Fatalf("approval=%v exit=%v scan=%v", approved, err, scanner.Err())
	}
	f.unchanged(t)
}
