# Prefix diagnostics contract

`BuildPrefixManifest`, `PrefixManifest.Validate`, `DiagnosePrefix` and
`WithPrefixWireConfirmation` implement this contract. The local reference adapter
is runnable with `go run ./examples/prefix_diagnostics`.

This optional recipe diagnoses an explicitly ordered, already compiled prompt.
It is not a cache, a compilation shortcut, or permission to reuse old content.
Run final budgeting, freshness checks and host privacy/trust projection first.
The recipe never changes roles, order, persistence or content to obtain reuse.

`DiagnosePrefix` accepts messages in their actual adapter-facing order and a
`PrefixRecipe`. Boundaries have caller-owned IDs and terminate **after** an exact
message ID. Boundary IDs and message IDs must be unique; boundaries must occur
in increasing message order. The last boundary separates the static prefix from
the variable tail. Missing, repeated or reversed boundaries fail explicitly.
Tail messages do not participate in prefix hashing. `BuildPrefixManifest` admits
only the prefix. `DiagnosePrefix` additionally returns a separate `TailDigest`
over ordered full typed tail content and pinned rendering/encoding/policy/hints.
It therefore freshly admits **all** messages before their respective encoding;
private tail data is never hashed merely to diagnose reuse. Tail changes do not
invalidate the prefix or change its manifest. An empty tail has a deterministic
digest, not an absent/unknown identity.

Renderer, semantic encoding and admission policy have required opaque
descriptors. The host pins the serializer implementation/registry to the encoding
descriptor and revises it whenever its behavior changes. Core snapshots registry
containers but cannot establish identity of arbitrary host code.
`Authorize` is mandatory and is called on an owned copy of each hashed message
on **every** invocation, even when the previous digest matches. The host must
reject stale, over-budget or private/untrusted content according to its policy.
Failure or cancellation returns no partial report. No serializer runs on a
message until the host has authorized it. This does not claim that contexty can
infer host authorization, remote freshness or a provider's wire budget.

Each boundary digest includes the ordered full typed message references, cache
hints and all other serialized metadata, pinned renderer/encoding/policy and
canonical hint capabilities. Optional per-message compaction/offload references
are host evidence of the final projection and participate in identity. They are
not storage handles or permissions. Changed content remains changed content
without such evidence; evidence permits the more specific invalidation reason.

The metadata-only `PrefixManifest` is self-digested and validated before previous
state is used. It contains no message payload. Comparison returns all affected
boundaries in current order, the first affected ID, and deterministic reasons:
content, order, policy, codec, compaction, offload. Initial construction is not
an invalidation or confirmation of stability. Removing a previous boundary is
reported explicitly as an order change; a missing current boundary has no digest.
An incompatible previous renderer fails with `ErrPrefixRendererMismatch` and
does not claim stability. Encoding changes are reported as codec invalidation.
Required hints not supported by the adapter's declared capabilities fail with
`ErrPrefixRequiredHint`. Optional unsupported hints remain hashed metadata.

Wire confirmation is a separate adapter-owned fact, bound to the exact semantic
boundary digest and renderer. Attaching one never changes semantic identity.
Core validates the binding and canonical SHA-256 syntax, not the provider's
actual request. A new diagnostic run never carries old wire confirmation forward,
even for an unchanged semantic prefix. Confirmations cannot assert remote cache
hits, TTL, availability, billing or savings. The adapter must render/count/check
the final wire request itself.

Acceptance tests cover deterministic multiple boundaries, variable-tail
independence, full wire metadata, all invalidation categories, removed boundaries,
malformed previous manifests, invalid boundary order/IDs, unsupported required
hints, renderer mismatch, fresh authorization, denial before encoding,
cancellation dominance, ownership and separate wire confirmation. A local example
shows host admission, diagnostics and explicit wire confirmation with no remote
cache operation.

## Comparison and confirmation API

`DiagnosePrefix(ctx, messages, recipe, previous)` takes an optional previous
`*PrefixManifest` and returns `PrefixDiagnosticReport`. It validates and owns the
previous manifest before admission callbacks; renderer mismatch fails before
encoding or host execution. `Compared` distinguishes an initial run from an
actual comparison. An empty invalidation list is only semantic equality under
the pinned contracts, not a remote cache claim. All host admission checks run
again even on equality, including variable tail admission. The complete input
and serializer containers are snapshotted before any admission callback, so a
host mutation during prefix admission cannot change the later tail digest.

Invalidations for surviving/new boundaries follow current order. Removed
boundaries follow in previous order and carry `Removed: true`. Their current
digest is absent. `FirstAffectedBoundary` selects the earliest affected prefix
termination position across current and removed boundaries; on equal positions
a removed boundary takes precedence. Removing an earlier diagnostic boundary
does not invalidate an otherwise identical surviving prefix. Changing content,
ordered IDs, hint/policy/capabilities, encoding or projection facts produces the
corresponding reasons in the fixed order listed above; reasons may coexist.

`WithPrefixWireConfirmation(report, confirmation)` returns a deeply owned report
with a separate adapter fact. It requires a valid canonical SHA-256 wire digest,
an existing boundary, its exact semantic digest and the same renderer. Duplicate
confirmation for one boundary or stale/mismatched bindings fail explicitly with
`ErrPrefixWireMismatch`. A new `DiagnosePrefix` report has no confirmations.

