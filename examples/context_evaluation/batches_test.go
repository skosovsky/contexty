package main

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/skosovsky/contexty"
)

func TestBatchPreflight(t *testing.T) {
	for _, tc := range []struct {
		sizes []int
		calls int
		stop  bool
	}{{[]int{6, 4}, 1, false}, {[]int{6, 5}, 2, false}, {[]int{6, 11}, 0, false}, {[]int{6, 5}, 1, true}} {
		// Arrange.
		ctx, cancel := context.WithCancel(t.Context())
		host := &batchHost{}
		if tc.stop {
			host.cancel = cancel
		}
		req := contexty.SummaryRequest{Messages: batchRounds(tc.sizes), MaxTokens: 5}
		// Act.
		start := time.Now()
		out, err := host.Summarize(ctx, req)
		elapsed := time.Since(start)
		cancel()
		// Assert.
		require.Equal(t, tc.calls, host.calls)
		t.Logf(
			"sizes=%v calls=%d input=%d output=%d elapsed=%s",
			tc.sizes,
			host.calls,
			host.input,
			host.output,
			elapsed,
		)
		if tc.stop {
			require.ErrorIs(t, err, context.Canceled)
			require.Empty(t, out)
			continue
		}
		if tc.calls == 0 {
			var failure *oversizedRoundError
			require.ErrorAs(t, err, &failure)
			ref, refErr := contexty.MessageContentRef(req.Messages[2], contexty.DefaultJSONSerializer())
			require.NoError(t, refErr)
			require.Equal(t, ref, failure.ref)
			require.Empty(t, out)
			continue
		}
		require.NoError(t, err)
		require.Equal(t, "AB", out.TextContent())
		require.Equal(t, []contexty.SourceRef{{ID: "A"}, {ID: "B"}}, out.SourceRefs)
	}
}

type batchHost struct {
	calls, input, output int
	service              string
	cancel               context.CancelFunc
}
type oversizedRoundError struct{ ref contexty.ContentRef }

func (*oversizedRoundError) Error() string { return "round exceeds host capacity" }

func batchRounds(sizes []int) []contexty.Message {
	var history []contexty.Message
	for i, size := range sizes {
		id := string(rune('A' + i))
		call := contexty.ToolCallPart{ID: id, Name: "t"}
		result := contexty.ToolResultPart{
			ToolCallID: id,
			Name:       "t",
			Payload:    contexty.TextPayload(id + strings.Repeat(".", size-4)),
		}
		history = append(
			history,
			contexty.Message{ID: "call" + id, Role: contexty.RoleAssistant, Parts: []contexty.ContentPart{call}},
			contexty.Message{
				ID:         "result" + id,
				Role:       contexty.RoleTool,
				Parts:      []contexty.ContentPart{result},
				SourceRefs: []contexty.SourceRef{{ID: id}},
			},
		)
	}
	return history
}

func (h *batchHost) assemble(ctx context.Context, body []contexty.Message) ([]contexty.Message, int, error) {
	request := []contexty.Message{
		contexty.TextMessage(contexty.RoleSystem, "sum"),
		contexty.TextMessage(contexty.RoleDeveloper, "{}"),
		contexty.TextMessage(contexty.RoleDeveloper, h.service),
	}
	request = append(request, body...)
	n, err := (contexty.CharTokenEstimator{}).Estimate(ctx, request)
	return request, n, err
}

func (h *batchHost) preflight(ctx context.Context, messages []contexty.Message) ([][]contexty.Message, error) {
	rounds, err := validatedPairs(messages)
	if err != nil {
		return nil, err
	}
	var batches [][]contexty.Message
	start, end := 0, 0
	for _, r := range rounds {
		end = r.End + 1
		_, cost, countErr := h.assemble(ctx, messages[start:end])
		if countErr != nil {
			return nil, countErr
		}
		if cost <= 20-5 {
			continue
		}
		if r.Start > start {
			batches = append(batches, messages[start:r.Start])
			start = r.Start
		}
		_, cost, countErr = h.assemble(ctx, messages[start:end])
		if countErr != nil {
			return nil, countErr
		}
		if cost > 20-5 {
			ref, refErr := contexty.MessageContentRef(messages[start], contexty.DefaultJSONSerializer())
			if refErr != nil {
				return nil, refErr
			}
			return nil, &oversizedRoundError{ref: ref}
		}
	}
	return append(batches, messages[start:end]), nil
}

func (h *batchHost) Summarize(ctx context.Context, req contexty.SummaryRequest) (contexty.Message, error) {
	batches, err := h.preflight(ctx, req.Messages)
	if err != nil {
		return contexty.Message{}, err
	}
	return h.issue(ctx, batches, req.MaxTokens)
}

