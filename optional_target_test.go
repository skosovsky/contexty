package contexty_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skosovsky/contexty"
)

func optionalClassifier(limit int) contexty.CompileTarget {
	return contexty.CompileTarget{
		Name:             "classifier",
		Segments:         []contexty.SegmentName{contexty.SegmentHistory},
		Budget:           failurePipe(limit),
		OnBudgetOverflow: contexty.Omit,
	}
}

func TestOptionalAdmission(t *testing.T) {
	// Arrange.
	calls := 0
	engine := contexty.NewEngine(
		contexty.WithDeferredBlocks(
			contexty.DeferredBlock{
				Name:    "shared",
				Resolve: func(context.Context) (contexty.DeferredResult, error) { calls++; return contexty.DeferredResult{}, nil },
			},
		),
	)
	req := contexty.CompileRequest{
		History: failureMessages(),
		Targets: []contexty.CompileTarget{{Name: "later", Segments: []contexty.SegmentName{contexty.SegmentHistory}}},
	}
	base, err := engine.CompileSnapshot(t.Context(), req)
	require.NoError(t, err)
	req.Targets = append([]contexty.CompileTarget{optionalClassifier(2)}, req.Targets...)
	calls = 0
	// Act.
	got, err := engine.CompileSnapshot(t.Context(), req)
	// Assert.
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	require.Equal(t, base.Payload, got.Payload)
	require.Equal(t, base.Projections["later"].Messages, got.Projections["later"].Messages)
	require.NotContains(t, got.Projections, "classifier")
	require.Equal(
		t,
		map[string]contexty.TargetOmission{"classifier": {Stage: contexty.BudgetStrict, Limit: 2, Required: 3}},
		got.TargetOmissions,
	)
	want, err := base.DerivePersistenceState(contexty.DefaultJSONSerializer(), contexty.Descriptor{})
	require.NoError(t, err)
	state, err := got.DerivePersistenceState(contexty.DefaultJSONSerializer(), contexty.Descriptor{})
	require.NoError(t, err)
	require.Equal(t, want, state)
	req.Targets[0] = optionalClassifier(3)
	fit, err := engine.CompileSnapshot(t.Context(), req)
	require.NoError(t, err)
	require.Empty(t, fit.TargetOmissions)
	require.Len(t, fit.Projections, 2)
}

func TestOptionalAtomic(t *testing.T) {
	for _, mode := range []string{"strict", "unknown", "view", "missing", "main", "later", "denied", "cancel", "round", "wrapped", "joined", "repeated"} {
		t.Run(mode, func(t *testing.T) {
			// Arrange.
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			req := contexty.CompileRequest{
				History: failureMessages(),
				Targets: []contexty.CompileTarget{optionalClassifier(2)},
			}
			target := &req.Targets[0]
			var opts []contexty.EngineOption
			expected := contexty.ErrBudgetExceeded
			switch mode {
			case "strict":
				target.OnBudgetOverflow = ""
			case "unknown":
				target.OnBudgetOverflow = "other"
				expected = contexty.ErrConflictingCompileTargetFields
			case "view":
				target.View = "history"
				expected = nil
			case "missing":
				target.Budget = nil
				expected = contexty.ErrConflictingCompileTargetFields
			case "main":
				opts = append(opts, contexty.WithBudgetPipeline(failurePipe(1)))
			case "later":
				req.Targets = append(
					req.Targets,
					contexty.CompileTarget{Name: "later", Segments: target.Segments, Budget: failurePipe(1)},
				)
			case "denied", "cancel":
				expected = errors.New("denied")
				if mode == "cancel" {
					expected = context.Canceled
				}
				opts = append(opts, optionalGate(mode, cancel, expected))
			case "round":
				target.Budget = failurePipe(3)
				target.Formatter = func(_ context.Context, ms []contexty.Message) ([]contexty.Message, error) {
					ms[0].Role = contexty.RoleTool
					ms[0].Parts = []contexty.ContentPart{
						contexty.ToolResultPart{ToolCallID: "missing", Payload: contexty.TextPayload("orphan")},
					}
					return append(ms, fixtureRollingText("extra", "extra")), nil
				}
				expected = contexty.ErrInvalidToolRound
			default:
				_, prior := failurePipe(2).Apply(ctx, req.History)
				require.Error(t, prior)
				callback := prior
				if mode == "wrapped" {
					callback = fmt.Errorf("host: %w", expected)
				}
				if mode == "joined" {
					callback = errors.Join(prior, context.Canceled)
				}
				target.Budget = contexty.NewBudgetPipeline(
					contexty.BudgetConfig{Budget: contexty.EffectiveInputBudget(2)},
					fixtureEvidenceEstimator{
						total: func(context.Context, []contexty.Message) (int, error) { return 0, callback },
					},
				)
			}
			// Act.
			got, err := contexty.NewEngine(opts...).CompileSnapshot(ctx, req)
			// Assert.
			require.Error(t, err)
			if expected != nil {
				require.ErrorIs(t, err, expected)
			}
			require.Zero(t, got)
		})
	}
}

