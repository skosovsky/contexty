package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	c "github.com/skosovsky/contexty"
	host "github.com/skosovsky/contexty/internal/archivehost"
)

const archiveKey = "working"

// The fixture retains the final word from each fact. The optional delay only
// models service time in the measurement, never ordering in CAS tests.
type factSummary struct {
	calls int
	delay time.Duration
}

func (s *factSummary) Summarize(ctx context.Context, req c.SummaryRequest) (c.Message, error) {
	s.calls++
	if s.delay > 0 {
		timer := time.NewTimer(s.delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return c.Message{}, ctx.Err()
		case <-timer.C:
		}
	}
	var facts []string
	for _, m := range req.Messages {
		words := strings.Fields(m.TextContent())
		facts = append(facts, words[len(words)-1])
	}
	summary := c.TextMessage(c.RoleAssistant, strings.Join(facts, " "))
	summary.ID = "summary"
	return summary, ctx.Err()
}

func fact(id, text string) c.Message {
	msg := c.TextMessage(c.RoleUser, text)
	msg.ID = id
	return msg
}

func replaceHistory(t *testing.T, store c.ConversationStateStore, v int64, messages ...c.Message) {
	t.Helper()
	require.NoError(t, store.CommitState(t.Context(), archiveKey, v, c.ConversationDelta{
		Operation: c.DeltaReplaceSegment, Segment: c.SegmentHistory, Messages: messages,
	}))
}

func snapshot(t *testing.T, store c.ConversationStateStore) c.ConversationState {
	t.Helper()
	state, err := store.LoadState(t.Context(), archiveKey)
	require.NoError(t, err)
	return state
}

// A fresh synchronous preparation and explicit host acceptance.
func prepareFacts(
	t *testing.T,
	store c.ConversationStateStore,
	r *host.Rules,
	s *factSummary,
) (c.CompactionRecord, c.CompactionRecord) {
	t.Helper()
	proposal, err := host.Prepare(t.Context(), snapshot(t, store), *r, s)
	require.NoError(t, err)
	accepted, err := proposal.Accept("facts-checked")
	require.NoError(t, err)
	r.Accepted = c.ContentRef{ID: accepted.ID, Digest: accepted.Digest}
	return proposal, accepted
}

func TestFreshAdmission(t *testing.T) {
	for _, test := range []struct {
		name string
		want error
	}{
		{"B", c.ErrReplayMismatch}, {"order", c.ErrReplayMismatch}, {"profile", c.ErrReplayMismatch}, {"budget", c.ErrReplayMismatch}, {"digest", c.ErrReplayMismatch},
		{"proposal", c.ErrUnsupportedReplay}, {"superseded", c.ErrUnsupportedReplay}, {"grant", host.ErrDenied}, {"lost", host.ErrDenied}, {"bound", host.ErrDenied}, {"round", host.ErrDenied}, {"window", c.ErrBudgetExceeded},
	} {
		t.Run(test.name, func(t *testing.T) {
			// Arrange. The competing writer keeps the same B ID.
			store := c.NewMemoryConversationStateStore()
			a, b, tail := fact("A", "count 42"), fact("B", "region N"), fact("C", "follow-up")
			replaceHistory(t, store, 0, a, b)
			rules := host.FixtureRules()
			s := new(factSummary)
			proposal, record := prepareFacts(t, store, &rules, s)
			switch test.name {
			case "B":
				b = fact("B", "region S")
			case "order":
				a, b = b, a
			case "profile":
				rules.Profile.Model.Revision = "v2"
			case "budget":
				rules.Budget = c.EffectiveInputBudget(17)
			case "digest":
				rules.Accepted.Digest = proposal.Digest
			case "proposal":
				record = proposal
			case "superseded":
				replaced, err := record.Supersede("retired")
				require.NoError(t, err)
				record = replaced
			case "grant":
				rules.Allowed = false
			case "lost":
				rules.Required = []string{"B"}
			case "bound":
				ref, err := c.MessageContentRef(tail, c.DefaultJSONSerializer())
				require.NoError(t, err)
				rules.Bindings = []c.ContentRef{ref}
				tail = fact("C", "different")
			case "round":
				tail.Role = c.RoleTool
				tail.Parts = []c.ContentPart{c.ToolResultPart{ToolCallID: "tool", Payload: c.TextPayload("late")}}
			case "window":
				rules.Window = 5
			}
			replaceHistory(t, store, 1, a, b, tail)
			winner := snapshot(t, store)
			// Act.
			err := host.Publish(
				t.Context(),
				store,
				archiveKey,
				record,
				func(c.ConversationState) host.Rules { return rules },
			)
			// Assert.
			require.ErrorIs(t, err, test.want)
			require.Equal(t, winner, snapshot(t, store))
			require.Equal(t, 1, s.calls)
		})
	}
}

