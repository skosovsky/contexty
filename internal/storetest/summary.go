// Package storetest shares offline and isolated backend contracts.
package storetest

import (
	"context"
	"errors"
	"slices"
	"testing"

	c "github.com/skosovsky/contexty"
	"github.com/skosovsky/contexty/internal/archivehost"
)

type summaryBarrier struct {
	c.ConversationStateStore

	ready     chan int64
	resume    chan struct{}
	conflicts int
}

func (s *summaryBarrier) CommitState(ctx context.Context, id string, v int64, d ...c.ConversationDelta) error {
	if s.conflicts == 0 {
		select {
		case s.ready <- v:
		case <-ctx.Done():
			return ctx.Err()
		}
		select {
		case <-s.resume:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	err := s.ConversationStateStore.CommitState(ctx, id, v, d...)
	if errors.Is(err, c.ErrConversationVersionConflict) {
		s.conflicts++
	}
	return err
}

func event(id, text string) c.Message {
	m := c.TextMessage(c.RoleUser, text)
	m.ID = id
	return m
}

type summaryCounter struct{ calls int }

func (s *summaryCounter) Summarize(ctx context.Context, req c.SummaryRequest) (c.Message, error) {
	s.calls++
	return event("S", req.Messages[0].TextContent()+req.Messages[1].TextContent()), ctx.Err()
}

// SummaryCAS forces the competing client to publish C after planning at V.
func SummaryCAS(t *testing.T, store, peer c.ConversationStateStore) {
	t.Helper()
	// Arrange.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	const id = "archive-cas"
	must(
		store.CommitState(
			ctx,
			id,
			0,
			c.ConversationDelta{ArtifactIDs: nil, MessageIDs: nil, Artifact: nil, ToolRound: nil,
				Operation: c.DeltaAppendMessages,
				Segment:   c.SegmentHistory,
				Messages:  []c.Message{event("A", "42"), event("B", "N")},
			},
		),
	)
	state, err := store.LoadState(ctx, id)
	must(err)
	rules := archivehost.FixtureRules()
	counter := new(summaryCounter)
	proposal, err := archivehost.Prepare(ctx, state, rules, counter)
	must(err)
	accepted, err := proposal.Accept("host")
	must(err)
	rules.Accepted = c.ContentRef{ID: accepted.ID, Occurrence: "", Digest: accepted.Digest}
	gate := &summaryBarrier{
		conflicts:              0,
		ConversationStateStore: store,
		ready:                  make(chan int64),
		resume:                 make(chan struct{}),
	}
	done := make(chan error, 1)
	var checked []int64
	// Act.
	go func() {
		done <- archivehost.Publish(ctx, gate, id, accepted, func(snapshot c.ConversationState) archivehost.Rules {
			checked = append(checked, snapshot.Version())
			if snapshot.Version() != state.Version() {
				rules.Required = []string{"C"}
			}
			return rules
		})
	}()
	select {
	case v := <-gate.ready:
		if v != state.Version() {
			t.Fatal("wrong initial token")
		}
	case err = <-done:
		t.Fatalf("no first CAS: %v", err)
	}
	must(
		peer.CommitState(
			ctx,
			id,
			state.Version(),
			c.ConversationDelta{ArtifactIDs: nil, MessageIDs: nil, Artifact: nil, ToolRound: nil,
				Operation: c.DeltaAppendMessages,
				Segment:   c.SegmentHistory,
				Messages:  []c.Message{event("C", "tail")},
			},
		),
	)
	close(gate.resume)
	must(<-done)
	// Assert.
	after, err := peer.LoadState(ctx, id)
	must(err)
	messages := after.Segment(c.SegmentHistory)
	v := state.Version()
	if !slices.Equal(checked, []int64{v, v + 1}) || after.Version() != v+2 || gate.conflicts != 1 ||
		counter.calls != 1 ||
		len(messages) != 2 ||
		messages[0].ID != "S" ||
		messages[0].TextContent() != "42N" ||
		messages[1].ID != "C" ||
		messages[1].TextContent() != "tail" {
		t.Fatal("stale summary or lost tail")
	}
	t.Logf("archive CAS %v -> %d, conflicts=%d calls=%d", checked, after.Version(), gate.conflicts, counter.calls)
}
