package contexty_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skosovsky/contexty"
)

type auditEvict struct{ counter contexty.TokenEstimator }

func (e *auditEvict) Apply(
	_ context.Context,
	messages []contexty.Message,
	_, _ int,
	est contexty.TokenEstimator,
) ([]contexty.Message, error) {
	e.counter = est
	return messages[len(messages)-1:], nil
}

func TestAuditBudgetCounterOwnership(t *testing.T) {
	// Arrange
	evict := new(auditEvict)
	estimator := &contexty.FixedEstimator{TokensPerMessage: 5}
	pipe := contexty.NewBudgetPipeline(
		contexty.BudgetConfig{Budget: contexty.EffectiveInputBudget(5), TruncateStrategy: evict},
		estimator,
	)
	history := []contexty.Message{{ID: "a", Role: contexty.RoleUser}, {ID: "b", Role: contexty.RoleUser}}
	before, err := pipe.Apply(t.Context(), history)
	if err != nil || len(before.Messages) != 1 {
		t.Fatal(before, err)
	}
	// Act: mutate only the counter the extension saw, after the first call returned.
	saved := evict.counter.(*contexty.FixedEstimator)
	saved.TokensPerMessage = 1
	after, err := pipe.Apply(t.Context(), history)
	// Assert
	if err != nil {
		t.Fatal(err)
	}
	require.NotSame(t, saved, evict.counter)
	originalCost, err := estimator.Estimate(t.Context(), after.Messages)
	if err != nil || originalCost != 5 || after.Decision.AfterTokens != 5 || after.Messages[0].ID != "b" ||
		!reflect.DeepEqual(before, after) {
		t.Fatalf(
			"limit=%d reported=%d original=%d messages=%d err=%v",
			after.Decision.HardLimit,
			after.Decision.AfterTokens,
			originalCost,
			len(after.Messages),
			err,
		)
	}
}

type auditSummarizer struct{ calls int }

func (s *auditSummarizer) Summarize(_ context.Context, r contexty.SummaryRequest) (contexty.Message, error) {
	s.calls++
	if len(r.Messages) != 2 || r.Messages[0].ID != "old" || r.Messages[1].ID != "tail" || r.MaxTokens != 5 {
		return contexty.Message{}, errors.New("protected data or wrong budget")
	}
	r.Messages[0].ID = "mutated"
	return contexty.Message{
		ID:    "summary",
		Role:  contexty.RoleAssistant,
		Parts: []contexty.ContentPart{contexty.TextPart{Text: "sum"}},
	}, nil
}
func TestAuditRoundBoundary(t *testing.T) {
	// Arrange
	input := []contexty.Message{
		{ID: "old", Role: contexty.RoleUser},
		{
			ID:   "call",
			Role: contexty.RoleAssistant,
			Parts: []contexty.ContentPart{
				contexty.ToolCallPart{
					ID:        "id",
					Name:      "lookup",
					Arguments: contexty.JSONPayload(`{"n":9007199254740993}`),
				},
			},
		},
		{
			ID:   "answer",
			Role: contexty.RoleTool,
			Parts: []contexty.ContentPart{
				contexty.ToolResultPart{ToolCallID: "id", Name: "lookup", Payload: contexty.JSONPayload(`{"v":1}`)},
			},
		},
		{ID: "tail", Role: contexty.RoleUser},
	}
	s := new(auditSummarizer)
	pipe := contexty.NewBudgetPipeline(
		contexty.BudgetConfig{
			Budget:     contexty.EffectiveInputBudget(15),
			Retention:  contexty.RetentionPolicy{MessageIDs: []string{"answer"}},
			Summarizer: s,
		},
		&contexty.FixedEstimator{TokensPerMessage: 5},
	)
	// Act
	out, err := pipe.Apply(t.Context(), input)
	if err != nil || len(out.Messages) != 3 || !reflect.DeepEqual(input[1:3], out.Messages[1:]) {
		t.Fatal(out, err)
	}
	out.Messages[1].Parts[0].(contexty.ToolCallPart).Arguments.Data[0] = 'X'
	out.Messages[2].Parts[0].(contexty.ToolResultPart).Payload.Data[0] = 'X'
	short, shortErr := pipe.ApplyWithLimit(t.Context(), input, 9)
	// Assert
	if s.calls != 1 || input[0].ID != "old" ||
		string(input[1].Parts[0].(contexty.ToolCallPart).Arguments.Data) != `{"n":9007199254740993}` ||
		string(input[2].Parts[0].(contexty.ToolResultPart).Payload.Data) != `{"v":1}` ||
		out.Decision.AfterTokens != 15 ||
		!errors.Is(shortErr, contexty.ErrRetentionExceedsBudget) ||
		len(short.Messages) > 0 {
		t.Fatal(s.calls, input, out, short, shortErr)
	}
}

