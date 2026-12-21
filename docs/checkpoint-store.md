# Checkpoint store contract

`ConversationStateStore.CommitState(ctx, id, expectedVersion, deltas...)` is the
canonical batch write. `ApplyDelta` remains a pure state transition, never a store
method. All deltas are applied in order to one loaded state; the persistence
projection and codec must succeed before publishing anything. One successful
batch consumes one OCC revision, including an explicit no-op delta. An empty
batch returns `ErrEmptyCheckpointCommit` without consuming a revision. Concurrent
writers with the same token produce one success and one conflict. `ClearState`
keeps its payload-free, monotonic tombstone contract. Postgres clear locks and
checks only the stored version, then encodes a standard empty checkpoint. It does
not decode old payload or invoke retired host codecs; undecodable content can be
cleared with a known matching token. Stale/exhausted tokens still fail without
publication. Load/commit continue to require valid current codecs.

`ProjectCheckpoint` is the explicit pure persistence boundary. Artifact policy
Store retains all supported lifecycles; Skip retains none; Default retains only
Persistent (or the unspecified lifecycle). TurnBound and Ephemeral remain valid
in working state. Invalid lifecycle/persistence values are errors. Projection
owns the resulting data and does not mutate its input. All supplied stores use
this projection before encoding. Memory also validates through its configured
codec, so missing host codecs cannot silently create a different durable contract.

`ConversationCodec` and `ConversationStateCodec.EncodeState` are lossless semantic
codecs, including transient artifacts. Their envelope has a dedicated
`contexty/conversation/1` schema identifier; missing or unsupported schema is an
error. OCC revision is independent of this format. Durable application callers
must not supply duplicate artifact IDs in wire data; decoding rejects them rather
than merging or overwriting revisions. Artifact merges belong to state transitions.
Durable application callers
must use `ProjectCheckpoint` explicitly when encoding checkpoints themselves.

Memory operations recheck cancellation after acquiring the lock and before
publication. Cancellation observed while waiting cannot clear or advance state.
The reference store retains one mutex across codec callbacks, serializing even
different conversation IDs. Codecs must not reenter this store. Shared host callback
state needs its own synchronization when reused elsewhere. Deterministic tests and
local parallel benchmarks document this tradeoff; no production throughput target
justifies a new snapshot-compute-CAS design here. On this local M1 Max, three
parallel benchmark samples with distinct conversation IDs took 12.4–13.9µs/op
without synthetic decoder work and 18.9–22.2µs/op with 10,000 rotate/XOR
iterations per decode (76 allocs/op in both). This measures callback cost under
the shared lock, not production latency or a benefit from a different design.

Redis positive TTL rounds upward to milliseconds:1ns/999999ns→1ms,1500us→2ms.
Zero explicitly selects persistence; negative values panic at configuration.
Duration ceiling cannot overflow because milliseconds are much smaller than the
int64 nanosecond range. OCC revision/empty tombstones remain persistent.

Redis uses a new checkpoint namespace. Namespace and conversation ID are encoded
as hex; a nonempty conversation-specific hash tag binds revision/payload keys to
one Cluster slot. Braces, delimiters, Unicode and empty IDs cannot inject tags.
There is no legacy dual read. Revision markers never expire and must never be
deleted separately. Payload expiry/clear retain monotonic OCC semantics.
Redis 7+ is required for Lua ACL preflight. Publication uses a single MSET for
revision and payload; MSET/PEXPIRE permissions are checked before writes.
Clients require EVAL, GET and MSET permissions for their namespace; TTL writes
also require PEXPIRE. ACL validation happens before publication.
The host must retain revision keys (including a compatible eviction policy),
provide write availability, and configure Redis durability to its own needs.
Observed payload expiry is a separate tombstone transition and may advance the
revision even when a stale batch conflicts; its deltas are never published.

