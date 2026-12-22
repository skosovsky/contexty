# contexty

Moving from v0.13.4? Read the [v0.14.0 migration notice](docs/releases/v0.14.0/NOTICE.md) before changing chat history or replaying saved compilations.

A Go library for typed LLM context: durable message identity, prompt/checkpoint
projections, token budgets, resources, lineage and optimistic checkpoint storage.
The host supplies its own metadata, tokenizer, policies and callbacks. Tool
execution, model clients, retries and agent loops stay in the host.

## Development

Start with [AGENTS.md](AGENTS.md) and the [documentation index](docs/README.md).
Run `make setup` and `make check` from the repository root. On a minimal
Debian 12 image with Bash, run `bash scripts/setup.sh` first as root.
Use `make run` for the offline two-turn example.

## Installation

This contract makes a clear break in explicit target composition, selection and export,
budget configuration, compile-only selectors,
deferred callback results and transformation status. See the
[consumer migration guide](docs/migration.md) before updating stored state
or callers; old checkpoint/OCC namespaces may need explicit host migration.

```bash
go get github.com/skosovsky/contexty
```

All modules require Go 1.27.5+. See the [v0.14.1 upgrade notice](docs/releases/v0.14.1/NOTICE.md).

`make lint` uses golangci-lint from PATH. CI pins golangci-lint 2.16.0 and Go 1.27.5.

## Quick start

```sh
go run ./examples/quickstart
```

The [offline example](examples/quickstart/main.go) commits two turns using stable
IDs and the version read by each Compile. It prints only turn IDs and history
lengths. The second engine reloads the first approved message from memory.
WithPromptSafe alone leaves raw persistence enabled. Verify the approved text
before compilation and select CurrentTurnPersistPromptSafe for model history.
See the [persistence matrix](docs/output-policy.md#two-turns-and-persistence).

Compile does not commit state. Retry the same logical turn with the same TurnID;
assign a new TurnID to a new event. Nil System/History/Memory inherits stored data;
a nonnil empty slice clears that segment for this compile. Tools is request-only.
Returned result DTOs are owned mutable copies; ConversationState is a private
immutable view with defensive getters.

## Documentation

- [API guide and examples](docs/api-guide.md): messages, tools, deferred blocks, views, targets and wire contracts.
- [Glossary](docs/glossary.md), [migration](docs/migration.md), [contracts](docs/contracts.md).
- [Budget and retention](docs/retention-budget.md), [checkpoint stores](docs/checkpoint-store.md).
- [Projections](docs/context-projections.md), [output policy](docs/output-policy.md), [opaque state](docs/opaque-state.md).
- [Resources](docs/resource-content.md), [blob retention](docs/blob-retention.md), [prefix diagnostics](docs/prefix-diagnostics.md).
- [Release and recovery](docs/release.md), [ownership/concurrency matrix](docs/remediation-contracts.md#ownership-and-concurrency-matrix).
- [Review decisions](docs/remediation-decisions.md).

## Development

```sh
make lint
make test
make test-integration
make test-e2e
```

Use golangci-lint 2.16.0 and Docker for isolated Redis/Postgres integration tests.
All four modules are discovered automatically, with GOWORK=off. Missing mandatory
prerequisites fail the selected profile. See [verification](docs/verification.md)
for test tags, tooling and separate live/benchmark/fuzz commands.

## Native chat mapping

The closed role contract supports system, developer, user, assistant and tool.
Unknown or empty roles return `ErrInvalidRole` at compile, projection and storage
boundaries. Use `RoleDeveloper`; instruction retention and trust remain explicit
host policy. The [SupportedMapping](docs/supported-mapping.md) and
[optional offline consumer](integration/chat/README.md) demonstrate native mapping,
opaque state, final request evidence and terminal history CAS without dependencies
in core.
