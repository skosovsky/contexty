package contexty_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skosovsky/contexty"
)

type userID int64
type source string

func (id userID) ExtensionType() string              { return "host.user" }
func (id userID) CloneExtension() contexty.Extension { return id }
func (s source) ExtensionType() string               { return "host.source" }
func (s source) CloneExtension() contexty.Extension  { return s }

func TestBYOT(t *testing.T) {
	// Arrange
	m := contexty.TextMessage(contexty.RoleUser, "check")
	m.ID = "msg"
	m.Extensions = []contexty.Extension{userID(9007199254740993), source("calendar")}
	// Act
	out, err := contexty.NewEngine().
		CompileSnapshot(t.Context(), contexty.CompileRequest{History: []contexty.Message{m}})
	// Assert
	if err != nil || !reflect.DeepEqual(out.Payload.History[0].Extensions, m.Extensions) {
		t.Fatal(err, out.Payload)
	}
}

type hook struct {
	label  string
	trace  *string
	reject error
}

func (h hook) Transform(_ context.Context, s contexty.ConversationSnapshot) (contexty.ConversationSnapshot, error) {
	*h.trace += h.label
	return s, h.reject
}
func TestHooks(t *testing.T) {
	// Arrange
	denied := errors.New("stop")
	m := contexty.TextMessage(contexty.RoleUser, "hi")
	m.ID = "id"
	req := contexty.CompileRequest{History: []contexty.Message{m}}
	trace := ""
	e := contexty.NewEngine(
		contexty.WithTransformHooks(hook{"A", &trace, nil}, hook{"B", &trace, denied}, hook{"C", &trace, nil}),
	)
	// Act
	_, one := e.Compile(t.Context(), req)
	_, two := e.CompileSnapshot(t.Context(), req)
	// Assert
	if trace != "ABAB" || !errors.Is(one, denied) || !errors.Is(two, denied) {
		t.Fatal(trace, one, two)
	}
}

func TestSecondTurn(t *testing.T) {
	for _, tc := range []struct {
		policy contexty.CurrentTurnPersistencePolicy
		want   string
	}{
		{contexty.CurrentTurnPersistRaw, "RAW-MARKER"}, {contexty.CurrentTurnPersistPromptSafe, "clean"}, {contexty.CurrentTurnPersistNone, ""},
	} {
		t.Run(string(tc.policy), func(t *testing.T) {
			// Arrange.
			store := contexty.NewMemoryConversationStateStore()
			restart := func() *contexty.Engine {
				return contexty.NewEngine(contexty.WithStateStore(store), contexty.WithConversationID("chat"))
			}
			turn := contexty.NewCurrentTurn(contexty.TextMessage(contexty.RoleUser, "RAW-MARKER")).
				WithPromptSafe(contexty.TextMessage(contexty.RoleUser, "clean"))
			if tc.policy != contexty.CurrentTurnPersistRaw {
				turn = turn.WithPersistence(tc.policy)
			}
			req := contexty.CompileRequest{
				TurnID:                 "t1",
				CurrentTurn:            &turn,
				IdentityPolicy:         contexty.NewStableMessageIdentityPolicy("chat"),
				RequireDurableIdentity: true,
			}
			first, err := restart().Compile(t.Context(), req)
			require.NoError(t, err)
			require.Len(t, first.Payload.History, 1)
			require.Equal(t, "clean", first.Payload.History[0].TextContent())
			state, err := first.DerivePersistenceState(contexty.DefaultJSONSerializer(), contexty.Descriptor{})
			require.NoError(t, err)
			saved := state.Segment(contexty.SegmentHistory)
			require.NoError(
				t,
				store.CommitState(
					t.Context(),
					"chat",
					first.NormalizedSnapshot.Version(),
					contexty.ConversationDelta{
						Operation: contexty.DeltaReplaceSegment,
						Segment:   contexty.SegmentHistory,
						Messages:  saved,
					},
				),
			)
			// Act.
			next := contexty.NewCurrentTurn(contexty.TextMessage(contexty.RoleUser, "next"))
			req.TurnID, req.CurrentTurn = "t2", &next
			second, err := restart().Compile(t.Context(), req)
			// Assert.
			require.NoError(t, err)
			require.EqualValues(t, 1, second.NormalizedSnapshot.Version())
			history := second.Payload.History
			require.Len(t, history, len(saved)+1)
			require.Equal(t, "next", history[len(saved)].TextContent())
			if tc.want == "" {
				require.Empty(t, saved)
				return
			}
			require.Len(t, saved, 1)
			require.Equal(t, tc.want, saved[0].TextContent())
			require.Equal(t, tc.want, history[0].TextContent())
			require.Equal(t, first.Payload.History[0].ID, history[0].ID)
		})
	}
}

