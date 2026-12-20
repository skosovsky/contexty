package chat

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/skosovsky/prompty"

	"github.com/skosovsky/contexty"
)

// This host stores receipts separately from editable requests. It serializes
// writers per conversation and blocks reads until a staged receipt is confirmed.
type receipt struct {
	result     string
	version    int64
	mandatory  []string
	revisions  []contexty.ContentRef
	wireDigest string
	confirmed  bool
}

func receiptDigest(records []Record) (string, error) {
	messages := make([]prompty.ChatMessage, len(records))
	for i, record := range records {
		messages[i] = record.Message
	}
	wire, err := requestWire(prompty.NewExecution(messages))
	if err != nil {
		return "", err
	}
	return digest(wire), nil
}

func (r receipt) verifyWire(m Mapper, messages []contexty.Message, now time.Time) error {
	records, err := m.Export(messages, r.mandatory, now)
	if err != nil {
		return err
	}
	actual, err := receiptDigest(records)
	if err != nil || actual != r.wireDigest {
		return ErrStaleExecution
	}
	return nil
}

func (r receipt) check(m Mapper, version int64, p Prepared, messages []contexty.Message, now time.Time) error {
	if !r.confirmed || version != r.version || !slices.Equal(p.Mandatory, r.mandatory) ||
		len(r.revisions) == 0 || r.revisions[len(r.revisions)-1].ID != r.result ||
		len(p.Source) < len(r.revisions) || !slices.Equal(p.Source[:len(r.revisions)], r.revisions) {
		return ErrStaleExecution
	}
	if err := m.ValidatePrepared(p, messages, now); err != nil {
		return err
	}
	return r.verifyWire(m, messages[:len(r.revisions)], now)
}

func stageReceipt(
	m Mapper,
	sent Prepared,
	state contexty.ConversationState,
	turn contexty.Message,
	response *prompty.Response,
	now time.Time,
) (receipt, error) {
	prefix := append(state.Segment(contexty.SegmentSystem), state.Segment(contexty.SegmentHistory)...)
	prefix = append(prefix, turn)
	if err := m.ValidatePrepared(sent, prefix, now); err != nil {
		return receipt{}, err
	}
	assistant, err := response.AssistantMessage()
	if err != nil {
		return receipt{}, err
	}
	id := turn.ID + ":result"
	result, ids, err := m.Import([]Record{{ID: id, Message: assistant}}, now)
	if err != nil {
		return receipt{}, err
	}
	// Match the terminal binding without changing the already sent prefix.
	for i, extension := range result[0].Extensions {
		if statePart, ok := extension.(contexty.OpaqueState); ok {
			statePart.Binding.Prefix = slices.Clone(sent.Source)
			statePart.Binding.Boundary = turn.ID
			result[0].Extensions[i] = statePart
		}
	}
	mandatory := slices.Concat(sent.Mandatory, ids)
	records, err := m.Export(append(prefix, result...), mandatory, now)
	if err != nil {
		return receipt{}, err
	}
	wireDigest, err := receiptDigest(records)
	if err != nil {
		return receipt{}, err
	}
	ref, err := contexty.MessageContentRef(result[0], m.Codec)
	if err != nil {
		return receipt{}, err
	}
	return receipt{
		wireDigest: wireDigest,
		result:     id,
		version:    state.Version() + 1,
		mandatory:  mandatory,
		revisions:  append(slices.Clone(sent.Source), ref),
	}, nil
}

func (r receipt) confirm(m Mapper, state contexty.ConversationState, now time.Time) (receipt, error) {
	messages := append(state.Segment(contexty.SegmentSystem), state.Segment(contexty.SegmentHistory)...)
	if state.Version() != r.version || len(messages) != len(r.revisions) {
		return receipt{}, ErrStaleExecution
	}
	if err := r.verifyWire(m, messages, now); err != nil {
		return receipt{}, err
	}
	for i, message := range messages {
		ref, err := contexty.MessageContentRef(message, m.Codec)
		if err != nil || ref != r.revisions[i] {
			return receipt{}, ErrStaleExecution
		}
	}
	r.confirmed = true
	return r, nil
}

