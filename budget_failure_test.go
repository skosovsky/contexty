package contexty_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skosovsky/contexty"
)

func failureMessages() []contexty.Message {
	var messages []contexty.Message
	for index := range 3 {
		m := contexty.TextMessage(contexty.RoleUser, "message")
		m.ID = fmt.Sprintf("m%d", index)
		messages = append(messages, m)
	}
	return messages
}

func failurePipe(limit int) *contexty.BudgetPipeline {
	return contexty.NewBudgetPipeline(
		contexty.BudgetConfig{
			Budget:           contexty.EffectiveInputBudget(limit),
			TruncateStrategy: contexty.NewStrictStrategy(),
		},
		&contexty.FixedEstimator{TokensPerMessage: 1},
	)
}

func TestFailureCalls(t *testing.T) {
	for _, mode := range []string{"strict", "summary", "final"} {
		t.Run(mode, func(t *testing.T) {
			// Arrange.
			estimates, resources, formats, summaries := 0, 0, 0, 0
			counter := fixtureEvidenceEstimator{
				total: func(_ context.Context, ms []contexty.Message) (int, error) { estimates++; return len(ms), nil },
			}
			cfg := contexty.BudgetConfig{
				Budget:           contexty.EffectiveInputBudget(2),
				TruncateStrategy: contexty.NewStrictStrategy(),
			}
			if mode == "summary" {
				cfg.Budget = contexty.EffectiveInputBudget(0)
				cfg.Summarizer = summaryRequestFunc(
					func(context.Context, contexty.SummaryRequest) (contexty.Message, error) {
						summaries++
						return contexty.TextMessage(contexty.RoleUser, "summary"), nil
					},
				)
			}
			if mode == "final" {
				cfg.Budget = contexty.EffectiveInputBudget(3)
			}
			engine := contexty.NewEngine(
				contexty.WithDeferredBlocks(
					contexty.DeferredBlock{
						Name:    "resource",
						Segment: contexty.SegmentHistory,
						Resolve: func(context.Context) (contexty.DeferredResult, error) {
							resources++
							return contexty.DeferredResult{}, nil
						},
					},
				),
			)
			target := contexty.CompileTarget{
				Name:     "classifier",
				Segments: []contexty.SegmentName{contexty.SegmentHistory},
				Budget:   contexty.NewBudgetPipeline(cfg, counter),
				Formatter: func(_ context.Context, ms []contexty.Message) ([]contexty.Message, error) {
					formats++
					return append(ms, contexty.TextMessage(contexty.RoleUser, "extra")), nil
				},
			}
			// Act.
			_, err := engine.CompileSnapshot(
				t.Context(),
				contexty.CompileRequest{History: failureMessages(), Targets: []contexty.CompileTarget{target}},
			)
			// Assert.
			t.Logf(
				"estimates=%d resources=%d formats=%d summaries=%d error=%v",
				estimates,
				resources,
				formats,
				summaries,
				err,
			)
			require.ErrorIs(t, err, contexty.ErrBudgetExceeded)
			expected := map[string][]int{"strict": {2, 1, 0, 0, 2, 3}, "summary": {3, 1, 0, 1, 0, 1}, "final": {2, 1, 1, 0, 3, 4}}[mode]
			actual := []int{estimates, resources, formats, summaries}
			require.Equal(t, expected[:4], actual)
			checkFailure(t, err, "classifier", contexty.BudgetStage(mode), expected[4], expected[5])
		})
	}
}

func TestFailureMatrix(t *testing.T) {
	engine := contexty.NewEngine(contexty.WithBudgetPipeline(failurePipe(3)))
	for _, compile := range []func(context.Context, contexty.CompileRequest) (contexty.CompileResult, error){engine.Compile, engine.CompileSnapshot} {
		for _, limit := range []int{-1, 3, 2, 2, 2} {
			// Arrange.
			req := contexty.CompileRequest{History: failureMessages()}
			if limit >= 0 {
				req.Targets = []contexty.CompileTarget{
					{
						Name:     "classifier",
						Segments: []contexty.SegmentName{contexty.SegmentHistory},
						Budget:   failurePipe(limit),
					},
				}
			}
			// Act.
			result, err := compile(t.Context(), req)
			// Assert.
			if limit != 2 {
				require.NoError(t, err)
				require.Len(t, result.Payload.History, 3)
				require.Len(t, result.Projections["classifier"].Messages, max(0, limit))
				continue
			}
			require.Equal(t, contexty.CompileResult{}, result)
			require.ErrorIs(t, err, contexty.ErrBudgetExceeded)
			checkFailure(t, err, "classifier", contexty.BudgetStrict, 2, 3)
		}
	}
}

func checkFailure(t *testing.T, err error, target string, stage contexty.BudgetStage, limit, required int) {
	t.Helper()
	var f *contexty.BudgetFailure
	require.ErrorAs(t, err, &f)
	channel := contexty.ManifestMainOutput
	if target != "" {
		channel = contexty.ManifestTargetOutput
	}
	require.Equal(t, channel, f.Channel)
	require.Equal(t, target, f.Target)
	require.Equal(t, stage, f.Stage)
	require.Equal(t, contexty.BudgetTokens, f.Unit)
	require.True(t, f.LimitKnown && f.RequiredKnown)
	require.Equal(t, limit, f.Limit)
	require.Equal(t, required, f.Required)
	require.EqualError(t, err, "contexty: input budget exceeded")
}

