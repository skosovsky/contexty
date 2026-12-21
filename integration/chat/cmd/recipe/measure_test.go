package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/skosovsky/prompty"

	c "github.com/skosovsky/contexty"
	"github.com/skosovsky/contexty/integration/chat"
)

func fixture(t *testing.T, profile prompty.ProfileIdentity, media bool) (chat.Mapper, []c.Message, chat.Prepared) {
	t.Helper()
	m := chat.NewMapper(profile)
	records := []chat.Record{}
	for _, item := range []struct {
		id   string
		role prompty.Role
		text string
	}{
		{"policy", prompty.RoleDeveloper, "Policy."}, {"summary", prompty.RoleAssistant, "Summary: 42."}, {"blob", prompty.RoleUser, "Preview [blob/r1]."}, {"turn", prompty.RoleUser, "Question?"},
	} {
		records = append(
			records,
			chat.Record{
				ID: item.id,
				Message: prompty.ChatMessage{
					Role:    item.role,
					Content: []prompty.ContentPart{prompty.TextPart{Text: item.text}},
				},
			},
		)
	}
	if media {
		records[3].Message.Content = append(
			records[3].Message.Content,
			prompty.MediaPart{MediaType: "image", MIMEType: "image/png", Data: []byte{1, 2, 3}},
		)
	}
	now := time.Unix(100, 0)
	messages, ids, err := m.Import(records, now)
	must(t, err)
	prepared, err := m.Prepare(messages, ids, chat.ByteBudget{Window: 10000, Output: 5, Overhead: 3}, now)
	must(t, err)
	return m, messages, prepared
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func tool(t *testing.T) prompty.ToolDefinition {
	t.Helper()
	schema, err := prompty.MapToJSONDocument(map[string]any{"type": "object", "properties": map[string]any{}})
	must(t, err)
	return prompty.ToolDefinition{Name: "lookup", Description: "Read the approved report", Parameters: schema}
}

func TestAdmission(t *testing.T) {
	// Arrange. Pin the original report to a concrete request and profile.
	now := time.Unix(100, 0)
	profile := prompty.ProfileIdentity{
		Provider: "gemini",
		Model:    "gemini-4-neon",
		Endpoint: "https://generativelanguage.googleapis.com",
	}
	m, messages, p := fixture(t, profile, false)
	wire, err := prompty.MarshalExecution(p.Execution, prompty.WirePolicy{State: prompty.StatePreserve})
	must(t, err)
	raw, err := json.Marshal(wire)
	must(t, err)
	budget := chat.ByteBudget{Window: len(raw) + 8, Output: 5, Overhead: 3}
	// Act.
	fit, err := m.Prepare(messages, p.Mandatory, budget, now)
	must(t, err)
	budget.Window--
	_, err = m.Prepare(messages, p.Mandatory, budget, now)
	// Assert.
	if fit.Report.Bytes != len(raw) || fit.Report.EffectiveLimit != len(raw) || !errors.Is(err, chat.ErrBudget) {
		t.Fatal("byte boundary")
	}
	profile.Model = "different"
	if chat.NewMapper(profile).ValidatePrepared(p, messages, now) == nil {
		t.Fatal("changed model")
	}
	m2, media, prior := fixture(t, profile, true)
	media[3].Parts[1].(c.MediaPart).Data[0]++
	if m2.ValidatePrepared(prior, media, now) == nil {
		t.Fatal("changed media")
	}
	schema := tool(t)
	plan, err := assemble(m, p, messages, []prompty.ToolDefinition{schema}, now)
	must(t, err)
	base, err := assemble(m, p, messages, nil, now)
	must(t, err)
	if plan.bytes <= base.bytes || base.bytes <= fit.Report.Bytes || plan.digest == fit.Report.Digest {
		t.Fatal("schema missing")
	}
	calls := 0
	send := func([]byte) { calls++ }
	for _, tc := range []struct {
		bytes, tokens int
		count         *int
		want          error
	}{
		{plan.bytes + 7, 18, new(10), chat.ErrBudget}, {plan.bytes + 8, 17, new(10), chat.ErrBudget}, {plan.bytes + 8, 18, nil, errUnknown},
		{plan.bytes + 8, 18, new(-1), chat.ErrBudget},
	} {
		err = admit(plan, plan.key(), tc.count, tc.bytes, tc.tokens, send)
		if !errors.Is(err, tc.want) {
			t.Fatalf("gate: %v", err)
		}
	}
	wrong := plan.key()
	wrong.profile.Revision = "elsewhere"
	if !errors.Is(admit(plan, wrong, new(10), 10000, 18, send), chat.ErrStaleExecution) {
		t.Fatal("cross-profile count")
	}
	schema.Description = "changed"
	edited, err := assemble(m, p, messages, []prompty.ToolDefinition{schema}, now)
	must(t, err)
	if !errors.Is(admit(edited, plan.key(), new(10), 10000, 18, send), chat.ErrStaleExecution) || calls != 0 {
		t.Fatal("stale count or premature send")
	}
	must(t, admit(plan, plan.key(), new(10), plan.bytes+8, 18, send))
	must(t, admit(plan, plan.key(), new(0), plan.bytes+8, 9, send))
	if calls != 2 {
		t.Fatal("missing versus zero")
	}
	p.Execution.Tools = []prompty.ToolDefinition{schema}
	if m.ValidatePrepared(p, messages, now) == nil {
		t.Fatal("altered execution")
	}
}

var errUnknown = errors.New("host: required count is missing")

const outputTokens = 6

type assembly struct {
	raw     []byte
	digest  string
	bytes   int
	profile c.Descriptor
}

func assemble(
	m chat.Mapper,
	p chat.Prepared,
	messages []c.Message,
	tools []prompty.ToolDefinition,
	now time.Time,
) (assembly, error) {
	if err := m.ValidatePrepared(p, messages, now); err != nil {
		return assembly{}, err
	}
	exec := p.Execution.Clone()
	exec.Tools = tools
	exec.ModelOptions.MaxTokens = new(int64(outputTokens))
	wire, err := prompty.MarshalExecution(exec, prompty.WirePolicy{State: prompty.StatePreserve})
	if err != nil {
		return assembly{}, err
	}
	raw, err := json.Marshal(wire)
	if err != nil {
		return assembly{}, err
	}
	return assembly{raw, fingerprint(raw), len(raw), p.Report.Profile}, nil
}

// The only retained execution is the serialized snapshot. Each translation
// starts from a fresh restoration, never from mutable host tools.
func (a assembly) restore() (*prompty.PromptExecution, error) {
	if len(a.raw) != a.bytes || fingerprint(a.raw) != a.digest {
		return nil, chat.ErrStaleExecution
	}
	var wire prompty.PromptExecutionWire
	if err := json.Unmarshal(a.raw, &wire); err != nil {
		return nil, err
	}
	exec, err := prompty.UnmarshalExecution(wire)
	if err != nil {
		return nil, err
	}
	if exec.ModelOptions == nil || exec.ModelOptions.MaxTokens == nil || *exec.ModelOptions.MaxTokens != outputTokens {
		return nil, chat.ErrStaleExecution
	}
	return exec, nil
}

type countKey struct {
	profile c.Descriptor
	digest  string
}

func (a assembly) key() countKey    { return countKey{a.profile, a.digest} }
func fingerprint(raw []byte) string { return fmt.Sprintf("%x", sha256.Sum256(raw)) }

// This local transport consumes exactly the immutable prompty JSON snapshot.
// The isolated owner test separately binds provider-native request bytes.
func admit(plan assembly, countDigest countKey, count *int, byteWindow, tokenWindow int, send func([]byte)) error {
	if _, err := plan.restore(); err != nil || plan.key() != countDigest {
		return chat.ErrStaleExecution
	}
	if count == nil {
		return errUnknown
	}
	const byteReserve = 5 + 3
	const tokenReserve = outputTokens + 2
	if byteWindow < byteReserve || tokenWindow < tokenReserve || plan.bytes > byteWindow-byteReserve || *count < 0 ||
		*count > tokenWindow-tokenReserve {
		return chat.ErrBudget
	}
	send(append([]byte(nil), plan.raw...))
	return nil
}