type interferingStore struct {
	c.ConversationStateStore

	writes int
}

func (s *interferingStore) CommitState(ctx context.Context, id string, v int64, d ...c.ConversationDelta) error {
	s.writes++
	next := fact("C", "first")
	if s.writes == 2 {
		next = fact("D", "second")
	}
	if err := s.ConversationStateStore.CommitState(
		ctx,
		id,
		v,
		c.ConversationDelta{Operation: c.DeltaAppendMessages, Segment: c.SegmentHistory, Messages: []c.Message{next}},
	); err != nil {
		return err
	}
	return s.ConversationStateStore.CommitState(ctx, id, v, d...)
}

func TestSecondAdmissionStops(t *testing.T) {
	for _, revoke := range []bool{false, true} {
		// Arrange. Inject another winner exactly at the store boundary.
		store := c.NewMemoryConversationStateStore()
		a, b := fact("A", "count 42"), fact("B", "region N")
		replaceHistory(t, store, 0, a, b)
		rules := host.FixtureRules()
		s := new(factSummary)
		_, accepted := prepareFacts(t, store, &rules, s)
		peer := &interferingStore{ConversationStateStore: store}
		// Act.
		err := host.Publish(t.Context(), peer, archiveKey, accepted, func(state c.ConversationState) host.Rules {
			rules.Allowed = !revoke || state.Version() == 1
			return rules
		})
		// Assert.
		want := []c.Message{a, b, fact("C", "first")}
		if revoke {
			require.ErrorIs(t, err, host.ErrDenied)
		} else {
			require.ErrorIs(t, err, c.ErrConversationVersionConflict)
			want = append(want, fact("D", "second"))
		}
		state := snapshot(t, store)
		require.Equal(t, want, state.Segment(c.SegmentHistory))
		require.Equal(t, int64(len(want)-1), state.Version())
		require.Equal(t, 1, s.calls)
	}
}

func TestPreparationCost(t *testing.T) {
	for _, early := range []bool{false, true} {
		measurePreparation(t, early)
	}
}
func measurePreparation(t *testing.T, early bool) {
	t.Helper()

	// Arrange. Of 40 opportunities, five expire and five change before demand.
	var latencies []time.Duration
	s := &factSummary{delay: 2 * time.Millisecond}
	unused, rejected := 0, 0
	for n := range 40 {
		store := c.NewMemoryConversationStateStore()
		a, b := fact("A", "count 42"), fact("B", "region N")
		replaceHistory(t, store, 0, a, b)
		rules := host.FixtureRules()
		var record c.CompactionRecord
		if early {
			_, record = prepareFacts(t, store, &rules, s)
		}
		if n >= 35 {
			if early {
				unused++
			}
			continue
		}
		expected := "42 N"
		if n >= 30 {
			b = fact("B", "region S")
			expected = "42 S"
		}
		tail := fact("C", "follow-up")
		replaceHistory(t, store, 1, a, b, tail)
		rules.Required = []string{"C"}
		// Act. Only a known mismatch on the synthetic update permits fresh approval.
		start := time.Now()
		if !early {
			_, record = prepareFacts(t, store, &rules, s)
		}
		current := func(c.ConversationState) host.Rules { return rules }
		err := host.Publish(t.Context(), store, archiveKey, record, current)
		if early && errors.Is(err, c.ErrReplayMismatch) {
			rejected++
			_, record = prepareFacts(t, store, &rules, s)
			err = host.Publish(t.Context(), store, archiveKey, record, current)
		}
		latencies = append(latencies, time.Since(start))
		// Assert.
		require.NoError(t, err)
		history := snapshot(t, store).Segment(c.SegmentHistory)
		require.Len(t, history, 2)
		require.Equal(t, expected, history[0].TextContent())
		require.Equal(t, tail, history[1])
	}
	slices.Sort(latencies)
	require.Len(t, latencies, 35)
	if early {
		require.Equal(t, []int{45, 5, 5}, []int{s.calls, unused, rejected})
	} else {
		require.Equal(t, []int{35, 0, 0}, []int{s.calls, unused, rejected})
	}
	t.Logf(
		"early=%t p50=%s p95=%s calls=%d unused=%d rejected=%d facts=70/70",
		early,
		latencies[17],
		latencies[33],
		s.calls,
		unused,
		rejected,
	)
}