## Measuring the actual request

Resolve approved media, retrieval and offload projections, instructions and
tools before admission. Keep independent units and identities.

1. Estimate the prepared core messages. CharTokenEstimator counts runes.
   Inline binary media has unknown cost here. A mandatory unknown estimate
   stops its stage. Do not treat an unavailable estimate as zero.
2. Prepare the chat messages for the pinned destination and validate again
   immediately before use. Report.Bytes covers JSON of MarshalExecution with
   StatePreserve, including model options. For byte window W the fixture
   allows W − 5 output bytes − 3 overhead bytes.
3. Clone the execution, set MaxTokens to 6, add the authorized schema, serialize again and bind
   that entire snapshot to its own digest and limit. The final measurement
   replaces the base byte measurement for this stage. Never add both lengths.
4. Render through the target adapter. Bind the exact body hash to provider,
   endpoint, model, operation, adapter version and applicable settings. The
   owner fixture captures the SDK request body in memory. Headers and URL
   are outside its byte count. Use the target model's counter for that exact
   input, including tools and media. In the synthetic token gate reserve 6
   output tokens and 2 extra tokens once, independently of byte reserves.
   Stop on a required unknown count or overflow. Reauthorize and rebuild from
   the original if anything changes, without independently truncating a copy.
5. Record reported usage separately after execution. Compare corresponding
   input quantities and account for cache reads/writes and output under the
   actual billing contract. Never add a counter estimate to reported usage.

Run `go test -v ./examples/prefix_diagnostics` and the
[chat recipe](../integration/chat/README.md#offline-measurement-recipe).
The developer instruction, approved summary and offloaded report preview
precede a variable question. These are synthetic final projections. The
summary and original reference hashes identify fixture evidence only.
TestPrefix_NativeCompaction and TestPrefix_NativeOffload cover the corresponding
core operations. Changing only the question preserves both boundaries.
Editing the instruction invalidates from instruction onward. Of two adjacent
comparisons, one repeats the exact local NDJSON prefix. The complete local
request is 493 bytes for 46 runes.

The owner probe fixes prompty and both adapters at v0.18.0. Gemini uses
generativelanguage.googleapis.com with gemini-4-neon, GenerateContent,
genai v1.85.0. Claude uses api.anthropic.com with claude-fable-5-2,
Messages, anthropic-sdk-go/v2 v2.25.0. These names identify fixture inputs.
No endpoint availability or acceptance was tested. A replacement transport
captures body bytes and returns a synthetic error without dialing.
The counter and usage columns are independent invented responses shaped
like [Gemini countTokens](https://aistudio.google.com/docs/tokens) and
[Claude count_tokens](https://platform.claude.com/docs/en/build-with-claude/token-counting).
Counts are estimates. Delta is usage input minus count. The gate requires
the provider estimate here, while the rune estimate is diagnostic only.

| Profile / case | Core runes | Base bytes | Final prompty bytes | SDK body bytes | Count | Input usage | Delta |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| Gemini text | 46 | 381 | 396 | 275 | 22 | 23 | +1 |
| Gemini tools | 46 | 381 | 512 | 428 | 51 | 51 | 0 |
| Gemini media | unknown | 457 | 472 | 329 | 280 | 282 | +2 |
| Claude text | 46 | 384 | 399 | 306 | 24 | 24 | 0 |
| Claude tools | 46 | 384 | 515 | 424 | 60 | 59 | −1 |
| Claude media | unknown | 460 | 475 | 389 | 307 | 308 | +1 |

The SDK bodies explicitly carry maxOutputTokens or max_tokens equal to 6.
The synthetic media bytes test serialization only. The exact SDK bytes
preceding the question repeated in **both** adjacent comparisons. Gemini
placed the instruction at byte offset 248 after the question at 139.
Claude used 281 and 192 respectively. The second comparison changed that
instruction. A literal body prefix therefore missed an important change.
Reindenting the same JSON also changed its digest. Neither byte identity
nor semantic identity measures a provider's internal token order or cache hits.

### Cache decision on 2026-12-21

For the paid standard Gemini API Neon profile, Google lists $3 input, $0.15
cache reads and $15 output per million tokens in its
[pricing table](https://aistudio.google.com/docs/pricing#gemini-4-neon).
The [announced Gemini 4 changes](https://aistudio.google.com/docs/caching#gemini-4-caching-pricing-changes)
start January 12, 2027. Eligible writes at the default lifetime cost
1.25 times base input. The [per-request opt-out](https://aistudio.google.com/docs/caching#opt-out-cache-writes)
retains read lookups. Google illustrates it for Interactions. The tested
GenerateContent adapter rejects required request controls with
prompty.ErrCacheRequirement. Chat rejects cache policy with ErrUnsupported.
Do not bypass either refusal. Disabling writes through this stack remains
unconfirmed.

For ten identical hypothetical loads of 10,000 eligible input tokens and
1,000 output tokens each, assuming an empty initial cache and no other
charges, ten paid writes with no hits cost $0.525. No writes and no hits
would cost $0.450. One write and nine full reads would cost $0.201.
These are alternate scenarios for the same token volumes, independent of
the small serialization samples. **Do not add a shared cache.** No approved
live usage, hit rate, count deviation or savings were observed. Reconsider
only with eligible prefix repeats, provider telemetry and a lower measured
total including writes. Keep pricing in the host.
