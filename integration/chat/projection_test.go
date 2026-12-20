package chat

import (
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/skosovsky/prompty"

	"github.com/skosovsky/contexty"
)

func lookupPair() []Record {
	call := plainRecord("call", prompty.RoleAssistant, "")
	call.Message.Content = []prompty.ContentPart{prompty.ToolCallPart{ID: "c", Name: "lookup", Args: "{}"}}
	result := plainRecord("result", prompty.RoleTool, "")
	result.Message.Content = []prompty.ContentPart{
		prompty.ToolResultPart{
			ToolCallID: "c",
			Name:       "lookup",
			Content:    []prompty.ContentPart{prompty.TextPart{Text: "item"}},
		},
	}
	return []Record{call, result}
}

func prepareProjection(t *testing.T, m Mapper, messages []contexty.Message, ids []string) Prepared {
	t.Helper()
	p, err := m.Prepare(messages, ids, ByteBudget{Window: 8192}, time.Unix(100, 0))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func assertBlocked(t *testing.T, m Mapper, previous Prepared, edited []contexty.Message, want error) {
	t.Helper()
	now := time.Unix(100, 0)
	calls := 0
	// Act. Try every public projection path, including the previously approved request.
	records, exportErr := m.Export(edited, previous.Mandatory, now)
	p, err := m.Prepare(edited, previous.Mandatory, previous.Report.Budget, now)
	if err == nil {
		calls++
	}
	check := m.ValidatePrepared(previous, edited, now)
	if check == nil {
		calls++
	}
	// Assert.
	if calls != 0 || records != nil || !reflect.DeepEqual(p, Prepared{}) || !errors.Is(exportErr, want) ||
		!errors.Is(err, want) ||
		!errors.Is(check, want) {
		t.Fatal("projection should be blocked", calls, exportErr, err, check)
	}
}

func citedRecord(text, span string) Record {
	r := plainRecord("answer", prompty.RoleAssistant, text)
	r.Message.Annotations = []prompty.PartAnnotation{{PartIndex: 0, Kind: "citation", Value: []byte(span)}}
	return r
}

func TestAuditProjection(t *testing.T) {
	m := fixtureMapper()
	t.Run("orphan", func(t *testing.T) {
		// Arrange.
		pair := lookupPair()
		full, ids := mustImport(t, m, pair)
		previous := prepareProjection(t, m, full, ids)
		fragment, _ := mustImport(t, m, pair[1:])
		turns, _ := mustImport(t, m, []Record{plainRecord("turn", prompty.RoleUser, "next")})
		// Act.
		result, err := m.CompileTurn(
			t.Context(),
			contexty.EmptyState().WithSegment(contexty.SegmentHistory, fragment),
			turns[0],
		)
		// Assert.
		if !errors.Is(err, contexty.ErrInvalidToolRound) || len(result.Payload.History) != 0 {
			t.Fatal("compile", err)
		}
		assertBlocked(t, m, previous, full[1:], contexty.ErrInvalidToolRound)
		duplicate := full[1].Clone()
		duplicate.ID = "duplicate"
		assertBlocked(t, m, previous, append(slices.Clone(full), duplicate), contexty.ErrInvalidToolRound)
		pending, _ := mustImport(t, m, pair[:1])
		states, err := contexty.InspectToolRoundStates(pending, nil)
		if err != nil || len(states) != 1 || states[0].State != contexty.ToolRoundPending {
			t.Fatal("pending storage", err)
		}
		assertBlocked(t, m, previous, pending, contexty.ErrInvalidToolRound)
	})
	t.Run("citation", func(t *testing.T) {
		// Arrange.
		r := citedRecord("Revenue 300", `{"start_index":8,"end_index":11}`)
		full, ids := mustImport(t, m, []Record{r})
		previous := prepareProjection(t, m, full, ids)
		for _, text := range []string{"300", "Revenue 900"} {
			// Act / Assert.
			edited := full[0].Clone()
			edited.Parts[0] = contexty.TextPart{Text: text}
			assertBlocked(t, m, previous, []contexty.Message{edited}, ErrStaleExecution)
		}
		// The host re-verified the new span. Unicode offsets stay opaque.
		for _, fresh := range []Record{citedRecord("300", `{"start_index":0,"end_index":3}`), citedRecord("δοκιμή 🧭", `{"start_index":7,"end_index":8}`)} {
			messages, mandatory := mustImport(t, m, []Record{fresh})
			approved := prepareProjection(t, m, messages, mandatory)
			if !reflect.DeepEqual(approved.Execution.Messages[0], fresh.Message) {
				t.Fatal("changed citation")
			}
		}
	})
}

func TestAnnotationCarrier(t *testing.T) {
	// Arrange.
	m := fixtureMapper()
	r := citedRecord("300", `{"start":0,"end":3}`)
	r.Message.Content = append(r.Message.Content, prompty.TextPart{Text: "400"})
	messages, ids := mustImport(t, m, []Record{r})
	previous := prepareProjection(t, m, messages, ids)
	for _, edit := range []func(*contexty.Message){
		func(msg *contexty.Message) { msg.Parts[0], msg.Parts[1] = msg.Parts[1], msg.Parts[0] },
		func(msg *contexty.Message) { msg.Role = contexty.RoleUser },
		func(msg *contexty.Message) { msg.ID = "replacement" },
		func(msg *contexty.Message) { msg.SourceRefs[0].ID = "other" },
		func(msg *contexty.Message) { msg.Extensions[0] = Metadata{Wire: msg.Extensions[0].(Metadata).Wire} },
	} {
		// Act.
		changed := messages[0].Clone()
		edit(&changed)
		// Assert.
		assertBlocked(t, m, previous, []contexty.Message{changed}, ErrStaleExecution)
	}
	messages[0].Parts[1] = contexty.TextPart{Text: "new"}
	prepareProjection(t, m, messages, ids)
	r.Message.Annotations = nil
	r.Message.MessageAnnotations = []prompty.MessageAnnotation{{Kind: "message", Value: []byte(`{"ref":1}`)}}
	messages, ids = mustImport(t, m, []Record{r})
	previous = prepareProjection(t, m, messages, ids)
	messages[0].Parts[1] = contexty.TextPart{Text: "new"}
	assertBlocked(t, m, previous, messages, ErrStaleExecution)
}

func mixedProjection(m Mapper) []Record {
	records := stateRecords(m)
	records[1].Message.Content = append(records[1].Message.Content,
		prompty.MediaPart{MediaType: "image", MIMEType: "image/png", Data: []byte{0, 255, 1}},
		prompty.MediaPart{MediaType: "audio", MIMEType: "audio/wav", Data: []byte{7, 0, 128}})
	pair := lookupPair()
	pair[0].Message.Content = append(pair[0].Message.Content, prompty.ToolCallPart{ID: "d", Name: "count", Args: "{}"})
	parallel := plainRecord("parallel", prompty.RoleTool, "")
	parallel.Message.Content = []prompty.ContentPart{
		prompty.ToolResultPart{
			ToolCallID: "d",
			Name:       "count",
			Content:    []prompty.ContentPart{prompty.TextPart{Text: "2"}},
		},
	}
	return append(records, pair[0], parallel, pair[1], plainRecord("tail", prompty.RoleUser, "next"))
}

func TestTrimmedProjectionRestore(t *testing.T) {
	// Arrange a mandatory carrier after media and two parallel calls with reversed results.
	m := fixtureMapper()
	now := time.Unix(100, 0)
	records := mixedProjection(m)
	full, mandatory := mustImport(t, m, records)
	if !slices.Equal(mandatory, []string{"state:carrier"}) {
		t.Fatal("missing mandatory state")
	}
	trimmed := full[:len(full)-1]
	p := prepareProjection(t, m, trimmed, mandatory)
	codec := contexty.ConversationCodec{Extensions: m.Codec.Extensions, OpaqueProfile: m.Profile}
	// Act. Restore both the semantic history and the prepared native execution.
	data, err := codec.Encode(contexty.EmptyState().WithSegment(contexty.SegmentHistory, trimmed))
	if err != nil {
		t.Fatal(err)
	}
	state, err := codec.Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	restored := state.Segment(contexty.SegmentHistory)
	wire, err := prompty.MarshalExecution(p.Execution, prompty.WirePolicy{State: prompty.StatePreserve})
	if err != nil {
		t.Fatal(err)
	}
	p.Execution, err = prompty.UnmarshalExecution(wire)
	if err != nil {
		t.Fatal(err)
	}
	// Assert all native fields, source references and IDs in order.
	out, err := m.Export(restored, mandatory, now)
	if err != nil || !reflect.DeepEqual(records[:len(trimmed)], out) {
		t.Fatal("changed mixed records", err)
	}
	if err = m.ValidatePrepared(p, restored, now); err != nil {
		t.Fatal(err)
	}
	for i, record := range out {
		if !reflect.DeepEqual(record.Message, p.Execution.Messages[i]) {
			t.Fatal("native mismatch", i)
		}
	}
	assertRestoredGates(t, m, p, restored)
}

func assertRestoredGates(t *testing.T, m Mapper, p Prepared, restored []contexty.Message) {
	t.Helper()
	now := time.Unix(100, 0)
	changed := slices.Clone(restored)
	changed[1] = restored[1].Clone()
	changed[1].Parts[1].(contexty.MediaPart).Data[0]++
	if err := m.ValidatePrepared(p, changed, now); err == nil {
		t.Fatal("changed bound image accepted")
	}
	for _, edit := range []func(*Prepared){
		func(v *Prepared) { v.Mandatory = nil },
		func(v *Prepared) { v.Report.Digest = "changed" },
		func(v *Prepared) { v.Execution = nil },
		func(v *Prepared) { v.Execution.Messages[1].Content[2].(prompty.MediaPart).Data[1]++ },
	} {
		bad := p
		edit(&bad)
		if err := m.ValidatePrepared(bad, restored, now); err == nil {
			t.Fatal("stale request accepted")
		}
	}
}

func TestProjectionRecordIdentity(t *testing.T) {
	// Arrange a valid replacement character in a bound source reference.
	m := fixtureMapper()
	records := stateRecords(m)
	records[1].SourceRefs[0].ID = "src\uFFFD"
	records[2].ID = "carrier\uFFFD"
	messages, mandatory := mustImport(t, m, records)
	p := prepareProjection(t, m, messages, mandatory)
	// Act / Assert. Invalid UTF-8 must not normalize to the accepted identity.
	messages[1].SourceRefs[0].ID = "src\xff"
	assertBlocked(t, m, p, messages, ErrUnsupported)
	messages[1].SourceRefs[0].ID = "src\uFFFD"
	messages[2].ID = "carrier\xff"
	assertBlocked(t, m, p, messages, ErrUnsupported)
	r := citedRecord("first", "{}")
	first, ids := mustImport(t, m, []Record{r})
	second, _ := mustImport(t, m, []Record{citedRecord("another", "{}")})
	accepted := prepareProjection(t, m, first, ids)
	assertBlocked(t, m, accepted, append(first, second...), ErrUnsupported)
}

func TestAnnotatedToolArguments(t *testing.T) {
	// Arrange.
	m := fixtureMapper()
	pair := lookupPair()
	pair[0].Message.Annotations = []prompty.PartAnnotation{{Kind: "citation", PartIndex: 0, Value: []byte("{}")}}
	pair[0].Message.Content = []prompty.ContentPart{
		prompty.ToolCallPart{ID: "c", Name: "lookup", Args: `{"n":[{"k":1}]}`},
	}
	messages, ids := mustImport(t, m, pair)
	p := prepareProjection(t, m, messages, ids)
	// Act / Assert. The duplicate name decodes to k in both cases.
	call := messages[0].Parts[0].(contexty.ToolCallPart)
	original := call.Arguments
	call.Arguments = contexty.JSONPayload(`{"n":[{"k":2,"\u006b":1}]}`)
	messages[0].Parts[0] = call
	assertBlocked(t, m, p, messages, ErrStaleExecution)
	call.Arguments = original
	call.ArgumentsBlob = &contexty.BlobDescriptor{
		Object:       contexty.Descriptor{ID: "object", Revision: "1"},
		Digest:       digest([]byte("other")),
		Length:       5,
		MIMEType:     "application/json",
		ScopeRef:     "scope",
		RetentionRef: "retention",
	}
	if err := call.ArgumentsBlob.Validate(); err != nil {
		t.Fatal(err)
	}
	messages[0].Parts[0] = call
	assertBlocked(t, m, p, messages, ErrStaleExecution)
}

func TestMessageAnnotationBindsState(t *testing.T) {
	// Arrange two valid records differing only in optional provider state.
	m := fixtureMapper()
	r := stateRecords(m)[2]
	r.Message.Annotations = nil
	r.Message.MessageAnnotations = []prompty.MessageAnnotation{{Kind: "message", Value: []byte("{}")}}
	r.Message.ProviderState[0].Envelope.Required = false
	with, ids := mustImport(t, m, []Record{r})
	original := prepareProjection(t, m, with, ids)
	r.Message.ProviderState[0].Envelope.Payload[0]++
	other, _ := mustImport(t, m, []Record{r})
	r.Message.ProviderState = nil
	without, _ := mustImport(t, m, []Record{r})
	plain := prepareProjection(t, m, without, ids)
	// Act / Assert. Neither grafting nor deleting an envelope preserves this annotation.
	without[0].Extensions = append(without[0].Extensions, with[0].Extensions[1])
	assertBlocked(t, m, plain, without, ErrStaleExecution)
	with[0].Extensions[1] = other[0].Extensions[1]
	assertBlocked(t, m, original, with, ErrStaleExecution)
	with[0].Extensions = with[0].Extensions[:1]
	assertBlocked(t, m, original, with, ErrStaleExecution)
}

func TestEmptyAnnotatedDocumentRestore(t *testing.T) {
	// Arrange.
	m := fixtureMapper()
	r := plainRecord("empty", prompty.RoleUser, "")
	r.Message.Content = []prompty.ContentPart{
		prompty.MediaPart{MediaType: "document", MIMEType: "text/plain", Data: []byte{}},
	}
	r.Message.MessageAnnotations = []prompty.MessageAnnotation{{Kind: "source", Value: []byte("{}")}}
	messages, ids := mustImport(t, m, []Record{r})
	p := prepareProjection(t, m, messages, ids)
	codec := contexty.ConversationCodec{Extensions: m.Codec.Extensions, OpaqueProfile: m.Profile}
	// Act.
	wire, err := codec.Encode(contexty.EmptyState().WithSegment(contexty.SegmentHistory, messages))
	if err != nil {
		t.Fatal(err)
	}
	saved, err := codec.Decode(wire)
	if err != nil {
		t.Fatal(err)
	}
	// Assert.
	if err = m.ValidatePrepared(p, saved.Segment(contexty.SegmentHistory), time.Unix(100, 0)); err != nil {
		t.Fatal(err)
	}
}

func TestProjectionUnicodeArguments(t *testing.T) {
	// Arrange inputs where a lossy decode would replace a code unit with U+FFFD.
	m := fixtureMapper()
	for _, annotated := range []bool{false, true} {
		records := lookupPair()
		records[0].Message.Content = []prompty.ContentPart{
			prompty.ToolCallPart{ID: "c", Name: "lookup", Args: `{"id":"\uFFFD"}`},
		}
		want := ErrUnsupported
		if annotated {
			records[0].Message.Annotations = []prompty.PartAnnotation{
				{PartIndex: 0, Kind: "citation", Value: []byte("{}")},
			}
			want = ErrStaleExecution
		} else {
			records = append(records, stateRecords(m)[2])
		}
		msgs, ids := mustImport(t, m, records)
		original := prepareProjection(t, m, msgs, ids)
		// Act.
		call := msgs[0].Parts[0].(contexty.ToolCallPart)
		call.Arguments = contexty.JSONPayload(`{"id":"\uD800"}`)
		msgs[0].Parts[0] = call
		// Assert.
		assertBlocked(t, m, original, msgs, want)
	}
}

func TestArgumentUnicodeEscapes(t *testing.T) {
	for input, want := range map[string]bool{
		`{"\ud800":1}`: false, `{"x":"\udfff"}`: false, `["\ud800\u0061"]`: false,
		`{"x":"\udfff\ud800"}`: false, `"\uD83D\uDE00"`: true, `"\\uD800"`: true,
		`{"\uFFFD":"�"}`: true, `{"😀":1,"\ud83d\ude00":2}`: false,
	} {
		// Act.
		got := validArguments([]byte(input))
		// Assert.
		if got != want {
			t.Fatalf("input %s got %t", input, got)
		}
	}
}

func TestMessageAnnotationWithoutParts(t *testing.T) {
	m := fixtureMapper()
	now := time.Unix(100, 0)
	for _, scope := range []*prompty.ProfileIdentity{nil, &m.Destination} {
		// Arrange an annotation-only assistant record.
		r := plainRecord("empty", prompty.RoleAssistant, "")
		r.Message.Content = []prompty.ContentPart{}
		r.Message.MessageAnnotations = []prompty.MessageAnnotation{
			{Kind: "message", Value: []byte("{}"), Scope: scope, Required: scope != nil},
		}
		messages, ids := mustImport(t, m, []Record{r})
		if (len(ids) == 1) != (scope != nil) {
			t.Fatal("wrong mandatory list")
		}
		prepared := prepareProjection(t, m, messages, ids)
		codec := contexty.ConversationCodec{Extensions: m.Codec.Extensions, OpaqueProfile: m.Profile}
		// Act.
		data, err := codec.Encode(contexty.EmptyState().WithSegment(contexty.SegmentHistory, messages))
		if err != nil {
			t.Fatal(err)
		}
		state, err := codec.Decode(data)
		if err != nil {
			t.Fatal(err)
		}
		restored := state.Segment(contexty.SegmentHistory)
		out, err := m.Export(restored, ids, now)
		// Assert.
		if err != nil || len(out) != 1 || len(out[0].Message.Content) != 0 ||
			!reflect.DeepEqual(out[0].Message.MessageAnnotations, r.Message.MessageAnnotations) {
			t.Fatal("annotation-only restore", err)
		}
		if err = m.ValidatePrepared(prepared, restored, now); err != nil {
			t.Fatal(err)
		}
	}
}

func TestProjectionContinuationOwner(t *testing.T) {
	// Arrange distinct optional and required records.
	m := fixtureMapper()
	optional := stateRecords(m)[2]
	optional.ID = "optional"
	optional.Message.ProviderState[0].Envelope.Required = false
	optional.Message.Annotations = nil
	optional.Message.MessageAnnotations = nil
	records := []Record{optional, stateRecords(m)[2]}
	messages, ids := mustImport(t, m, records)
	p := prepareProjection(t, m, messages, ids)
	// Act. After selecting only the optional record, the required record is absent.
	selected := []contexty.Message{messages[0].Clone()}
	envelope := selected[0].Extensions[1].(contexty.OpaqueState)
	envelope.ID = ids[0]
	selected[0].Extensions[1] = envelope
	// Assert.
	assertBlocked(t, m, p, selected, prompty.ErrStateUnavailable)
	assertBlocked(
		t,
		m,
		Prepared{Execution: p.Execution, Report: p.Report, Mandatory: []string{"state:optional"}},
		messages[:1],
		prompty.ErrStateUnavailable,
	)
	assertBlocked(
		t,
		m,
		Prepared{Execution: p.Execution, Report: p.Report, Mandatory: []string{ids[0], ids[0]}},
		messages,
		prompty.ErrStateUnavailable,
	)
	prepareProjection(t, m, messages[:1], nil)
}

func TestAnnotationMediaCarrier(t *testing.T) {
	// Arrange.
	m := fixtureMapper()
	r := plainRecord("empty", prompty.RoleUser, "")
	r.Message.Content = []prompty.ContentPart{
		prompty.MediaPart{MediaType: "image", MIMEType: "image/png"},
	}
	r.Message.MessageAnnotations = []prompty.MessageAnnotation{{Kind: "source", Value: []byte("{}")}}
	messages, ids := mustImport(t, m, []Record{r})
	p := prepareProjection(t, m, messages, ids)
	// Act.
	messages[0].Parts[0] = contexty.ImagePart{}
	// Assert.
	assertBlocked(t, m, p, messages, ErrStaleExecution)
}
