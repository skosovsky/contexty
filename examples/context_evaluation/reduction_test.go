package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skosovsky/contexty"
)

func TestShortViews(t *testing.T) {
	for _, tc := range []struct{ allowed, tail, hard, wantCalls int }{{0, 2, 600, 1}, {10, 2, 600, 0}, {5, 2, 600, 1}, {9, 3, 700, 0}, {8, 4, 800, 0}, {10, 2, 800, 0}} {
		// Arrange.
		history, host := lookupCorpus(tc.allowed, tc.tail, tc.hard)
		data, err := contexty.MarshalMessages(history, contexty.DefaultMessageCodec())
		require.NoError(t, err)
		// Act.
		start := time.Now()
		got, err := host.compile(t.Context(), history)
		duration := time.Since(start)
		// Assert.
		require.NoError(t, err)
		require.Equal(t, tc.wantCalls, host.calls)
		if tc.wantCalls == 0 {
			require.Len(t, got, 26)
			require.LessOrEqual(t, host.final, tc.hard*80/100)
		}
		if tc.allowed == 10 && tc.hard == 800 {
			require.Len(t, host.log, 8)
		}
		assertLookup(t, history, got, tc.tail, tc.hard)
		t.Logf(
			"approved=%d tail=%d hard=%d calls=%d input=%d output=%d final=%d tailCost=%d choices=%d elapsed=%s",
			tc.allowed,
			tc.tail,
			tc.hard,
			host.calls,
			host.input,
			host.output,
			host.final,
			host.tailCost,
			len(host.log),
			duration,
		)
		restored, err := contexty.UnmarshalMessages(data, contexty.DefaultMessageCodec())
		require.NoError(t, err)
		_, again := lookupCorpus(tc.allowed, tc.tail, tc.hard)
		replay, err := again.compile(t.Context(), restored)
		require.NoError(t, err)
		require.Equal(t, host.log, again.log)
		again.revoked = "result-0"
		denied, denyErr := again.compile(t.Context(), restored)
		require.ErrorIs(t, denyErr, errDenied)
		require.Nil(t, denied)
		require.Equal(t, got, replay)
		after, err := contexty.MarshalMessages(history, contexty.DefaultMessageCodec())
		require.NoError(t, err)
		require.Equal(t, data, after)
	}
}

type lookupView struct {
	call, source, preview contexty.ContentRef
	text                  string
}
type choice struct {
	before, after contexty.ContentRef
	reason        string
	total         int
}
type lookupHost struct {
	allowed, tail, hard                   int
	signature                             *contexty.ContentRef
	archive                               map[string]lookupView
	revoked, protected, required, exclude string
	log                                   []choice
	calls, input, output, final, tailCost int
}

func lookupCorpus(allowed, tail, hard int) ([]contexty.Message, *lookupHost) {
	h := &lookupHost{allowed: allowed, tail: tail, hard: hard, archive: map[string]lookupView{}}
	rule := contexty.TextMessage(contexty.RoleSystem, "Do not change production data.")
	rule.ID = "rule"
	history := []contexty.Message{rule}
	for j := range 12 {
		id := strconv.Itoa(j)
		call := contexty.Message{
			ID:   "call-" + id,
			Role: contexty.RoleAssistant,
			Parts: []contexty.ContentPart{
				contexty.ToolCallPart{ID: id, Name: "lookup", Arguments: contexty.TextPayload("read-only")},
			},
		}
		text := fmt.Sprintf("F%02d;", j)
		part := contexty.ToolResultPart{
			ToolCallID: id,
			Name:       "lookup",
			Payload:    contexty.TextPayload(text + strings.Repeat("evidence ", 8)),
		}
		result := contexty.Message{
			ID:         "result-" + id,
			Role:       contexty.RoleTool,
			Parts:      []contexty.ContentPart{part},
			SourceRefs: []contexty.SourceRef{{Namespace: "archive", ID: id}},
		}
		history = append(history, call, result)
		short := result.Clone()
		part.Payload = contexty.TextPayload(text)
		short.Parts[0] = part
		h.archive[result.ID] = lookupView{lookupRef(call), lookupRef(result), lookupRef(short), text}
	}
	current := contexty.TextMessage(contexty.RoleUser, "Continue from the last result.")
	current.ID = "current"
	return append(history, current), h
}

