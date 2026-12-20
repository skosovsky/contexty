//go:build integration

// Package storetest exercises the real adapters with published host data.
package storetest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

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
		p := payload{kind: kind}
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
		Extensions: reg,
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
			require.NoError(t, err)
			original, err := codec.Decode(raw)
			require.NoError(t, err)
			expected, err := contexty.ProjectCheckpoint(
				original,
				contexty.JSONSerializer{Extensions: codec.Extensions},
				codec.OpaqueProfile,
			)
			require.NoError(t, err)
			wire, err := codec.Encode(expected)
			require.NoError(t, err)
			require.Equal(t, raw, wire)
			id := "restored-" + name
			put(t, id, expected.Version(), wire)

			// Act and assert the complete canonical bytes before and after a no-op CAS.
			check := func(id string, want contexty.ConversationState) {
				got, loadErr := store.LoadState(t.Context(), id)
				require.NoError(t, loadErr)
				actual, encodeErr := codec.Encode(got)
				require.NoError(t, encodeErr)
				target, encodeErr := codec.Encode(want)
				require.NoError(t, encodeErr)
				require.Equal(t, target, actual)
			}
			check(id, expected)
			require.NoError(t, store.CommitState(t.Context(), id, expected.Version(), contexty.ConversationDelta{}))
			updated := expected.WithVersion(expected.Version() + 1)
			check(id, updated)
			// Back up the live checkpoint and restore a separate namespace.
			saved, loadErr := store.LoadState(t.Context(), id)
			require.NoError(t, loadErr)
			backup, encodeErr := codec.Encode(saved)
			require.NoError(t, encodeErr)
			put(t, id+"-copy", saved.Version(), backup)
			check(id+"-copy", updated)
		})
	}
	// Arrange malformed checkpoints with independently valid artifact contents.
	artifact := contexty.NewMemoryBlock("same", contexty.TextPayload("fact")).ContextArtifact
	wire, err := codec.Encode(contexty.EmptyState().WithArtifacts([]contexty.ContextArtifact{artifact}))
	require.NoError(t, err)
	var fields map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(wire, &fields))
	var list []json.RawMessage
	require.NoError(t, json.Unmarshal(fields["artifacts"], &list))
	require.Len(t, list, 1)
	fields["artifacts"], err = json.Marshal(append(list, list[0]))
	require.NoError(t, err)
	duplicate, err := json.Marshal(fields)
	require.NoError(t, err)
	put(t, "duplicate", 0, duplicate)
	put(t, "missing-schema", 0, []byte(`{"version":0,"segments":{}}`))
	// Act / Assert.
	_, err = store.LoadState(t.Context(), "duplicate")
	require.ErrorIs(t, err, contexty.ErrInvalidCheckpoint)
	_, err = store.LoadState(t.Context(), "missing-schema")
	require.ErrorIs(t, err, contexty.ErrUnsupportedCheckpointSchema)
}

func appendID(id string) contexty.ConversationDelta {
	m := contexty.TextMessage(contexty.RoleUser, "payload-"+id)
	m.ID = id
	return contexty.ConversationDelta{
		Operation: contexty.DeltaAppendMessages,
		Segment:   contexty.SegmentHistory,
		Messages:  []contexty.Message{m},
	}
}

// Writers checks two distinct clients and host-side acknowledgement loss.
func Writers(t *testing.T, a, b contexty.ConversationStateStore) {
	t.Helper()
	ctx := t.Context()
	const id = "two-writers"
	require.NoError(t, a.CommitState(ctx, id, 0, appendID("base")))
	load := func(store contexty.ConversationStateStore) contexty.ConversationState {
		got, err := store.LoadState(ctx, id)
		require.NoError(t, err)
		return got
	}
	v := load(a)
	require.Equal(t, v, load(b))
	delta := appendID("first")
	invalid := contexty.ConversationDelta{Operation: "invalid"}
	require.Error(t, a.CommitState(ctx, id, v.Version(), delta, invalid))
	require.Equal(t, v, load(b))
	require.ErrorIs(t, a.CommitState(ctx, id, v.Version()), contexty.ErrEmptyCheckpointCommit)
	require.Equal(t, v, load(b))
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	require.ErrorIs(t, a.CommitState(canceled, id, v.Version(), delta), context.Canceled)
	require.Equal(t, v, load(b))
	expired, stop := context.WithDeadline(ctx, time.Unix(1, 0))
	defer stop()
	require.ErrorIs(t, a.CommitState(expired, id, v.Version(), delta), context.DeadlineExceeded)
	require.Equal(t, v, load(b))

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
		require.ErrorIs(t, firstErr, contexty.ErrConversationVersionConflict)
		require.NoError(t, secondErr)
		winner = other
	} else {
		require.ErrorIs(t, secondErr, contexty.ErrConversationVersionConflict)
	}
	expected, err := contexty.ApplyDelta(v, winner)
	require.NoError(t, err)
	expected = expected.WithVersion(v.Version() + 1)
	require.Equal(t, expected, load(a))
	require.ErrorIs(t, b.ClearState(ctx, id, v.Version()), contexty.ErrConversationVersionConflict)
	require.Equal(t, expected, load(b))

	// Simulate losing a reply on either side of dispatch at the host boundary.
	for _, phase := range []string{"before", "other-writer", "same-id", "after"} {
		prior := load(a)
		pending := appendID("unique-" + phase)
		want, applyErr := contexty.ApplyDelta(prior, pending)
		require.NoError(t, applyErr)
		want = want.WithVersion(prior.Version() + 1)
		send := func() error {
			switch phase {
			case "other-writer":
				require.NoError(t, b.CommitState(ctx, id, prior.Version(), appendID("intervening")))
			case "same-id":
				mismatch := appendID("different")
				mismatch.Messages[0].ID = pending.Messages[0].ID
				require.NoError(t, b.CommitState(ctx, id, prior.Version(), mismatch))
			case "after":
				require.NoError(t, a.CommitState(ctx, id, prior.Version(), pending))
			}
			return context.DeadlineExceeded
		}
		require.ErrorIs(t, send(), context.DeadlineExceeded)
		observed := load(b)
		require.Equal(t, phase == "after", reflect.DeepEqual(want, observed))
		if phase == "before" {
			require.Equal(t, prior, observed)
		}
		if phase == "other-writer" {
			require.Equal(t, want.Version(), observed.Version())
		}
		require.Equal(t, observed, load(a))
	}
}
