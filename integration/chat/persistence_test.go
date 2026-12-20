package chat

import (
	"bytes"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/skosovsky/prompty"

	"github.com/skosovsky/contexty"
)

func TestSecondTurnExecutionPersistence(t *testing.T) {
	for _, tc := range []struct {
		name   string
		policy contexty.CurrentTurnPersistencePolicy
		want   []string
	}{
		{"default", contexty.CurrentTurnPersistRaw, []string{"RAW-MARKER", "next"}},
		{"safe", contexty.CurrentTurnPersistPromptSafe, []string{"clean", "next"}},
		{"skip", contexty.CurrentTurnPersistNone, []string{"next"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Arrange the same host and a new engine for each turn.
			store := contexty.NewMemoryConversationStateStore()
			compile := func(id string, turn contexty.CurrentTurn) contexty.CompileResult {
				engine := contexty.NewEngine(
					contexty.WithStateStore(store),
					contexty.WithConversationID("conversation"),
				)
				result, err := engine.Compile(
					t.Context(),
					contexty.CompileRequest{
						TurnID:                 id,
						CurrentTurn:            &turn,
						IdentityPolicy:         contexty.NewStableMessageIdentityPolicy("conversation"),
						RequireDurableIdentity: true,
					},
				)
				if err != nil {
					t.Fatal(err)
				}
				return result
			}
			firstTurn := contexty.NewCurrentTurn(contexty.TextMessage(contexty.RoleUser, "RAW-MARKER")).
				WithPromptSafe(contexty.TextMessage(contexty.RoleUser, "clean"))
			if tc.policy != contexty.CurrentTurnPersistRaw {
				firstTurn = firstTurn.WithPersistence(tc.policy)
			}
			first := compile("t1", firstTurn)
			assertExecutionHistory(t, first.Payload.History, []string{"clean"})
			checkpoint, err := first.DerivePersistenceState(contexty.DefaultJSONSerializer(), contexty.Descriptor{})
			if err != nil {
				t.Fatal(err)
			}
			if err = store.CommitState(
				t.Context(),
				"conversation",
				first.NormalizedSnapshot.Version(),
				contexty.ConversationDelta{
					Operation: contexty.DeltaReplaceSegment,
					Segment:   contexty.SegmentHistory,
					Messages:  checkpoint.Segment(contexty.SegmentHistory),
				},
			); err != nil {
				t.Fatal(err)
			}
			// Act.
			second := compile("t2", contexty.NewCurrentTurn(contexty.TextMessage(contexty.RoleUser, "next")))
			// Assert.
			assertExecutionHistory(t, second.Payload.History, tc.want)
			if second.NormalizedSnapshot.Version() != 1 ||
				len(tc.want) > 1 && second.Payload.History[0].ID != first.Payload.History[0].ID {
				t.Fatal("checkpoint revision or identity changed")
			}
		})
	}
}

func assertExecutionHistory(t *testing.T, history []contexty.Message, want []string) {
	t.Helper()
	prepared, err := fixtureMapper().Prepare(history, nil, ByteBudget{Window: 10000}, time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	wire, err := prompty.MarshalExecution(prepared.Execution, prompty.WirePolicy{State: prompty.StatePreserve})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(wire)
	if err != nil || len(history) != len(want) || len(wire.Messages) != len(want) {
		t.Fatal("invalid execution", err)
	}
	for i, text := range want {
		if history[i].ID == "" || history[i].TextContent() != text || len(wire.Messages[i].Content) != 1 ||
			wire.Messages[i].Content[0].Text != text ||
			!bytes.Contains(data, []byte(text)) {
			t.Fatal("unexpected message", i)
		}
	}
	for _, marker := range []string{"RAW-MARKER", "clean", "next"} {
		if bytes.Contains(data, []byte(marker)) != slices.Contains(want, marker) {
			t.Fatal("unexpected serialized content")
		}
	}
}
