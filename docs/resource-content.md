# Selected resource contract

The host discovers resources and authorizes access. Core receives a selected
opaque `ResourceDescriptor`: reference ID/revision, display name, exact typed
artifact content reference and serialized byte length. Display names never act
as identity or permission. Descriptor and body are separate values.

`ResourceReader.ReadResource` receives a fresh scope, selected descriptor and
explicit maximum bytes. It returns a body with the actual storage reference and
a typed artifact. The adapter must enforce authorization and bounded loading;
core additionally checks revision, complete artifact digest and length before
projecting. Missing body is an error, never prompt content or an implicit fallback.
Only typed retrieval/memory artifacts are supported; host file formats and paths
are not interpreted by core.

`ResourceResolver.Resolve` composes pinned reader/projection ports, strict host
label transport and an explicit estimate reporter/budget. Projection returns a
typed artifact with an explicit identity; host owns lifecycle/persistence. Labels
and source ancestry follow LabelProjection, including explicit upgrade decisions.
Source artifact, projected artifact, materialized message, report and lineage are
independent immutable values. No projection/estimator runs on changed content.
No body grants permissions or installs capabilities, and no executable actions
are inferred from text. Cancellation dominates callback returns and stops later
stages; failure returns no partial resolved body/projection.

`DescribeResource` defines digest/length using the artifact's full typed JSON
contract, including host metadata. Digests use the same canonical JSON identity
as ArtifactContentRef; byte length is the serialized typed artifact length, not
provider tokens or the size of an external file. Unknown/lossy host label codecs
fail explicitly during resolution. Budget is checked against actual materialized
content, without truncation or implicit fallback.

Standalone resolution alone does not complete C4. Native deferred, manifest,
privacy-controlled checkpoint capture, exact accepted replay and the reference
adapter/example below provide the selected-resource workflow. Native replacement,
deduplication and append update the existing artifact set using the contracts below.

`DeferredBlock.Resolve` now returns `(DeferredResult, error)` rather than
`([]Message, error)`. Explicit message content lives in `DeferredResult.Messages`.
The old callback form is removed, without adapters/aliases or compatibility
overloads. Compile defensively owns this content and rechecks cancellation before
using it. Resource evidence is explicit in `DeferredResult.Resources`, independently
of `Messages`. Declare ordered selections in `DeferredBlock.Resources` and their
host codecs in `DeferredBlock.ResourceCodec` before compile. A selection pins
resolution ID, descriptor, complete configuration, budget and maximum byte bound;
it contains no reader handle or access scope. Missing/extra/reordered or changed
resource evidence fails instead of silently becoming arbitrary prompt content.
Message-only deferred results are not claimed to resolve resources.

Selections and codec registries freeze when installed in the engine. All
declarations validate before the first deferred callback, including duplicate
resolution IDs across blocks. `CompileResult.Source.DeferredResources` retains
selected metadata before resolution, with no raw body, callback or read scope.
Actual resource lineage is imported before deferred/merge/target transforms;
targets use the same resolved message without invoking readers again. Manifest
compile configuration includes selections and owns their nested containers.

Resolved artifacts pass lifecycle checks and merge during shared preparation,
before local or whole-output budget admission. Inactive turn-bound projections
remain unavailable. Main and each target then select independently from the
prepared artifact set, using their own estimator for artifact-local caps. A main
exclusion cannot remove a prepared candidate from another target. Manifest
estimate/exclusion evidence belongs to the actual output; targets do not read
resources again. Default replacement and `PolicyReplaceByOrigin` may replace an
existing same-ID artifact; ephemeral artifacts retain their replacement semantics.
Resolution evidence and preparation state are owned by one compile operation.

`CompileResult.Artifacts` contains main participating projections; each named
projection owns its own participating artifacts. Choose one output artifact set
and apply normal checkpoint policy explicitly. Artifact-generated messages are
not also saved through `DerivePersistenceState(codec, profile)`, which prevents an ephemeral
projection becoming a persistent ordinary message. Source retains pre-resolution
input metadata, not an implicitly approved downstream resource body.

