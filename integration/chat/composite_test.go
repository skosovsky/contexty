package chat

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/skosovsky/prompty"

	"github.com/skosovsky/contexty"
)

func TestCompositeRound(t *testing.T) {
	// Arrange.
	m := compositeMapper()
	now := time.Unix(100, 0)
	input := stateRecords(m)
	scan := []byte{0, 255, 1}
	parts := []prompty.ContentPart{
		prompty.TextPart{Text: "answer"},
		prompty.MediaPart{MediaType: "image", MIMEType: "image/png", Data: scan},
		prompty.TextPart{Text: "explanation"},
	}
	call := plainRecord("call", prompty.RoleAssistant, "")
	call.Message.Content[0] = prompty.ToolCallPart{ID: "a", Name: "read", Args: "{}"}
	result := plainRecord("result", prompty.RoleTool, "")
	result.Message.Content[0] = prompty.ToolResultPart{ToolCallID: "a", Name: "read", Content: parts, IsError: true}
	input = append(input, call, result)
	original, err := compositeWire(input)
	if err != nil {
		t.Fatal(err)
	}
	if ms, ids, importErr := m.Import(input, now); !errors.Is(importErr, ErrUnsupported) || ms != nil || ids != nil {
		t.Fatal(importErr)
	}

	// Act.
	messages, seal, err := importComposite(m, input, now)
	if err != nil {
		t.Fatal(err)
	}
	selected, err := seal.project(m, messages, len(original), now)
	if err != nil || !bytes.Equal(selected, original) {
		t.Fatal("selection", err)
	}
	snapshot := contexty.EmptySnapshot().WithSegment(contexty.SegmentHistory, messages)
	scan[0] = 7
	parts[0], parts[2] = parts[2], parts[0]
	input[4].SourceRefs[0].ID = "changed"
	messages[4].Extensions[len(messages[4].Extensions)-1].(composite).Wire[0] = 0
	data, err := contexty.MarshalMessages(
		snapshot.Segment(contexty.SegmentHistory),
		contexty.MessageCodec{Extensions: m.Codec.Extensions},
	)
	if err != nil {
		t.Fatal(err)
	}
	restarted := compositeMapper()
	restored, err := contexty.UnmarshalMessages(data, contexty.MessageCodec{Extensions: restarted.Codec.Extensions})
	if err != nil {
		t.Fatal(err)
	}
	out, err := seal.project(restarted, restored, len(original), now)

	// Assert.
	if err != nil || !bytes.Equal(out, original) || restored[4].SourceRefs[0].ID != "result" {
		t.Fatal("restart", err)
	}
	t.Logf("native=%d selected=%d stored=%d projected=%d", len(original), len(selected), len(data), len(out))
	if _, err = contexty.UnmarshalMessages(
		data,
		contexty.MessageCodec{Extensions: fixtureMapper().Codec.Extensions},
	); err == nil {
		t.Fatal("missing codec")
	}
	if issued, missingErr := seal.project(
		fixtureMapper(),
		restored,
		len(original),
		now,
	); missingErr == nil ||
		issued != nil {
		t.Error("issued without registered codec")
	}
	extensions := restored[4].Extensions
	var part prompty.ContentPartWire
	if err = json.Unmarshal(
		extensions[len(extensions)-1].(composite).Wire,
		&part,
	); err != nil || part.Type != prompty.ContentPartWireToolResult ||
		len(part.Content) != 3 {
		t.Error("extension must contain just the tool result")
	}
	checkRoundEdits(t, snapshot, seal, restarted, len(original), now)
}

func checkRoundEdits(
	t *testing.T,
	snapshot contexty.ConversationState,
	seal roundSeal,
	restarted Mapper,
	size int,
	now time.Time,
) {
	t.Helper()
	for _, edit := range []string{"order", "call", "signature", "limit", "position", "source", "partial"} {
		t.Run(edit, func(t *testing.T) {
			// Arrange.
			changed := snapshot.Segment(contexty.SegmentHistory)
			limit := size
			switch edit {
			case "order":
				idx := len(changed[4].Extensions) - 1
				v := changed[4].Extensions[idx].(composite)
				if !bytes.Contains(v.Wire, []byte("answer")) || !bytes.Contains(v.Wire, []byte("explanation")) {
					t.Fatal("missing parts")
				}
				v.Wire = bytes.ReplaceAll(v.Wire, []byte("answer"), []byte("temporary"))
				v.Wire = bytes.ReplaceAll(v.Wire, []byte("explanation"), []byte("answer"))
				v.Wire = bytes.ReplaceAll(v.Wire, []byte("temporary"), []byte("explanation"))
				changed[4].Extensions[idx] = v
			case "call":
				changed[3].Parts[0] = contexty.ToolCallPart{
					ID:        "b",
					Name:      "read",
					Arguments: contexty.JSONPayload("{}"),
				}
			case "signature":
				changed[2].Extensions = nil
			case "limit":
				limit--
			case "position":
				changed[3], changed[4] = changed[4], changed[3]
			case "source":
				changed[4].SourceRefs[0].ID = "other"
			case "partial":
				changed = changed[:4]
			}
			// Act.
			wire, projectErr := seal.project(restarted, changed, limit, now)
			// Assert.
			if edit == "limit" && !errors.Is(projectErr, ErrBudget) {
				t.Fatal(projectErr)
			}
			if projectErr == nil || wire != nil {
				t.Fatal("issued altered round")
			}
		})
	}
}