func TestOptionalReplay(t *testing.T) {
	// Arrange.
	target := optionalClassifier(2)
	target.Name = "main"
	engine := fixtureEngine(
		contexty.WithTraceProfile(fixtureTraceProfile()),
		contexty.WithCompileRecording(fixtureRecordProfile(target.Name)),
		contexty.WithCompileContentCapture(
			contexty.Descriptor{ID: "privacy", Revision: "pinned"},
			fixtureContentPolicy(fixtureAllowContent),
		),
		contexty.WithBudgetPipeline(failurePipe(3)),
	)
	req := contexty.CompileRequest{
		CompilationID: "omitted",
		History:       failureMessages(),
		Targets:       []contexty.CompileTarget{target},
	}
	got, err := engine.CompileSnapshot(t.Context(), req)
	require.NoError(t, err)
	req.Targets[0].Segments[0] = contexty.SegmentTools
	require.Equal(t, contexty.SegmentHistory, got.Source.Targets[0].Segments[0])
	delete(got.TargetOmissions, "main")
	delete(got.Manifest.TargetOmissions, "main")
	accepted, err := got.Record.Accept("approved")
	require.NoError(t, err)
	expected, err := contexty.ReplayExpectationFor(accepted.Manifest)
	require.NoError(t, err)
	// Act.
	wire, err := contexty.EncodeSavedRecord(accepted)
	require.NoError(t, err)
	restored, err := contexty.DecodeSavedRecord(wire)
	require.NoError(t, err)
	replay, err := contexty.Replay(t.Context(), restored, expected, contexty.DefaultJSONSerializer())
	// Assert.
	require.NoError(t, err)
	require.Len(t, replay.Outputs, 1)
	require.Equal(t, contexty.ManifestMainOutput, replay.Outputs[0].Kind)
	require.Len(t, replay.Manifest.Budgets, 2)
	require.Equal(
		t,
		contexty.TargetOmission{Stage: contexty.BudgetStrict, Limit: 2, Required: 3},
		replay.TargetOmissions["main"],
	)
	require.Empty(t, restored.Omitted)
	delete(expected.TargetOmissions, "main")
	_, err = contexty.Replay(t.Context(), restored, expected, contexty.DefaultJSONSerializer())
	require.ErrorIs(t, err, contexty.ErrReplayMismatch)
	for _, mutate := range []func(*contexty.CompileManifest){
		func(m *contexty.CompileManifest) { m.Revision = 0 },
		func(m *contexty.CompileManifest) { m.Revision++ },
		func(m *contexty.CompileManifest) { m.CompileConfiguration.Outputs[1].OnBudgetOverflow = "" },
		func(m *contexty.CompileManifest) {
			m.TargetOmissions["main"] = contexty.TargetOmission{Stage: contexty.BudgetFinal, Limit: 2, Required: 4}
		},
		func(m *contexty.CompileManifest) { delete(m.TargetOmissions, "main") },
		func(m *contexty.CompileManifest) {
			o := m.Outputs[0]
			o.Kind = contexty.ManifestTargetOutput
			m.Outputs = append(m.Outputs, o)
		},
	} {
		m, cloneErr := restored.Manifest.Clone()
		require.NoError(t, cloneErr)
		mutate(&m)
		raw, jsonErr := json.Marshal(m)
		require.NoError(t, jsonErr)
		_, decodeErr := contexty.DecodeManifest(raw)
		require.Error(t, decodeErr)
	}
}

