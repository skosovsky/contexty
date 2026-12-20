package chat

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/skosovsky/prompty"

	"github.com/skosovsky/contexty"
)

func TestCompileBridgeToolRoundOwnershipCancel(t *testing.T) {
	// Arrange a complete round. The audit bridge flattened JSON results.
	mapper := fixtureMapper()
	const args = `{"n":9007199254740993}`
	input := []Record{
		plainRecord("u", prompty.RoleUser, "question"),
		{
			ID: "a",
			Message: prompty.ChatMessage{
				Role:    prompty.RoleAssistant,
				Content: []prompty.ContentPart{prompty.ToolCallPart{ID: "call", Name: "lookup", Args: args}},
			},
		},
		{
			ID: "r",
			Message: prompty.ChatMessage{
				Role: prompty.RoleTool,
				Content: []prompty.ContentPart{
					prompty.ToolResultPart{
						ToolCallID: "call",
						Name:       "lookup",
						IsError:    true,
						Content:    []prompty.ContentPart{prompty.TextPart{Text: "failed"}},
					},
				},
			},
		},
	}
	history, ids := mustImport(t, mapper, input)
	turn := contexty.TextMessage(contexty.RoleUser, "next")
	turn.ID = "next"
	// Act.
	compiled, err := mapper.CompileTurn(
		t.Context(),
		contexty.EmptyState().WithSegment(contexty.SegmentHistory, history),
		turn,
	)
	if err != nil {
		t.Fatal(err)
	}
	out, err := mapper.Export(compiled.Payload.History, ids, time.Unix(100, 0))
	// Assert identity and ownership in both directions.
	if err != nil || len(out) != 4 || !reflect.DeepEqual(out[:3], input) || out[3].ID != "next" {
		t.Fatal("round changed", err)
	}
	input[2].Message.Content[0].(prompty.ToolResultPart).Content[0] = prompty.TextPart{Text: "changed"}
	history[1].Parts[0].(contexty.ToolCallPart).Arguments.Data[0] = 'x'
	again, err := mapper.Export(compiled.Payload.History, ids, time.Unix(100, 0))
	if err != nil || !reflect.DeepEqual(out, again) ||
		again[1].Message.Content[0].(prompty.ToolCallPart).Args != args ||
		again[2].Message.Content[0].(prompty.ToolResultPart).Content[0].(prompty.TextPart).Text != "failed" {
		t.Fatal("aliased round", err)
	}
	bad := compiled.Payload.History
	result := bad[2].Parts[0].(contexty.ToolResultPart)
	result.Payload = contexty.JSONPayload(`{"ok":true}`)
	bad[2].Parts[0] = result
	if _, err = mapper.Export(bad, ids, time.Unix(100, 0)); !errors.Is(err, ErrUnsupported) {
		t.Fatal("JSON result flattened", err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	bad[0].Role = contexty.Role("invalid")
	if _, err = contexty.NewEngine().
		CompileSnapshot(canceled, contexty.CompileRequest{History: bad}); !errors.Is(
		err,
		context.Canceled,
	) {
		t.Fatal("input examined before cancellation", err)
	}
}

func TestDeveloperRoleOutputPolicyBoundary(t *testing.T) {
	// Arrange.
	mapper := fixtureMapper()
	input := []Record{plainRecord("dev", prompty.RoleDeveloper, "rules")}
	messages, ids := mustImport(t, mapper, input)
	for _, engine := range []*contexty.Engine{contexty.NewEngine(), mapper.turnEngine()} {
		// Act.
		compiled, err := engine.CompileSnapshot(
			t.Context(),
			contexty.CompileRequest{CompilationID: "role", System: messages},
		)
		if err != nil {
			t.Fatal(err)
		}
		out, err := mapper.Export(compiled.Payload.System, ids, time.Unix(100, 0))
		// Assert.
		if err != nil || !reflect.DeepEqual(out, input) {
			t.Fatal("developer changed", err)
		}
		bad := messages[0]
		bad.Role = "unknown"
		if _, err = engine.CompileSnapshot(
			t.Context(),
			contexty.CompileRequest{CompilationID: "role", System: []contexty.Message{bad}},
		); !errors.Is(
			err,
			contexty.ErrInvalidRole,
		) {
			t.Fatal("invalid role accepted", err)
		}
	}
}

func TestBYOTRequiresExplicitHistoryBridge(t *testing.T) {
	// Arrange.
	mapper := fixtureMapper()
	messages, ids := mustImport(t, mapper, []Record{plainRecord("u", prompty.RoleUser, "hello")})
	// Act.
	_, rawErr := prompty.PlanInputFrom(struct{ History []contexty.Message }{History: messages})
	out, err := mapper.Export(messages, ids, time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	_, mappedErr := prompty.PlanInputFrom(
		struct{ History []prompty.ChatMessage }{History: []prompty.ChatMessage{out[0].Message}},
	)
	// Assert.
	if !errors.Is(rawErr, prompty.ErrInvalidPayload) || mappedErr != nil {
		t.Fatal(rawErr, mappedErr)
	}
}

func TestReasoningHasNoDirectSemanticPart(t *testing.T) {
	// Arrange.
	mapper := fixtureMapper()
	response := prompty.NewResponse(
		[]prompty.ContentPart{prompty.ReasoningPart{Text: "summary"}, prompty.TextPart{Text: "answer"}},
	)
	assistant, err := response.AssistantMessage()
	if err != nil {
		t.Fatal(err)
	}
	// Act.
	messages, _, err := mapper.Import([]Record{{ID: "a", Message: assistant}}, time.Unix(100, 0))
	// Assert.
	if !errors.Is(err, ErrUnsupported) || len(messages) != 0 {
		t.Fatal("lost reasoning boundary", err)
	}
}

func TestOpaqueProviderWireCheckpoint(t *testing.T) {
	// Arrange.
	mapper := fixtureMapper()
	records := stateRecords(mapper)
	messages, ids := mustImport(t, mapper, records)
	codec := contexty.ConversationCodec{Extensions: mapper.Codec.Extensions, OpaqueProfile: mapper.Profile}
	// Act.
	data, err := codec.Encode(contexty.EmptyState().WithSegment(contexty.SegmentHistory, messages))
	if err != nil {
		t.Fatal(err)
	}
	state, err := codec.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	history := state.Segment(contexty.SegmentHistory)
	prepared, err := mapper.Prepare(history, ids, ByteBudget{Window: 10000}, time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	wire, err := prompty.MarshalExecution(prepared.Execution, prompty.WirePolicy{State: prompty.StatePreserve})
	if err != nil {
		t.Fatal(err)
	}
	prepared.Execution, err = prompty.UnmarshalExecution(wire)
	if err != nil {
		t.Fatal(err)
	}
	// Assert.
	if err = mapper.ValidatePrepared(prepared, history, time.Unix(100, 0)); err != nil {
		t.Fatal(err)
	}
	for i, record := range records {
		if !reflect.DeepEqual(record.Message, prepared.Execution.Messages[i]) {
			t.Fatal("changed wire", i)
		}
	}
	if _, err = contexty.NewEngine().
		CompileSnapshot(t.Context(), contexty.CompileRequest{History: history}); !errors.Is(
		err,
		contexty.ErrMissingOpaqueStatePolicy,
	) {
		t.Fatal("missing policy", err)
	}
}

func TestUnavailableContinuationRetainsCause(t *testing.T) {
	// Arrange.
	mapper := fixtureMapper()
	record := plainRecord("a", prompty.RoleAssistant, "reply")
	record.Message.ContinuationUnavailable = true
	// Act.
	messages, ids, err := mapper.Import(
		[]Record{plainRecord("u", prompty.RoleUser, "request"), record},
		time.Unix(100, 0),
	)
	// Assert.
	if !errors.Is(err, prompty.ErrStateUnavailable) || messages != nil || ids != nil {
		t.Fatal("partial import or lost continuation error", err)
	}
}

func TestTerminalRetrySourceRefs(t *testing.T) {
	// Arrange.
	mapper := fixtureMapper()
	record := plainRecord("turn", prompty.RoleUser, "question")
	record.SourceRefs = []contexty.SourceRef{}
	messages, _ := mustImport(t, mapper, []Record{record})
	reply, err := consumeAnswer(answerStream(t.Context(), prompty.OutcomeCompleted, "complete"), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, turn := range []contexty.Message{messages[0], contexty.TextMessage(contexty.RoleUser, "question")} {
		turn.ID = "turn"
		turn.SourceRefs = []contexty.SourceRef{}
		store := &observedStore{
			ConversationStateStore: contexty.NewMemoryConversationStateStore(
				contexty.WithMemoryStateCodec(
					contexty.ConversationCodec{Extensions: mapper.Codec.Extensions, OpaqueProfile: mapper.Profile},
				),
			),
		}
		commit := func() error {
			return mapper.CommitTerminal(t.Context(), store, "thread", 0, turn, reply, true, time.Unix(100, 0))
		}
		// Act.
		first := commit()
		retry := commit()
		turn.SourceRefs = nil
		empty := commit()
		turn.SourceRefs = []contexty.SourceRef{{ID: "changed"}}
		conflict := commit()
		// Assert.
		if first != nil || retry != nil || empty != nil || !errors.Is(conflict, ErrStaleExecution) ||
			store.writes != 1 {
			t.Fatal("retry", first, retry, empty, conflict, store.writes)
		}
	}
}