For distinct artifact IDs, a lifecycle-visible `PolicyReplaceByOrigin` resource
applies typed-origin replacement against existing artifacts and earlier
resolutions during preparation. Removed artifact messages disappear from shared
segments before output selection/transforms. Replaced projections in the same
callback are filtered from collected messages too. Unrelated origins remain
unchanged; inactive replacements cannot evict active artifacts. An over-budget
replacement can replace the old revision in preparation and then be excluded by
an output; that exclusion does not restore the old revision. Selected source and
actual resolution records remain immutable evidence, with `artifact_merge`
exclusions for replaced artifacts. Replay restores each output's recorded set
without resolving again. Same-ID replacement retains the last prepared message,
including when revisions are identical. Different revisions sharing an ID remain
distinct manifest inputs and exclusions use full content refs. Ordinary deferred
messages may not reuse a resource materialization ID in the same result; that
conflict fails explicitly. Same-ID append produces a separate derived artifact
without rewriting incoming resolution evidence.

### Same-ID deduplication contract

A lifecycle-visible non-ephemeral `PolicyDeduplicateByLayer` projection follows
the artifact source-layer contract: if its non-empty source reference intersects
the active same-ID artifact, retain the existing artifact unchanged and emit no
incoming materialization. Otherwise replace it with the incoming artifact.
Ephemeral lifecycle retains replacement precedence. Resolution evidence and
approved replay dependencies remain present even when preparation deduplicates
the incoming projection. Inactive incoming projections cannot replace active
artifacts. Budget admission follows preparation independently for each output;
local overflow does not roll back a replacement or trigger another read.
Deduplication selects one intact artifact; it does not merge labels, broaden trust
or treat an empty source identity as a common origin. Repeated identical typed
revisions have one actual budget request/estimate per output, not duplicate entries.

### Same-ID append contract

Append creates a separate derived artifact, never rewrites the incoming resolved
record. It preserves the incoming lifecycle/persistence/local-budget contract and
unions both source sets. Host labels are reconciled through the compile label
policy; missing policy, conflicts and unauthorized upgrades fail atomically.
Lineage binds both complete typed artifact inputs to the derived artifact, then
binds that artifact to its actual materialized message. Byte content is joined
using the existing newline text-append semantics. Media and blob-bound previews
are unsupported for append and fail explicitly instead of flattening or reusing
an invalid immutable-object binding.

Append is prepared before output-local admission. `ResourceResolution.Merge`
records the immutable old/incoming refs, derived artifact/message refs and two
derivation edges; `Prepared` states that the shared merge entered preparation,
not that it fits or survives every output. Original resolution refs, reports and
four edges remain unchanged. Host-approved capture includes both inputs and the
derived artifact/message, including a derivation later excluded by an output.

Each output estimates the actual derived artifact using its own estimator and
applies its local cap plus final output budget. Derived local-budget evidence
belongs to that artifact, not to the incoming resolution report. Exclusion does
not restore the prior active revision. A later shared merge may replace an earlier
prepared derivation; `Prepared` is not a final participation flag. Derived refs
are not declared as external manifest inputs. Accepted replay restores recorded
output sets and validates saved text/source/lifecycle/persistence/budget bindings
without running reader, label policy, projector or estimator again.

Contract tests cover sequential same/separate-callback append with strict origins,
independent-codec labeled accepted replay, missing old/incoming/derived dependencies,
decoder and estimator cancellation, main/target hard budgets, checkpoint lifecycle
and independently owned typed outputs, metadata and saved proposals. Replay also
binds each derived local-budget request to the decoded typed artifact's actual
budget: missing, invented or changed requests cannot replace that contract.

Artifact checkpoints alone do not establish an accepted resolved record. Explicit
host capture/acceptance and the replay dependencies below remain mandatory.