A network error during mutation may occur after the backend committed. Neither
retrying with the same token and receiving a conflict nor reloading a newer token
proves that this host's write succeeded. Hosts may reconcile against unique
application message/artifact identities and exact expected checkpoint content;
without sufficient evidence the outcome remains unknown. No blind reapply with
a fresh token, durable operation journal, or cross-backend transaction is provided.
Compile produces proposals and never commits checkpoint state automatically.

## Driver contract

LoadState returns an empty revision zero for an absent conversation. Read the
checkpoint and its revision together. Supply that revision to CommitState or
ClearState. A mismatched revision returns ErrConversationVersionConflict.
A rejected second delta, cancellation before the operation or a failed
projection leaves a live checkpoint unchanged. A deadline after dispatch is
an unknown outcome. Never infer success from a newer revision alone. Use a
unique operation identity in the application data and compare the entire
projected result, including order and revision, before acknowledging it.
Keep compile archives separately. Back up the version and data together.

The host supplies an authenticated client, timeouts, retry policy and TLS.
The integration targets are PostgreSQL 16 and 19 with pgx extended queries
and Redis 7 and 8 with RESP2 or RESP3, including Cluster. Containers use
disposable data. For a remote service require certificate and hostname
verification. The original isolated PostgreSQL fixture disabled TLS and
did not set require_auth or require channel binding. No example configures
these options. [GHSA-95fj-3fxw-g62g](https://github.com/jackc/pgx/security/advisories/GHSA-95fj-3fxw-g62g)
concerns hosts relying on those controls without verifying server identity
on pgx v5.9.0 through v5.11.0. Upgrade to v5.13.0 and verify the server even
when authentication is mandatory.

### Recovery example

Stop writers and invalidate outstanding tokens before restoring a backup.
Use a fresh namespace. Restore the PostgreSQL row or the Redis revision
and payload together. An explicit revision of zero is valid in a restored
pair. A payload without a revision fails with ErrUnavailable. Preserve TTL
policy and never expire the Redis revision. Check the projected bytes and
version before enabling writers. Do not edit the version to resolve a CAS
conflict.

For example, given an authenticated store, application codec and a batch
containing a unique message ID, compute the expected durable result first.

```go
before, err := store.LoadState(ctx, id)
if err != nil {
    return err
}
next, err := contexty.ApplyDeltas(before, batch...)
if err != nil {
    return err
}
projected, err := contexty.ProjectCheckpoint(next, serializer, profile)
if err != nil {
    return err
}
version, err := contexty.NextConversationVersion(before.Version())
if err != nil {
    return err
}
expected, err := codec.Encode(projected.WithVersion(version))
if err != nil {
    return err
}
err = store.CommitState(ctx, id, before.Version(), batch...)
if err == nil {
    return nil
}
// The host supplies a fresh bounded read context for reconciliation.
observed, readErr := store.LoadState(readCtx, id)
if readErr == nil {
    actual, encodeErr := codec.Encode(observed)
    if encodeErr == nil && bytes.Equal(expected, actual) {
        return nil
    }
}
return err
```

Use this reconciliation only when the unique ID survives projection and
cannot be written by a different operation. Otherwise retain the original
failure. Configure transport retries explicitly. Cluster slot redirection
may be necessary even with retries disabled on individual Redis nodes.

### Reference store concurrency limit

MemoryConversationStateStore holds one mutex across IDs while running its
codec. Keep codecs bounded and avoid callbacks into the same store. In a
local barrier experiment, holding the decoder for an additional 20 ms after
a second ID entered LoadState delayed completion of the second operation
by 22.16–26.87 ms across three runs under the race detector. This is a
synthetic hold. Correctness tests use channels, with no latency threshold.

On an M1 Max (10 logical CPUs), three runs of
`go test -run '^$' -bench '^BenchmarkRemediation_MemoryStoreParallel$' -count=3 -benchmem .`
gave median 26,328 ns/op with no extra decoder work and 38,926 ns/op with
10,000 loop iterations. These are parallel commit costs, not individual
read latencies. Use the memory store for bounded reference workloads.
Moving decode outside the mutex requires independent proof of snapshot
ownership, cancellation and atomic CAS under contention. This release
preserves the existing critical section.
