// Offline two-turn conversation with explicit checkpoint publication.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/skosovsky/contexty"
)

const (
	conversation = "chat-1"
	inputLimit   = 1000
	perMessage   = 4
	perPart      = 8
)

var errProjection = errors.New("missing or unapproved prompt text")

func main() {
	if err := run(context.Background(), contexty.NewMemoryConversationStateStore(), os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "conversation stopped")
		os.Exit(1)
	}
}

func run(ctx context.Context, store contexty.ConversationStateStore, out io.Writer) error {
	// An archive, if required, belongs in a separate access-controlled host store.
	if err := publish(
		ctx,
		store,
		out,
		"turn-1",
		"My private account is 123. Help me.",
		"Help with my account.",
	); err != nil {
		return err
	}
	return publish(ctx, store, out, "turn-2", "What happens next?", "What happens next?")
}

func publish(ctx context.Context, store contexty.ConversationStateStore, out io.Writer, id, raw, safe string) error {
	// This demo accepts only two reviewed strings. A real host checks its own policy.
	approved := map[string]string{"turn-1": "Help with my account.", "turn-2": "What happens next?"}
	if safe == "" || safe != approved[id] {
		return errProjection
	}
	turn := contexty.NewCurrentTurn(contexty.TextMessage(contexty.RoleUser, raw)).
		WithPromptSafe(contexty.TextMessage(contexty.RoleUser, safe)).
		WithPersistence(contexty.CurrentTurnPersistPromptSafe)
	// A new engine loads the previously committed history because History is nil.
	engine := contexty.NewEngine(contexty.WithStateStore(store), contexty.WithConversationID(conversation),
		contexty.WithBudgetPipeline(contexty.NewBudgetPipeline(
			contexty.BudgetConfig{Budget: contexty.EffectiveInputBudget(inputLimit)},
			&contexty.FixedEstimator{TokensPerMessage: perMessage, TokensPerContentPart: perPart})))
	result, err := engine.Compile(ctx, contexty.CompileRequest{
		TurnID:                 id,
		CurrentTurn:            &turn,
		IdentityPolicy:         contexty.NewStableMessageIdentityPolicy(conversation),
		RequireDurableIdentity: true,
	})
	if err != nil {
		return err
	}
	checkpoint, err := result.DerivePersistenceState(contexty.DefaultJSONSerializer(), contexty.Descriptor{})
	if err != nil {
		return err
	}
	history := checkpoint.Segment(contexty.SegmentHistory)
	if err = store.CommitState(ctx, conversation, result.NormalizedSnapshot.Version(), contexty.ConversationDelta{
		Operation: contexty.DeltaReplaceSegment, Segment: contexty.SegmentHistory, Messages: history,
	}); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "%s committed, history length %d\n", id, len(history))
	return err
}
