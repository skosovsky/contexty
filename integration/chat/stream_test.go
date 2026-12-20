package chat

import (
	"context"
	"errors"
	"iter"
	"reflect"
	"testing"
	"time"

	"github.com/skosovsky/prompty"

	"github.com/skosovsky/contexty"
)

type observedStore struct {
	contexty.ConversationStateStore

	reads, writes int
}

func (s *observedStore) LoadState(ctx context.Context, id string) (contexty.ConversationState, error) {
	s.reads++
	return s.ConversationStateStore.LoadState(ctx, id)
}
func (s *observedStore) CommitState(ctx context.Context, id string, v int64, d ...contexty.ConversationDelta) error {
	s.writes++
	return s.ConversationStateStore.CommitState(ctx, id, v, d...)
}

var errLateSchema = errors.New("fixture schema rejected final result")

func answerStream(ctx context.Context, outcome prompty.Outcome, scenario string) *prompty.Stream {
	return prompty.NewStream(ctx, prompty.StreamNative, func(context.Context) iter.Seq2[*prompty.ResponseChunk, error] {
		return func(yield func(*prompty.ResponseChunk, error) bool) {
			var part prompty.ContentPart = prompty.TextPart{Text: "answer"}
			if scenario == "changed" {
				part = prompty.TextPart{Text: "changed"}
			}
			if scenario == "call" {
				part = prompty.ToolCallPart{ID: "call", Name: "lookup", Args: "{}"}
			}
			delta := &prompty.ResponseChunk{
				Kind:     prompty.StreamDelta,
				Identity: prompty.StreamIdentity{PartIDs: []string{"answer"}},
				Content:  []prompty.ContentPart{part},
			}
			if !yield(delta, nil) || scenario == "eof" {
				return
			}
			if !yield(&prompty.ResponseChunk{Kind: prompty.StreamFinish, Outcome: outcome}, nil) {
				return
			}
			if scenario == "protocol" {
				yield(delta, nil)
			}
		}
	}, prompty.WithStreamFinalizer(func(context.Context, *prompty.Response) error {
		if scenario == "schema" {
			return errLateSchema
		}
		return nil
	}))
}

// The host must observe the complete iterator before it can confirm a result.
func consumeAnswer(stream *prompty.Stream, stop bool) (*prompty.Response, error) {
	var result *prompty.Response
	for event, err := range stream.Events() {
		if err != nil {
			return nil, err
		}
		if stop {
			break
		}
		if event.Result != nil {
			result = event.Result
		}
	}
	status := stream.Status()
	if status.Err != nil {
		return nil, status.Err
	}
	if status.State != prompty.StreamCompleted || status.StopReason != "" || result == nil {
		return nil, ErrIncomplete
	}
	if err := prompty.ValidateResponseMetadata(result); err != nil {
		return nil, err
	}
	if result.Outcome != prompty.OutcomeCompleted {
		return nil, &prompty.OutcomeError{Outcome: result.Outcome, FinishReason: result.FinishReason}
	}
	if _, err := result.StrictText(); err != nil {
		return nil, err
	}
	return result, nil
}

