# Context strategy evaluation contract

Run `go run ./examples/context_evaluation` for JSON offline results. The runner compares sliding window, rolling summary, explicit offload and host-selected retrieval with the same corpus, input capacity, estimator and evaluator. All ports, fixture identities and policies are local host types. No provider SDK, credentials or network client belongs to contexty.

Every row records the actual selected semantic messages and exact content references, pinned policy identities and actual policy thresholds, complete issued-content estimate reports of issued content, original input exclusions, strategy callback counts and host wall-clock duration. Independent adversarial behavior preflights are recorded once per fixture in `behaviors`, outside each strategy row. Timing is diagnostic and excluded from reproducibility comparisons. Offline model quality, provider usage and money are `not measured`; character estimates are never priced as provider tokens. Fixture fact checks prove only deterministic preservation, source attribution, constraints and protocol mechanics. They do not establish LLM answer quality or resistance to retrieved instructions.

Rolling summary processes chronological atomic steps (a completed tool round and the following ordinary host message form one step, so a giant completed result is not an impossible protected recent tail) and feeds the previous working result into later compaction. Its deterministic fixture callback keeps explicit `FACT` markers and their sources. This is an intentionally privileged fixture summarizer, not an LLM. Sliding window exposes fact loss. Offload explicitly stores completed tool evidence as typed artifacts before compiling previews; pending calls are never rewritten. Retrieval searches host source IDs and passes only selected descriptors through bounded, authorized ResourceResolver reads. Summaries and working windows are not archives.

`evaluation.RunLive` is an opt-in host runner with typed Model, Summarizer and Evaluator ports. A host must invoke it explicitly and supply pinned identities, estimator, number of runs and adapters. The offline command cannot enable a provider by flag or environment variable. A host executable calls this port after its own SDK/credential initialization; ordinary tests use mechanical test adapters only. Live reports contain only usage/cost values actually returned by the adapter and evaluation values actually returned by its evaluator. Usage and cost cover only final answer generation; summarizer and evaluator provider usage/cost are `not measured` because their typed ports do not return those observations. Missing measurements remain `not measured`. Provider results are not a universal ranking of strategies.

The in-memory blob/resource adapters in this example are process-local fixtures. See [blob retention](../../docs/blob-retention.md) and [resource content](../../docs/resource-content.md) for durable retention claims, scopes, authorization and bounded restore. Offload reduces issued context, while exact replay capture may retain original private bytes. Capture is a separate retention decision. The external-context cookbook shows checkpoint/claims composition; this evaluation does not claim durability across process restarts.

## Two offline experiments

The control is `go run ./examples/context_budget`. For the paired runs use
the same rule, twelve read-only lookups and a final question. Add one
distinct fact marker and source per result. The local model profile
`fixture/runes-v1` uses CharTokenEstimator for both arms. Reserve 20 output
and 5 wire units before applying the 80% trigger and 50% soft target.
Keep at least two recent rounds. Compare calls, estimated input and output,
retained markers with sources, exact round identity, host code and elapsed
time. Re-run from a serialized copy without a model. Reject promotion if
a shorter view changes rights, arguments, references, protected content
or repeatability, or if the benefit depends on corpus-specific approvals.

Independently compare a single summarizer request with whole-round batches.
The additive fixture has a 20-unit window, 3 instruction units, 2 schema
units and 5 reserved for output. Count service content before accepting a
batch. Require complete preflight, cancellation between calls, no split
rounds and the same attributed facts. More calls or profile-specific
packing alone do not justify a shared helper.

Run `GOWORK=off go test -count=1 -v ./examples/context_evaluation` from
the repository root. Both prototypes are test-only. Times below are single
local samples on Go 1.27.5, darwin/arm64, without the race detector.

### Host-provided short views

