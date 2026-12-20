package main

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skosovsky/contexty"
)

func TestReportRestart(t *testing.T) {
	// Arrange. Keep the primary chunks outside the reduced conversation.
	index, objects, err := indexReport("v1", []string{"title", "date", "units", "4317"})
	require.NoError(t, err)
	require.Len(t, index, 2)
	require.NotEqual(t, index[0].Content, index[1].Content)
	current := index[1]
	original := reportMessage("source", "title\ndate\nunits\n4317")
	state := contexty.EmptyState().WithSegment(contexty.SegmentHistory, []contexty.Message{original})
	state = state.WithSegment(contexty.SegmentHistory, []contexty.Message{reportMessage("summary", "report available")})
	codec := contexty.ConversationCodec{}
	wire, err := codec.Encode(state)
	require.NoError(t, err)
	require.NotContains(t, string(wire), "4317")
	restored, err := codec.Decode(wire)
	require.NoError(t, err)
	require.Equal(t, "report available", restored.Segment(contexty.SegmentHistory)[0].TextContent())
	checkpoint, err := json.Marshal(index)
	require.NoError(t, err)
	require.NotContains(t, string(checkpoint), "4317")
	index = nil
	require.NoError(t, json.Unmarshal(checkpoint, &index))
	selected := index[1]
	require.Equal(t, "report/3-4", selected.Reference.ID)
	for _, fault := range []string{"ok", "scope", "revoked", "late", "size", "stale", "corrupt", "cancel"} {
		t.Run(fault, func(t *testing.T) {
			// Arrange.
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			reads, checks := 0, 0
			reader := reportReader{current: current, allow: func(scope string, ref contexty.Descriptor) bool {
				checks++
				return authorizeReport(fault, scope, ref, selected, checks, cancel)
			}, load: func(id string) []byte {
				reads++
				require.Equal(t, selected.Reference.ID, id)
				raw := append([]byte(nil), objects[id]...)
				if fault == "corrupt" {
					raw = bytes.Replace(raw, []byte("4317"), []byte("3417"), 1)
				}
				return raw
			}}
			req := contexty.ResourceReadRequest{
				ScopeRef: authorizedScope,
				Resource: selected,
				MaxBytes: selected.Length,
			}
			switch fault {
			case "size":
				req.MaxBytes--
			case "scope":
				req.ScopeRef = "different"
			case "stale":
				reader.current.Reference.Revision = "v2"
			}
			// Act.
			body, err := reader.ReadResource(ctx, req)
			// Assert.
			if fault == "ok" {
				require.NoError(t, err)
				require.Equal(t, "units\n4317", body.Artifact.Payload.PlainText())
				require.Equal(t, []contexty.SourceRef{reportSource("v1")}, body.Artifact.SourceRefs)
				require.Equal(t, 2, checks)
				require.Equal(t, 1, reads)
				return
			}
			require.Equal(t, contexty.ResourceBody{}, body)
			switch fault {
			case "size":
				require.ErrorIs(t, err, contexty.ErrResourceSizeLimit)
			case "stale", "corrupt":
				require.ErrorIs(t, err, contexty.ErrResourceMismatch)
			case "cancel":
				require.ErrorIs(t, err, context.Canceled)
			default:
				require.ErrorIs(t, err, contexty.ErrResourceDenied)
			}
			if fault != "late" && fault != "corrupt" && fault != "cancel" {
				require.Zero(t, reads)
			}
		})
	}
}

func TestOneVersion(t *testing.T) {
	for _, tc := range []struct {
		limit      int
		id, reason string
		cost       int
	}{
		{14, "full", "prefer_full", 10}, {4, "excerpt", "full_over_budget", 4}, {3, "", "both_over_budget", 0},
	} {
		for _, policy := range []bool{false, true} {
			// Arrange.
			ctx := t.Context()
			// Act.
			result, decision, err := compileVersion(ctx, tc.limit, false, policy)
			// Assert.
			require.NoError(t, err)
			require.Equal(t, tc.reason, decision.reason)
			require.NotEqual(t, decision.full, decision.excerpt)
			messages := result.Payload.FlattenMessages()
			ids := []string{"before"}
			if tc.id != "" {
				ids = append(ids, tc.id)
			}
			ids = append(ids, "after")
			require.Len(t, messages, len(ids))
			for n, msg := range messages {
				require.Equal(t, ids[n], msg.ID)
				if msg.ID == tc.id {
					require.Equal(t, []contexty.SourceRef{reportSource("v1")}, msg.SourceRefs)
				}
			}
			cost, err := (contexty.CharTokenEstimator{}).Estimate(ctx, messages)
			require.NoError(t, err)
			require.Equal(t, tc.cost, cost)
			require.LessOrEqual(t, cost, tc.limit)
			if policy {
				checkCandidates(t, result, decision, tc.id)
			}
			t.Logf(
				"policy=%t limit=%d cost=%d reason=%s candidates=%d",
				policy,
				tc.limit,
				cost,
				decision.reason,
				len(result.Selection.Candidates),
			)
		}
	}
	for _, policy := range []bool{false, true} {
		// Arrange / Act. An excerpt cannot satisfy this request.
		result, decision, err := compileVersion(t.Context(), 4, true, policy)
		// Assert.
		require.ErrorIs(t, err, contexty.ErrBudgetExceeded)
		require.Equal(t, "required_full", decision.reason)
		if policy {
			var failure *contexty.BudgetFailure
			require.ErrorAs(t, err, &failure)
			require.Equal(t, contexty.BudgetSelection, failure.Stage)
			require.Equal(t, 10, failure.Required)
			require.Equal(t, 4, failure.Limit)
		}
		require.Empty(t, result.Payload.FlattenMessages())
	}
}

func authorizeReport(
	fault, scope string,
	ref contexty.Descriptor,
	selected contexty.ResourceDescriptor,
	checks int,
	cancel context.CancelFunc,
) bool {
	if fault == "cancel" && checks == 2 {
		cancel()
	}
	return scope == authorizedScope && ref.ID == selected.Reference.ID && fault != "revoked" &&
		(fault != "late" || checks != 2)
}

func checkCandidates(t *testing.T, result contexty.CompileResult, decision versionDecision, id string) {
	t.Helper()
	require.Len(t, result.Selection.Candidates, 4)
	require.Equal(t, decision.full, result.Selection.Candidates[1].Ref)
	require.Equal(t, decision.excerpt, result.Selection.Candidates[2].Ref)
	for _, candidate := range result.Selection.Candidates {
		if candidate.Ref == decision.full || candidate.Ref == decision.excerpt {
			require.Equal(t, candidate.Ref.ID == id, candidate.Selected)
			if !candidate.Selected {
				require.Equal(t, "not_selected", candidate.Reason)
			}
		}
	}
}