func TestOptionalFinalCapture(t *testing.T) {
	// Arrange.
	profile := fixtureCompactionFixture(t).Profile
	profile.Summarizer = fixtureTraceProfile().Stages["summarize"]
	reporter, err := contexty.NewEstimateReporter(
		contexty.CharTokenEstimator{},
		fixtureEstimateProfile(),
		contexty.DefaultJSONSerializer(),
	)
	require.NoError(t, err)
	calls := 0
	target := optionalClassifier(3)
	target.Budget = contexty.NewBudgetPipeline(
		contexty.BudgetConfig{
			Budget: contexty.EffectiveInputBudget(3),
			Summarizer: stubSummarizer(func(context.Context, contexty.SummaryRequest) (contexty.Message, error) {
				calls++
				return fixtureRollingText("private-summary", "ok"), nil
			}),
		},
		reporter,
		contexty.WithCompactionCapture(profile),
	)
	target.Formatter = func(_ context.Context, ms []contexty.Message) ([]contexty.Message, error) {
		ms[0] = fixtureRollingText(ms[0].ID, "unique-private-marker-long")
		return ms, nil
	}
	recording := fixtureBindings(
		fixtureRecordProfile(target.Name),
		fixtureBinding(contexty.RecordingTargetFormatter, target.Name, "", 0),
	)
	engine := fixtureEngine(
		contexty.WithTraceProfile(fixtureTraceProfile()),
		contexty.WithCompileRecording(recording),
		contexty.WithCompileContentCapture(profile.Privacy, fixtureContentPolicy(fixtureAllowContent)),
	)
	// Act.
	got, err := engine.CompileSnapshot(
		t.Context(),
		contexty.CompileRequest{
			CompilationID: "late",
			History:       failureMessages(),
			Targets:       []contexty.CompileTarget{target},
		},
	)
	// Assert.
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	require.Equal(t, contexty.BudgetFinal, got.TargetOmissions[target.Name].Stage)
	require.Empty(t, got.Compactions)
	require.Empty(t, got.Manifest.Compactions)
	require.Empty(t, got.Estimates)
	require.Empty(t, got.BudgetDecisions)
	require.Empty(t, got.Record.Omitted)
	accepted, err := got.Record.Accept("yes")
	require.NoError(t, err)
	wire, err := contexty.EncodeSavedRecord(accepted)
	require.NoError(t, err)
	require.NotContains(t, string(wire), "private-summary")
	require.NotContains(t, string(wire), "unique-private-marker")
	require.Len(t, got.Manifest.Outputs, 1)
}

func TestOptionalSharedDenial(t *testing.T) {
	// Arrange.
	target := optionalClassifier(3)
	target.Budget = contexty.NewBudgetPipeline(
		contexty.BudgetConfig{Budget: contexty.EffectiveInputBudget(30)},
		contexty.CharTokenEstimator{},
	)
	inTarget := false
	target.Formatter = func(_ context.Context, ms []contexty.Message) ([]contexty.Message, error) {
		inTarget = true
		ms[2] = fixtureRollingText("m2", strings.Repeat("discard", 50))
		return ms, nil
	}
	recording := fixtureBindings(
		fixtureRecordProfile(target.Name),
		fixtureBinding(contexty.RecordingTargetFormatter, target.Name, "", 0),
	)
	policy := fixtureContentPolicy(func(_ context.Context, c contexty.CaptureCandidate) (bool, error) {
		return !inTarget || c.Purpose != contexty.CaptureTransform ||
			(c.Content.Ref.ID != "m0" && c.Content.Ref.ID != "m2"), nil
	})
	engine := fixtureEngine(
		contexty.WithTraceProfile(fixtureTraceProfile()),
		contexty.WithCompileRecording(recording),
		contexty.WithCompileContentCapture(contexty.Descriptor{ID: "privacy", Revision: "pinned"}, policy),
	)
	// Act.
	got, err := engine.CompileSnapshot(
		t.Context(),
		contexty.CompileRequest{
			CompilationID: "deny",
			History:       failureMessages(),
			Targets:       []contexty.CompileTarget{target},
		},
	)
	// Assert.
	require.NoError(t, err)
	require.Len(t, got.Record.Omitted, 1)
	require.Equal(t, "m0", got.Record.Omitted[0].ID)
	for _, item := range got.Record.Content {
		require.NotEqual(t, "m0", item.Ref.ID)
	}
	_, err = got.Record.Accept("denied")
	require.Error(t, err)
}

