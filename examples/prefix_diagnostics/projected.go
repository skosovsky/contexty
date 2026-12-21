package main

import (
	"context"
	"crypto/sha256"

	"github.com/skosovsky/contexty"
)

const summaryID = "summary"

type projection struct {
	report       contexty.PrefixDiagnosticReport
	prefix, wire [sha256.Size]byte
	role         contexty.Role
	bytes, runes int
}

// These are the final approved projections of the offline host. Only their
// preview enters this request. Replacing it with restored bytes requires a new run.
func measureProjection(
	ctx context.Context,
	policy, tail string,
	previous *contexty.PrefixManifest,
) (projection, error) {
	var empty projection
	messages := []contexty.Message{
		contexty.TextMessage(contexty.RoleDeveloper, policy),
		contexty.TextMessage(contexty.RoleAssistant, "Summary: 42."),
		contexty.TextMessage(contexty.RoleUser, "Preview [blob/r1]."),
		contexty.TextMessage(contexty.RoleUser, tail),
	}
	ids := []string{policyID, summaryID, blobID, turnID}
	for n := range messages {
		messages[n].ID = ids[n]
	}
	recipe := hostRecipe()
	recipe.SupportedHints = nil
	recipe.RequiredHints = nil
	recipe.Authorize = func(ctx context.Context, m contexty.Message) error {
		switch m.ID {
		case policyID, summaryID, blobID, turnID:
			return ctx.Err()
		}
		return contexty.ErrPrefixAdmission
	}
	recipe.Boundaries = []contexty.PrefixBoundary{
		{ID: "instruction", AfterMessageID: policyID},
		{ID: "stable", AfterMessageID: blobID},
	}
	summary, err := contexty.MessageContentRef(messages[1], recipe.Codec)
	if err != nil {
		return empty, err
	}
	original := contexty.TextMessage(contexty.RoleUser, "Original report with 42 units.")
	original.ID = "blob/r1"
	blob, err := contexty.MessageContentRef(original, recipe.Codec)
	if err != nil {
		return empty, err
	}
	recipe.Evidence = []contexty.PrefixProjectionEvidence{
		{MessageID: summaryID, Compaction: &summary},
		{MessageID: blobID, Offload: &blob},
	}
	runes, err := (contexty.CharTokenEstimator{}).Estimate(ctx, messages)
	if err != nil {
		return empty, err
	}
	if runes > inputLimit {
		return empty, contexty.ErrBudgetExceeded
	}
	report, err := contexty.DiagnosePrefix(ctx, messages, recipe, previous)
	if err != nil {
		return empty, err
	}
	wire, offsets, err := renderWire(ctx, messages)
	if err != nil {
		return empty, err
	}
	return projection{
		report: report,
		role:   messages[0].Role,
		runes:  runes,
		bytes:  len(wire),
		wire:   sha256.Sum256(wire),
		prefix: sha256.Sum256(wire[:offsets[blobID]]),
	}, nil
}
