// Package archivehost implements the text-only archive_resume experiment.
// It has no background work. The application owns all decisions and storage.
package archivehost

import (
	"context"
	"errors"
	"slices"

	c "github.com/skosovsky/contexty"
)

// ErrDenied means the current host contract forbids using this snapshot.
var ErrDenied = errors.New("archive: current history or grant disallows compaction")

// Rules are independently supplied by the current archive owner.
type Rules struct {
	Profile  c.CompactionProfile
	Budget   c.BudgetRequest
	Window   int
	Required []string
	Bindings []c.ContentRef
	Accepted c.ContentRef
	Allowed  bool
}

// Current reads the owner's grant and configuration for this exact checkpoint.
type Current func(c.ConversationState) Rules

// FixtureRules returns the local experiment's deterministic contract.
func FixtureRules() Rules {
	const window, summaryLimit = 32, 16
	d := func(id string) c.Descriptor { return c.Descriptor{ID: id, Revision: "v1"} }
	return Rules{
		Required: nil,
		Bindings: nil,
		Accepted: c.ContentRef{ID: "", Digest: "", Occurrence: ""},
		Allowed:  true,
		Window:   window,
		Budget:   c.EffectiveInputBudget(summaryLimit),
		Profile: c.CompactionProfile{
			Model: d(
				"offline",
			),
			Estimator:  d("runes"),
			Encoding:   d("json"),
			Privacy:    d("private"),
			Summarizer: d("facts"),
			Policy:     d("prefix"),
		},
	}
}

func refs(messages []c.Message) ([]c.ContentRef, error) {
	var out []c.ContentRef
	for _, m := range messages {
		ref, err := c.MessageContentRef(m, c.DefaultJSONSerializer())
		if err != nil {
			return nil, err
		}
		out = append(out, ref)
	}
	return out, nil
}

// No implicit repair or rebinding. This example admits only plain text
// history. Even a complete round crossing the prefix boundary is ineligible.
func check(messages []c.Message) error {
	rounds, err := c.InspectToolRoundStates(messages, nil)
	if err != nil || len(rounds) > 0 {
		return ErrDenied
	}
	seen := make(map[string]bool)
	for _, m := range messages {
		if m.ID == "" || seen[m.ID] || len(m.Extensions) != 0 || len(m.Parts) != 1 || m.Origin != nil ||
			m.Provenance != nil ||
			m.LLMCache != nil {
			return ErrDenied
		}
		if _, ok := m.Parts[0].(c.TextPart); !ok || (m.Role != c.RoleUser && m.Role != c.RoleAssistant) {
			return ErrDenied
		}
		seen[m.ID] = true
	}
	return nil
}

func input(state c.ConversationState, r Rules) ([]c.Message, error) {
	if !r.Allowed || len(state.SegmentNames()) != 1 || len(state.Artifacts()) != 0 {
		return nil, ErrDenied
	}
	messages := state.Segment(c.SegmentHistory)
	if len(messages) < 2 || check(messages) != nil {
		return nil, ErrDenied
	}
	if err := checkRequired(r, messages[2:]); err != nil {
		return nil, err
	}
	return messages, nil
}

// Prepare returns a proposal. Approval and the trusted digest are separate.
func Prepare(ctx context.Context, state c.ConversationState, r Rules, s c.Summarizer) (c.CompactionRecord, error) {
	var empty c.CompactionRecord
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	history, err := input(state, r)
	if err != nil {
		return empty, err
	}
	prefix := history[:2:2]
	covered, err := refs(prefix)
	if err != nil {
		return empty, err
	}
	limit, err := r.Budget.Resolve()
	if err != nil {
		return empty, err
	}
	summary, err := s.Summarize(
		ctx,
		c.SummaryRequest{Messages: prefix, MaxTokens: limit, TargetTokens: limit, Purpose: r.Profile.Policy},
	)
	if err != nil {
		return empty, err
	}
	return proposal(ctx, r, covered, summary, limit)
}