func TestOptionalSignature(t *testing.T) {
	// Arrange. Only this branch loses the required prefix.
	ms, codec, profile := acceptanceOpaqueFixture(t)
	engine := acceptanceOpaqueEngine(codec, profile, contexty.OpaqueFailClosed)
	req := contexty.CompileRequest{
		CompilationID: "signature", System: ms[:1],
		History: ms[1:],
		Targets: []contexty.CompileTarget{optionalClassifier(2)},
	}
	req.Targets[0].Budget = contexty.NewBudgetPipeline(
		contexty.BudgetConfig{Budget: contexty.EffectiveInputBudget(2), TruncateStrategy: contexty.NewStrictStrategy()},
		acceptanceOpaqueCounter{},
	)
	// Act.
	got, err := engine.CompileSnapshot(t.Context(), req)
	// Assert.
	require.ErrorIs(t, err, contexty.ErrOpaqueStateInvalidated)
	require.Zero(t, got)
}

func optionalGate(mode string, cancel context.CancelFunc, expected error) contexty.EngineOption {
	return contexty.WithOutputPolicy(
		contexty.OutputPolicy{
			Identity: contexty.Descriptor{ID: "policy", Revision: "1"},
			Project: func(_ context.Context, in contexty.OutputPolicyInput) (contexty.AbstractPayload, error) {
				if in.Kind == contexty.ManifestTargetOutput {
					if mode == "cancel" {
						cancel()
						return in.Payload, nil
					}
					return contexty.AbstractPayload{}, expected
				}
				return in.Payload, nil
			},
		},
	)
}

func TestOptionalReplayBlob(t *testing.T) {
	// Arrange.
	store, blob, record, expected := replayBlobRequest(t, []contexty.CompileTarget{optionalClassifier(2)})
	// Act.
	refused, err := contexty.Replay(
		t.Context(),
		record,
		expected,
		contexty.DefaultJSONSerializer(),
		contexty.WithReplayBlobAvailability(blob.ScopeRef, store),
	)
	// Assert.
	require.ErrorIs(t, err, contexty.ErrBlobDenied)
	require.Zero(t, refused)
	replay, err := contexty.Replay(
		t.Context(),
		record,
		expected,
		contexty.DefaultJSONSerializer(),
		contexty.WithReplayBlobAvailability("fresh-replay", store),
	)
	require.NoError(t, err)
	require.Len(t, replay.TargetOmissions, 1)
	require.Equal(t, 2, store.checks)
	require.Zero(t, store.gets)
}

