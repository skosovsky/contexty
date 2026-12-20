# Supported mapping

The semantic role set is closed: system, developer, user, assistant, tool.
`Role.Validate` returns `ErrInvalidRole` for empty or unknown roles. Compilation
validates inputs before host transforms, and outputs before publication, regardless
of output policy. Codecs, materialization, export and delta application use the
same contract. Developer is preserved; it is never implicitly mapped to system.
A role does not grant trust, permissions, or instruction precedence.

Instruction retention is explicit: messages outside history are fixed during
compile budgeting; history instructions are retained only when selected by the
host's `Retention.Roles` (include both system and developer if desired), IDs or
references. Overflow of required messages is an error, not silent eviction.

## Host mapping profile

The optional module `integration/chat` contains a real execution consumer. Core
has no dependency on that consumer. Inputs are ordered host records with stable
message IDs and native chat values; outputs retain the host record identity and
source metadata. Assembly order is system, history (including the current turn
once), tools, memory. This is a host choice, not provider instruction precedence.

| Field | Contract |
|---|---|
| Five roles, message ID, ordered parts | Exact preservation |
| Text | Exact preservation |
| URL image, MIME, inline media bytes | Exact preservation via typed MediaPart |
| Image detail | Explicit unsupported when the destination has no detail field |
| Tool call ID/name/arguments | Exact argument string in host codec; semantic JSON in AST, without float64 |
| Tool result text/name/CallID/IsError | Exact preservation |
| Structured error/progress/control, binary or JSON tool result | Unsupported unless a separate host mapping profile declares it |
| Nested multimodal tool result | Explicit unsupported; never flattened |
| Reasoning | Explicit unsupported; never converted to ordinary text |
| Part and message annotations, scoped metadata | Exact preservation in registered host extension/state codec |
| Provider bytes/scope/Required | Exact preservation in OpaqueState host payload |
| Provider expiry | Import and ValidatePrepared reject offsets with sub-minute precision (`ErrUnsupported`). JSON preserves the instant and whole-minute offset. Location names and monotonic readings are omitted. |
| SourceRefs and native provenance/layer kind | Exact preservation in host records and codec; no inferred source authority |
| Native JSON metadata/annotation values | Semantic JSON preservation, including large integers |
| Core Actor/Origin/LLMCache/Provenance and unrecognized extensions | Unsupported in this profile |
| Native cache controls, argument chunks | Explicit unsupported |
| ContinuationUnavailable | Import returns `prompty.ErrStateUnavailable` without partial output |

Unsupported mapping returns the consumer's `ErrUnsupported`. No partial output
is returned. This is an executable subset, not a claim that native messages and
semantic AST nodes are interchangeable. Exact argument bytes are kept in a typed
host extension because JSON envelopes may normalize whitespace; the native request
restores them only when they still match the semantic arguments. Unsupported
image detail is detected before execution. Core's other media capabilities remain
available to hosts defining a broader profile.

## State and persistence

The host registers one defensive codec for metadata and one for opaque payloads.
Provider state and scoped annotations bind to the exact ordered context prefix
before their carrier through declared OpaqueBinding references. State metadata is
not ordinary text. The core checks codecs, placement, profile and dependencies;
the host checks provider destination, expiry and mandatory continuation at restore
and immediately before execution. Unknown codecs, invalid bytes and stale bindings
fail closed. Required state IDs are pinned by the host; dropping their carrier or
wrapper remains an execution error even under a permissive compile policy.

Save through ConversationCodec with the same registries/profile. Restore performs
core binding validation, then host continuation validation. Clone implementations
must own slices, JSON bytes, timestamps and nested metadata. Live provider replay
and signature verification are outside this offline recipe's evidence.

## Budget and history ownership

Core is the primary history selection/budget owner. The host uses no second
independent history truncation. Its final wire-byte report counts the actual native execution
representation, pins a digest and destination identity, and applies output/wire
reservations once. This offline byte budget is not a provider token budget;
unknown counting or stale reports fail. A provider tokenizer can replace the host
counter. Compile estimates and actual provider usage are distinct evidence.

Native projection validates semantic identity/provenance, declared bindings,
mandatory state, scope/expiry and the final report immediately before execution.
An altered projection requires a new preparation and report; a stale prepared
request is rejected. Hosts must not silently normalize, reorder or truncate it.

The recipe loads an immutable state, compiles a current turn exactly once and
accepts only a terminal complete response. Cancellation and incomplete streaming
produce no ordinary history commit. A single CAS delta appends the current turn
and terminal assistant message. Stable turn/result IDs make successful retries
idempotent; CAS conflicts preserve concurrent writes. Interrupted history needs a
separate explicit host decision. The example uses an in-memory store and offline
terminal response, not a durable backend or a live execution engine.

## Prompty boundary

The host adapts its own types explicitly to ordered Record values.
Mapper.Import consumes prompty.ChatMessage and returns owned semantic
messages plus mandatory state IDs. Mapper.Export checks continuation with
prompty.ValidateContinuation and reconstructs the native parts. The default
tool result contains exactly one text value. A JSON result in the audit
bridge was rendered as text. This profile rejects that conversion.

CompileTurn passes one user turn to CompileSnapshot. Prepare serializes the
selected execution with prompty.MarshalExecution and StatePreserve. Restore
with prompty.UnmarshalExecution, then ValidatePrepared against the retained
source before invoking the model. The host owns dispatch and side effects.