func TestHostReceipt(t *testing.T) {
	// Arrange. The dispatch snapshot is private to the host.
	m := fixtureMapper()
	now := time.Unix(100, 0)
	store := contexty.NewMemoryConversationStateStore(
		contexty.WithMemoryStateCodec(
			contexty.ConversationCodec{Extensions: m.Codec.Extensions, OpaqueProfile: m.Profile},
		),
	)
	messages, _ := mustImport(t, m, []Record{plainRecord("turn", prompty.RoleUser, "question")})
	turn := messages[0]
	sent := prepareProjection(t, m, messages, nil)
	native := stateRecords(m)[2].Message
	response := prompty.NewResponse(native.Content)
	response.ProviderState = native.ProviderState
	state, err := store.LoadState(t.Context(), "conversation")
	if err != nil {
		t.Fatal(err)
	}
	// Act. The staged record predates any selection and is unusable until read-back.
	staged, err := stageReceipt(m, sent, state, turn, response, now)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.CommitTerminal(
		t.Context(),
		store,
		"conversation",
		state.Version(),
		turn,
		response,
		true,
		now,
	); err != nil {
		t.Fatal(err)
	}
	saved, err := store.LoadState(t.Context(), "conversation")
	if err != nil {
		t.Fatal(err)
	}
	confirmed, err := staged.confirm(m, saved, now)
	if err != nil {
		t.Fatal(err)
	}
	history := saved.Segment(contexty.SegmentHistory)
	full := prepareProjection(t, m, history, confirmed.mandatory)
	cut := prepareProjection(t, m, history[:1], nil)
	// Assert.
	if confirmed.result != "turn:result" || !slices.Equal(confirmed.mandatory, []string{"state:turn:result"}) ||
		confirmed.check(m, saved.Version(), full, history, now) != nil {
		t.Fatal("missing confirmed state")
	}
	if staged.check(m, saved.Version(), full, history, now) == nil ||
		confirmed.check(m, state.Version(), full, history, now) == nil ||
		confirmed.check(m, saved.Version(), cut, history[:1], now) == nil {
		t.Fatal("unconfirmed or truncated continuation")
	}
	if _, err = staged.confirm(m, state, now); err == nil {
		t.Fatal("wrong version")
	}
	turn.Parts = []contexty.ContentPart{contexty.TextPart{Text: "changed"}}
	if _, err = stageReceipt(m, sent, state, turn, response, now); err == nil {
		t.Fatal("sent prefix differs")
	}
}

func TestReceiptExactPrefix(t *testing.T) {
	for _, test := range []string{"native", "tight"} {
		t.Run(test, func(t *testing.T) {
			checkReceiptPrefix(t, test)
		})
	}
}

func checkReceiptPrefix(t *testing.T, test string) {
	t.Helper()
	// Arrange.
	m := fixtureMapper()
	now := time.Unix(100, 0)
	messages, _ := mustImport(t, m, []Record{plainRecord("turn", prompty.RoleUser, "question")})
	if test == "native" {
		messages[0] = contexty.TextMessage(contexty.RoleUser, "question")
		messages[0].ID = "turn"
	}
	sent := prepareProjection(t, m, messages, nil)
	if test == "tight" {
		var err error
		sent, err = m.Prepare(messages, nil, ByteBudget{Window: sent.Report.Bytes + 1024, Output: 1024}, now)
		if err != nil {
			t.Fatal(err)
		}
	}
	native := stateRecords(m)[2].Message
	response := prompty.NewResponse(native.Content)
	response.ProviderState = native.ProviderState
	store := contexty.NewMemoryConversationStateStore(
		contexty.WithMemoryStateCodec(
			contexty.ConversationCodec{Extensions: m.Codec.Extensions, OpaqueProfile: m.Profile},
		),
	)
	// Act.
	staged, err := stageReceipt(m, sent, contexty.EmptyState(), messages[0], response, now)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.CommitTerminal(t.Context(), store, "thread", 0, messages[0], response, true, now); err != nil {
		t.Fatal(err)
	}
	saved, err := store.LoadState(t.Context(), "thread")
	if err != nil {
		t.Fatal(err)
	}
	// Assert.
	if _, err = staged.confirm(m, saved, now); err != nil {
		t.Fatal(err)
	}
}