func TestArchiveProjectionBeforeDispatch(t *testing.T) {
	for _, reject := range []bool{false, true} {
		// Arrange. Only the authorized archive retains the original between turns.
		archive := map[string]string{"turn": "RAW-MARKER"}
		denied := errors.New("recipient refused")
		calls := map[string]int{}
		policy := checkRecipients(calls, reject, denied)
		turn := contexty.NewCurrentTurn(contexty.TextMessage(contexty.RoleUser, archive["turn"])).
			WithPromptSafe(contexty.TextMessage(contexty.RoleUser, "clean")).
			WithPersistence(contexty.CurrentTurnPersistPromptSafe)
		req := contexty.CompileRequest{
			CurrentTurn:    &turn,
			TurnID:         "turn",
			IdentityPolicy: contexty.NewStableMessageIdentityPolicy("chat"),
			Targets: []contexty.CompileTarget{
				{
					Name:               "secondary",
					Segments:           []contexty.SegmentName{contexty.SegmentHistory},
					IncludeCurrentTurn: true,
				},
			},
		}
		// Act. The host releases neither channel on a failed compilation.
		result, err := contexty.NewEngine(contexty.WithOutputPolicy(policy)).CompileSnapshot(t.Context(), req)
		var delivered []string
		if err == nil {
			for _, m := range append(result.Payload.FlattenMessages(), result.Projections["secondary"].Messages...) {
				delivered = append(delivered, m.TextContent())
			}
		}
		// Assert.
		if reject {
			require.ErrorIs(t, err, denied)
			require.Empty(t, delivered)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, map[string]int{"main": 1, "secondary": 1}, calls)
		require.Equal(t, []string{"clean", "clean"}, delivered)
		require.Equal(t, "RAW-MARKER", archive["turn"])
		saved, err := result.DerivePersistenceState(contexty.DefaultJSONSerializer(), contexty.Descriptor{})
		require.NoError(t, err)
		history := saved.Segment(contexty.SegmentHistory)
		require.Len(t, history, 1)
		require.Equal(t, "clean", history[0].TextContent())
	}
}

func checkRecipients(calls map[string]int, reject bool, denied error) contexty.OutputPolicy {
	return contexty.OutputPolicy{
		Identity: contexty.Descriptor{ID: "host/review", Revision: "1"},
		Project: func(_ context.Context, in contexty.OutputPolicyInput) (contexty.AbstractPayload, error) {
			calls[in.Name]++
			if reject && in.Name == "secondary" {
				return contexty.AbstractPayload{}, denied
			}
			for _, m := range in.Payload.FlattenMessages() {
				if m.TextContent() != "clean" {
					return contexty.AbstractPayload{}, denied
				}
			}
			return in.Payload, nil
		},
	}
}

func TestMissingSafeProjectionFallback(t *testing.T) {
	// Arrange an explicit policy but no prompt-safe representation.
	turn := contexty.NewCurrentTurn(contexty.TextMessage(contexty.RoleUser, "RAW-MARKER")).
		WithPersistence(contexty.CurrentTurnPersistPromptSafe)
	req := contexty.CompileRequest{
		TurnID:         "missing",
		CurrentTurn:    &turn,
		IdentityPolicy: contexty.NewStableMessageIdentityPolicy("demo"),
	}
	// Act.
	result, err := contexty.NewEngine().CompileSnapshot(t.Context(), req)
	require.NoError(t, err)
	checkpoint, err := result.DerivePersistenceState(contexty.DefaultJSONSerializer(), contexty.Descriptor{})
	// Assert the library fallback that the example must prevent.
	require.NoError(t, err)
	require.Equal(t, "RAW-MARKER", result.Payload.History[0].TextContent())
	require.Equal(t, "RAW-MARKER", checkpoint.Segment(contexty.SegmentHistory)[0].TextContent())
}