func lookupRef(msg contexty.Message) contexty.ContentRef {
	ref, err := contexty.MessageContentRef(msg, contexty.DefaultJSONSerializer())
	if err != nil {
		return contexty.ContentRef{}
	}
	return ref
}

func (h *lookupHost) compile(ctx context.Context, history []contexty.Message) ([]contexty.Message, error) {
	ids, err := h.preflight(history)
	if err != nil {
		return nil, err
	}
	pipe := contexty.NewBudgetPipeline(contexty.BudgetConfig{
		Budget:     contexty.WindowInputBudget(h.hard+25, 20, 5),
		Retention:  contexty.RetentionPolicy{MessageIDs: ids},
		Summarizer: h,
		Compaction: &contexty.CompactionPolicy{
			Descriptor:     contexty.Descriptor{ID: "host/session-summary", Revision: "1"},
			TriggerPercent: 80,
			TargetPercent:  50,
		},
	}, contexty.CharTokenEstimator{}, contexty.WithRollingSummary(contexty.RollingSummaryPolicy{Descriptor: contexty.Descriptor{ID: "host/recent-tail", Revision: "1"}, RecentMessages: h.tail*2 + 1}))
	options := []contexty.EngineOption{contexty.WithBudgetPipeline(pipe)}
	if h.allowed > 0 {
		prepared, hookErr := contexty.TransformPipeline(
			ctx,
			contexty.EmptySnapshot().WithSegment(contexty.SegmentHistory, history),
			h,
		)
		if hookErr != nil {
			return nil, hookErr
		}
		history = prepared.Segment(contexty.SegmentHistory)
	}
	result, err := contexty.NewEngine(options...).CompileSnapshot(ctx, contexty.CompileRequest{History: history})
	if err != nil {
		return nil, err
	}
	out := result.Payload.History
	counter := contexty.CharTokenEstimator{}
	h.final, err = counter.Estimate(ctx, out)
	if err != nil {
		return nil, err
	}
	h.tailCost, err = counter.Estimate(ctx, history[len(history)-h.tail*2-1:])
	return out, err
}

var errDenied = errors.New("unavailable host view")

func (h *lookupHost) Transform(
	ctx context.Context,
	snap contexty.ConversationSnapshot,
) (contexty.ConversationSnapshot, error) {
	history := snap.Segment(contexty.SegmentHistory)
	if _, preErr := h.preflight(history); preErr != nil {
		return contexty.EmptySnapshot(), preErr
	}
	rounds, err := contexty.InspectToolRoundStates(history, nil)
	if err != nil {
		return contexty.EmptySnapshot(), err
	}
	counter := contexty.CharTokenEstimator{}
	total, err := counter.Estimate(ctx, history)
	if err != nil {
		return contexty.EmptySnapshot(), err
	}

	for j, r := range rounds {
		if total <= h.hard*80/100 {
			break
		}

		call, result := history[r.Start], history[r.End]
		view := h.archive[result.ID]
		reason := h.reason(call, result, view, j, len(rounds))
		entry := choice{before: view.source, after: view.source, reason: reason, total: total}
		if reason == "replace" {
			part := result.Parts[0].(contexty.ToolResultPart)
			part.Payload = contexty.TextPayload(view.text)
			result.Parts[0] = part
			entry.after = lookupRef(result)
			if entry.after.ID == "" || entry.after != view.preview {
				entry.reason = "stale preview"
				h.log = append(h.log, entry)
				return contexty.EmptySnapshot(), errDenied
			}
			history[r.End] = result
			next, countErr := counter.Estimate(ctx, history)
			if countErr != nil {
				return contexty.EmptySnapshot(), countErr
			}
			if next >= total {
				entry.reason = "not shorter"
				h.log = append(h.log, entry)
				return contexty.EmptySnapshot(), errDenied
			}
			total = next
			entry.total = total
		}
		h.log = append(h.log, entry)
		if reason == "denied" {
			return contexty.EmptySnapshot(), errDenied
		}
	}
	return snap.WithSegment(contexty.SegmentHistory, history), nil
}