func TestReceiptWire(t *testing.T) {
	// Arrange. A hand-built call has no native argument hint.
	m := fixtureMapper()
	now := time.Unix(100, 0)
	prefix, _ := mustImport(t, m, lookupPair())
	prefix[0].Extensions = nil
	turn := contexty.TextMessage(contexty.RoleUser, "question")
	turn.ID = "turn"
	messages := append(slices.Clone(prefix), turn)
	sent := prepareProjection(t, m, messages, nil)
	native := stateRecords(m)[2].Message
	response := prompty.NewResponse(native.Content)
	response.ProviderState = native.ProviderState
	// Recreate the committed snapshot using the real terminal writer.
	store := contexty.NewMemoryConversationStateStore(
		contexty.WithMemoryStateCodec(
			contexty.ConversationCodec{Extensions: m.Codec.Extensions, OpaqueProfile: m.Profile},
		),
	)
	if err := store.CommitState(
		t.Context(),
		"thread",
		0,
		contexty.ConversationDelta{
			Operation: contexty.DeltaAppendMessages,
			Segment:   contexty.SegmentHistory,
			Messages:  prefix,
		},
	); err != nil {
		t.Fatal(err)
	}
	state, err := store.LoadState(t.Context(), "thread")
	if err != nil {
		t.Fatal(err)
	}
	staged, err := stageReceipt(m, sent, state, turn, response, now)
	if err != nil {
		t.Fatal(err)
	}
	if err = m.CommitTerminal(t.Context(), store, "thread", state.Version(), turn, response, true, now); err != nil {
		t.Fatal(err)
	}
	saved, err := store.LoadState(t.Context(), "thread")
	if err != nil {
		t.Fatal(err)
	}
	confirmed, err := staged.confirm(m, saved, now)
	if err != nil {
		t.Fatal(err)
	}
	// Act.
	edited := saved.Segment(contexty.SegmentHistory)
	call := edited[0].Parts[0].(contexty.ToolCallPart)
	call.Arguments = contexty.JSONPayload("{ }")
	edited[0].Parts[0] = call
	prepared := prepareProjection(t, m, edited, confirmed.mandatory)
	// Assert.
	if !slices.Equal(prepared.Source, confirmed.revisions) ||
		confirmed.check(m, saved.Version(), prepared, edited, now) == nil {
		t.Fatal("changed original arguments")
	}
}

func TestExpiryOffsetSeconds(t *testing.T) {
	// Arrange.
	m := fixtureMapper()
	now := time.Unix(100, 0)
	expiry := now.Add(time.Minute).In(time.FixedZone("offset", 30))
	records := stateRecords(m)
	records[2].Message.ProviderState[0].Envelope.ExpiresAt = &expiry
	// Act.
	messages, ids, err := m.Import(records, now)
	// Assert.
	if err == nil {
		_, exportErr := m.Export(messages, ids, expiry)
		t.Fatalf("lossy expiry accepted, export at expiry: %v", exportErr)
	}
	if !errors.Is(err, ErrUnsupported) || len(messages)+len(ids) != 0 {
		t.Fatal(err)
	}
}

func TestExpiryWholeMinutes(t *testing.T) {
	// Arrange.
	m := fixtureMapper()
	now := time.Unix(100, 0)
	expiry := now.Add(time.Minute + 123).In(time.FixedZone("offset", -90*60))
	records := stateRecords(m)
	records[2].Message.ProviderState[0].Envelope.ExpiresAt = &expiry

	// Act.
	messages, ids, err := m.Import(records, now)
	if err != nil {
		t.Fatal(err)
	}
	out, err := m.Export(messages, ids, expiry.Add(-time.Nanosecond))
	expired, expiryErr := m.Export(messages, ids, expiry)

	// Assert.
	if err != nil || len(out) != 3 || len(out[2].Message.ProviderState) != 1 {
		t.Fatal(err)
	}
	got := out[2].Message.ProviderState[0].Envelope.ExpiresAt
	if got == nil || !got.Equal(expiry) || got.Format(time.RFC3339Nano) != expiry.Format(time.RFC3339Nano) {
		t.Fatalf("expiry changed: %v", got)
	}
	if expiryErr == nil || len(expired) != 0 {
		t.Fatal("export at expiry")
	}
}

func TestEditedExpiry(t *testing.T) {
	// Arrange.
	m := fixtureMapper()
	now := time.Unix(100, 0).UTC()
	expiry := now.Add(time.Minute).In(time.FixedZone("offset", 3600))
	records := stateRecords(m)
	records[2].Message.ProviderState[0].Envelope.ExpiresAt = &expiry
	messages, ids, err := m.Import(records, now)
	if err != nil {
		t.Fatal(err)
	}
	p, err := m.Prepare(messages, ids, ByteBudget{Window: 65536, Output: 1024}, now)
	if err != nil {
		t.Fatal(err)
	}
	edited := expiry.Add(-30 * time.Second).In(time.FixedZone("offset", 3630))
	p.Execution.Messages[2].ProviderState[0].Envelope.ExpiresAt = &edited

	// Act.
	err = m.ValidatePrepared(p, messages, now)

	// Assert.
	if !errors.Is(err, ErrUnsupported) {
		t.Fatalf("inexact prepared expiry: %v", err)
	}
}