func TestOptionalRecordedSuccess(t *testing.T) {
	// Arrange.
	engine := fixtureEngine(
		contexty.WithTraceProfile(fixtureTraceProfile()),
		contexty.WithCompileRecording(fixtureRecordProfile("classifier")),
		contexty.WithCompileContentCapture(
			contexty.Descriptor{ID: "privacy", Revision: "pinned"},
			fixtureContentPolicy(fixtureAllowContent),
		),
	)
	req := contexty.CompileRequest{
		History:       failureMessages(),
		CompilationID: "fits",
		Targets:       []contexty.CompileTarget{optionalClassifier(3)},
	}
	// Act.
	result, err := engine.CompileSnapshot(t.Context(), req)
	// Assert.
	require.NoError(t, err)
	require.Empty(t, result.TargetOmissions)
	require.Len(t, result.Manifest.Outputs, 2)
	require.Equal(t, 3, result.Manifest.Budgets[0].EstimatedTokens)
	require.NotNil(t, result.Manifest.Budgets[0].Decision)
	record, err := result.Record.Accept("host")
	require.NoError(t, err)
	expected, err := contexty.ReplayExpectationFor(record.Manifest)
	require.NoError(t, err)
	expected.CompileConfiguration.Outputs[1].OnBudgetOverflow = ""
	_, err = contexty.Replay(t.Context(), record, expected, contexty.DefaultJSONSerializer())
	require.ErrorIs(t, err, contexty.ErrReplayMismatch)
}

type optionalWrapped struct{ *contexty.FixedEstimator }

func TestOptionalMixed(t *testing.T) {
	for _, mode := range []string{"system", "pending", "retention", "required"} {
		for _, wrapped := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/%t", mode, wrapped), func(t *testing.T) {
				// Arrange.
				ms := failureMessages()
				target := optionalClassifier(2)
				cfg := contexty.BudgetConfig{
					Budget:           contexty.EffectiveInputBudget(2),
					TruncateStrategy: contexty.NewStrictStrategy(),
				}
				fixed := &contexty.FixedEstimator{TokensPerMessage: 1}
				var estimator contexty.TokenEstimator = fixed
				if wrapped {
					estimator = optionalWrapped{fixed}
				}
				req := contexty.CompileRequest{History: ms[:2]}
				switch mode {
				case "system":
					req.System = ms[2:]
					target.Segments = append(target.Segments, contexty.SegmentSystem)
				case "pending":
					req.Pending = ms[2:]
					target.IncludeCurrentTurn = true
				case "retention":
					req.History = ms
					cfg.Retention.MessageIDs = []string{"m0"}
				case "required":
					req.System = ms
					req.History = []contexty.Message{fixtureRollingText("tail", "tail")}
					target.Segments = append(target.Segments, contexty.SegmentSystem)
				}
				target.Budget = contexty.NewBudgetPipeline(cfg, estimator)
				req.Targets = []contexty.CompileTarget{target}
				// Act.
				got, err := contexty.NewEngine().CompileSnapshot(t.Context(), req)
				// Assert.
				if mode == "required" {
					require.Zero(t, got)
					var failure *contexty.BudgetFailure
					require.ErrorAs(t, err, &failure)
					require.Equal(t, contexty.BudgetRequired, failure.Stage)
					return
				}
				require.NoError(t, err)
				require.Equal(
					t,
					contexty.TargetOmission{Stage: contexty.BudgetStrict, Limit: 2, Required: 3},
					got.TargetOmissions[target.Name],
				)
			})
		}
	}
}

type optionalStore struct {
	contexty.ConversationStateStore

	reads int
}

func (s *optionalStore) LoadState(context.Context, string) (contexty.ConversationState, error) {
	s.reads++
	return contexty.ConversationState{}, errors.New("unexpected read")
}
func TestOptionalPreflight(t *testing.T) {
	for _, policy := range []contexty.BudgetOverflowPolicy{contexty.Omit, "bad"} {
		// Arrange.
		store := new(optionalStore)
		engine := contexty.NewEngine(contexty.WithConversationID("local"), contexty.WithStateStore(store))
		// Act.
		got, err := engine.Compile(
			t.Context(),
			contexty.CompileRequest{Targets: []contexty.CompileTarget{{Name: "target", OnBudgetOverflow: policy}}},
		)
		// Assert.
		require.ErrorIs(t, err, contexty.ErrConflictingCompileTargetFields)
		require.Zero(t, store.reads)
		require.Zero(t, got)
	}
}

