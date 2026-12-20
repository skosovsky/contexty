package contexty

import "context"

// BudgetStage identifies the block measured at the point of refusal.
type BudgetStage string

const (
	BudgetRequired   BudgetStage = "required"
	BudgetStrict     BudgetStage = "strict"
	BudgetTruncation BudgetStage = "truncation"
	BudgetSummary    BudgetStage = "summary"
	BudgetRecomposed BudgetStage = "recomposed"
	BudgetSelection  BudgetStage = "selection"
	BudgetFinal      BudgetStage = "final"
	BudgetTokens                 = "tokens"
)

// BudgetFailure describes a failed admission. Do not log Target or the unwrapped cause.
type BudgetFailure struct { //nolint:errname // BudgetFailure is the documented public diagnostic.
	Channel       ManifestOutputKind
	Target        string
	Stage         BudgetStage
	Unit          string
	Limit         int
	LimitKnown    bool
	Required      int
	RequiredKnown bool
	cause         error
	owner         *budgetAttempt
}

func (*BudgetFailure) Error() string { return "contexty: input budget exceeded" }
func (f *BudgetFailure) Unwrap() error {
	if f == nil {
		return nil
	}
	return f.cause
}

// Each compile channel and standalone pipeline invocation has its own identity.
// Never interpret a callback's error chain as a decision made by this invocation.
type budgetAttempt struct{ target string }
type budgetAttemptKey struct{}

func beginBudget(ctx context.Context, target string) context.Context {
	return context.WithValue(ctx, budgetAttemptKey{}, &budgetAttempt{target: target})
}

func ownFailure(ctx context.Context, err error) *BudgetFailure {
	owner, _ := ctx.Value(budgetAttemptKey{}).(*budgetAttempt)
	failure, ok := directFailure(err)
	if !ok || failure == nil || owner == nil || failure.owner != owner {
		return nil
	}
	return failure
}

// Negative readings are unavailable, never a measured zero.
func overflow(ctx context.Context, stage BudgetStage, limit, required int, cause error) *BudgetFailure {
	owner, _ := ctx.Value(budgetAttemptKey{}).(*budgetAttempt)
	f := &BudgetFailure{
		Channel:       ManifestMainOutput,
		Target:        "",
		Stage:         stage,
		Unit:          BudgetTokens,
		Limit:         max(0, limit),
		LimitKnown:    limit >= 0,
		Required:      max(0, required),
		RequiredKnown: required >= 0,
		cause:         cause,
		owner:         owner,
	}
	if owner != nil && owner.target != "" {
		f.Channel = ManifestTargetOutput
		f.Target = owner.target
	}
	return f
}

type compileRefusalError struct{ cause error }

func (compileRefusalError) Error() string   { return "contexty: compilation failed" }
func (r compileRefusalError) Unwrap() error { return r.cause }

func directFailure(err error) (*BudgetFailure, bool) {
	failure, ok := err.(*BudgetFailure) //nolint:errorlint // Wrappers and custom As methods cannot establish decision ownership.
	return failure, ok
}