func proposal(
	ctx context.Context,
	r Rules,
	covered []c.ContentRef,
	summary c.Message,
	limit int,
) (c.CompactionRecord, error) {
	var empty c.CompactionRecord
	codec := c.DefaultJSONSerializer()
	output, err := c.MessageContentRef(summary, codec)
	if err != nil {
		return empty, err
	}
	wire, err := codec.Marshal(summary)
	if err != nil {
		return empty, err
	}
	p := r.Profile
	est := c.CharTokenEstimator{}
	reporter, err := c.NewEstimateReporter(
		est,
		c.EstimateProfile{Fallback: nil, Extensions: nil,
			Model:        p.Model,
			Estimator:    p.Estimator,
			Method:       c.Descriptor{ID: "semantic", Revision: "v1"},
			Encoding:     p.Encoding,
			Capabilities: est.EstimateCapabilities(),
		},
		codec,
	)
	if err != nil {
		return empty, err
	}
	report, err := reporter.Report(
		ctx,
		c.EstimateRequest{ManifestRef: nil, WireRef: nil,
			Budget:   r.Budget,
			Segments: []c.EstimateSegment{{Name: "summary", Messages: []c.Message{summary}}},
		},
	)
	if err != nil {
		return empty, err
	}
	graph := c.Lineage{Unresolved: nil,
		Records: []c.LineageRecord{
			{
				ID: "prefix", DecisionRef: "",
				Stage:     "summarize",
				Transform: p.Summarizer,
				Inputs:    covered,
				Outputs:   []c.ContentRef{output},
			},
		},
	}
	content := c.SavedContent{Ref: output, Kind: c.SavedMessage, Encoding: p.Encoding, Wire: wire}
	execution := c.CompactionExecution{
		Retention: c.RetentionPolicy{MessageIDs: nil, ContentRefs: nil, Roles: nil},
		Policy:    nil,
		Required:  nil,
		Summary:   c.SummaryBudget{MaxTokens: limit, TargetTokens: limit, Purpose: p.Policy},
	}
	return c.NewCompactionRecord(
		"archive/"+output.Digest,
		p,
		covered,
		output,
		graph,
		r.Budget,
		execution,
		&content,
		&report,
	)
}

func final(ctx context.Context, r Rules, messages []c.Message) error {
	if err := check(messages); err != nil {
		return err
	}
	if err := checkRequired(r, messages); err != nil {
		return err
	}
	total, err := (c.CharTokenEstimator{}).Estimate(ctx, messages)
	if err != nil {
		return err
	}
	if total > r.Window {
		return c.ErrBudgetExceeded
	}
	return nil
}

func plan(
	ctx context.Context,
	state c.ConversationState,
	r Rules,
	record c.CompactionRecord,
) (c.ConversationDelta, error) {
	var empty c.ConversationDelta
	messages, err := input(state, r)
	if err != nil {
		return empty, err
	}
	covered, err := refs(messages[:2])
	if err != nil {
		return empty, err
	}
	summary, err := c.ReplayCompaction(ctx, record, r.Accepted, r.Profile, covered, r.Budget, c.DefaultJSONSerializer())
	if err != nil {
		return empty, err
	}
	next := append([]c.Message{summary}, messages[2:]...)
	if err = final(ctx, r, next); err != nil {
		return empty, err
	}
	return c.ConversationDelta{
		ArtifactIDs: nil,
		MessageIDs:  nil,
		Artifact:    nil,
		ToolRound:   nil,
		Operation:   c.DeltaReplaceSegment,
		Segment:     c.SegmentHistory,
		Messages:    next,
	}, nil
}

// Publish uses at most two fresh plans. The host holds policy stable for
// each attempt. An unknown commit result is never a signal to retry.
func Publish(
	ctx context.Context,
	store c.ConversationStateStore,
	id string,
	record c.CompactionRecord,
	current Current,
) error {
	for range 2 {
		state, err := store.LoadState(ctx, id)
		if err != nil {
			return err
		}
		delta, err := plan(ctx, state, current(state), record)
		if err != nil {
			return err
		}
		err = store.CommitState(ctx, id, state.Version(), delta)
		if !errors.Is(err, c.ErrConversationVersionConflict) {
			return err
		}
	}
	return c.ErrConversationVersionConflict
}

func checkRequired(r Rules, messages []c.Message) error {
	actual, err := refs(messages)
	if err != nil {
		return err
	}
	for _, id := range r.Required {
		if !slices.ContainsFunc(actual, func(ref c.ContentRef) bool { return ref.ID == id }) {
			return ErrDenied
		}
	}
	for _, ref := range r.Bindings {
		if !slices.Contains(actual, ref) {
			return ErrDenied
		}
	}
	return nil
}