func TestOptionalNested(t *testing.T) {
	// Arrange.
	target := optionalClassifier(3)
	target.Formatter = func(ctx context.Context, ms []contexty.Message) ([]contexty.Message, error) {
		_, err := failurePipe(1).Apply(ctx, ms[:1])
		return ms, err
	}
	// Act.
	got, err := contexty.NewEngine().
		CompileSnapshot(t.Context(), contexty.CompileRequest{History: failureMessages(), Targets: []contexty.CompileTarget{target}})
	// Assert.
	require.NoError(t, err)
	require.Len(t, got.BudgetDecisions, 1)
	require.Equal(t, 3, got.BudgetDecisions[0].Decision.HardLimit)
}

func TestOptionalForeignContent(t *testing.T) {
	// Arrange.
	engine := fixtureEngine(
		contexty.WithTraceProfile(fixtureTraceProfile()),
		contexty.WithCompileRecording(fixtureRecordProfile("classifier")),
		contexty.WithCompileContentCapture(
			contexty.Descriptor{ID: "privacy", Revision: "pinned"},
			fixtureContentPolicy(fixtureAllowContent),
		),
	)
	run := func(limit int) contexty.SavedCompileRecord {
		got, err := engine.CompileSnapshot(
			t.Context(),
			contexty.CompileRequest{
				CompilationID: "test",
				History:       failureMessages(),
				Targets:       []contexty.CompileTarget{optionalClassifier(limit)},
			},
		)
		require.NoError(t, err)
		accepted, err := got.Record.Accept("yes")
		require.NoError(t, err)
		return accepted
	}
	fit, skip := run(3), run(2)
	for _, content := range fit.Content {
		if content.Kind == contexty.SavedText {
			skip.Content = append(skip.Content, content)
		}
	}
	// Act.
	_, err := contexty.EncodeSavedRecord(skip)
	// Assert.
	require.ErrorIs(t, err, contexty.ErrReplayContentMismatch)
}

func TestOptionalParallelViews(t *testing.T) {
	// Arrange.
	engine := contexty.NewEngine(
		contexty.WithNamedView(
			"aux",
			contexty.ViewConfiguration{SourceSegment: contexty.SegmentHistory, Budget: failurePipe(5)},
		),
	)
	target := optionalClassifier(3)
	target.Formatter = func(ctx context.Context, ms []contexty.Message) ([]contexty.Message, error) {
		var group sync.WaitGroup
		failures := make([]error, 2)
		for i := range failures {
			group.Go(func() {
				snap := contexty.EmptySnapshot().WithSegment(contexty.SegmentHistory, failureMessages())
				_, failures[i] = engine.RenderView(ctx, snap, "aux")
			})
		}
		group.Wait()
		return ms, errors.Join(failures...)
	}
	// Act.
	got, err := engine.CompileSnapshot(
		t.Context(),
		contexty.CompileRequest{History: failureMessages(), Targets: []contexty.CompileTarget{target}},
	)
	// Assert.
	require.NoError(t, err)
	require.Len(t, got.Projections, 1)
	require.Len(t, got.BudgetDecisions, 1)
	require.Equal(t, 3, got.BudgetDecisions[0].Decision.HardLimit)
}

func TestOptionalViewNestedParallel(t *testing.T) {
	// Arrange.
	target := optionalClassifier(3)
	engine := contexty.NewEngine(contexty.WithNamedView("nested", contexty.ViewConfiguration{
		Formatter: func(ctx context.Context, msgs []contexty.Message) ([]contexty.Message, error) {
			var group sync.WaitGroup
			errs := make([]error, 2)
			for i := range errs {
				group.Go(func() { _, errs[i] = failurePipe(3).Apply(ctx, msgs) })
			}
			group.Wait()
			return msgs, errors.Join(errs...)
		},
	}))
	target.Formatter = func(ctx context.Context, msgs []contexty.Message) ([]contexty.Message, error) {
		_, err := engine.RenderView(ctx, contexty.EmptySnapshot().WithSegment(contexty.SegmentHistory, msgs), "nested")
		return msgs, err
	}
	// Act.
	result, err := engine.CompileSnapshot(
		t.Context(),
		contexty.CompileRequest{History: failureMessages(), Targets: []contexty.CompileTarget{target}},
	)
	// Assert.
	if err != nil || len(result.BudgetDecisions) != 1 {
		t.Fatalf("result %v %v", err, result.BudgetDecisions)
	}
}

