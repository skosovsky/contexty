package contexty

import (
	"context"
	"slices"
)

// Apply executes a budget plan once and returns its output and decision.
func (p *BudgetPipeline) Apply(ctx context.Context, messages []Message) (BudgetResult, error) {
	limit, err := p.cfg.Budget.Resolve()
	if err != nil {
		return BudgetResult{}, err
	}
	return p.ApplyWithLimit(ctx, messages, limit)
}

// ApplyWithLimit uses the actual remaining capacity after compile reservations.
func (p *BudgetPipeline) ApplyWithLimit(ctx context.Context, messages []Message, limit int) (BudgetResult, error) {
	return p.applyLimit(beginBudget(isolateInvocation(ctx), ""), messages, limit)
}

func (p *BudgetPipeline) applyLimit(ctx context.Context, messages []Message, limit int) (BudgetResult, error) {
	if err := p.validateBudgetInvocation(ctx, limit); err != nil {
		return BudgetResult{}, err
	}
	var err error
	ctx = ensureBudgetObservation(ctx, p.observer)
	if err = ctx.Err(); err != nil {
		return BudgetResult{}, err
	}
	cur, err := ownCompileMessages(messages)
	if err != nil {
		return BudgetResult{}, err
	}
	rounds, err := p.inspectBudgetRounds(cur)
	if err != nil {
		return BudgetResult{}, err
	}
	selected, err := p.selectRequired(ctx, cur, rounds)
	if err != nil {
		return BudgetResult{}, err
	}
	decision := BudgetDecision{HardLimit: limit, TriggerTokens: limit, TargetTokens: limit,
		BeforeTokens: 0, AfterTokens: 0, Required: nil, Summary: nil, Compacted: false, TargetReached: false}
	if p.cfg.Compaction != nil {
		decision.TriggerTokens = budgetPercent(limit, p.cfg.Compaction.TriggerPercent)
		decision.TargetTokens = budgetPercent(limit, p.cfg.Compaction.TargetPercent)
	}
	decision.BeforeTokens, err = p.observeBudgetMessages(ctx, cur)
	if err != nil {
		return BudgetResult{}, err
	}
	if err = ctx.Err(); err != nil {
		return BudgetResult{}, err
	}
	p.protectCompileBudgetSuffix(cur, selected, rounds)
	if err = validateUniqueMessageIDs(cur); err != nil {
		return BudgetResult{}, err
	}
	required, _ := splitRequired(cur, selected)
	explicit, requiredErr := p.explicitRequiredMessages(ctx, required)
	if requiredErr != nil {
		return BudgetResult{}, requiredErr
	}
	decision.Required, err = p.requiredRefs(ctx, explicit)
	if err != nil {
		return BudgetResult{}, err
	}
	if decision.BeforeTokens > decision.TriggerTokens {
		cur, err = p.executeOverflow(ctx, cur, selected, &decision)
		if err != nil {
			return BudgetResult{}, err
		}
	} else {
		decision.AfterTokens = decision.BeforeTokens
	}
	decision.TargetReached = decision.AfterTokens <= decision.TargetTokens
	if err = p.validateRequiredOutput(ctx, cur, decision.Required); err != nil {
		return BudgetResult{}, err
	}
	if err = ctx.Err(); err != nil {
		return BudgetResult{}, err
	}
	return BudgetResult{Messages: cur, Decision: decision.clone()}, nil
}

func (p *BudgetPipeline) observeBudgetMessages(ctx context.Context, messages []Message) (int, error) {
	cost, err := p.estimateBudgetMessages(ctx, messages)
	if err != nil {
		return 0, err
	}
	observeBudgetInput(ctx, cost)
	return cost, nil
}

func observeBudgetInput(ctx context.Context, tokens int) {
	if observer := observerFrom(ctx); observer != nil {
		blockID := budgetBlockIDFrom(ctx)
		if blockID == "" {
			blockID = string(EvictionReasonBudget)
		}
		observer.OnTokensEstimated(ctx, blockID, tokens)
	}
}