func TestFailureRequired(t *testing.T) {
	// Arrange.
	req := contexty.CompileRequest{History: failureMessages()}
	engine := contexty.NewEngine(contexty.WithBudgetPipeline(failurePipe(0)))
	// Act.
	_, err := engine.CompileSnapshot(t.Context(), req)
	// Assert.
	checkFailure(t, err, "", contexty.BudgetStrict, 0, 3)
	// Arrange.
	req.Pending = []contexty.Message{contexty.TextMessage(contexty.RoleUser, "private")}
	// Act.
	_, err = engine.CompileSnapshot(t.Context(), req)
	// Assert.
	require.ErrorIs(t, err, contexty.ErrPendingExceedsBudget)
	checkFailure(t, err, "", contexty.BudgetRequired, 0, 1)
}

func TestFailureReporter(t *testing.T) {
	// Arrange.
	reporter, err := contexty.NewEstimateReporter(
		&contexty.FixedEstimator{TokensPerMessage: 1},
		fixtureEstimateProfile(),
		contexty.DefaultJSONSerializer(),
	)
	require.NoError(t, err)
	observer := &contexty.RecordingObserver{}
	pipe := contexty.NewBudgetPipeline(
		contexty.BudgetConfig{Budget: contexty.EffectiveInputBudget(3)},
		reporter,
		contexty.WithBudgetObserver(observer),
	)
	target := contexty.CompileTarget{
		Name:     "private-target",
		Segments: []contexty.SegmentName{contexty.SegmentHistory},
		Budget:   pipe,
		Formatter: func(_ context.Context, ms []contexty.Message) ([]contexty.Message, error) {
			return append(ms, contexty.TextMessage(contexty.RoleUser, "https://private.invalid")), nil
		},
	}
	history := failureMessages()
	history[0].ID = "private-id"
	// Act.
	_, err = contexty.NewEngine().
		CompileSnapshot(t.Context(), contexty.CompileRequest{History: history, Targets: []contexty.CompileTarget{target}})
	// Assert.
	checkFailure(t, err, target.Name, contexty.BudgetFinal, 3, 4)
	require.Len(t, observer.Tokens, 1)
	require.Equal(t, string(contexty.SegmentHistory), observer.Tokens[0].BlockID)
	require.Empty(t, observer.Evictions)
	require.Empty(t, observer.Compilations)
}

func TestFailureCallback(t *testing.T) {
	for _, cause := range []error{context.Canceled, fs.ErrPermission, errors.New("private-host"), contexty.ErrBudgetExceeded, &contexty.BudgetFailure{Target: "private-target", Channel: contexty.ManifestTargetOutput}} {
		// Arrange.
		target := contexty.CompileTarget{
			Name:     "private-target",
			Segments: []contexty.SegmentName{contexty.SegmentHistory},
			Budget:   failurePipe(3),
			Formatter: func(context.Context, []contexty.Message) ([]contexty.Message, error) {
				return nil, fmt.Errorf("private: %w", cause)
			},
		}
		// Act.
		result, err := contexty.NewEngine().
			CompileSnapshot(t.Context(), contexty.CompileRequest{History: failureMessages(), Targets: []contexty.CompileTarget{target}})
		// Assert.
		require.ErrorIs(t, err, cause)
		require.NotContains(t, err.Error(), "private")
		require.Equal(t, contexty.CompileResult{}, result)
	}
}

func TestFailureMixedProtection(t *testing.T) {
	// Arrange.
	history := fixtureProtectedHistory()
	pipe := contexty.NewBudgetPipeline(contexty.BudgetConfig{
		Budget:    contexty.EffectiveInputBudget(1),
		Retention: contexty.RetentionPolicy{MessageIDs: []string{history[0].ID}},
		Summarizer: summaryRequestFunc(func(context.Context, contexty.SummaryRequest) (contexty.Message, error) {
			t.Fatal("unexpected summary")
			return contexty.Message{}, nil
		}),
	}, &contexty.FixedEstimator{TokensPerMessage: 1}, contexty.WithRollingSummary(fixtureRollingPolicy(1)))
	// Act.
	_, err := pipe.Apply(t.Context(), history)
	// Assert.
	require.ErrorIs(t, err, contexty.ErrBudgetExceeded)
	checkFailure(t, err, "", contexty.BudgetRequired, 1, 3)
}