type optionalObserver struct {
	contexty.NoopObserver

	counts []int
}

func (o *optionalObserver) OnTokensEstimated(_ context.Context, _ string, count int) {
	o.counts = append(o.counts, count)
}

func TestOptionalViewObservers(t *testing.T) {
	// Arrange.
	outer, inner := new(optionalObserver), new(optionalObserver)
	aux := contexty.NewBudgetPipeline(
		contexty.BudgetConfig{Budget: contexty.EffectiveInputBudget(10)},
		&contexty.FixedEstimator{TokensPerMessage: 1},
		contexty.WithBudgetObserver(inner),
	)
	target := optionalClassifier(2)
	target.Budget = contexty.NewBudgetPipeline(
		contexty.BudgetConfig{Budget: contexty.EffectiveInputBudget(2), TruncateStrategy: contexty.NewStrictStrategy()},
		fixtureEvidenceEstimator{
			total: func(ctx context.Context, ms []contexty.Message) (int, error) {
				_, err := aux.Apply(ctx, ms[:1])
				return len(ms), err
			},
		},
		contexty.WithBudgetObserver(outer),
	)
	// Act.
	result, err := contexty.NewEngine().
		CompileSnapshot(t.Context(), contexty.CompileRequest{History: failureMessages(), Targets: []contexty.CompileTarget{target}})
	// Assert.
	if err != nil || len(result.TargetOmissions) != 1 {
		t.Fatalf("err=%v", err)
	}
	require.Equal(t, []int{3}, outer.counts)
	require.Equal(t, []int{1, 1}, inner.counts)
}