## Compile capture and exact replay

`CompileManifest.Resources` contains metadata-only `ResourceResolution` records:
the selected descriptor/configuration/bounds, actual projected/final artifact refs,
actual estimate and the four resolution edges. Records must match the ordered
declarations, profile/budget and every main/target graph. Manifest self-digests and
clones include these records; they contain no body bytes or access scope.

With explicit compile content capture, the host sees original body, pre-label
projection and final artifact as separate `SavedArtifact` candidates at
`resource-read`, `resource-project` and `resource-labels`; the materialized message
is a `SavedMessage` candidate at `resource-materialize`. Denial for a content
revision dominates later capture purposes. These actual saved bytes are mandatory
resolution dependencies, including for a projection excluded from prompt admission.
If required bytes are denied/deleted, the proposal cannot be accepted; hashes do
not replace the missing body. A prompt-safe compile may still succeed.

Exact accepted `Replay` first checks current caller intent, then reconstructs and
validates every resource's source/projection/final/message bindings, estimate and
lineage from saved typed content before issuing any output. It never calls a
reader, projector, label policy or estimator, and never refetches missing content.
Missing dependencies, incorrect content kinds, missing/lossy host codecs or changed
current configuration fail with a zero result. Replay exposes final admitted
artifacts/outputs, not an executable or raw Source. The host owns saved-record
authorization, retention/deletion and the explicit acceptance decision.

Resource-bearing replay requires `WithReplayResourceCodecs`, keyed by the declared
resolution ID. The map and registry containers freeze when the option is created.
It must contain exactly the resolutions in the accepted manifest: missing/extra
IDs, duplicate capability options and missing/surplus codec topology fail before
any decoder callback. Blob-free/resource-free replay needs no additional capability.

```go
option := contexty.WithReplayResourceCodecs(map[string]contexty.ResourceCodec{
    resolutionID: {Messages: resourceMessages, Labels: resourceLabels},
})
result, err := contexty.Replay(ctx, accepted, currentIntent, outputMessages, option)
```

`resourceMessages`, `resourceLabels` and `outputMessages` may have independent
configured topologies. Resource artifacts decode only through the selected label
registry; the materialized resource message uses its own message registry. Returned
outputs/artifacts still require their current output codecs. Unused configured
decoders participate in topology identity but never execute just because they are
registered. Resource-local dependency messages are not decoded using the root
output codec; each returned output is independently checked before publication.
Resource decoder cancellation stops later callbacks and dominates callback errors.

Migration: supplying only the root message codec is no longer sufficient for
resource-bearing replay. Declare the exact resource codec map explicitly. No
registry substitution, reader invocation or compatibility fallback is provided.

## Reference host reader and progressive disclosure

`adapters/resource/memory.New` accepts host-owned typed body snapshots, an explicit
maximum serialized body size and a mandatory authorization callback. It is an
immutable in-process reference adapter, not durable storage or an ACL system.
Discovery, catalog construction, resource selection and permission interpretation
remain with the application. No file paths or instruction formats are parsed.

Each read checks fresh scope, declared/actual byte bounds and authorization before
body/existence disclosure, then selects by opaque reference ID and verifies exact
revision/content/length. Names do not affect lookup. Missing, denied, changed,
oversized and canceled reads return no body. Constructor and returned containers
are owned independently; concurrent reads cannot mutate stored snapshots. Publish
a new host reader snapshot for changed storage content, rather than updating a
revision in place. The host pins the reader identity for that interpretation.

Run `go run ./examples/progressive_disclosure`. The host searches descriptor
metadata deterministically, selects a checkpoint chunk, then selects a permissions
chunk on the next step. Each bounded authorized read passes frozen evidence and
host labels through native compile and a target. Reader attempts and delivered
body IDs are reported separately: the unrelated deployment chunk is never read.
Stale revisions and denied scopes return typed errors with no body. Catalog
metadata is not an access grant, and search does not read bodies. The fixture
stores source strings in process and constructs typed bodies during selected
reads; it is not a remote storage or search performance measurement.

