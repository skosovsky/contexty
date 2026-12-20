package contexty

import "context"

// EvictionStrategy shrinks a message block to fit a token limit.
// BudgetPipeline supplies a per-call copy of mutable built-in estimators.
// Hosts control the lifetime and synchronization of custom counters and closures.
type EvictionStrategy interface {
	Apply(
		ctx context.Context,
		msgs []Message,
		originalTokens int,
		limit int,
		estimator TokenEstimator,
	) ([]Message, error)
}
