package main

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/skosovsky/contexty"
)

func TestQuickstart(t *testing.T) {
	// Arrange.
	store := contexty.NewMemoryConversationStateStore()
	var out bytes.Buffer
	// Act.
	err := run(t.Context(), store, &out)
	// Assert.
	if err != nil || out.String() != "turn-1 committed, history length 1\nturn-2 committed, history length 2\n" {
		t.Fatal("unexpected output", err)
	}
	state, err := store.LoadState(t.Context(), conversation)
	history := state.Segment(contexty.SegmentHistory)
	if err != nil || state.Version() != 2 || len(history) != 2 || history[0].ID == "" || history[1].ID == "" ||
		history[0].ID == history[1].ID ||
		history[0].TextContent() != "Help with my account." ||
		history[1].TextContent() != "What happens next?" {
		t.Fatal("unexpected checkpoint", err)
	}
}

type racingStore struct {
	contexty.ConversationStateStore

	loads int
}

func (s *racingStore) LoadState(ctx context.Context, id string) (contexty.ConversationState, error) {
	s.loads++
	return s.ConversationStateStore.LoadState(ctx, id)
}
func (s *racingStore) CommitState(ctx context.Context, id string, v int64, d ...contexty.ConversationDelta) error {
	winner := contexty.TextMessage(contexty.RoleUser, "another writer")
	winner.ID = "winner"
	if err := s.ConversationStateStore.CommitState(
		ctx,
		id,
		v,
		contexty.ConversationDelta{
			Operation: contexty.DeltaAppendMessages,
			Segment:   contexty.SegmentHistory,
			Messages:  []contexty.Message{winner},
		},
	); err != nil {
		return err
	}
	return s.ConversationStateStore.CommitState(ctx, id, v, d...)
}

func TestProjectionBeforeCompileAndCASBeforeOutput(t *testing.T) {
	// Arrange.
	store := &racingStore{ConversationStateStore: contexty.NewMemoryConversationStateStore()}
	var out bytes.Buffer
	// Act.
	missing := publish(t.Context(), store, &out, "turn-1", "private", "")
	invalid := publish(t.Context(), store, &out, "turn-1", "private", "unapproved")
	reads := store.loads
	conflict := run(t.Context(), store, &out)
	// Assert.
	if !errors.Is(missing, errProjection) || !errors.Is(invalid, errProjection) || reads != 0 ||
		!errors.Is(conflict, contexty.ErrConversationVersionConflict) ||
		out.Len() != 0 {
		t.Fatal("invalid publication", missing, invalid, reads, conflict)
	}
	state, err := store.LoadState(t.Context(), conversation)
	history := state.Segment(contexty.SegmentHistory)
	if err != nil || state.Version() != 1 || len(history) != 1 || history[0].ID != "winner" {
		t.Fatal("competing write lost", err)
	}
}
