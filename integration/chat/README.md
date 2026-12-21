# Offline native chat consumer

This optional module owns mapping between semantic context and actual native chat
messages. It has no provider SDK or network execution. Run from the repository root:

```sh
make test
make test-integration
make test-e2e
cd integration/chat && GOWORK=off go run ./cmd/recipe
```

Run the recipe from integration/chat with GOWORK=off. The module's development
replace points to the local core; prompty v0.18.0 resolves from its published tag.
Use Go 1.27.5 or later.
Mapping and focused adversarial fixtures run as unit tests. Persistence/restore,
terminal result, cancellation, concurrent CAS and the recipe run under e2e.
The integration profile separately checks the published v0.13.4 core and chat with prompty v0.17.3 in a
temporary module without replacements.
Release publishes this module with prepared manifests alongside core and stores.

`Mapper.Import` accepts stable host records and returns semantic messages plus
mandatory continuation IDs. Persist both in the host; after truncation the list
must still come from the accepted source, not be recomputed from surviving state.
`Mapper.Export` fails if a mandatory state disappeared. It verifies core bindings
and native continuation scope/expiry. Unknown data is rejected explicitly.

The profile supports five roles, text, inline media and URL images, complete JSON
tool calls and single-text tool results. Reasoning, composite media tool results,
image detail, cache controls, streaming argument chunks and unrecognized core
metadata fail. The typed metadata extension keeps native part hints, annotations,
provenance and JSON metadata. The opaque codec carries provider bytes and scoped
annotations. Native JSON metadata is semantically preserved (including large
integers); argument strings and provider payload bytes are exact. No raw state is
rendered as text. See [SupportedMapping](../../docs/supported-mapping.md).

`CompileTurn` uses a traced identity output policy and fail-closed state policy.
`Prepare` checks semantic revisions, projects the final native execution and
produces a report in **wire bytes**, not estimated provider tokens. `ValidatePrepared`
checks source/provenance identity, state gates and the actual execution digest
immediately before use. Do not apply independent native normalization/truncation.
A provider-specific host can substitute its tokenizer and broader mapping profile.

`CommitTerminal` requires an explicit terminal flag and completed native outcome.
For streaming, drain the stream and check both iteration errors and final status.
Confirm completion only after ValidateResponseMetadata, OutcomeCompleted and
StrictText succeed. A partial answer, tool call or early exit cannot authorize a write.
Only the current user turn and terminal assistant response are appended through one
CAS commit. The example is idempotent after a successful retry and preserves
concurrent writes on conflict. Bind terminal continuation to the committed prefix.
The host remains responsible for authenticating terminal events and persisting
mandatory IDs/codec descriptors. Usage is independent of the final request report.

`cmd/recipe` executes the full offline path using an in-memory codec-backed store.
These tests do not prove live provider replay, signature validity, token estimates
or production durability.

Use errors.Is with chat.ErrIncomplete for rejected outcomes and chat.ErrStaleExecution
for a retry whose content conflicts with a saved pair. Reload and reconcile a
conflict before dispatching another turn.

## Editing a projection

Import can stage a fragment while tools run. Keep the mandatory IDs separately.
Send only a complete ordered projection. Export, Prepare and ValidatePrepared
reject broken or pending rounds with contexty.ErrInvalidToolRound. Editing
a cited part, changing its position or moving the annotation to another
record invalidates the binding. A message annotation covers all its parts.
An edited citation or a historical annotated record without annotation_binding
requires a fresh Import of the host-verified record. The host validates offset
units and ranges. Treat ErrStaleExecution as a stop before dispatch. After a
restore check the source and the retained mandatory list, then ValidatePrepared.

## Ordered tool results

**Keep the base refusal.** Run `GOWORK=off go test -v -run '^TestCompositeRound$' .`
in this module. The test host registers example/result/v1. It keeps a short
text view for selection. The extension contains only the final tool result
at part zero. Projection checks the decoder again and reconstructs the
request from the validated prefix and result. Its independent receipt pins ordered message
revisions, call ID, required state IDs and exact wire digest. Selection
accepts or rejects the entire signed round. The wire cost includes the
scan once. The view and checkpoint storage do not consume request bytes.

The offline fixture measured 1,128 bytes before selection and after restart.
The encoded messages occupied 3,665 bytes, excluding the host receipt.
This measures StatePreserve JSON, not provider billing. Gemini represents
ordered images with references and separate parts. OpenAI Responses uses
an ordered output list and rejects IsError. Both carry call ID, ordered
text and image content, MIME and inline bytes. They share a prompty input.
Neither independently implements this checkpoint algorithm. The error
case cannot be replayed through both, so no array is added to ToolPayload.

Keep original media and the independent receipt under host control.
For a one-time migration, read a copy of the original native request,
register the versioned codec, rebuild the whole round and compare bytes,
source references and revisions after a fresh decode. Recheck destination
capabilities and current access before use. If only flattened text remains,
stop. Never infer missing positions, signatures or media.

## Offline measurement recipe

From the repository root run

```sh
(cd integration/chat && GOWORK=off go test -count=1 -v ./cmd/recipe)
sh integration/chat/testdata/measure/run.sh
```

The second command builds an isolated consumer with Go 1.27.5 from the
pinned testdata module and the local core and chat trees. Populate the Go
module cache first if needed. From the same repository root, in a private
temporary directory, copy testdata/measure/go.mod.txt and go.sum.txt from
integration/chat as go.mod and go.sum, apply the two local replacements
shown in run.sh and run `GOWORK=off go mod download`. The test itself uses
GOPROXY=off. Fixture SDK clients have an in-memory transport only. Neither
provider requests nor remote cache writes leave the process.

Migrate byte-based token gates to two checks. Resolve media and instructions
and measure the core projection. Call Prepare and ValidatePrepared using
the same messages, mandatory IDs, profile and current time. MarshalExecution
with StatePreserve measures the base execution. For N bytes, N+8 with output
5 and overhead 3 fits exactly. One fewer byte fails. Clone before adding
tool schemas and check the complete final serialization under a separate
byte limit and hash. The base Report.Bytes stays unchanged.

Bind the final native body fingerprint to the exact destination and model.
Require a fresh input count from the target model, reserve output and remaining
overhead once in tokens and check the token window. Rebuild after any edit.
The local receipt test sends only a copy of the checked byte snapshot to a
counter stub. The isolated consumer verifies the native bytes against pinned
profile-specific synthetic responses. Record actual usage separately, with
missing values distinct from zero. See the [measurements and assumptions](../../docs/prefix-diagnostics.md#measuring-the-actual-request).
Do not turn a rejected cache policy into a silently altered request.

The final clone sets MaxTokens to the reserved 6 output tokens. The immutable
snapshot is the sole input to fresh SDK translations. The probe checks both
providers' actual output fields and mutates the original tools after assembly
to verify that neither count nor request can drift.