The unmodified control measured 1,132 → 214 at 300. Its soft target of
150 was missed. No retry followed. The marked corpus starts at 1,180.
The host runs a TransformHook through TransformPipeline on an owned copy
before CompileSnapshot. Registering it inside compile changed a selected
round revision and failed the complete-round check. Original and approved
references, decisions and reasons remain with the host. The test fixture
accepts only its twelve single-call pairs. An open parallel call stops it. Tool exclusions follow the call name even when the result omits it.

| Approved / 12 | Tail messages / units | Effective limit | Changes | Summary calls | Summary in / out | Final | Facts with sources | ms |
|---|---|---:|---:|---:|---|---:|---|---:|
| 0 | 5 / 220 | 600 | 0 | 1 | 930 / 40 | 290 | 12/12 | 2.16 |
| 10 | 5 / 220 | 600 | 10 | 0 | 0 / 0 | 460 | 12/12 | 6.58 |
| 5 | 5 / 220 | 600 | 5 | 1 | 570 / 40 | 290 | 12/12 | 3.74 |
| 9 | 7 / 313 | 700 | 9 | 0 | 0 / 0 | 532 | 12/12 | 5.50 |
| 8 | 9 / 406 | 800 | 8 | 0 | 0 / 0 | 604 | 12/12 | 6.81 |
| 10 | 5 / 220 | 800 | 8 | 0 | 0 / 0 | 604 | 12/12 | 6.09 |

Tail counts include the final question. The archive is read-only. Restart
decodes the source, recreates approvals, checks references again and
compares the decision log and output. The summary fixture copies markers
and sources. A changed authorization stops replay. A required native
signature uses a separate receipt. Without a known cost the unsigned
shortening path and the no-summary strict pipeline both refuse the input.

**Shared helper decision: no.** Avoiding one summary kept all twelve pairs
but increased final input from 290 to 460 and required trusted short views.
The host still owns authorization and the native profile. See
[reduction_test.go](reduction_test.go), 689 lines including corpus and tests.
Counting inclusive gofmt line spans, the shared host is 258 lines
(70–87, 125–175, 234–301, 402–410, 467–549, 596–600 and 632–655). This includes
the conditional hook invocation and authorization common to the comparison.
Transform adds 58 lines (176–233), for 316 with shortening. Counts exclude
imports, tests, assertion helpers and corpus generation.

### Summarizer input

| Rounds | Policy | Calls | Sent in / out | Attributed facts returned | µs |
|---|---|---:|---|---|---:|
| 6 + 4 | Single | 1 | 15 / 2 | 2/2 | 7.96 |
| 6 + 4 | Batches | 1 | 15 / 2 | 2/2 | 150.62 |
| 6 + 5 | Single | 0 | 0 / 0 | 0/2 | 1.17 |
| 6 + 5 | Batches | 2 | 21 / 2 | 2/2 | 3.29 |
| 6 + 11 | Single | 0 | 0 / 0 | 0/2 | 1.38 |
| 6 + 11 | Batches | 0 | 0 / 0 | 0/2 | 554.58 |
| 6 + 5 | Cancel after one | 1 | 11 / 1 | 0/2 | 6.75 |

Single-request preflight measured 15, 16 and 22 before the reserve.
One additional service unit splits 6 + 4 into two calls with 22 input
units total. A late oversized round returns its assistant content reference
before any call. Cancellation discards partial output.

**Shared helper decision: no.** Batches admitted 6 + 5 at the expense of
a second call. The fixture knows how to combine single-letter facts and
their sources. A general merge and provider accounting remain host work.
See [batches_test.go](batches_test.go), 314 lines including fixtures and tests.
The shared host spans 88 lines (62–66, 95–105, 149–187, 228–236 and 291–314). Single adds
12 lines (253–264), for 100. Batching adds 47 lines (67–70, 106–148),
for 135. Both call the same issue function. Single checks the
complete request independently and never runs the packing algorithm.
These costs are synthetic and do not measure provider tokens or spending.