func (h *lookupHost) reason(call, result contexty.Message, view lookupView, index, count int) string {
	if len(view.text) != 4 || view.call.ID == "" || view.source.ID == "" || view.call != lookupRef(call) ||
		view.source != lookupRef(result) ||
		h.revoked == result.ID || h.revoked == call.ID {
		return "denied"
	}

	part := result.Parts[0].(contexty.ToolResultPart)
	switch {
	case h.toolPolicy(call, part) != "":
		return h.toolPolicy(call, part)
	case part.IsError || part.Payload.Error != nil:
		return "error"
	case call.ID == h.protected || result.ID == h.protected:
		return "protected"
	case h.requiresSource(call) || h.requiresSource(result):
		return "required source"
	case result.Annotations.Timestamp != nil || call.Annotations.Timestamp != nil:
		return "annotated"
	case index >= count-h.tail:
		return "recent"
	case index >= h.allowed:
		return "no preview"
	default:
		return "replace"
	}
}

func (h *lookupHost) Summarize(ctx context.Context, request contexty.SummaryRequest) (contexty.Message, error) {
	h.calls++
	counter := contexty.CharTokenEstimator{}
	var err error
	h.input, err = counter.Estimate(ctx, request.Messages)
	if err != nil {
		return contexty.Message{}, err
	}
	var facts strings.Builder
	var sources []contexty.SourceRef
	for index, msg := range request.Messages {
		if msg.ID == "rule" || msg.ID == h.protected || msg.ID == h.revoked || msg.ID == "current" {
			return contexty.Message{}, errDenied
		}
		if msg.Role != contexty.RoleTool {
			continue
		}
		v := h.archive[msg.ID]
		part := msg.Parts[0].(contexty.ToolResultPart)
		if !h.summaryAllowed(request.Messages, index, part) {
			return contexty.Message{}, errDenied
		}
		for j := 12 - h.tail; j < 12; j++ {
			if msg.ID == fmt.Sprintf("result-%d", j) {
				return contexty.Message{}, errDenied
			}
		}
		if ref := lookupRef(msg); ref != v.source && ref != v.preview {
			return contexty.Message{}, errDenied
		}
		facts.WriteString(msg.Parts[0].(contexty.ToolResultPart).Payload.Text[:4])
		sources = append(sources, msg.SourceRefs...)
	}
	summary := contexty.TextMessage(contexty.RoleAssistant, facts.String())
	summary.ID = "summary"
	summary.SourceRefs = sources
	h.output, err = counter.Estimate(ctx, []contexty.Message{summary})
	return summary, err
}

func assertLookup(t *testing.T, history, got []contexty.Message, tail, hard int) {
	t.Helper()
	cost, err := (contexty.CharTokenEstimator{}).Estimate(t.Context(), got)
	require.NoError(t, err)
	require.LessOrEqual(t, cost, hard)
	require.Equal(t, history[0], got[0])
	n := 2*tail + 1
	require.Equal(t, history[len(history)-n:], got[len(got)-n:])
	var markers strings.Builder
	var sources []contexty.SourceRef
	for _, msg := range got {
		if msg.ID == "summary" {
			markers.WriteString(msg.TextContent())
		}
		if msg.Role == contexty.RoleTool {
			markers.WriteString(msg.Parts[0].(contexty.ToolResultPart).Payload.Text[:4])
		}
		sources = append(sources, msg.SourceRefs...)
	}
	facts := markers.String()
	require.Len(t, facts, 48)
	require.Len(t, sources, 12)
	for j := range 12 {
		require.Equal(t, fmt.Sprintf("F%02d;", j), facts[4*j:4*j+4])
		require.Equal(t, history[2*j+2].SourceRefs[0], sources[j])
	}

	if len(got) == len(history) {
		for j := range 12 {
			require.Equal(t, history[2*j+1], got[2*j+1])
			require.Equal(t, history[2*j+2].ID, got[2*j+2].ID)
		}
		rounds, inspectErr := contexty.InspectToolRoundStates(got, nil)
		require.NoError(t, inspectErr)
		require.Len(t, rounds, 12)
	}
}

