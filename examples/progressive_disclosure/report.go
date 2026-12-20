package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/skosovsky/contexty"
)

func reportSource(revision string) contexty.SourceRef {
	return contexty.SourceRef{Namespace: "reports", Kind: "report", ID: "report/" + revision}
}

// One object per inclusive line range. The host retains these separately.
func indexReport(revision string, lines []string) ([]contexty.ResourceDescriptor, map[string][]byte, error) {
	var index []contexty.ResourceDescriptor
	objects := make(map[string][]byte)
	for start := 0; start < len(lines); start += 2 {
		end := min(start+2, len(lines))
		id := fmt.Sprintf("report/%d-%d", start+1, end)
		artifact := contexty.NewRetrievalDocument(
			id,
			contexty.TextPayload(strings.Join(lines[start:end], "\n")),
		).ContextArtifact
		artifact.SourceRefs = []contexty.SourceRef{reportSource(revision)}
		desc, err := contexty.DescribeResource(contexty.Descriptor{ID: id, Revision: revision}, id, artifact)
		if err != nil {
			return nil, nil, err
		}
		wire, err := json.Marshal(artifact)
		if err != nil {
			return nil, nil, err
		}
		objects[id] = wire
		index = append(index, desc)
	}
	return index, objects, nil
}

type reportReader struct {
	current contexty.ResourceDescriptor
	allow   func(string, contexty.Descriptor) bool
	load    func(string) []byte // immutable host map, no transfer or copy
}

func (r reportReader) ReadResource(
	ctx context.Context,
	req contexty.ResourceReadRequest,
) (contexty.ResourceBody, error) {
	var empty contexty.ResourceBody
	d := r.current
	authorize := func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !r.allow(req.ScopeRef, d.Reference) {
			return contexty.ErrResourceDenied
		}
		return ctx.Err()
	}
	if err := authorize(); err != nil {
		return empty, err
	}
	if d.Validate() != nil || d != req.Resource {
		return empty, contexty.ErrResourceMismatch
	}
	if d.Length > req.MaxBytes {
		return empty, contexty.ErrResourceSizeLimit
	}
	raw := r.load(d.Reference.ID)
	if int64(len(raw)) != d.Length {
		return empty, contexty.ErrResourceMismatch
	}
	a, err := contexty.UnmarshalArtifactJSON(raw, nil)
	if err != nil {
		return empty, contexty.ErrResourceMismatch
	}
	actual, err := contexty.DescribeResource(d.Reference, d.Name, a)
	if err != nil || actual != d {
		return empty, contexty.ErrResourceMismatch
	}
	if err = authorize(); err != nil {
		return empty, err
	}
	return contexty.ResourceBody{Reference: d.Reference, Artifact: a}, nil
}

type versionDecision struct {
	full, excerpt contexty.ContentRef
	reason        string
}

func reportMessage(id, text string) contexty.Message {
	m := contexty.TextMessage(contexty.RoleUser, text)
	m.ID = id
	if text != "" {
		m.SourceRefs = []contexty.SourceRef{reportSource("v1")}
	}
	return m
}

// The empty framing messages measure chronology without consuming runes.
func compileVersion(
	ctx context.Context,
	limit int,
	mandatory, policy bool,
) (contexty.CompileResult, versionDecision, error) {
	history := []contexty.Message{
		reportMessage("before", ""),
		reportMessage("full", "ABCDE-FGHI"),
		reportMessage("excerpt", "FGHI"),
		reportMessage("after", ""),
	}
	var decision versionDecision
	var empty contexty.CompileResult
	var err error
	codec := contexty.DefaultJSONSerializer()
	decision.full, err = contexty.MessageContentRef(history[1], codec)
	if err != nil {
		return empty, decision, err
	}
	decision.excerpt, err = contexty.MessageContentRef(history[2], codec)
	if err != nil {
		return empty, decision, err
	}
	est := contexty.CharTokenEstimator{}
	costs, err := est.EstimatePerMessage(ctx, history)
	if err != nil {
		return empty, decision, err
	}
	chosen := contexty.ContentRef{}
	switch {
	case costs[1] <= limit:
		chosen, decision.reason = decision.full, "prefer_full"
	case mandatory:
		chosen, decision.reason = decision.full, "required_full"
	case costs[2] <= limit:
		chosen, decision.reason = decision.excerpt, "full_over_budget"
	default:
		decision.reason = "both_over_budget"
	}
	pipe := contexty.NewBudgetPipeline(contexty.BudgetConfig{Budget: contexty.EffectiveInputBudget(limit)}, est)
	opts := []contexty.EngineOption{contexty.WithBudgetPipeline(pipe)}
	if policy {
		selection := decision.policy(chosen, mandatory)
		opts = append(opts, contexty.WithSelectionPolicy(selection))
	} else {
		if mandatory && costs[1] > limit {
			return empty, decision, contexty.ErrBudgetExceeded
		}
		filtered := []contexty.Message{history[0]}
		for _, msg := range history[1:3] {
			if msg.ID == chosen.ID {
				filtered = append(filtered, msg)
			}
		}
		filtered = append(filtered, history[3])
		history = filtered
	}
	result, err := contexty.NewEngine(opts...).
		CompileSnapshot(ctx, contexty.CompileRequest{CompilationID: "report", History: history})
	return result, decision, err
}

func (decision versionDecision) policy(chosen contexty.ContentRef, mandatory bool) contexty.SelectionPolicy {
	selection := contexty.SelectionPolicy{
		Identity: contexty.Descriptor{ID: "one-report", Revision: "v1"},
		Select: func(ctx context.Context, candidates []contexty.ContextCandidate) ([]contexty.SelectionChoice, error) {
			var plan []contexty.SelectionChoice
			for _, candidate := range candidates {
				if candidate.Ref == chosen ||
					(candidate.Ref != decision.full && candidate.Ref != decision.excerpt) {
					plan = append(plan, contexty.SelectionChoice{Ref: candidate.Ref})
				}
			}
			return plan, ctx.Err()
		},
	}
	if mandatory {
		selection.Required = []contexty.ContentRef{decision.full}
	}
	return selection
}
