//go:build integration

// Package storetest exercises the real adapters with published host data.
package storetest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/skosovsky/contexty"
)

// Keep the historical extension contract independent of the current chat module.
type payload struct {
	kind   string
	Wire   []byte `json:"wire"`
	Digest string `json:"digest,omitempty"`
}

func (p payload) ExtensionType() string              { return p.kind }
func (p payload) CloneExtension() contexty.Extension { p.Wire = bytes.Clone(p.Wire); return p }

func decoder(kind string) func([]byte) (contexty.Extension, error) {
	return func(data []byte) (contexty.Extension, error) {
		p := payload{kind: kind, Wire: nil, Digest: ""}
		if err := json.Unmarshal(data, &p); err != nil {
			return nil, err
		}
		if kind == "host.chat_state" && p.Digest != fmt.Sprintf("%x", sha256.Sum256(p.Wire)) {
			return nil, contexty.ErrInvalidOpaqueState
		}
		return p, nil
	}
}

// Codec reads the synthetic conversation and chat fixtures.
func Codec() contexty.ConversationCodec {
	reg := contexty.NewExtensionRegistry()
	reg.Register("host.chat_metadata", decoder("host.chat_metadata"))
	reg.RegisterOpaquePayload(
		"host.chat_state",
		contexty.Descriptor{ID: "host/chat-state", Revision: "fixed"},
		decoder("host.chat_state"),
	)
	return contexty.ConversationCodec{
		Extensions: reg, Provenance: nil,
		OpaqueProfile: contexty.Descriptor{
			ID:       `{"provider":"fixture","endpoint":"https://fixture.invalid","model":"offline"}`,
			Revision: "fixed",
		},
	}
}

// Published checks restoration, CAS and failed reads using actual backend writes.
func Published(t *testing.T, store contexty.ConversationStateStore, put func(*testing.T, string, int64, []byte)) {
	t.Helper()
	codec := Codec()
	for _, name := range []string{"state", "chat"} {
		t.Run(name, func(t *testing.T) {
			// Arrange a restored v0.13.4 projection at its original revision.
			raw, err := os.ReadFile("../../../testdata/v0.13.4/" + name + ".json")
			requireSuccess(t, err)
			original, err := codec.Decode(raw)
			requireSuccess(t, err)
			expected, err := contexty.ProjectCheckpoint(
				original,
				contexty.JSONSerializer{Extensions: codec.Extensions, Provenance: nil},
				codec.OpaqueProfile,
			)
			requireSuccess(t, err)
			wire, err := codec.Encode(expected)
			requireSuccess(t, err)
			requireEqual(t, raw, wire)
			id := "restored-" + name
			put(t, id, expected.Version(), wire)

			// Act and assert the complete canonical bytes before and after a no-op CAS.
			check := func(id string, want contexty.ConversationState) {
				got, loadErr := store.LoadState(t.Context(), id)
				requireSuccess(t, loadErr)
				actual, encodeErr := codec.Encode(got)
				requireSuccess(t, encodeErr)
				target, encodeErr := codec.Encode(want)
				requireSuccess(t, encodeErr)
				requireEqual(t, target, actual)
			}
			check(id, expected)
			var noop contexty.ConversationDelta
			requireSuccess(t, store.CommitState(t.Context(), id, expected.Version(), noop))
			updated := expected.WithVersion(expected.Version() + 1)
			check(id, updated)
			// Back up the live checkpoint and restore a separate namespace.
			saved, loadErr := store.LoadState(t.Context(), id)
			requireSuccess(t, loadErr)
			backup, encodeErr := codec.Encode(saved)
			requireSuccess(t, encodeErr)
			put(t, id+"-copy", saved.Version(), backup)
			check(id+"-copy", updated)
		})
	}
	// Arrange malformed checkpoints with independently valid artifact contents.
	artifact := contexty.NewMemoryBlock("same", contexty.TextPayload("fact")).ContextArtifact
	wire, err := codec.Encode(contexty.EmptyState().WithArtifacts([]contexty.ContextArtifact{artifact}))
	requireSuccess(t, err)
	var fields map[string]json.RawMessage
	requireSuccess(t, json.Unmarshal(wire, &fields))
	var list []json.RawMessage
	requireSuccess(t, json.Unmarshal(fields["artifacts"], &list))
	requireEqual(t, 1, len(list))
	fields["artifacts"], err = json.Marshal(append(list, list[0]))
	requireSuccess(t, err)
	duplicate, err := json.Marshal(fields)
	requireSuccess(t, err)
	put(t, "duplicate", 0, duplicate)
	put(t, "missing-schema", 0, []byte(`{"version":0,"segments":{}}`))
	// Act / Assert.
	_, err = store.LoadState(t.Context(), "duplicate")
	requireCause(t, err, contexty.ErrInvalidCheckpoint)
	_, err = store.LoadState(t.Context(), "missing-schema")
	requireCause(t, err, contexty.ErrUnsupportedCheckpointSchema)
}