func (h *batchHost) issue(ctx context.Context, batches [][]contexty.Message, maxTokens int) (contexty.Message, error) {
	var err error
	var facts strings.Builder
	var sources []contexty.SourceRef
	for _, body := range batches {
		request, cost, countErr := h.assemble(ctx, body)
		if countErr != nil {
			return contexty.Message{}, countErr
		}
		if err = ctx.Err(); err != nil {
			return contexty.Message{}, err
		}
		if cost > 20-5 {
			return contexty.Message{}, errDenied
		}
		h.calls++
		h.input += cost
		for _, msg := range request {
			if msg.Role == contexty.RoleTool {
				facts.WriteByte(msg.Parts[0].(contexty.ToolResultPart).Payload.Text[0])
				sources = append(sources, msg.SourceRefs...)
				h.output++
			}
		}
		if h.cancel != nil {
			h.cancel()
		}
		if err = ctx.Err(); err != nil {
			return contexty.Message{}, err
		}
	}
	if facts.Len() > maxTokens {
		return contexty.Message{}, contexty.ErrBudgetExceeded
	}
	result := contexty.TextMessage(contexty.RoleAssistant, facts.String())
	result.SourceRefs = sources
	return result, nil
}

func TestUnsplitAndService(t *testing.T) {
	for _, sizes := range [][]int{{6, 4}, {6, 5}, {6, 11}} {
		// Arrange.
		host := &batchHost{}
		request := contexty.SummaryRequest{Messages: batchRounds(sizes), MaxTokens: 5}
		// Act.
		start := time.Now()
		result, input, err := host.single(t.Context(), request)
		elapsed := time.Since(start)
		// Assert.
		require.NoError(t, err)
		require.Equal(t, sizes[0]+sizes[1]+5, input)
		t.Logf(
			"single=%v measured=%d calls=%d input=%d output=%d facts=%d elapsed=%s",
			sizes,
			input,
			host.calls,
			host.input,
			host.output,
			len(result.SourceRefs),
			elapsed,
		)
		if sizes[1] == 4 {
			require.Equal(t, "AB", result.TextContent())
			require.Equal(t, 1, host.calls)
		} else {
			require.Zero(t, host.calls)
		}
	}
	// Arrange.
	host := &batchHost{service: "!"}
	// Act.
	out, err := host.Summarize(t.Context(), contexty.SummaryRequest{Messages: batchRounds([]int{6, 4}), MaxTokens: 5})
	// Assert.
	require.NoError(t, err)
	require.Equal(t, "AB", out.TextContent())
	require.Equal(t, 2, host.calls)
	require.Equal(t, 22, host.input)
}

func batchPair(messages []contexty.Message, r contexty.ToolRoundObservation, end int) bool {
	if r.State != contexty.ToolRoundComplete || r.Start != end || r.End != r.Start+1 ||
		len(messages[r.End].Parts) != 1 {
		return false
	}
	part, ok := messages[r.End].Parts[0].(contexty.ToolResultPart)
	return ok && part.Payload.Text != "" && len(messages[r.End].SourceRefs) == 1
}

func TestBatchMissingID(t *testing.T) {
	// Arrange.
	host := &batchHost{}
	msgs := batchRounds([]int{6, 11})
	msgs[2].ID = ""
	// Act.
	var err error
	require.NotPanics(
		t,
		func() { _, err = host.Summarize(t.Context(), contexty.SummaryRequest{Messages: msgs, MaxTokens: 5}) },
	)
	// Assert.
	require.Error(t, err)
	require.Zero(t, host.calls)
}

func (h *batchHost) single(ctx context.Context, req contexty.SummaryRequest) (contexty.Message, int, error) {
	if _, err := validatedPairs(req.Messages); err != nil {
		return contexty.Message{}, 0, err
	}
	_, input, err := h.assemble(ctx, req.Messages)
	if err != nil || input+5 > 20 {
		return contexty.Message{}, input, err
	}
	result, err := h.issue(ctx, [][]contexty.Message{req.Messages}, req.MaxTokens)
	return result, input, err
}

func TestSingleInvalid(t *testing.T) {
	for _, edit := range []string{"id", "text"} {
		t.Run(edit, func(t *testing.T) {
			// Arrange.
			host := &batchHost{}
			msgs := batchRounds([]int{6, 4})
			if edit == "id" {
				msgs[0].ID = ""
			} else {
				part := msgs[3].Parts[0].(contexty.ToolResultPart)
				part.Payload = contexty.TextPayload("")
				msgs[3].Parts[0] = part
			}
			// Act.
			var err error
			require.NotPanics(
				t,
				func() { _, _, err = host.single(t.Context(), contexty.SummaryRequest{Messages: msgs, MaxTokens: 5}) },
			)
			// Assert.
			require.Error(t, err)
			require.Zero(t, host.calls)
		})
	}
}

func validatedPairs(messages []contexty.Message) ([]contexty.ToolRoundObservation, error) {
	rounds, err := contexty.InspectToolRoundStates(messages, nil)
	if err != nil {
		return nil, err
	}
	end := 0
	seen := map[string]bool{}
	for _, msg := range messages {
		if msg.ID == "" || seen[msg.ID] {
			return nil, errDenied
		}
		seen[msg.ID] = true
	}
	for _, r := range rounds {
		if !batchPair(messages, r, end) {
			return nil, errDenied
		}
		end = r.End + 1
	}
	if end == 0 || end != len(messages) {
		return nil, errDenied
	}
	return rounds, nil
}
