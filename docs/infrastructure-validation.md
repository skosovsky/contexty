# Infrastructure verification

## Dependency baseline for v0.14.0, 2026-12-20

Measured on darwin/arm64 from two isolated copies based on d6a9cc9.
This checkpoint precedes the separate driver and chat upgrades. The
[repeatable matrix](verification.md#repeating-dependency-verification)
covers the four modules independently, including the chat recipe outside
go.work. No live provider was contacted.

| Module | Go 1.27.1 called advisories | Go 1.27.5 after common updates |
|---|---|---|
| core and examples | GO-2026-7038 | none |
| PostgreSQL | GO-2026-7038, GO-2026-6809, GO-2026-6607 | none |
| Redis | GO-2026-7038, GO-2026-6809, GO-2026-6607 | none |
| integration/chat | GO-2026-7038 | none |

govulncheck v1.11.0 used vuln.go.dev dated 2026-12-16 21:59:06 UTC.
All four original scans exited 3. All four updated scans exited 0.
The Go 1.27.5 external application imported all four local modules,
compiled a synthetic one-message snapshot and passed binary scanning.
A separate published v0.13.4 test binary reported one module-only finding
with no affected calls. Keep it for fixture reproduction only. Rebuild and
scan each deployed executable with its actual toolchain and selected graph.
A module directive alone cannot remediate a standard library advisory.

All four modules passed verify, build, vet and ordinary tests on both
copies. Only the original chat sum file failed tidy -diff. The workspace
passed with core and both stores. Each updated graph also resolved tagged
imports and built on its declared minimum 1.27.1 with GOTOOLCHAIN=local.
The same minimum fails for prompty v0.17.3, which requires at least 1.27.2.
CI pins Go 1.27.5 and golangci-lint 2.16.0 built with that patch. Its
exhaustive checker now calls the map literal check mapliteral.

The core package only imports the standard library at runtime. In the two
stores the tagged test graphs include compress v1.21.0, OTel v1.48.0 and
otelhttp v0.73.0. The normal build excludes those packages. No package
from external x/net v0.65.0 or gRPC was active on this platform. Tidy
removed the temporary gRPC v1.86.0 requirement. containerd/errdefs/pkg
v0.3.0 selects v1.67.0. OTel log/global is deprecated and unused.
Chat now resolves mimetype v1.4.17 in place of retracted v1.4.15.

In an isolated in-memory OTel SDK test, matching resource schemas at
1.45.0 merged and a conflicting schema returned ErrSchemaURLConflict.
Both handler and client transport spans preserved the synthetic query
marker in two of two URLs, with no marker on a query-free control.
Keep sensitive data out of URLs and remove sensitive attributes before
export. These checks used a fake transport and no network exporter.

## Chat upgrade, 2026-12-20

On darwin/arm64 the current mapper passed race tests and four offline E2E
tests with published prompty v0.17.3 on Go 1.27.2 and v0.18.0 on Go 1.27.5.
The latter requires Go 1.27.5 and is the selected dependency. An independent
development checkout also passed on Go 1.27.5. Its contents differ from the
release. The recipe produced identical request bytes across those graphs
and the previous v0.15.0 control (179 bytes, version 1, two messages).
govulncheck v1.11.0 found no called vulnerabilities in chat or its recipe
with the selected graph on Go 1.27.5 using the December 16 database above.

## Historical infrastructure verification

This report covers the earlier migration. See the [current runbook](release/runbook.md).

Validated working tree on local main, based on 912c041. Reference:
[ragy 91e3ff2cdc87c49b5ad9d1cf0afa23d35832521e](https://github.com/skosovsky/ragy/tree/91e3ff2cdc87c49b5ad9d1cf0afa23d35832521e).

### Changes and deviations

- Makefile and scripts/release.sh are byte-identical to the pinned reference.
  All four modules share automatic hidden/vendor-excluding discovery, GOWORK=off,
  standard Make commands and the same source release gate.
- CI keeps the reference actions and Go 1.27.2 / golangci-lint 2.14.0 pins, downloads
  all module dependencies and caches all go.sum files. The ragy PDF/Python step is
  replaced by a Docker prerequisite. Only main and root version tags trigger CI;
  contents: read and persist-credentials: false are retained.
- The chat module has a development core replacement and published prompty v0.15.0.
  PostgreSQL/Redis integration and chat e2e tests use matching build tags and name
  prefixes. The Docker SDK is promoted from indirect to direct test dependency to
  ping the explicitly selected daemon without testcontainers fallback.
- Lint keeps the reference common rules, removes ragy-specific type/path exceptions,
  and uses contexty's local prefix. The sole contexty type exception is Message,
  whose constructors/codecs intentionally fill optional host fields incrementally.
  The runnable recipe has one explained console-output suppression. Private consumer
  helpers are refactored and literals made explicit; public APIs are preserved.
- Release fixtures live in the root tooling test package rather than a separate
  tooling module. The old published baseline is a separate Go integration fixture.
  Python release/consumer entrypoints and legacy Make gates are removed.

### Verification results

| Check | macOS arm64, Go 1.27.1 | Linux amd64, Go 1.27.2 |
|---|---|---|
| make lint | PASS, all four modules, 0 issues | PASS, all four modules, 0 issues |
| make test | PASS, fresh race tests | PASS |
| make test-integration | PASS | PASS |
| make test-e2e | PASS | PASS |
| Bash release fixtures | PASS, Bash 5.3.15 | PASS |

Additional macOS checks: release fixtures on the shebang-selected /bin/bash 3.2.57
(PASS), actionlint 1.7.7, bash -n, golangci-lint config verify,
Git diff whitespace checks and lint with integration/e2e build tags: PASS.
The only t.Skip in the repository is a fuzz-input filter outside required profiles;
required test profiles contain no prerequisite skips.

Integration runs real PostgreSQL, Redis standalone and Redis Cluster containers;
network-dependent published baseline failures propagate. E2e runs persistence/restore,
terminal history with cancellation/retry, simultaneous CAS and the offline recipe.
No live-provider or paid campaign was executed.

Final Linux timings: core race suite 40.199s, release/tooling fixtures 192.198s,
published baseline 23.007s, PostgreSQL integration 2.993s, Redis standalone/Cluster
integration 14.697s, chat e2e 3.401s. The complete sequential Linux run exited 0.

Docker negative check: setting DOCKER_HOST=unix:///tmp/contexty-no-docker.sock
makes TestIntegrationStore fail immediately with a Docker prerequisite error;
it does not skip or silently select another daemon.

The 19 release test functions exercise the actual Bash script against temporary bare
repositories: exact source main / manifest-only candidate tags, nested module paths,
caller HEAD/index/untracked preservation, each required gate failure, collisions,
atomic push refusal, changed candidates, ambiguous delivery, interrupted preparation,
confirmation refusal and inspect/resume/finish. A separate Make fixture checks module
discovery outside adapters and hidden/vendor exclusions. No production remote is used.

Linux uses an isolated /tmp copy, the available golang:1.27.1-bookworm image with
GOTOOLCHAIN=go1.27.2, and golangci-lint built with Go 1.27.2. The Docker socket is
mounted; TESTCONTAINERS_HOST_OVERRIDE=host.docker.internal makes published container
ports reachable from the verification container. The requested 1.27.2 image tag is
unavailable, but the exact 1.27.2 toolchain resolves successfully. This run is under
Docker Desktop amd64 emulation, rather than a native Linux host or GitHub Actions.

### Publication boundary

Production release, push and history repair were not performed. Remote main still
points at cdda9b30fcdf163a2265578592a12e1762f193e5. Local main contains its amended
replacement and therefore is not a fast-forward continuation of remote main.
The release script rejects this situation before publication; history must be
resolved separately before a future production release. All discovered modules,
including integration/chat, receive prepared candidate tags in the new protocol.