func TestStreamFinalToHistory(t *testing.T) {
	for _, tc := range []struct {
		name    string
		outcome prompty.Outcome
		want    error
	}{
		{"complete", prompty.OutcomeCompleted, nil}, {"paused", prompty.OutcomePaused, prompty.ErrResponseOutcome},
		{"tools", prompty.OutcomeToolCalls, prompty.ErrResponseOutcome}, {"refusal", prompty.OutcomeRefusal, prompty.ErrResponseOutcome},
		{"partial", prompty.OutcomeIncomplete, prompty.ErrResponseOutcome}, {"eof", prompty.OutcomeCompleted, prompty.ErrStreamProtocol},
		{"schema", prompty.OutcomeCompleted, errLateSchema}, {"protocol", prompty.OutcomeCompleted, prompty.ErrStreamProtocol},
		{"cancel", prompty.OutcomeCompleted, context.Canceled}, {"stop", prompty.OutcomeCompleted, context.Canceled},
		{"call", prompty.OutcomeCompleted, prompty.ErrNonTextResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Arrange an instrumented host and a real prompty stream over synthetic frames.
			m := fixtureMapper()
			turns, _ := mustImport(t, m, []Record{plainRecord("turn", prompty.RoleUser, "question")})
			store := &observedStore{
				ConversationStateStore: contexty.NewMemoryConversationStateStore(
					contexty.WithMemoryStateCodec(
						contexty.ConversationCodec{Extensions: m.Codec.Extensions, OpaqueProfile: m.Profile},
					),
				),
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			stream := answerStream(ctx, tc.outcome, tc.name)
			if tc.name == "cancel" {
				cancel()
			}
			// Act.
			response, err := consumeAnswer(stream, tc.name == "stop")
			if err == nil {
				err = m.CommitTerminal(ctx, store, "thread", 0, turns[0], response, true, time.Unix(100, 0))
			}
			assertStreamHistory(t, m, store, response, err, tc.want)
		})
	}
}

func TestTerminalRejectsInvalidResponseBeforeLoad(t *testing.T) {
	// Arrange invalid results with a caller that incorrectly asserted completion.
	m := fixtureMapper()
	turns, _ := mustImport(t, m, []Record{plainRecord("turn", prompty.RoleUser, "question")})
	bad := prompty.NewResponse([]prompty.ContentPart{prompty.TextPart{Text: "answer"}})
	bad.Usage.TotalTokens = -1
	partial := prompty.NewResponse([]prompty.ContentPart{prompty.TextPart{Text: "partial"}})
	partial.Outcome = prompty.OutcomeIncomplete
	for _, tc := range []struct {
		response *prompty.Response
		cause    error
	}{
		{bad, prompty.ErrUsage},
		{partial, prompty.ErrResponseOutcome},
		{prompty.NewResponse(nil), prompty.ErrEmptyTextResponse},
		{prompty.NewResponse([]prompty.ContentPart{prompty.ToolCallPart{ID: "call", Name: "lookup", Args: "{}"}}), prompty.ErrNonTextResponse},
	} {
		// Act.
		store := &observedStore{ConversationStateStore: contexty.NewMemoryConversationStateStore()}
		err := m.CommitTerminal(t.Context(), store, "thread", 0, turns[0], tc.response, true, time.Unix(100, 0))
		// Assert.
		if !errors.Is(err, ErrIncomplete) || !errors.Is(err, tc.cause) || store.reads != 0 || store.writes != 0 {
			t.Fatalf("invalid response reached store or lost cause: %v", err)
		}
	}
}

func assertStreamHistory(t *testing.T, m Mapper, store *observedStore, response *prompty.Response, err, want error) {
	t.Helper()
	// Assert using a read outside the observed adapter.
	state, readErr := store.ConversationStateStore.LoadState(t.Context(), "thread")
	if readErr != nil {
		t.Fatal(readErr)
	}
	messages := state.Segment(contexty.SegmentHistory)
	if !errors.Is(err, want) {
		t.Fatalf("cause %v, want %v", err, want)
	}
	if want != nil {
		if store.reads != 0 || store.writes != 0 || state.Version() != 0 || len(messages) != 0 {
			t.Fatal("failed stream touched history")
		}
		return
	}
	if store.reads != 1 || store.writes != 1 || state.Version() != 1 || len(messages) != 2 ||
		messages[0].ID != "turn" ||
		messages[1].ID != "turn:result" {
		t.Fatal("expected exactly one terminal pair")
	}
	expected, err := response.AssistantMessage()
	if err != nil {
		t.Fatal(err)
	}
	records, err := m.Export(messages, nil, time.Unix(100, 0))
	if err != nil || !reflect.DeepEqual(records[1].Message, expected) {
		t.Fatal("assistant differs", err)
	}
}