func appendID(id string) contexty.ConversationDelta {
	m := contexty.TextMessage(contexty.RoleUser, "payload-"+id)
	m.ID = id
	return contexty.ConversationDelta{
		Operation: contexty.DeltaAppendMessages,
		Segment:   contexty.SegmentHistory,
		Messages:  []contexty.Message{m}, ArtifactIDs: nil, MessageIDs: nil, Artifact: nil, ToolRound: nil,
	}
}

// Writers checks two distinct clients and host-side acknowledgement loss.
func Writers(t *testing.T, a, b contexty.ConversationStateStore) {
	t.Helper()
	ctx := t.Context()
	const id = "two-writers"
	requireSuccess(t, a.CommitState(ctx, id, 0, appendID("base")))
	load := func(store contexty.ConversationStateStore) contexty.ConversationState {
		got, err := store.LoadState(ctx, id)
		requireSuccess(t, err)
		return got
	}
	v := load(a)
	requireEqual(t, v, load(b))
	delta := appendID("first")
	var invalid contexty.ConversationDelta
	invalid.Operation = "invalid"
	if a.CommitState(ctx, id, v.Version(), delta, invalid) == nil {
		t.Fatal("invalid batch committed")
	}
	requireEqual(t, v, load(b))
	requireCause(t, a.CommitState(ctx, id, v.Version()), contexty.ErrEmptyCheckpointCommit)
	requireEqual(t, v, load(b))
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	requireCause(t, a.CommitState(canceled, id, v.Version(), delta), context.Canceled)
	requireEqual(t, v, load(b))
	expired, stop := context.WithDeadline(ctx, time.Unix(1, 0))
	defer stop()
	requireCause(t, a.CommitState(expired, id, v.Version(), delta), context.DeadlineExceeded)
	requireEqual(t, v, load(b))

	// Act on the same observed revision.
	start := make(chan struct{})
	result := make(chan error, 1)
	go func() { <-start; result <- a.CommitState(ctx, id, v.Version(), delta) }()
	other := appendID("second")
	close(start)
	secondErr := b.CommitState(ctx, id, v.Version(), other)
	firstErr := <-result

	// Assert exact winner and no side effects from a stale clear.
	winner := delta
	if firstErr != nil {
		requireCause(t, firstErr, contexty.ErrConversationVersionConflict)
		requireSuccess(t, secondErr)
		winner = other
	} else {
		requireCause(t, secondErr, contexty.ErrConversationVersionConflict)
	}
	expected, err := contexty.ApplyDelta(v, winner)
	requireSuccess(t, err)
	expected = expected.WithVersion(v.Version() + 1)
	requireEqual(t, expected, load(a))
	requireCause(t, b.ClearState(ctx, id, v.Version()), contexty.ErrConversationVersionConflict)
	requireEqual(t, expected, load(b))

	checkLostReplies(t, a, b, id, load)
}

func checkLostReplies(
	t *testing.T,
	a, b contexty.ConversationStateStore,
	id string,
	load func(contexty.ConversationStateStore) contexty.ConversationState,
) {
	t.Helper()
	ctx := t.Context()
	const after = "after"
	const otherWriter = "other-writer"
	// Simulate losing a reply on either side of dispatch at the host boundary.
	for _, phase := range []string{"before", otherWriter, "same-id", after} {
		prior := load(a)
		pending := appendID("unique-" + phase)
		want, applyErr := contexty.ApplyDelta(prior, pending)
		requireSuccess(t, applyErr)
		want = want.WithVersion(prior.Version() + 1)
		send := func() error {
			switch phase {
			case otherWriter:
				requireSuccess(t, b.CommitState(ctx, id, prior.Version(), appendID("intervening")))
			case "same-id":
				mismatch := appendID("different")
				mismatch.Messages[0].ID = pending.Messages[0].ID
				requireSuccess(t, b.CommitState(ctx, id, prior.Version(), mismatch))
			case after:
				requireSuccess(t, a.CommitState(ctx, id, prior.Version(), pending))
			}
			return context.DeadlineExceeded
		}
		requireCause(t, send(), context.DeadlineExceeded)
		observed := load(b)
		requireEqual(t, phase == after, reflect.DeepEqual(want, observed))
		if phase == "before" {
			requireEqual(t, prior, observed)
		}
		if phase == otherWriter {
			requireEqual(t, want.Version(), observed.Version())
		}
		requireEqual(t, observed, load(a))
	}
}

func requireSuccess(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func requireCause(t *testing.T, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
}

func requireEqual[T any](t *testing.T, want, got T) {
	t.Helper()
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("unexpected %T value", got)
	}
}
