package contexty

import (
	"context"
	"maps"
	"slices"
)

// BudgetOverflowPolicy defaults to atomic failure for the entire request.
type BudgetOverflowPolicy string

// Omit allows a named target to decline its own strict or final admission.
const Omit BudgetOverflowPolicy = "omit"

// TargetOmission describes a measured target refusal in tokens.
type TargetOmission struct {
	Stage    BudgetStage `json:"stage"`
	Limit    int         `json:"limit"`
	Required int         `json:"required"`
}

func (o TargetOmission) valid(limit int) bool {
	return (o.Stage == BudgetStrict || o.Stage == BudgetFinal) && o.Limit == limit && limit >= 0 && o.Required > limit
}

func (target CompileTarget) omission(f *BudgetFailure) (TargetOmission, bool) {
	if target.OnBudgetOverflow != Omit || f == nil || !f.LimitKnown || !f.RequiredKnown || f.Unit != BudgetTokens ||
		f.Channel != ManifestTargetOutput || f.Target != target.Name {
		return TargetOmission{}, false
	}
	limit, err := target.Budget.cfg.Budget.Resolve()
	reason := TargetOmission{Stage: f.Stage, Limit: f.Limit, Required: f.Required}
	return reason, err == nil && reason.valid(limit)
}

type optionalAttemptKey struct{}
type optionalAdmission struct {
	owner     *budgetAttempt
	selection *SelectionDecision
	policy    *SelectionPolicy
}

// A strict refusal precedes final admission. Check the exact rejected candidate
// before allowing the surrounding compile to succeed.
func (e *Engine) checkStrictRefusal(ctx context.Context, payload AbstractPayload, err error) error {
	attempt, _ := ctx.Value(optionalAttemptKey{}).(optionalAdmission)
	if f := ownFailure(ctx, err); f != nil && f.Stage == BudgetStrict && f.owner == attempt.owner {
		if _, policyErr := e.acceptSemanticOutput(
			ctx,
			payload,
			nil,
			attempt.selection,
			attempt.policy,
		); policyErr != nil {
			return policyErr
		}
	}
	return err
}

func targetEvidence(ctx context.Context, target CompileTarget) context.Context {
	if target.OnBudgetOverflow != Omit {
		return ctx
	}
	ctx = withOutputEvidence(ctx)
	if shared := contentCaptureFrom(ctx); shared != nil {
		local := *shared
		local.kept = make(map[ContentRef]SavedContent)
		local.denied = make(map[ContentRef]struct{})
		ctx = context.WithValue(ctx, contentCaptureKey{}, &local)
	}
	return ctx
}

func mergeEvidence[T any](dst, src context.Context, key any) {
	parent, _ := dst.Value(key).(map[manifestChannelKey]T)
	child, _ := src.Value(key).(map[manifestChannelKey]T)
	if parent != nil {
		maps.Copy(parent, child)
	}
}

func finishTargetEvidence(dst, src context.Context, accepted bool) {
	if parent := contentCaptureFrom(dst); parent != nil {
		local := contentCaptureFrom(src)
		for ref := range local.denied {
			_, shared := parent.kept[ref]
			if accepted || shared {
				parent.denied[ref] = struct{}{}
			}
			delete(parent.kept, ref)
		}
		if accepted {
			maps.Copy(parent.kept, local.kept)
		}
	}
	if !accepted {
		return
	}
	mergeEvidence[OpaqueStateDecision](dst, src, opaqueStateDecisionsKey{})
	mergeEvidence[OutputPolicyDecision](dst, src, outputPolicyDecisionsKey{})
	mergeEvidence[BudgetDecision](dst, src, budgetDecisionsKey{})
	mergeEvidence[EstimateReport](dst, src, finalEstimateReportsKey{})
	mergeEvidence[int](dst, src, finalBudgetEvidenceKey{})
	parent, _ := dst.Value(compactionCaptureKey{}).(*compactionCaptureState)
	child, _ := src.Value(compactionCaptureKey{}).(*compactionCaptureState)
	parent.records = append(parent.records, child.records...)
	parent.channels = append(parent.channels, child.channels...)
}