func (p *BudgetPipeline) executeOverflow(
	ctx context.Context,
	before []Message,
	selected []bool,
	decision *BudgetDecision,
) ([]Message, error) {
	required, evictable := splitRequired(before, selected)
	if err := p.optionalStrictOverflow(ctx, required, evictable, decision); err != nil {
		return nil, err
	}
	if out, handled, evictionErr := p.tryCompleteEviction(ctx, before, selected, required, decision); handled {
		return out, evictionErr
	}
	reserved := 0
	var err error
	if len(required) > 0 {
		reserved, err = p.estimateBudgetMessages(ctx, required)
		if err != nil {
			return nil, err
		}
	}
	if reserved > decision.HardLimit {
		return nil, p.requiredFailure(ctx, required, decision, reserved)
	}
	if len(evictable) == 0 {
		decision.AfterTokens = decision.BeforeTokens
		if decision.AfterTokens > decision.HardLimit {
			return nil, p.requiredFailure(ctx, required, decision, decision.AfterTokens)
		}
		return cloneMessageSlice(before), nil
	}
	maxTokens := decision.HardLimit - reserved
	targetTokens := max(0, decision.TargetTokens-reserved)
	var output []Message
	if p.cfg.Summarizer != nil {
		output, err = p.summarizeOptional(ctx, before, evictable, maxTokens, targetTokens, decision)
	} else {
		output, err = p.evictOptional(ctx, evictable, maxTokens)
	}
	if err != nil {
		return nil, err
	}
	out, err := mergeRequired(before, selected, output, decision.Compacted)
	if err != nil {
		return nil, err
	}
	if _, err = p.inspectBudgetRounds(out); err != nil {
		return nil, err
	}
	decision.AfterTokens, err = p.estimateBudgetMessages(ctx, out)
	if err != nil {
		return nil, err
	}
	if decision.AfterTokens > decision.HardLimit {
		return nil, overflow(ctx, BudgetRecomposed, decision.HardLimit, decision.AfterTokens, ErrBudgetExceeded)
	}
	return out, nil
}

func (p *BudgetPipeline) summarizeOptional(ctx context.Context, before, evictable []Message,
	maxTokens, targetTokens int, decision *BudgetDecision) ([]Message, error) {
	cost, err := p.estimateBudgetMessages(ctx, evictable)
	if err != nil {
		return nil, err
	}
	summaryBudget := SummaryBudget{MaxTokens: maxTokens, TargetTokens: targetTokens, Purpose: p.summaryPurpose()}
	decision.Summary = &summaryBudget
	ctx = context.WithValue(ctx, compactionExecutionKey{}, CompactionExecution{
		Summary:   summaryBudget,
		Retention: p.cfg.Retention.clone(),
		Policy:    cloneCompactionPolicy(p.cfg.Compaction),
		Required:  decision.Required,
	})
	output, _, err := p.summarize(ctx, evictable, cost, maxTokens, targetTokens)
	decision.Compacted = true
	if err != nil {
		return nil, err
	}
	if err = validateEvictableRounds(output); err != nil {
		return nil, err
	}
	if p.rolling != nil {
		if err = validateRollingSummaryIdentity(output[0], before); err != nil {
			return nil, err
		}
	}
	return output, nil
}

