package contexty

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestBudgetFailureOrigin(t *testing.T) {
	// Arrange.
	ctx := beginBudget(t.Context(), "same")
	other := beginBudget(ctx, "same")
	original := overflow(ctx, BudgetStrict, 0, -1, ErrBudgetExceeded)
	nestedErr := NewBudgetPipeline(
		BudgetConfig{Budget: EffectiveInputBudget(0), TruncateStrategy: NewStrictStrategy()},
		&FixedEstimator{TokensPerMessage: 1},
	)
	// Act.
	_, nested := nestedErr.Apply(ctx, []Message{TextMessage(RoleUser, "test")})
	// Assert.
	if !errors.Is(nested, ErrBudgetExceeded) || ownFailure(ctx, original) != original || !original.LimitKnown ||
		original.Limit != 0 ||
		original.RequiredKnown {
		t.Fatal("bad provenance or availability")
	}
	for _, err := range []error{nested, ErrBudgetExceeded, fmt.Errorf("host: %w", original), overflow(other, BudgetStrict, -1, 0, ErrBudgetExceeded), &BudgetFailure{Target: "same"}} {
		if ownFailure(ctx, err) != nil {
			t.Fatal("foreign failure")
		}
	}
}

func TestBudgetPendingCorrection(t *testing.T) {
	// Arrange.
	ctx := beginBudget(t.Context(), "classifier")
	cause := errors.New("private")
	estimator := pendingProbe{cause: cause}
	pending := []Message{TextMessage(RoleUser, "pending")}
	// Act.
	foreign := classifyCompileBudgetError(ctx, estimator, pending, 0, ErrBudgetExceeded)
	local := classifyCompileBudgetError(
		ctx,
		estimator,
		pending,
		0,
		overflow(ctx, BudgetStrict, 0, 1, ErrBudgetExceeded),
	)
	// Assert.
	if !errors.Is(foreign, ErrBudgetExceeded) || !errors.Is(local, cause) || ownFailure(ctx, local) != nil {
		t.Fatal("changed host cause")
	}
}

type pendingProbe struct{ cause error }

func (p pendingProbe) Estimate(context.Context, []Message) (int, error) { return 0, p.cause }
func (p pendingProbe) EstimatePerMessage(context.Context, []Message) ([]int, error) {
	return nil, p.cause
}