func (m CompileManifest) validBudgetOutcome(b ManifestBudget) bool {
	if manifestHasOutput(m.Outputs, b.Kind, b.Target) {
		return true
	}
	reason, ok := m.TargetOmissions[b.Target]
	if !ok || b.Kind != ManifestTargetOutput || !reason.valid(b.TokenLimit) || b.Decision != nil ||
		b.EstimatedTokens != 0 {
		return false
	}
	return reason.Stage != BudgetStrict || (b.Truncation.Descriptor.ID == truncationStrictID && b.Summarizer == nil)
}

func (m CompileManifest) validateTargetOutcomes() error {
	budgets := make(map[manifestChannelKey]bool)
	for _, b := range m.Budgets {
		budgets[manifestChannelKey{kind: b.Kind, name: b.Target}] = true
	}
	for name := range m.TargetOmissions {
		if _, declared := m.Profile.Targets[name]; !declared {
			return ErrInvalidManifest
		}
	}
	for _, cfg := range m.CompileConfiguration.Outputs {
		hasBudget := budgets[manifestChannelKey{kind: cfg.Kind, name: cfg.Name}]
		if cfg.OnBudgetOverflow != "" &&
			(cfg.OnBudgetOverflow != Omit || cfg.Kind != ManifestTargetOutput || cfg.View != "" || !hasBudget) {
			return ErrInvalidManifest
		}
		if cfg.Kind != ManifestTargetOutput {
			continue
		}
		_, omitted := m.TargetOmissions[cfg.Name]
		if omitted == manifestHasOutput(m.Outputs, cfg.Kind, cfg.Name) || (omitted && cfg.OnBudgetOverflow != Omit) {
			return ErrInvalidManifest
		}
	}
	return nil
}

// Strict optional admission concerns the whole measured candidate. A protected
// subset that exceeds the limit by itself must still abort the request.
func (p *BudgetPipeline) optionalStrictOverflow(
	ctx context.Context,
	required, evictable []Message,
	d *BudgetDecision,
) error {
	if len(required) == 0 || len(evictable) == 0 || p.cfg.Summarizer != nil || d.BeforeTokens <= d.HardLimit {
		return nil
	}
	if _, strict := p.cfg.TruncateStrategy.(*strictStrategy); !strict {
		return nil
	}
	a, ok := ctx.Value(optionalAttemptKey{}).(optionalAdmission)
	if !ok || a.owner != ctx.Value(budgetAttemptKey{}) {
		return nil
	}
	cost, err := p.estimateBudgetMessages(ctx, required)
	if err != nil {
		return err
	}
	if cost > d.HardLimit {
		return p.requiredFailure(ctx, required, d, cost)
	}
	return overflow(ctx, BudgetStrict, d.HardLimit, d.BeforeTokens, ErrBudgetExceeded)
}

func targetTextID(name string) string { return "target/" + name + "/text" }

func (m CompileManifest) outputShape(out ManifestOutput) bool {
	if out.Kind == ManifestMainOutput {
		names := snapshotSegmentOrder()
		if len(out.Segments) != len(names) || out.Text != nil || out.Rendered != nil || out.View != "" ||
			len(out.SourceSegments) != 0 {
			return false
		}
		for i, seg := range out.Segments {
			if seg.Name != string(names[i]) {
				return false
			}
		}
		return true
	}
	if out.Text == nil || out.Text.ID != targetTextID(out.Name) || out.Text.Occurrence != "" ||
		len(out.Segments) != 1 ||
		out.Segments[0].Name != manifestMessagesSegment {
		return false
	}
	for _, cfg := range m.CompileConfiguration.Outputs {
		if cfg.Kind == out.Kind && cfg.Name == out.Name {
			return string(out.View) == cfg.View && slices.Equal(out.SourceSegments, cfg.Segments) &&
				(out.Rendered != nil) == (cfg.View != "") &&
				(cfg.View == "" || len(out.Segments[0].Messages) == 0)
		}
	}
	return false
}