func (p *BudgetPipeline) evictOptional(ctx context.Context, messages []Message, limit int) ([]Message, error) {
	cost, err := p.estimateBudgetMessages(ctx, messages)
	if err != nil {
		return nil, err
	}
	if cost <= limit {
		return messages, nil
	}
	strategy := p.cfg.TruncateStrategy
	if strategy == nil {
		strategy = NewDropHeadStrategy(p.cfg.DropHead)
	}
	apply, external := strategyCall(strategy)
	output, err := apply(
		ctx,
		evictionCallbackInput(strategy, messages),
		cost,
		limit,
		freezeBuiltinEstimator(p.estimator),
	)
	if canceled := ctx.Err(); canceled != nil {
		return nil, canceled
	}
	if err != nil {
		switch strategy.(type) {
		case *strictStrategy, *dropTailStrategy:
			if decision, ok := directFailure(err); ok {
				return nil, overflow(ctx, decision.Stage, decision.Limit, decision.Required, decision.cause)
			}
		}
		return nil, err
	}
	if err = validateEvictableRounds(output); err != nil {
		return nil, err
	}
	result, err := ownCompileMessages(output)
	if err != nil {
		return nil, err
	}
	if external {
		recordStrategyResult(ctx, messages, result)
	}
	return result, ctx.Err()
}

// Attribute a protection only when it covers the measured set alone.
// All configured content references have already been resolved by selectRequired.
func (p *BudgetPipeline) requiredFailure(
	ctx context.Context,
	required []Message,
	decision *BudgetDecision,
	cost int,
) *BudgetFailure {
	retention := len(p.cfg.Retention.ContentRefs) > 0
	fixed, rolling, pending := false, false, false
	for _, msg := range required {
		isFixed := slices.Contains(p.fixedIDs, msg.ID)
		fixed = fixed || isFixed
		rolling = rolling || (!isFixed && p.rolling != nil)
		retention = retention || slices.Contains(p.cfg.Retention.MessageIDs, msg.ID) ||
			slices.Contains(p.cfg.Retention.Roles, msg.Role)
	}
	rounds, _ := p.inspectBudgetRounds(required)
	for _, round := range rounds {
		pending = pending || round.State == ToolRoundPending
	}
	f := overflow(ctx, BudgetRequired, decision.HardLimit, cost, ErrBudgetExceeded)
	switch {
	case retention && !rolling && !pending && len(required) == len(decision.Required):
		f.cause = ErrRetentionExceedsBudget
	case rolling && !fixed && !retention && !pending:
		f.cause = ErrRecentTailExceedsBudget
	case pending && !fixed && !rolling && !retention:
		f.cause = ErrPendingExceedsBudget
	case p.pendingCount > 0 && p.pendingCount == len(required):
		// Every pending ID is fixed. Equality proves that this measurement
		// covers exactly the pending set, even with inactive retention rules.
		f.cause = ErrPendingExceedsBudget
	}
	return f
}

func (p *BudgetPipeline) tryCompleteEviction(
	ctx context.Context,
	before []Message,
	selected []bool,
	required []Message,
	decision *BudgetDecision,
) ([]Message, bool, error) {
	if p.cfg.Summarizer != nil || len(required) == 0 || intrinsicAdditiveEstimator(p.estimator) {
		return nil, false, nil
	}
	out, handled, err := p.evictCompleteCandidate(ctx, before, selected, decision)
	if !handled || err != nil {
		return out, handled, err
	}
	if _, roundErr := p.inspectBudgetRounds(out); roundErr != nil {
		return nil, true, roundErr
	}
	decision.AfterTokens, err = p.estimateBudgetMessages(ctx, out)
	if err == nil && decision.AfterTokens > decision.HardLimit {
		return nil, true, overflow(ctx, BudgetRecomposed, decision.HardLimit, decision.AfterTokens, ErrBudgetExceeded)
	}
	return out, true, err
}

func (p *BudgetPipeline) validateBudgetInvocation(ctx context.Context, limit int) error {
	if err := p.validateBudgetPolicy(); err != nil {
		return err
	}
	hard, err := p.cfg.Budget.Resolve()
	if err != nil {
		return err
	}
	if limit < 0 || limit > hard {
		return ErrInvalidBudgetRequest
	}
	return p.validateCompactionContext(ctx)
}

func evictionCallbackInput(strategy EvictionStrategy, messages []Message) []Message {
	switch strategy.(type) {
	case *dropHeadStrategy, *dropTailStrategy, *dropStrategy, *strictStrategy:
		return messages
	default:
		return cloneMessageSlice(messages)
	}
}
