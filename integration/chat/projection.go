package chat

import (
	"encoding/json"
	"reflect"
	"unicode/utf8"

	"github.com/skosovsky/prompty"

	"github.com/skosovsky/contexty"
)

// Import can hold a fragment. Only a complete ordered projection is dispatchable.
func validateRounds(messages []contexty.Message) error {
	rounds, err := contexty.InspectToolRoundStates(messages, nil)
	if err != nil {
		return err
	}
	for _, round := range rounds {
		if round.State != contexty.ToolRoundComplete {
			return contexty.ErrInvalidToolRound
		}
	}
	seen := make(map[string]bool, len(messages))
	for _, message := range messages {
		if !validRecordIdentity(message.ID, message.SourceRefs) || seen[message.ID] {
			return ErrUnsupported
		}
		seen[message.ID] = true
	}
	return nil
}

func requiresContinuation(message prompty.ChatMessage) bool {
	for _, part := range message.ProviderState {
		if part.Envelope.Required {
			return true
		}
	}
	for _, annotation := range message.MessageAnnotations {
		if annotation.Required {
			return true
		}
	}
	return false
}

// The host authenticates the imported metadata. This only detects stale bindings.
func annotationBinding(
	id string,
	refs []contexty.SourceRef,
	wire []byte,
	annotations []prompty.MessageAnnotation,
	states []prompty.PartState,
) string {
	identity, err := json.Marshal(struct {
		States      []prompty.PartState         `json:"states,omitempty"`
		Annotations []prompty.MessageAnnotation `json:"annotations,omitempty"`
		ID          string                      `json:"id"`
		Sources     []contexty.SourceRef        `json:"sources,omitempty"`
	}{ID: id, Sources: refs, Annotations: annotations, States: states})
	if err != nil {
		return ""
	}
	return digest(append(identity, wire...))
}

func (d decodedMessage) validateAnnotations(message contexty.Message) error {
	whole := len(d.native.MessageAnnotations) > 0
	if !whole && len(d.native.Annotations) == 0 && d.binding == "" {
		return nil
	}
	if d.binding == "" || d.originalRole != message.Role || len(message.Parts) != len(d.hints) ||
		d.binding != annotationBinding(
			message.ID,
			message.SourceRefs,
			d.wire,
			d.native.MessageAnnotations,
			d.native.ProviderState,
		) {
		return ErrStaleExecution
	}
	if whole {
		for i := range message.Parts {
			if !d.samePart(message, i) {
				return ErrStaleExecution
			}
		}
	}
	for _, a := range d.native.Annotations {
		if !d.samePart(message, a.PartIndex) {
			return ErrStaleExecution
		}
	}
	return nil
}

func (d decodedMessage) samePart(message contexty.Message, index int) bool {
	if index < 0 || index >= len(d.hints) {
		return false
	}
	hint := d.hints[index]
	original, err := importPart(hint)
	if err != nil || reflect.TypeOf(original) != reflect.TypeOf(message.Parts[index]) {
		return false
	}
	projected, err := exportPart(message.Parts[index], hint)
	return err == nil && reflect.DeepEqual(projected, hint)
}

func validRecordIdentity(id string, refs []contexty.SourceRef) bool {
	if id == "" || !utf8.ValidString(id) {
		return false
	}
	for _, ref := range refs {
		if !utf8.ValidString(ref.ID) || !utf8.ValidString(ref.Namespace) || !utf8.ValidString(ref.Kind) ||
			!utf8.ValidString(ref.CheckpointID) ||
			!utf8.ValidString(ref.URI) {
			return false
		}
	}
	return true
}