func TestProtectedViews(t *testing.T) {
	for _, mode := range []string{"protected", "required source", "error", "annotated", "excluded", "denied", "stale", "parallel", "mandatory"} {
		t.Run(mode, func(t *testing.T) {
			// Arrange.
			history, h := lookupCorpus(10, 2, 600)
			part := history[2].Parts[0].(contexty.ToolResultPart)
			switch mode {
			case "protected":
				h.protected = history[1].ID
			case "required source":
				h.required = history[2].SourceRefs[0].ID
			case "error":
				part.IsError = true
				history[2].Parts[0] = part
			case "annotated":
				stamp := time.Unix(1, 0)
				history[2].Annotations.Timestamp = &stamp
			case "excluded":
				h.exclude = "lookup"
			case "denied":
				h.revoked = "result-9"
			case "stale":
				history[2].SourceRefs[0].ID = "other"
			case "parallel":
				history[23].Parts = append(history[23].Parts, contexty.ToolCallPart{ID: "open", Name: "lookup"})
			case "mandatory":
				h.hard = 10
			}
			if mode == "error" || mode == "annotated" {
				view := h.archive[history[2].ID]
				view.source = lookupRef(history[2])
				h.archive[history[2].ID] = view
			}
			// Act.
			got, err := h.compile(t.Context(), history)
			// Assert.
			switch mode {
			case "denied", "stale", "parallel", "mandatory", "excluded":
				require.Error(t, err)
				require.Nil(t, got)
				require.Zero(t, h.calls)
				if mode == "mandatory" || mode == "excluded" {
					var failure *contexty.BudgetFailure
					require.ErrorAs(t, err, &failure)
					require.Equal(t, contexty.BudgetRequired, failure.Stage)
				}
			default:
				require.NoError(t, err)
				require.Equal(t, mode, h.log[0].reason)
				require.Equal(t, 1, h.calls)
				require.True(
					t,
					slices.ContainsFunc(
						got,
						func(m contexty.Message) bool { return m.ID == history[2].ID && lookupRef(m) == lookupRef(history[2]) },
					),
				)
			}
		})
	}
}

type nativeBytes struct {
	Data []byte `json:"data"`
}

func (nativeBytes) ExtensionType() string { return "host/native" }
func (n nativeBytes) CloneExtension() contexty.Extension {
	return nativeBytes{Data: slices.Clone(n.Data)}
}

func TestNativeNoSummary(t *testing.T) {
	// Arrange.
	history, h := lookupCorpus(10, 2, 600)
	profile := contexty.Descriptor{ID: "fixture/runes", Revision: "1"}
	codec := nativeCodec()
	carrier := contexty.TextMessage(contexty.RoleAssistant, "signed")
	carrier.ID = "carrier"
	carrier.Extensions = []contexty.Extension{
		contexty.OpaqueState{
			ID:        "required",
			Codec:     profile,
			Payload:   nativeBytes{Data: []byte{0, 1}},
			Placement: contexty.OpaquePlacement{AfterPart: 0},
			Binding:   contexty.OpaqueBinding{Profile: profile, Required: []contexty.ContentRef{lookupRef(history[2])}},
		},
	}
	history = append(history, carrier)
	receipt, err := contexty.MessageContentRef(carrier, codec)
	require.NoError(t, err)
	pipe := contexty.NewBudgetPipeline(
		contexty.BudgetConfig{
			Budget:           contexty.EffectiveInputBudget(600),
			TruncateStrategy: contexty.NewStrictStrategy(),
		},
		contexty.CharTokenEstimator{},
	)
	// Act.
	out, budgetErr := pipe.Apply(t.Context(), history)
	valid := contexty.ValidateOpaqueState(history, codec, profile)
	h.signature = &receipt
	_, hookErr := contexty.TransformPipeline(
		t.Context(),
		contexty.EmptySnapshot().WithSegment(contexty.SegmentHistory, history),
		h,
	)
	_, blocked := h.compile(t.Context(), history)
	history[2].SourceRefs[0].ID = "changed"
	stale := contexty.ValidateOpaqueState(history, codec, profile)
	history[2].SourceRefs[0].ID = "0"
	history[len(history)-1].Extensions = nil
	issued, missingErr := h.compile(t.Context(), history)
	lost, err := contexty.MessageContentRef(history[len(history)-1], codec)
	// Assert.
	require.NoError(t, err)
	require.NoError(t, valid)
	require.Error(t, stale)
	require.ErrorIs(t, budgetErr, contexty.ErrUnknownEstimateCost)
	require.ErrorIs(t, hookErr, contexty.ErrUnknownEstimateCost)
	require.NotEqual(t, receipt, lost)
	require.ErrorIs(t, blocked, contexty.ErrUnknownEstimateCost)
	require.ErrorIs(t, missingErr, errDenied)
	require.Nil(t, issued)
	require.Empty(t, out.Messages)
	require.NotEmpty(t, h.log)
	require.Zero(t, h.calls)
}
func nativeCodec() contexty.JSONSerializer {
	profile := contexty.Descriptor{ID: "fixture/runes", Revision: "1"}
	codec := contexty.DefaultJSONSerializer()
	codec.Extensions.RegisterOpaquePayload("host/native", profile, func(data []byte) (contexty.Extension, error) {
		var v nativeBytes
		err := json.Unmarshal(data, &v)
		return v, err
	})
	return codec
}