Consume Stream.Events through exhaustion. Check the final stream status,
all transport and validation errors, prompty.ValidateResponseMetadata,
OutcomeCompleted and strict text before asserting terminal completion.
An early stop, cancellation, missing Finish, late failure, pause, tool call,
refusal or incomplete response leaves the pair uncommitted even if a text
delta was visible. CommitTerminal uses Response.AssistantMessage for the
assistant projection. A confirmed retry with identical messages is a no-op.
Empty and absent SourceRefs denote the same list after persistence.
A change to a source reference is a content change.
Different content under either ID returns ErrStaleExecution. A competing
write preserves the winner and returns ErrConversationVersionConflict.

## Manual projection before dispatch

Import accepts fragments. Pending calls may be stored while the host collects
results. Export checks the entire ordered projection with InspectToolRoundStates.
Only complete rounds can be sent. Orphan or duplicate results and missing replies
return contexty.ErrInvalidToolRound. Prepare uses Export before counting bytes.
ValidatePrepared repeats the same checks after restoration and compares the
actual native request with its report. Never send partial results or repair a
round by dropping individual messages.

For annotated records the host metadata extension carries an annotation_binding
digest over the original record identity, source references and wire hints.
Part annotations require the original role and the same core part type and content at the same
part index. A message annotation covers every part. An unrelated unannotated
part may change if no continuation binds it. A stale annotation returns
ErrStaleExecution. Reimport a newly verified record after editing its citation.
The host determines syntax, offset units and correctness at import. No offset
is inferred from length or adjusted during export. Keep imported metadata and
the mandatory IDs from Import in trusted host storage. A digest detects stale
data but does not authenticate host input. Reimport older annotated records
without the binding from verified source data before dispatch.

Record IDs must be nonempty and unique across the assembled projection. IDs
and source reference strings must be valid UTF-8. Tool arguments are inline
JSON with valid Unicode scalar values and unique object keys at every level. Blob references for arguments are
unsupported. A whole-message annotation binds provider state as well as all
parts. Empty inline media has the same wire value before and after restoration.

A continuation belongs to its imported record. Its ID is `state:<record ID>`.
Supply the exact set of mandatory IDs retained at import, without duplicates.
An optional state cannot satisfy a mandatory entry.

### Separate signed parts

A signature attached to supported text can round-trip as StatePayload.
An empty standalone ReasoningPart still occupies a position. The standard
profile returns ErrUnsupported for reasoning, including empty parts. Never
coerce it to text. Keep the full ordered prefix and the independent host
checkpoint described in [opaque state](opaque-state.md#chat-host-checkpoint).
A generation continuation token belongs to an unfinished operation and must
stay outside history. Preserve scoped response annotations with StatePreserve
and use only an adapter-confirmed final answer for display.

**Decision for v0.14.0 — keep standalone reasoning outside the standard
profile.** The [host experiment](../integration/chat/testdata/continuation)
uses 176 lines of Go for a registered opaque codec and host checkpoint.
It replays one assistant wire after an ordinary prefix. Two restorations
preserved the exact StatePreserve execution bytes on each tested graph.

| Local fixture | Original bytes | First restore | Second restore |
| --- | ---: | ---: | ---: |
| Text with signature | 793 | 793 | 793 |
| Text then separate signature | 794 | 794 | 794 |
| Signature between adjacent parts | 844 | 844 | 844 |
| Separate signature first | 790 | 790 | 790 |
| Synthetic nonempty reasoning with expiry | 810 | 810 | 810 |

The prototype requires a separate trusted record of the carrier revision,
owner, destination and mandatory IDs. Its prefix cannot include an earlier
experimental carrier. TestSecondCarrierOutsideProfile records the failed
second turn (ErrStateUnavailable). The public mapper still returns
ErrUnsupported on direct reasoning import. These offline checks establish
neither signature authenticity nor acceptance by a live model.

For an incompatible codec, work once on a copy with the original registered
decoder and trusted source bytes. Validate the original prefix, carrier
revision, owner, destination and expiry. Reimport the original ordered
parts under the new codec, persist and restore, then compare exact execution
bytes, positions, source references and IDs before switching records.
Stop if a part or its original position is unavailable. Retain the original
for rollback. Do not install a runtime fallback.

See [TestHostReceipt](../integration/chat/receipt_test.go) for the standard
profile. The example uses a private dispatch snapshot and serializes writers.
Use a durable receipt store in an application. Block writes and model calls
while reconciling a failed or ambiguous commit.

## Tool result boundaries

| Input | Base chat behaviour |
|---|---|
| One text block, including JSON-looking text | Preserves text, call ID, name and IsError. No JSON parsing. |
| Several ordered blocks, including two texts or text and a scan | ErrUnsupported. No concatenation. |
| Typed JSON, binary payload or structured error | ErrUnsupported on export. No conversion to text. |
| Progress and control payloads | ErrUnsupported. Keep outside the transcript. |
| Valid native cache policy on the message, result or nested text | ErrUnsupported. Malformed policies can fail native validation earlier with prompty.ErrCachePolicy. |
| Partial argument stream | ErrUnsupported. Wait for complete arguments. |
| Unknown semantic extension | ErrUnsupported on export. Register the matching codec before decoding stored data. |
| Standalone user image or audio | Preserved independently of tool results. |

Import fails atomically. See TestUnsupported, TestMalformedCachePolicy,
TestRoundtrip and the [host experiment](../integration/chat/README.md#ordered-tool-results).