// This test host accepts one final tool result at part zero. The native
// execution owns the ordering. A shorter text view only supports selection.
type composite struct {
	Wire []byte `json:"wire"`
}

func (composite) ExtensionType() string                { return "example/result/v1" }
func (v composite) CloneExtension() contexty.Extension { return composite{bytes.Clone(v.Wire)} }
func compositeMapper() Mapper {
	m := fixtureMapper()
	m.Codec.Extensions.Register(composite{}.ExtensionType(), func(data []byte) (contexty.Extension, error) {
		var v composite
		err := json.Unmarshal(data, &v)
		return v, err
	})
	return m
}

func compositeWire(records []Record) ([]byte, error) {
	native := make([]prompty.ChatMessage, len(records))
	for j, r := range records {
		native[j] = r.Message
	}
	return requestWire(prompty.NewExecution(native))
}

// Kept by the host independently of the editable snapshot.
type roundSeal struct {
	revisions   []contexty.ContentRef
	required    []string
	call, exact string
}

func importComposite(m Mapper, input []Record, now time.Time) ([]contexty.Message, roundSeal, error) {
	if len(input) < 2 {
		return nil, roundSeal{}, ErrUnsupported
	}
	last := len(input) - 1
	msg := input[last].Message
	if msg.Role != prompty.RoleTool || len(msg.Content) != 1 {
		return nil, roundSeal{}, ErrUnsupported
	}
	result, ok := msg.Content[0].(prompty.ToolResultPart)
	if !ok || len(result.Content) != 3 {
		return nil, roundSeal{}, ErrUnsupported
	}
	_, first := result.Content[0].(prompty.TextPart)
	_, scan := result.Content[1].(prompty.MediaPart)
	_, final := result.Content[2].(prompty.TextPart)
	if !first || !scan || !final {
		return nil, roundSeal{}, ErrUnsupported
	}
	wire, err := compositeWire(input)
	if err != nil {
		return nil, roundSeal{}, err
	}
	short := slices.Clone(input)
	result.Content = result.Content[:1:1]
	short[last].Message.Content = []prompty.ContentPart{result}
	messages, ids, err := m.Import(short, now)
	if err != nil {
		return nil, roundSeal{}, err
	}
	if _, err = m.Export(messages, ids, now); err != nil {
		return nil, roundSeal{}, err
	}
	var original prompty.PromptExecutionWire
	if err = json.Unmarshal(wire, &original); err != nil {
		return nil, roundSeal{}, err
	}
	part, err := json.Marshal(original.Messages[last].Content[0])
	if err != nil {
		return nil, roundSeal{}, err
	}
	messages[last].Extensions = append(messages[last].Extensions, composite{part})
	seal := roundSeal{required: slices.Clone(ids), call: result.ToolCallID, exact: digest(wire)}
	for _, message := range messages {
		ref, refErr := contexty.MessageContentRef(message, m.Codec)
		if refErr != nil {
			return nil, roundSeal{}, refErr
		}
		seal.revisions = append(seal.revisions, ref)
	}
	return messages, seal, nil
}

func (s roundSeal) project(m Mapper, messages []contexty.Message, limit int, now time.Time) ([]byte, error) {
	if len(messages) < 2 || len(messages) != len(s.revisions) {
		return nil, ErrStaleExecution
	}
	for j, message := range messages {
		ref, err := contexty.MessageContentRef(message, m.Codec)
		if err != nil || ref != s.revisions[j] {
			return nil, ErrStaleExecution
		}
	}
	last := len(messages) - 1
	out, err := s.rebuild(m, messages, last, now)
	if err != nil {
		return nil, err
	}
	if digest(out) != s.exact {
		return nil, ErrStaleExecution
	}
	if len(out) > limit {
		return nil, ErrBudget
	}
	return out, nil
}

func (s roundSeal) rebuild(m Mapper, messages []contexty.Message, last int, now time.Time) ([]byte, error) {
	// Require a working decoder even when a different mapper restored the snapshot.
	encoded, err := m.Codec.Marshal(messages[last])
	if err != nil {
		return nil, err
	}
	var decoded contexty.Message
	if err = m.Codec.Unmarshal(encoded, &decoded); err != nil {
		return nil, err
	}
	ext := decoded.Extensions
	if len(ext) == 0 {
		return nil, ErrStaleExecution
	}
	native, ok := ext[len(ext)-1].(composite)
	if !ok {
		return nil, ErrStaleExecution
	}
	short := slices.Clone(messages)
	short[last] = decoded
	short[last].Extensions = ext[:len(ext)-1]
	records, err := m.Export(short, s.required, now)
	if err != nil {
		return nil, err
	}
	base, err := compositeWire(records)
	if err != nil {
		return nil, err
	}
	var wire prompty.PromptExecutionWire
	if err = json.Unmarshal(base, &wire); err != nil {
		return nil, err
	}
	var result prompty.ContentPartWire
	if err = json.Unmarshal(
		native.Wire,
		&result,
	); err != nil || result.Type != prompty.ContentPartWireToolResult ||
		result.ToolCallID != s.call {
		return nil, ErrStaleExecution
	}
	wire.Messages[last].Content[0] = result
	exec, err := prompty.UnmarshalExecution(wire)
	if err != nil {
		return nil, err
	}
	return requestWire(exec)
}