func TestOptionalChild(t *testing.T) {
	// Arrange.
	var vars map[string]string
	var format contexty.Descriptor
	target := optionalClassifier(3)
	target.Budget = contexty.NewBudgetPipeline(
		contexty.BudgetConfig{Budget: contexty.EffectiveInputBudget(30)},
		contexty.CharTokenEstimator{},
	)
	child := contexty.NewEngine(
		contexty.WithTraceProfile(fixtureTraceProfile()),
		contexty.WithDeferredBlocks(
			contexty.DeferredBlock{Name: "local", Resolve: func(ctx context.Context) (contexty.DeferredResult, error) {
				vars = contexty.CompileResolveVarFromContext(ctx)
				return contexty.DeferredResult{}, nil
			}},
		),
		contexty.WithSegmentFormatter(
			contexty.SegmentHistory,
			func(_ context.Context, ms []contexty.Message) ([]contexty.Message, error) { return ms, nil },
		),
	)
	run := func(ctx context.Context) error {
		result, err := child.CompileSnapshot(
			ctx,
			contexty.CompileRequest{CompilationID: "inner", History: failureMessages()},
		)
		if err != nil {
			return err
		}
		for _, r := range result.Lineage.Records {
			if r.Stage == "format" {
				format = r.Transform
			}
		}
		return nil
	}
	if err := run(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := format
	if want != fixtureTraceProfile().Stages["format"] || len(vars) > 0 {
		t.Fatalf("control %v %v", format, vars)
	}
	target.Formatter = func(ctx context.Context, ms []contexty.Message) ([]contexty.Message, error) {
		if err := run(ctx); err != nil {
			return nil, err
		}
		ms[0] = fixtureRollingText("m0", string(make([]byte, 350)))
		return ms, nil
	}
	parent := fixtureEngine(contexty.WithTraceProfile(fixtureTraceProfile()), contexty.WithCompileRecording(
		fixtureBindings(
			fixtureRecordProfile(target.Name),
			fixtureBinding(contexty.RecordingTargetFormatter, target.Name, "", 0),
		),
	))
	// Act.
	got, err := parent.CompileSnapshot(
		t.Context(),
		contexty.CompileRequest{
			CompilationID: "outer",
			History:       failureMessages(),
			Targets:       []contexty.CompileTarget{target},
			Options:       []contexty.CompileOption{contexty.WithResolveVar("locale", "outer")},
		},
	)
	// Assert.
	if err != nil || len(got.TargetOmissions) != 1 {
		t.Fatalf("parent error=%v outcome=%v", err, got.TargetOmissions)
	}
	if format != want {
		t.Errorf("child format=%v want=%v", format, want)
	}
	if len(vars) > 0 {
		t.Errorf("child variables=%v want empty", vars)
	}
}

func TestOptionalStrategy(t *testing.T) {
	// Arrange.
	target := optionalClassifier(3)
	engine := contexty.NewEngine(
		contexty.WithOutputPolicy(
			contexty.OutputPolicy{
				Identity: contexty.Descriptor{ID: "policy", Revision: "1"},
				Project: func(ctx context.Context, in contexty.OutputPolicyInput) (contexty.AbstractPayload, error) {
					if in.Kind == contexty.ManifestTargetOutput {
						_, err := contexty.NewDropStrategy().
							Apply(ctx, []contexty.Message{fixtureRollingText("aux", "aux")}, 1, 0, &contexty.FixedEstimator{TokensPerMessage: 1})
						return in.Payload, err
					}
					return in.Payload, nil
				},
			},
		),
	)
	// Act.
	got, err := engine.CompileSnapshot(
		t.Context(),
		contexty.CompileRequest{History: failureMessages(), Targets: []contexty.CompileTarget{target}},
	)
	// Assert.
	if err != nil || len(got.Projections) != 1 {
		t.Fatalf("error=%v", err)
	}
	if tr, ok := got.Projections["classifier"].Transformations["aux"]; ok {
		t.Errorf("unrelated transformation %v", tr)
	}
}

func TestOptionalWrappedEviction(t *testing.T) {
	for _, all := range []bool{true, false} {
		// Arrange.
		strategy := contexty.NewDropHeadStrategy(contexty.DropHeadConfig{})
		expected := contexty.ActionTruncated
		removed := 2
		if all {
			strategy = contexty.NewDropStrategy()
			expected = contexty.ActionEvicted
			removed = 3
		}
		observer := new(contexty.RecordingObserver)
		pipe := contexty.NewBudgetPipeline(
			contexty.BudgetConfig{
				Budget:           contexty.EffectiveInputBudget(1),
				TruncateStrategy: struct{ contexty.EvictionStrategy }{strategy},
			},
			&contexty.FixedEstimator{TokensPerMessage: 1},
			contexty.WithBudgetObserver(observer),
		)
		engine := fixtureEngine(contexty.WithBudgetPipeline(pipe))
		// Act.
		result, err := engine.CompileSnapshot(t.Context(), contexty.CompileRequest{History: failureMessages()})
		// Assert.
		require.NoError(t, err)
		require.Equal(t, expected, result.Transformations["m0"].Final().Action)
		require.Equal(t, []string{"m0", "m1", "m2"}[:removed], observer.EvictionNodeIDs())
		require.Equal(t, result.Payload.History, fixturePersistenceSegment(t, result, contexty.SegmentHistory))
	}
}

func TestOptionalUnidentified(t *testing.T) {
	// Arrange.
	observer := new(contexty.RecordingObserver)
	strategy := struct{ contexty.EvictionStrategy }{contexty.NewDropHeadStrategy(contexty.DropHeadConfig{})}
	pipe := contexty.NewBudgetPipeline(
		contexty.BudgetConfig{Budget: contexty.EffectiveInputBudget(1), TruncateStrategy: strategy},
		&contexty.FixedEstimator{TokensPerMessage: 1},
		contexty.WithBudgetObserver(observer),
	)
	ms := []contexty.Message{
		contexty.TextMessage(contexty.RoleUser, "old"),
		contexty.TextMessage(contexty.RoleUser, "kept"),
	}
	// Act.
	result, err := pipe.Apply(t.Context(), ms)
	// Assert.
	require.NoError(t, err)
	require.Len(t, result.Messages, 1)
	require.Len(t, observer.Evictions, 1)
}
