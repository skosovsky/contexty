package contexty

import "context"

// compileSession binds private stage dependencies. Bindings are copied when a
// target overrides them; operation-owned collectors are shared deliberately.
// The context bridge propagates bindings through contextual callbacks/helpers.
type compileSession struct {
	Context     context.Context
	Recorder    *transformRecorder
	Resources   *resourceCompileState
	Identity    compileIdentitySettings
	HasIdentity bool
}

type compileSessionKey struct{}

func newCompileSession(ctx context.Context) *compileSession {
	return &compileSession{
		Context:     ctx,
		Recorder:    nil,
		Resources:   nil,
		Identity:    compileIdentitySettings{policy: nil, requireDurable: false, turnID: "", targetName: ""},
		HasIdentity: false,
	}
}

func compileSessionFrom(ctx context.Context) *compileSession {
	if ctx == nil {
		return nil
	}
	session, _ := ctx.Value(compileSessionKey{}).(*compileSession)
	return session
}

func forkCompileSession(ctx context.Context) *compileSession {
	session := newCompileSession(ctx)
	if parent := compileSessionFrom(ctx); parent != nil {
		*session = *parent
		session.Context = ctx
	}
	return session
}

func (s *compileSession) bind() context.Context {
	s.Context = context.WithValue(s.Context, compileSessionKey{}, s)
	return s.Context
}

// A callback may use its context for a new public compile or standalone budget.
// Keep cancellation and host values, but never write into the caller's evidence.
func isolateInvocation(ctx context.Context) context.Context {
	if _, nested := ctx.Value(budgetAttemptKey{}).(*budgetAttempt); nested {
		ctx = context.WithValue(ctx, observeContextKey{}, budgetObserve{observer: nil, blockID: ""})
	}
	if compileSessionFrom(ctx) == nil {
		return ctx
	}
	ctx = context.WithValue(ctx, finalBudgetEvidenceKey{}, map[manifestChannelKey]int(nil))
	ctx = context.WithValue(ctx, compileSessionKey{}, (*compileSession)(nil))
	ctx = context.WithValue(ctx, compileTraceKey{}, (*compileTrace)(nil))
	ctx = context.WithValue(ctx, contentCaptureKey{}, (*contentCapture)(nil))
	return ctx
}

// Nested compilations own their options and recording profile even when the
// parent supplies the context through an intermediate helper.
func compileInvocation(ctx context.Context) context.Context {
	if _, nested := ctx.Value(budgetAttemptKey{}).(*budgetAttempt); !nested {
		return ctx
	}
	ctx = isolateInvocation(ctx)
	ctx = context.WithValue(ctx, compileResolveVarsKey{}, map[string]string(nil))
	ctx = context.WithValue(ctx, recordingComponentsKey{}, []RecordingComponent(nil))
	return context.WithValue(
		ctx,
		recordingStageComponentKey{},
		recordingStageComponent{stage: "", descriptor: Descriptor{ID: "", Revision: ""}},
	)
}