Source contains descriptor/configuration, not body messages. The projected
ephemeral artifact is not duplicated as ordinary persistent history. The example
neither interprets resource text as instructions nor installs capabilities. See
the [external context cookbook](context-strategies.md) for archive/resume and
offload composition using this same protocol.

## Interpretation identity

`ResourceResolver.Configuration` pins reader, projection, label policy, complete
estimate profile and configured codec topology. `LabelPolicyIdentity` is required
for a host label callback, independent of `ProjectionIdentity`. With no callback,
only the intrinsic source-reference transport identity applies; callers cannot
impersonate that identity. Required labels without a policy fail before reading.

Provide `Codecs` bindings for every configured custom label/extension decoder,
including unused decoders. Default provenance codecs have intrinsic bindings;
unknown functions/types never receive inferred identities. Missing, extra,
duplicate or malformed bindings fail before host I/O. Registry/type/binding
containers freeze before the reader runs. `ResourceConfiguration.Clone` owns
all containers; `Ref` hashes the complete validated configuration. Configuration
identity changes when the label policy, codec, encoding, model or estimate intent
changes, even if the text output remains identical.

Lineage separates `resource-read`, `resource-project`, `resource-labels` and
`resource-materialize`. The projection edge describes the host's actual initial
artifact. The labels edge references both original body and projected artifact,
uses the actual label policy identity and records its upgrade decision. The
materialization edge links the final artifact to the actual counted message.
Source labels remain unchanged. Returned `ResolvedResource.Configuration` is
the frozen interpretation used by that invocation, not reconstructed caller state.

## Local evidence restoration

`ResolvedResource.ID` identifies the actual resolution invocation. `Source`
contains the original body and actual reference; `Projected` is the independently
owned artifact before label transport; `Artifact` and `Message` are the final
materialization. `Validate(ctx, ResourceCodec)` binds all of these to the selected
descriptor, frozen configuration, estimate profile/message refs and four exact
lineage edges. It rejects changed revisions, bodies, projections, roles, costs,
configuration or lineage. Intrinsic label transport cannot claim an upgrade
decision. Validation proves internal consistency, not authorization or authenticity.

`Clone` owns all containers. `EncodeResolvedResource` and `DecodeResolvedResource`
round-trip typed evidence with explicit message and label registries, exact codec
topology, a canonical envelope digest and lossless label checks. Missing required
content, unknown codecs, inconsistent bindings, unknown envelope fields and
trailing JSON fail with no partial result. Cancellation stops subsequent extension
decoder callbacks, including round-trip checks, and dominates callback errors.
Readers, projectors, label policies and estimators never run during restoration.

This encoding deliberately includes the **original private body**. It is neither
a safe export nor an accepted checkpoint: the host must explicitly approve raw
retention before calling it. Fresh read scope is not serialized. A self-digest is
not a signature, a host permission or evidence that current interpretation intent
still matches. Native compile capture must apply the host privacy/deletion policy;
exact accepted replay must independently check the caller's current configuration
and required saved dependencies, as described above. The standalone evidence codec
does not perform those native capture/acceptance/replay steps itself.

## Materialization and issued output

`ResourceResolver.Materialization` is mandatory and pins the same host policy
identity configured on the engine with `WithArtifactMaterialization`. The host
chooses provider role and typed parts explicitly; retrieved instructions do not
become system messages through a library default. Resolution reports count that
chosen message representation. Resource append uses the agreed materializer for
the derived artifact; each output subsequently applies its own artifact caps.
Sources and BYOT extensions remain bound through codecs and materialization
lineage, without inferring trust or permissions from roles.

