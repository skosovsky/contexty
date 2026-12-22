# Repository verification

Make uses a Python 3.9+ runner for Go commands and golangci-lint. Modules are discovered
from go.mod files, excluding hidden directories and vendor. All commands use
GOWORK=off. See the [release runbook](release/runbook.md) for full verification.

| Command | Scope |
|---|---|
| `make setup` | Install pinned tools in .tools/bin, download and verify all module dependencies. |
| `make build` / `make vet` | Build or vet every module with read-only manifests. |
| `make run` | Run the offline quickstart. |
| `make unit` | Cacheable ordinary Go tests. |
| `make fmt` | Apply configured gofmt, goimports and golines formatting. |
| `make check` | Build, vet, lint and cacheable tests. No service credentials or Docker required. |
| `make matrix` | Full release sequence, including live tests. |
| `make vuln` | govulncheck v1.11.0 with public database timestamp. |
| `make modules` | List all discovered development modules. |
| `make test` | Fresh ordinary race tests across all modules. |
| `make test-integration` | Files with integration build tag; execute TestIntegration… functions only. |
| `make test-e2e` | Files with e2e build tag; execute TestE2E… functions only. |
| `make test-live` | Files with live build tag; execute TestLive… functions only, including paid calls. |
| `make lint` | Formatting diff and lint without rewriting files. |
| `make fix` | Go fix, formatting and lint fixes; modifies files. |
| `make fuzz` | Every discovered fuzz function separately, 30 seconds per function. |
| `make bench` / `make cover` | Benchmarks / per-module coverage. |

Build tags alone do not exclude ordinary test files. Profile targets combine the tag
with a matching test-name prefix so a module without such tests executes none.
Use the same convention for new tests; each profile runs directly through Go too:

```sh
GOWORK=off go test -race -tags=integration -run '^TestIntegration' ./...
GOWORK=off go test -race -tags=e2e -run '^TestE2E' ./...
```

Recipes use tools from PATH and explicitly propagate command failures.
CI runs lint, fresh unit tests, integration and e2e sequentially.
The runner compares test registrations with build constraints and JSON events.
Set RELEASE_GATE=1 to fail on skipped tests. Run `python3 scripts/test_checks.py -v`
with the pinned scanner on PATH for the offline verification fixtures.

## Contexty profiles

All four modules are discovered, tested and published: core, PostgreSQL, Redis and
integration/chat. Store modules and the chat consumer retain development replacements
for core; GOWORK=off makes these dependencies explicit. Prompty is pinned to its
published v0.18.0. This raises the minimum for chat to Go 1.27.5.
No adjacent checkout is required.

PostgreSQL, Redis standalone and Redis Cluster use integration-tagged tests. They
start isolated containers and clean them with t.Cleanup. Docker daemon availability
is mandatory; selected tests fail rather than skip when prerequisites are missing.
The published core and chat v0.13.4 run with prompty v0.17.3 in an isolated module without replacements.
This graph requires Go 1.27.2 or later and does not prove the current source contract.

The offline chat consumer uses e2e for persistence/restore and terminal history CAS,
including cancellation and concurrent writers. Mapping and focused adversarial cases
remain ordinary tests. Its recipe is also executed by an e2e test.
Contract acceptance and allocation guardrails remain ordinary root tests. Benchmarks
and extended fuzz campaigns are separate. Live evaluation unit tests use fake host
adapters and incur no API charges; no paid provider test is currently supplied.

The tooling package tests the actual Bash release against disposable bare repositories.
It belongs to the root module and adds no runtime executable or module.
CI pins Go 1.27.5 and golangci-lint 2.16.0; local commands use tools from PATH.
The Python tooling uses the standard library.

## Dependency and build matrix

Run from a clean copy. Check the previous revision separately. The production
build target is Go 1.27.5. Check the minimum Go version declared in each
module with automatic toolchain switching disabled.

| Module | Ordinary tests | Tagged suites | Workspace | Scan scope |
|---|---|---|---|---|
| . | core, examples, tooling | integration, fuzz | yes | all packages and examples |
| adapters/store/postgres | adapter | integration | yes | all adapter packages |
| adapters/store/redis | adapter | integration | yes | all adapter packages |
| integration/chat | mapper | e2e | no | mapper and cmd/recipe |

Use GOWORK=off per module. Compare go list -m all before and after tidy.
Verify modules, check tidy -diff, build examples, vet and run both ordinary
and race tests. Check the workspace separately. Run govulncheck v1.11.0
with the public database timestamp in each module and on the external build.
The default source scan covers the active build, excluding test-only imports.
Inventory those separately with go list -deps -test and the matching tags.

### Repeating dependency verification

Use a fresh copy for each graph. Put Go 1.27.5, golangci-lint 2.16.0
built with that toolchain, and govulncheck v1.11.0 on PATH.
`make verify-toolchain` checks the release toolchain, all four expected
module directories, dependency resolution, module integrity, tidy and
the runtime import boundary of the core package. A module may declare a
lower Go minimum. To test that minimum, repeat its build and tagged
dependency listing with the corresponding Go executable first on PATH
and GOTOOLCHAIN=local. An implicit download cannot validate a minimum.

Run the following before and after changes to drivers or the chat adapter.
Capture each graph outside the source checkout. Repeat the two listings
around `go mod tidy` on a disposable update copy. Investigate lower versions
with `go mod graph` and `go mod why -m`. A requirement in the module graph
does not imply the corresponding package is linked.

```sh
set -e
export GOTOOLCHAIN=local
make verify-toolchain
modules=$(make modules)
for module in $modules
do
  (
    cd "$module"
    export GOWORK=off
    go list -m -u -retracted -json all
    go mod graph
    go list -deps ./...
    go list -deps -test -tags=integration,e2e,fuzz,live ./...
    go build ./...
    go vet ./...
    go test -count=1 ./...
  )
done
GOWORK="$PWD/go.work" go test -count=1 ./... ./adapters/store/postgres/... ./adapters/store/redis/...
make lint
make test
make vuln
```

For changes to stores also run `make test-integration` with an isolated Docker
daemon. For chat run `make test-e2e` and the direct dependency combination
under review. Rebuild the external consumer with the target Go executable,
inspect `go version -m` and run `govulncheck -mode=binary -show traces,version`
on that binary. Check the [published wire fixtures](../testdata/v0.13.4/README.md)
separately before switching persisted data.

### Checkpoint integration

Use an isolated Docker daemon. No existing PostgreSQL or Redis instance is
needed. Run from the repository root with the published testdata present.

```sh
make test-integration MODULES="adapters/store/postgres adapters/store/redis"
```

The store tests pin image digests in postgresImages and redisImages.
They create disposable TLS material, check PostgreSQL extended queries
with SCRAM channel binding, and exercise RESP3 and RESP2 on Redis.
TestIntegrationStoreCluster starts three nodes in one disposable container
and checks slot placement and CAS using mutual TLS. The host maps advertised
ports to their Docker ports. Use the logged server versions and subtest
results to validate each image when changing a digest. Never point the
fixtures at an application database. The [checkpoint contract](checkpoint-store.md)
describes recovery and the boundary for acknowledgement loss.
