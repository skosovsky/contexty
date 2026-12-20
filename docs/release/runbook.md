# Release contract

Use Bash, Git, GNU Make, Python 3.9+, the Go toolchain selected by the project,
golangci-lint and govulncheck v1.11.0. Run from a clean local main. Check tracked
files and the index. Keep private or unrelated untracked files outside the commit.
Review every nested module reported by `make modules`. Confirm the live test
environment and spend limits before starting. Never provide production credentials.

## Source

Save the full commit ID and run each command in order. Keep logs outside the tree.
Inspect test names, tags, unselected tests, SKIP reasons and process exits.
Resolve failures or unavailable required suites before proceeding. The runner uses
the public vulnerability database and checks the version and update timestamp
reported by the scan. A local file database is for offline tests only.

```sh
set -e
export GIT_ALLOW_PROTOCOL=https:file
export RELEASE_GATE=1
source_sha=$(git -c commit.gpgSign=false -c tag.gpgSign=false -c push.gpgSign=false rev-parse --verify HEAD)
make matrix
test "$source_sha" = "$(git -c commit.gpgSign=false -c tag.gpgSign=false -c push.gpgSign=false rev-parse --verify HEAD)"
make release RELEASE_SOURCE="${source_sha:?}"
```

The matrix runs modules, lint, test, test-integration, test-e2e, test-live,
vuln, cover, fuzz and bench in order. CI runs a subset. Do not override MODULES
or filter tests. Break increments the minor version before v1. Track
`docs/releases/<version>/NOTICE.md` in source with the correct version heading.
Use `make release-patch` separately for patch changes. A v2 transition needs
new import paths. Version selection uses the highest remote stable root tag.

## Candidate and approval

The only network destination is https://github.com/skosovsky/contexty.git.
A single canonical SSH origin is translated in memory. URL rewrites, multiple
destinations, incompatible main, missing NOTICE, tag collisions, dirty index,
wrong module paths and unexpected candidate files block publication. Local tests
use an absolute path to a bare repository.

Preparation checks the selected source in isolation and pins internal requirements
in a detached checkout. Only module manifests and sums may change. Temporary
module archives and a separate module cache allow an external consumer to build
without workspace or replace directives. The candidate runs the full matrix,
which may incur a second live charge. Inspect gate logs under the common Git
directory in library-releases/active. Verification records source, candidate,
version, directories and module paths. Changes invalidate approval.

Compare the displayed destination, source, candidate, NOTICE and every ref.
Answer y interactively only for the exact set. One unsigned atomic push sends
source to main and lightweight tags to candidate. Declining keeps the transaction.

## Recovery

Run `make release-inspect` after interruption. Check the remote refs and saved
IDs. For the same transaction use `make release-resume`. An intact receipt
avoids repeating live tests. An incomplete gate must pass before delivery.
If the result is unknown, partial, colliding or the remote version changed,
stop and reconcile refs. Never bump again to recover. Only a verified complete
publication can be archived with `make release-finish`.

For a preparation failure before any attempt, `make release-abandon` checks
unchanged remote main and absence of every planned tag, then archives the
transaction under history. Correct the source and repeat its matrix. Never
remove active state. A lock requires checking for a concurrent release and
investigating interruption before moving a confirmed stale lock aside.
