package chat

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"time"

	"github.com/skosovsky/prompty"

	"github.com/skosovsky/contexty"
)

var (
	ErrStaleExecution = errors.New("chat consumer: stale execution or report")
	ErrBudget         = errors.New("chat consumer: invalid or exceeded native budget")
	ErrIncomplete     = errors.New("chat consumer: incomplete terminal result")
)

// ByteBudget is an offline wire-byte budget, not a provider token count.
// Window includes output and wire overhead reservations. Each is deducted once.
type ByteBudget struct{ Window, Output, Overhead int }

type Report struct {
	Digest                string
	Profile               contexty.Descriptor
	Bytes, EffectiveLimit int
	Budget                ByteBudget
}

// Prepared pins semantic revisions as well as the final native request.
// Mutating Execution requires preparing a new request and report.
type Prepared struct {
	Execution *prompty.PromptExecution
	Report    Report
	Source    []contexty.ContentRef
	Mandatory []string
}

func requestWire(execution *prompty.PromptExecution) ([]byte, error) {
	for _, message := range execution.Messages {
		if err := validateExpiry(message); err != nil {
			return nil, err
		}
	}
	wire, err := prompty.MarshalExecution(execution, prompty.WirePolicy{State: prompty.StatePreserve})
	if err != nil {
		return nil, err
	}
	return json.Marshal(wire)
}

func digest(wire []byte) string { sum := sha256.Sum256(wire); return hex.EncodeToString(sum[:]) }

func budgetLimit(budget ByteBudget) (int, error) {
	if budget.Window <= 0 || budget.Output < 0 || budget.Overhead < 0 || budget.Output >= budget.Window ||
		budget.Overhead >= budget.Window-budget.Output {
		return 0, ErrBudget
	}
	return budget.Window - budget.Output - budget.Overhead, nil
}

// Prepare projects without a second truncation and reports on the final execution.
func (m Mapper) Prepare(
	messages []contexty.Message,
	mandatory []string,
	budget ByteBudget,
	now time.Time,
) (Prepared, error) {
	records, err := m.Export(messages, mandatory, now)
	if err != nil {
		return Prepared{}, err
	}
	native := make([]prompty.ChatMessage, len(records))
	var refs []contexty.ContentRef
	for i, record := range records {
		native[i] = record.Message
		ref, refErr := contexty.MessageContentRef(messages[i], m.Codec)
		if refErr != nil {
			return Prepared{}, refErr
		}
		refs = append(refs, ref)
	}
	execution := prompty.NewExecution(native)
	execution.ModelOptions = &prompty.ModelOptions{
		Model:            m.Destination.Model,
		Temperature:      nil,
		MaxTokens:        nil,
		TopP:             nil,
		Stop:             nil,
		ProviderSettings: nil,
	}
	wire, err := requestWire(execution)
	if err != nil {
		return Prepared{}, err
	}
	limit, err := budgetLimit(budget)
	if err != nil || len(wire) > limit {
		return Prepared{}, ErrBudget
	}
	return Prepared{
		Execution: execution,
		Source:    refs,
		Mandatory: slices.Clone(mandatory),
		Report: Report{
			Digest:         digest(wire),
			Profile:        m.Profile,
			Bytes:          len(wire),
			EffectiveLimit: limit,
			Budget:         budget,
		},
	}, nil
}

// ValidatePrepared runs immediately before execution, also after a restore.
func (m Mapper) ValidatePrepared(prepared Prepared, messages []contexty.Message, now time.Time) error {
	if prepared.Execution == nil {
		return ErrStaleExecution
	}
	actual, err := m.Prepare(messages, prepared.Mandatory, prepared.Report.Budget, now)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(actual.Source, prepared.Source) || actual.Report != prepared.Report {
		return ErrStaleExecution
	}
	wire, err := requestWire(prepared.Execution)
	if err != nil {
		return err
	}
	if digest(wire) != actual.Report.Digest {
		return ErrStaleExecution
	}
	return prompty.ValidateContinuation(prepared.Execution.Messages, m.Destination, now)
}

// CompileTurn compiles exactly one current turn from a host snapshot.
func (m Mapper) CompileTurn(
	ctx context.Context,
	state contexty.ConversationState,
	turn contexty.Message,
) (contexty.CompileResult, error) {
	if turn.ID == "" || turn.Role != contexty.RoleUser {
		return contexty.CompileResult{}, ErrUnsupported
	}
	for _, message := range state.Segment(contexty.SegmentHistory) {
		if message.ID == turn.ID {
			return contexty.CompileResult{}, ErrStaleExecution
		}
	}
	current := contexty.NewCurrentTurn(turn)
	return m.turnEngine().CompileSnapshot(
		ctx,
		contexty.CompileRequest{
			DeferredResources:      nil,
			TurnID:                 "",
			Pending:                nil,
			Artifacts:              nil,
			Options:                nil,
			IdentityPolicy:         nil,
			RequireDurableIdentity: false,
			Targets:                nil,
			Lineage:                contexty.Lineage{Records: nil, Unresolved: nil},
			Origins:                nil,
			PreviousRecord:         nil,
			System:                 state.Segment(contexty.SegmentSystem),
			History: state.Segment(
				contexty.SegmentHistory,
			),
			Tools:          state.Segment(contexty.SegmentTools),
			Memory:         state.Segment(contexty.SegmentMemory),
			CompilationID:  "turn:" + turn.ID,
			CurrentTurn:    &current,
			SourceRevision: state.Version(),
		},
	)
}