The optional engine `OutputPolicy` runs once per final semantic output after
ordinary transformations/current-turn insertion/patches and before final checks
and text rendering. Its accepted messages can differ from canonical resource
artifact payloads. Accepted replay restores these revisions without callbacks.
Raw capture, checkpoint persistence and canonical artifact export require separate
host decisions; a redacted prompt is not approval to disclose the backing body.

`ExportSelection.ArtifactPayloadRefs` explicitly approves exact canonical artifact
revisions from `ArtifactContentRef`, independently of `MessageIDs` selecting accepted
prompt messages. This replaces export selection `ArtifactIDs`; projection
`ArtifactIDs` remains participation evidence. Stale, malformed or duplicate payload
refs fail export. A payload ref grants disclosure of the original canonical typed
body, not the output-policy representation; select only messages when handing off
the accepted prompt. Neither sanitization nor metadata allowlisting rewrites that
canonical body.

## Report ranges and version choice

Run `go test -count=2 -v ./examples/progressive_disclosure ./examples/context_composition`.
In TestReportRestart the host splits title, date, units and 4317 into two
separately encoded retrieval artifacts. The ordered index has one descriptor per
inclusive pair of lines (report/1-2 and report/3-4), revision v1, typed length
and ContentRef. Both carry the same SourceRef for reports/report/v1.
The host retains the primary data and authoritative catalog independently.
Only a summary survives in the conversation checkpoint. Restore the index,
select lines 3–4 and compare with the current catalog. The in-memory fixture
recreates the reader after a codec round trip. It models restart without
claiming durable storage. The reader checks the current scope and grant before
lookup and again before delivery. It bounds and verifies the complete selected
artifact. A changed grant, revision, length, digest or cancellation stops delivery.
Host formulas, domain types, storage, revision naming and authorization stay
outside the library. In production read a bounded immutable object under the
authorized revision, then recheck at every later use.

TestOneVersion uses a separate synthetic full document ABCDE-FGHI and its FGHI
excerpt. They share a source revision and have distinct MessageContentRefs.
Empty before/after markers verify order at zero rune cost. Both implementations
use the same four decisions (full fits, mandatory overflow, excerpt fits,
neither fits). Priority alone could admit both at 14. The host explicitly
chooses one alternative before packing.

| Limit | Output | Measured runes | Host reason | Candidates recorded by preselection / policy |
| --- | --- | --- | --- | --- |
| 14 | full | 10 | prefer_full | 3 / 4 |
| 4 | excerpt | 4 | full_over_budget | 3 / 4 |
| 3 | neither | 0 | both_over_budget | 2 / 4 |
| 4, full required | failure | 10 required | required_full | no result |

Preselection handles the mandatory rejection itself. SelectionPolicy marks
the original required and obtains BudgetSelection. It retains both candidate
references and the not_selected reason on success. Keep the host reason too,
since it explains the particular choice. No new API. The same four branches
produce the same ordered, source-linked payload on repeat. Existing selection
already retains more evidence when that matters. A summary cannot stand in
for a mandatory original.

### Consumer handoff

* ragy owns retrieval and ranking. Return scoped IDs and revisions. Verify
  every mandatory fragment against actual compiled output and source references.
  A hit, a selected candidate or even a compiled payload cannot prove delivery.
  The host must check the final outbound request and record completion from
  the receiving boundary. Fail the required operation on a missing fragment.
* memy owns canonical text, revision checks, source validity and Forget.
  Reauthorize before compiling projections. Discard index snippets, wrong
  revisions and revoked candidates. A local offline consumer probe with a
  synthetic ragy search and real memy registry compiled only canonical knowledge.
  After a source change it produced zero projections and an error matching
  both memy.ErrSourceUnavailable and memy.ErrStaleInput. After Forget it
  filtered both candidates and made no further compilation. Check the owner's
  version when integrating. No live retrieval or model delivery was tested.

The adapters remain with their consumers. See [blob retention](blob-retention.md#moving-inline-evidence-to-a-reference)
for the whole-object alternative.