func TestFailureCombinedPending(t *testing.T) {
	// Arrange.
	var calls []int
	estimator := fixtureEvidenceEstimator{total: func(_ context.Context, ms []contexty.Message) (int, error) {
		calls = append(calls, len(ms))
		if len(ms) == 1 {
			return 0, fs.ErrPermission
		}
		return len(ms), nil
	}}
	pipe := contexty.NewBudgetPipeline(
		contexty.BudgetConfig{
			Budget:    contexty.EffectiveInputBudget(1),
			Retention: contexty.RetentionPolicy{MessageIDs: []string{"m0"}},
		},
		estimator,
	)
	req := contexty.CompileRequest{History: failureMessages()[:1], Pending: failureMessages()[1:2]}
	// Act.
	_, err := contexty.NewEngine(contexty.WithBudgetPipeline(pipe)).CompileSnapshot(t.Context(), req)
	// Assert.
	require.Equal(t, []int{2}, calls)
	require.ErrorIs(t, err, contexty.ErrBudgetExceeded)
	checkFailure(t, err, "", contexty.BudgetRequired, 1, 2)
}

func TestFailureFixedRetention(t *testing.T) {
	// Arrange.
	pipe := contexty.NewBudgetPipeline(
		contexty.BudgetConfig{
			Budget:    contexty.EffectiveInputBudget(0),
			Retention: contexty.RetentionPolicy{Roles: []contexty.Role{contexty.RoleSystem}},
		},
		&contexty.FixedEstimator{TokensPerMessage: 1},
	)
	req := contexty.CompileRequest{System: []contexty.Message{{ID: "m0", Role: contexty.RoleSystem}}}
	// Act.
	_, err := contexty.NewEngine(contexty.WithBudgetPipeline(pipe)).CompileSnapshot(t.Context(), req)
	// Assert.
	require.ErrorIs(t, err, contexty.ErrRetentionExceedsBudget)
	checkFailure(t, err, "", contexty.BudgetRequired, 0, 1)
}

func TestFailureTypedNil(t *testing.T) {
	// Arrange.
	var absent *contexty.BudgetFailure
	target := contexty.CompileTarget{
		Name:      "classifier",
		Segments:  []contexty.SegmentName{contexty.SegmentHistory},
		Formatter: func(context.Context, []contexty.Message) ([]contexty.Message, error) { return nil, absent },
	}
	// Act.
	_, err := contexty.NewEngine().
		CompileSnapshot(t.Context(), contexty.CompileRequest{History: failureMessages(), Targets: []contexty.CompileTarget{target}})
	// Assert.
	var failure *contexty.BudgetFailure
	require.ErrorAs(t, err, &failure)
	require.Nil(t, failure)
	require.NotPanics(t, func() { require.NotErrorIs(t, err, contexty.ErrBudgetExceeded) })
}

func TestFailurePurePending(t *testing.T) {
	for _, target := range []string{"", "classifier"} {
		// Arrange.
		pipe := contexty.NewBudgetPipeline(
			contexty.BudgetConfig{
				Budget:    contexty.EffectiveInputBudget(0),
				Retention: contexty.RetentionPolicy{Roles: []contexty.Role{contexty.RoleSystem}},
			},
			&contexty.FixedEstimator{TokensPerMessage: 1},
		)
		engine := contexty.NewEngine(contexty.WithBudgetPipeline(pipe))
		req := contexty.CompileRequest{Pending: failureMessages()[:1]}
		if target != "" {
			engine = contexty.NewEngine()
			req.Targets = []contexty.CompileTarget{
				{
					Name:               target,
					Segments:           []contexty.SegmentName{contexty.SegmentHistory},
					IncludeCurrentTurn: true,
					Budget:             pipe,
				},
			}
		}
		// Act.
		_, err := engine.CompileSnapshot(t.Context(), req)
		// Assert.
		require.ErrorIs(t, err, contexty.ErrPendingExceedsBudget)
		checkFailure(t, err, target, contexty.BudgetRequired, 0, 1)
	}
}

func TestFailureAllProtected(t *testing.T) {
	for _, mode := range []string{"system", "strict"} {
		t.Run(mode, func(t *testing.T) {
			// Arrange.
			var calls []int
			estimator := fixtureEvidenceEstimator{total: func(_ context.Context, ms []contexty.Message) (int, error) {
				calls = append(calls, len(ms))
				if len(ms) == 1 {
					return 0, fs.ErrPermission
				}
				return len(ms), nil
			}}
			cfg := contexty.BudgetConfig{Budget: contexty.EffectiveInputBudget(1)}
			req := contexty.CompileRequest{Pending: failureMessages()[1:2]}
			if mode == "system" {
				req.System = []contexty.Message{{ID: "s", Role: contexty.RoleSystem}}
			} else {
				req.History = failureMessages()[:1]
				cfg.Retention.MessageIDs = []string{"m0"}
				cfg.TruncateStrategy = contexty.NewStrictStrategy()
			}
			// Act.
			_, err := contexty.NewEngine(contexty.WithBudgetPipeline(contexty.NewBudgetPipeline(cfg, estimator))).
				CompileSnapshot(t.Context(), req)
			// Assert.
			require.Equal(t, []int{2}, calls)
			require.ErrorIs(t, err, contexty.ErrBudgetExceeded)
			checkFailure(t, err, "", contexty.BudgetRequired, 1, 2)
		})
	}
}
