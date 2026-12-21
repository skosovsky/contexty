package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/skosovsky/contexty"
)

func TestProjectedPrefix(t *testing.T) {
	// Arrange.
	ctx := context.Background()
	first, err := measureProjection(ctx, "Policy.", "Question?", nil)
	require.NoError(t, err)
	// Act.
	tail, err := measureProjection(ctx, "Policy.", "Modified?", &first.report.Manifest)
	require.NoError(t, err)
	changed, err := measureProjection(ctx, "Revised.", "Modified?", &first.report.Manifest)
	require.NoError(t, err)
	// Assert.
	require.Empty(t, tail.report.FirstAffectedBoundary)
	require.NotEqual(t, first.report.TailDigest, tail.report.TailDigest)
	require.Equal(t, first.prefix, tail.prefix)
	require.NotEqual(t, first.wire, tail.wire)
	require.Equal(t, "instruction", changed.report.FirstAffectedBoundary)
	require.NotEqual(t, first.prefix, changed.prefix)
	require.NotZero(t, first.runes)
	require.Positive(t, first.bytes)
	require.Equal(t, contexty.RoleDeveloper, first.role)
	t.Logf("runes=%d bytes=%d exact repeats=1/2", first.runes, first.bytes)
}