func (h *lookupHost) checkNative(history []contexty.Message) error {
	if len(history) == 0 {
		return errDenied
	}
	last := history[len(history)-1]
	if last.ID != h.signature.ID || len(last.Extensions) != 1 {
		return errDenied
	}
	ref, err := contexty.MessageContentRef(last, nativeCodec())
	if err != nil || ref != *h.signature {
		return errDenied
	}
	if err = contexty.ValidateOpaqueState(
		history,
		nativeCodec(),
		contexty.Descriptor{ID: "fixture/runes", Revision: "1"},
	); err != nil {
		return err
	}
	return contexty.ErrUnknownEstimateCost
}

func (h *lookupHost) preflight(history []contexty.Message) ([]string, error) {
	if h.signature != nil {
		h.log = append(h.log, choice{before: *h.signature, reason: "required native state"})
		return nil, h.checkNative(history)
	}
	ids, err := h.authorize(history)
	if err != nil {
		h.log = append(h.log, choice{reason: "invalid round or archive authorization"})
	}
	return ids, err
}
func (h *lookupHost) authorize(history []contexty.Message) ([]string, error) {
	ids := []string{"rule"}
	if h.tail < 2 || h.tail > 12 || len(history) != 26 || history[0].ID != "rule" || history[25].ID != "current" {
		return nil, errDenied
	}
	rounds, inspectErr := contexty.InspectToolRoundStates(history, nil)
	if inspectErr != nil {
		return nil, inspectErr
	}
	if len(rounds) != 12 {
		return nil, errDenied
	}
	for j, r := range rounds {
		if r.State != contexty.ToolRoundComplete || r.End != r.Start+1 {
			h.log = append(h.log, choice{before: lookupRef(history[r.Start]), reason: "pending or parallel round"})
			return nil, errDenied
		}
		call, result := history[r.Start], history[r.End]
		if len(result.Parts) != 1 || len(result.SourceRefs) != 1 || result.ID != "result-"+strconv.Itoa(j) {
			return nil, errDenied
		}
		if _, ok := result.Parts[0].(contexty.ToolResultPart); !ok {
			return nil, errDenied
		}
		if len(call.Extensions)+len(result.Extensions) > 0 {
			return nil, errDenied
		}
		why := h.reason(call, result, h.archive[result.ID], j, len(rounds))
		switch why {
		case "denied":
			h.log = append(h.log, choice{before: lookupRef(result), reason: why})
			return nil, errDenied
		case "protected", "required source", "error", "excluded", "annotated":
			ids = append(ids, result.ID)
		}
	}
	return ids, nil
}