// CommitTerminal accepts a complete response only. Outcome is a host-declared
// transport terminal fact; no streaming completion is inferred from text.
func (m Mapper) CommitTerminal(ctx context.Context, store contexty.ConversationStateStore, conversationID string,
	expected int64, turn contexty.Message, response *prompty.Response, terminal bool, now time.Time) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if turn.ID == "" || turn.Role != contexty.RoleUser {
		return ErrUnsupported
	}
	if err := validateTerminal(response, terminal); err != nil {
		return err
	}
	assistant, err := response.AssistantMessage()
	if err != nil {
		return err
	}
	result, _, err := m.Import([]Record{{ID: turn.ID + ":result", SourceRefs: nil, Message: assistant}}, now)
	if err != nil {
		return err
	}
	state, err := store.LoadState(ctx, conversationID)
	if err != nil {
		return err
	}
	history := state.Segment(contexty.SegmentHistory)
	var savedTurn, savedResult *contexty.Message
	for i := range history {
		switch history[i].ID {
		case turn.ID:
			savedTurn = &history[i]
		case result[0].ID:
			savedResult = &history[i]
		}
	}
	if err := m.bindTerminalState(&result[0], state, history, turn, savedTurn != nil); err != nil {
		return err
	}

	if savedTurn != nil || savedResult != nil {
		// Match the store snapshot, which canonicalizes empty reference lists.
		if savedTurn != nil && savedResult != nil && contexty.MessageEqual(*savedTurn, turn.Clone()) &&
			contexty.MessageEqual(*savedResult, result[0]) {
			return nil
		}
		return ErrStaleExecution
	}
	if state.Version() != expected {
		return contexty.ErrConversationVersionConflict
	}
	return store.CommitState(
		ctx,
		conversationID,
		expected,
		contexty.ConversationDelta{
			Operation:   contexty.DeltaAppendMessages,
			Segment:     contexty.SegmentHistory,
			Messages:    []contexty.Message{turn, result[0]},
			ArtifactIDs: nil,
			MessageIDs:  nil,
			Artifact:    nil,
			ToolRound:   nil,
		},
	)
}

func (m Mapper) bindTerminalState(
	result *contexty.Message,
	state contexty.ConversationState,
	history []contexty.Message,
	turn contexty.Message,
	saved bool,
) error {
	// Bind terminal state to the actual committed prefix, not an empty import prefix.
	prefixHistory := history
	if saved {
		for index, message := range history {
			if message.ID == turn.ID {
				prefixHistory = history[:index]
				break
			}
		}
	}
	prefix := append(slices.Clone(prefixHistory), turn)
	for i, extension := range result.Extensions {
		if envelope, ok := extension.(contexty.OpaqueState); ok {
			for _, message := range append(state.Segment(contexty.SegmentSystem), prefix...) {
				ref, refErr := contexty.MessageContentRef(message, m.Codec)
				if refErr != nil {
					return refErr
				}
				envelope.Binding.Prefix = append(envelope.Binding.Prefix, ref)
			}
			envelope.Binding.Boundary = turn.ID
			result.Extensions[i] = envelope
		}
	}
	return nil
}

type preserveLabels struct{}

func (preserveLabels) ProjectLabels(
	_ context.Context,
	_ []contexty.Message,
	output contexty.Message,
	_ contexty.Descriptor,
) (contexty.LabelDecision, error) {
	return contexty.LabelDecision{Extensions: output.Extensions, Upgrade: false, DecisionRef: ""}, nil
}

func (m Mapper) turnEngine() *contexty.Engine {
	stages := make(map[string]contexty.Descriptor)
	for _, stage := range []string{"source", "project", "opaque-state", "prompt-template", "prompt", "patch", "merge", "format", "role", "hook", "budget"} {
		stages[stage] = contexty.Descriptor{ID: "host/" + stage, Revision: profileRevision}
	}
	return contexty.NewEngine(
		contexty.WithTraceProfile(
			contexty.TraceProfile{
				Encoding: contexty.Descriptor{ID: "host/json", Revision: profileRevision},
				Codec:    m.Codec,
				Stages:   stages,
				Labels: contexty.LabelProjection{
					Registry:      m.Codec.Extensions,
					Policy:        preserveLabels{},
					RequiredTypes: nil,
				},
				Mapping:        nil,
				RequireOrigins: false,
				Codecs:         nil,
			},
		),
		contexty.WithOpaqueStatePolicy(
			contexty.OpaqueStatePolicy{
				Identity:    contexty.Descriptor{ID: "host-state-policy", Revision: profileRevision},
				Profile:     m.Profile,
				Invalidated: contexty.OpaqueFailClosed,
			},
		),
		contexty.WithOutputPolicy(
			contexty.OutputPolicy{Identity: contexty.Descriptor{ID: "host-output-policy", Revision: profileRevision},
				Project: func(_ context.Context, input contexty.OutputPolicyInput) (contexty.AbstractPayload, error) {
					return input.Payload, nil
				}},
		),
	)
}

func validateTerminal(response *prompty.Response, terminal bool) error {
	if !terminal || response == nil {
		return ErrIncomplete
	}
	if err := prompty.ValidateResponseMetadata(response); err != nil {
		return errors.Join(ErrIncomplete, err)
	}
	if response.Outcome != prompty.OutcomeCompleted {
		return errors.Join(
			ErrIncomplete,
			&prompty.OutcomeError{Outcome: response.Outcome, FinishReason: response.FinishReason},
		)
	}
	if _, err := response.StrictText(); err != nil {
		return errors.Join(ErrIncomplete, err)
	}
	return nil
}