type meter struct{ err error }

func (m meter) Estimate(_ context.Context, x []contexty.Message) (int, error) {
	return len(x) * 5, m.err
}
func (m meter) EstimatePerMessage(_ context.Context, x []contexty.Message) ([]int, error) {
	v := make([]int, len(x))
	for i := range v {
		v[i] = 5
	}
	return v, m.err
}

func TestRound(t *testing.T) {
	// Arrange
	msgs := []contexty.Message{
		{ID: "old", Role: contexty.RoleUser, Parts: []contexty.ContentPart{contexty.TextPart{Text: "old"}}},
		{
			ID:   "a",
			Role: contexty.RoleAssistant,
			Parts: []contexty.ContentPart{
				contexty.ToolCallPart{
					ID:        "one",
					Name:      "get",
					Arguments: contexty.JSONPayload(`{"id":9007199254740993}`),
				},
			},
		},
		{
			ID:   "b",
			Role: contexty.RoleTool,
			Parts: []contexty.ContentPart{
				contexty.ToolResultPart{ToolCallID: "one", Name: "get", Payload: contexty.TextPayload("ok")},
			},
		},
	}
	cfg := contexty.BudgetConfig{
		Budget:           contexty.WindowInputBudget(18, 5, 3),
		Retention:        contexty.RetentionPolicy{MessageIDs: []string{"b"}},
		TruncateStrategy: contexty.NewDropStrategy(),
	}
	for _, est := range []contexty.TokenEstimator{&contexty.FixedEstimator{TokensPerMessage: 5}, meter{}} {
		p := contexty.NewBudgetPipeline(cfg, est)
		// Act
		out, err := p.Apply(t.Context(), msgs)
		low, fail := p.ApplyWithLimit(t.Context(), msgs, 9)
		high, higher := p.ApplyWithLimit(t.Context(), msgs, 11)
		// Assert
		if err != nil || out.Decision.HardLimit != 10 || out.Decision.AfterTokens != 10 ||
			!reflect.DeepEqual(out.Messages, msgs[1:]) {
			t.Fatalf("round %v %#v", err, out.Messages)
		}
		if len(high.Messages) != 0 || len(low.Messages) != 0 || !errors.Is(fail, contexty.ErrRetentionExceedsBudget) ||
			!errors.Is(higher, contexty.ErrInvalidBudgetRequest) {
			t.Fatal(low, fail, higher)
		}
		out.Messages[0].Parts[0] = nil
		if msgs[1].Parts[0] == nil {
			t.Fatal("shared input")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	canceled, cancelErr := contexty.NewBudgetPipeline(cfg, meter{}).Apply(ctx, msgs)
	require.ErrorIs(t, cancelErr, context.Canceled)
	require.Zero(t, canceled)
	boom := errors.New("broken estimator")
	_, err := contexty.NewBudgetPipeline(cfg, meter{boom}).Apply(t.Context(), msgs)
	if !errors.Is(err, boom) || !errors.Is(err, contexty.ErrTokenCountFailed) {
		t.Fatal(err)
	}
}

type changeEstimate struct{ keepAll bool }

func (s changeEstimate) Apply(
	_ context.Context,
	messages []contexty.Message,
	_, _ int,
	estimator contexty.TokenEstimator,
) ([]contexty.Message, error) {
	switch counter := estimator.(type) {
	case *contexty.FixedEstimator:
		counter.TokensPerMessage = 1
	case *contexty.CharFallbackEstimator:
		counter.CharsPerToken = 100
		counter.TokensPerNonTextPart = 1
	case *contexty.EstimateReporter:
		*counter = contexty.EstimateReporter{}
	default:
		return nil, errors.New("unexpected estimator")
	}
	if s.keepAll {
		return messages, nil
	}
	return messages[1:], nil
}

func TestBudgetEstimatorRecount(t *testing.T) {
	for _, kind := range []string{"fixed", "character", "reporter"} {
		t.Run(kind, func(t *testing.T) {
			// Arrange. Both messages cost five under the original settings.
			estimator := ownershipEstimator(t, kind)
			config := contexty.BudgetConfig{
				Budget:           contexty.EffectiveInputBudget(5),
				TruncateStrategy: changeEstimate{keepAll: true},
			}
			reject := contexty.NewBudgetPipeline(config, estimator)
			config.TruncateStrategy = changeEstimate{}
			pipe := contexty.NewBudgetPipeline(
				config,
				estimator,
				contexty.WithTruncationDescriptor(contexty.Descriptor{ID: "host/last", Revision: "1"}),
			)
			engine := fixtureTruncationEngine(pipe)
			history := []contexty.Message{fixtureRollingText("a", "abcdefghij"), fixtureRollingText("b", "abcdefghij")}
			if kind == "character" {
				history[0].Parts = []contexty.ContentPart{contexty.ImagePart{URL: "https://example.invalid/a"}}
			}
			// Act.
			invalid, err := reject.ApplyWithLimit(t.Context(), history, 5)
			// Assert.
			require.ErrorIs(t, err, contexty.ErrBudgetExceeded)
			require.Zero(t, invalid)
			request := contexty.CompileRequest{CompilationID: "ownership", History: history}
			for _, compile := range []func(context.Context, contexty.CompileRequest) (contexty.CompileResult, error){engine.Compile, engine.CompileSnapshot} {
				result, compileErr := compile(t.Context(), request)
				require.NoError(t, compileErr)
				require.Equal(t, history[1:], result.Payload.History)
				require.Len(t, result.Manifest.Budgets, 1)
				budget := result.Manifest.Budgets[0]
				require.Equal(t, 5, budget.EstimatedTokens)
				if kind == "character" {
					require.Equal(t, 2, budget.Estimator.Character.CharsPerToken)
					require.Equal(t, 5, budget.Estimator.Character.NonTextWeight)
				} else {
					require.Equal(t, 5, budget.Estimator.Fixed.PerMessage)
				}
			}
			for range 8 {
				t.Run("independent", func(t *testing.T) {
					t.Parallel()
					// Arrange per-call input for a shared pipeline.
					input := []contexty.Message{
						fixtureRollingText("a", "abcdefghij"),
						fixtureRollingText("b", "abcdefghij"),
					}
					// Act.
					out, applyErr := pipe.Apply(t.Context(), input)
					// Assert.
					require.NoError(t, applyErr)
					require.Equal(t, input[1:], out.Messages)
					require.Equal(t, 5, out.Decision.AfterTokens)
				})
			}
		})
	}
}

func ownershipEstimator(t *testing.T, kind string) contexty.TokenEstimator {
	t.Helper()
	var estimator contexty.TokenEstimator = &contexty.FixedEstimator{TokensPerMessage: 5}
	if kind == "character" {
		estimator = &contexty.CharFallbackEstimator{CharsPerToken: 2, TokensPerNonTextPart: 5}
	}
	if kind == "reporter" {
		reporter, err := contexty.NewEstimateReporter(
			estimator,
			fixtureEstimateProfile(),
			contexty.DefaultJSONSerializer(),
		)
		require.NoError(t, err)
		estimator = reporter
	}
	return estimator
}

func TestBudgetCharacterSavedCounter(t *testing.T) {
	// Arrange.
	strategy := new(auditEvict)
	pipe := contexty.NewBudgetPipeline(
		contexty.BudgetConfig{Budget: contexty.EffectiveInputBudget(5), TruncateStrategy: strategy},
		ownershipEstimator(t, "character"),
	)
	history := []contexty.Message{
		fixtureRollingText("text", "abcdefghij"),
		{
			ID:    "image",
			Role:  contexty.RoleUser,
			Parts: []contexty.ContentPart{contexty.ImagePart{URL: "https://example.invalid/a"}},
		},
	}
	before, err := pipe.Apply(t.Context(), history)
	require.NoError(t, err)
	saved := strategy.counter.(*contexty.CharFallbackEstimator)
	// Act.
	saved.CharsPerToken = 100
	saved.TokensPerNonTextPart = 1
	after, err := pipe.ApplyWithLimit(t.Context(), history, 5)
	// Assert.
	require.NoError(t, err)
	require.NotSame(t, saved, strategy.counter)
	require.Equal(t, before, after)
	require.Equal(t, 10, after.Decision.BeforeTokens)
	require.Equal(t, 5, after.Decision.AfterTokens)
	require.Equal(t, history[1:], after.Messages)
}