func TestHostBoundaries(t *testing.T) {
	for _, mode := range []string{"missing", "source", "carrier", "preview", "pending"} {
		t.Run(mode, func(t *testing.T) {
			// Arrange.
			history, h := lookupCorpus(5, 2, 600)
			view := h.archive["result-0"]
			switch mode {
			case "missing":
				history[1].ID = ""
			case "source":
				h.required = "protected"
				history[1].SourceRefs = []contexty.SourceRef{{Namespace: "archive", ID: h.required}}
				view.call = lookupRef(history[1])
			case "carrier":
				h.signature = &contexty.ContentRef{ID: "carrier"}
			case "preview":
				view.preview.Digest = "stale"
			case "pending":
				history[1].Parts = append(history[1].Parts, contexty.ToolCallPart{ID: "pending", Name: "lookup"})
			}
			h.archive["result-0"] = view
			// Act.
			if mode == "source" {
				out, err := h.compile(t.Context(), history)
				require.NoError(t, err)
				require.Contains(t, out, history[1])
				require.Equal(t, "required source", h.log[0].reason)
				return
			}
			var err error
			require.NotPanics(t, func() {
				_, err = contexty.TransformPipeline(
					t.Context(),
					contexty.EmptySnapshot().WithSegment(contexty.SegmentHistory, history),
					h,
				)
			})
			// Assert.
			require.Error(t, err)
			require.NotEmpty(t, h.log)
			require.NotEmpty(t, h.log[len(h.log)-1].reason)
			require.Zero(t, h.calls)
		})
	}
}

func (h *lookupHost) requiresSource(msg contexty.Message) bool {
	return h.required != "" &&
		slices.ContainsFunc(msg.SourceRefs, func(ref contexty.SourceRef) bool { return ref.ID == h.required })
}

func TestExcludedCall(t *testing.T) {
	for _, allowed := range []int{5, 10} {
		// Arrange.
		history, h := lookupCorpus(allowed, 2, 600)
		h.exclude = "lookup"
		for j := range 12 {
			index := 2*j + 2
			result := history[index]
			part := result.Parts[0].(contexty.ToolResultPart)
			part.Name = ""
			result.Parts[0] = part
			view := h.archive[result.ID]
			view.source = lookupRef(result)
			short := result.Clone()
			part.Payload = contexty.TextPayload(view.text)
			short.Parts[0] = part
			view.preview = lookupRef(short)
			h.archive[result.ID] = view
		}
		// Act.
		got, err := h.compile(t.Context(), history)
		// Assert.
		require.Error(t, err)
		require.Nil(t, got)
		require.Zero(t, h.calls)
		for _, entry := range h.log {
			require.Equal(t, "excluded", entry.reason)
		}
	}
}

func (h *lookupHost) toolPolicy(call contexty.Message, result contexty.ToolResultPart) string {
	if len(call.Parts) != 1 {
		return "denied"
	}
	part, ok := call.Parts[0].(contexty.ToolCallPart)
	if !ok || part.ID != result.ToolCallID || part.Name == "" || (result.Name != "" && part.Name != result.Name) {
		return "denied"
	}
	if h.exclude != "" && part.Name == h.exclude {
		return "excluded"
	}
	return ""
}

func (h *lookupHost) summaryAllowed(messages []contexty.Message, index int, part contexty.ToolResultPart) bool {
	if index == 0 || part.IsError || part.Payload.Error != nil {
		return false
	}
	call, result := messages[index-1], messages[index]
	return h.toolPolicy(call, part) == "" && !h.requiresSource(call) && !h.requiresSource(result) &&
		call.Annotations.Timestamp == nil &&
		result.Annotations.Timestamp == nil
}

func TestConflictingErrorName(t *testing.T) {
	// Arrange.
	history, h := lookupCorpus(10, 2, 600)
	part := history[2].Parts[0].(contexty.ToolResultPart)
	part.IsError = true
	part.Name = "other"
	history[2].Parts[0] = part
	view := h.archive[history[2].ID]
	view.source = lookupRef(history[2])
	h.archive[history[2].ID] = view
	// Act.
	got, err := h.compile(t.Context(), history)
	// Assert.
	require.Error(t, err)
	require.Nil(t, got)
	require.Zero(t, h.calls)
}

func TestRevokedArchive(t *testing.T) {
	for _, allowed := range []int{0, 5, 10} {
		for _, id := range []string{"call-0", "result-0", "call-11", "result-11"} {
			// Arrange.
			history, h := lookupCorpus(allowed, 2, 600)
			h.revoked = id
			// Act.
			out, err := h.compile(t.Context(), history)
			// Assert.
			require.ErrorIs(t, err, errDenied)
			require.Nil(t, out)
			require.Zero(t, h.calls)
			require.NotEmpty(t, h.log)
		}
	}
}
