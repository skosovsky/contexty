package main

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"github.com/skosovsky/contexty"
)

const windowSize = 1500

func line(m contexty.Message) string { return "[Пациент]: " + m.TextContent() + "\n" }

// Synthetic plain user messages only. Budget includes role and newline.
func newest(history []contexty.Message) []contexty.Message {
	remaining := windowSize
	for i := range slices.Backward(history) {
		cost := utf8.RuneCountInString(line(history[i]))
		if cost > remaining {
			if i == len(history)-1 {
				text := []rune(history[i].TextContent())
				return []contexty.Message{message(history[i].ID, string(text[:len(text)-(cost-remaining)]))}
			}
			return history[i+1:]
		}
		remaining -= cost
	}
	return history
}

type probe struct {
	inputs            []string
	scopes            []string
	prepares, formats int
	deny              bool
}

func (p *probe) engine() *contexty.Engine {
	return contexty.NewEngine(
		contexty.WithDeferredBlocks(
			contexty.DeferredBlock{Name: "prepare", Resolve: func(context.Context) (contexty.DeferredResult, error) {
				p.prepares++
				return contexty.DeferredResult{}, nil
			}},
		),
		contexty.WithOutputPolicy(
			contexty.OutputPolicy{
				Identity: contexty.Descriptor{ID: "local", Revision: "1"},
				Project: func(_ context.Context, in contexty.OutputPolicyInput) (contexty.AbstractPayload, error) {
					p.scopes = append(p.scopes, string(in.Kind)+"/"+in.Name)
					if p.deny && in.Kind == contexty.ManifestTargetOutput {
						return contexty.AbstractPayload{}, errors.New("denied")
					}
					return in.Payload, nil
				},
			},
		),
	)
}

func (p *probe) target() contexty.CompileTarget {
	return contexty.CompileTarget{
		Name:             "classifier",
		Segments:         []contexty.SegmentName{contexty.SegmentHistory},
		Budget:           budget(10),
		OnBudgetOverflow: contexty.Omit,
		Formatter: func(_ context.Context, ms []contexty.Message) ([]contexty.Message, error) {
			p.formats++
			for i, m := range ms {
				p.inputs = append(p.inputs, m.ID+"/"+m.TextContent())
				ms[i] = message(m.ID, line(m))
			}
			return ms, nil
		},
	}
}

func (p *probe) separate(ctx context.Context, history []contexty.Message) (string, error) {
	engine := p.engine()
	if _, err := engine.CompileSnapshot(ctx, contexty.CompileRequest{History: history}); err != nil {
		return "", err
	}
	result, err := engine.CompileSnapshot(
		ctx,
		contexty.CompileRequest{History: newest(history), Targets: []contexty.CompileTarget{p.target()}},
	)
	return result.Projections["classifier"].Text, err
}

func (p *probe) shared(ctx context.Context, history []contexty.Message) (string, error) {
	result, err := p.engine().
		CompileSnapshot(ctx, contexty.CompileRequest{History: history, Targets: []contexty.CompileTarget{p.target()}})
	return result.Projections["classifier"].Text, err
}

func TestWindow(t *testing.T) {
	for _, size := range []int{20, 1490, 1600} {
		// Arrange.
		history := []contexty.Message{message("old", "earlier"), message("new", strings.Repeat("я", size))}
		a, b := new(probe), new(probe)
		// Act.
		separate, err := a.separate(t.Context(), history)
		require.NoError(t, err)
		shared, err := b.shared(t.Context(), history)
		// Assert.
		require.NoError(t, err)
		require.Equal(t, []int{2, 1, 1, 1}, []int{a.prepares, b.prepares, a.formats, b.formats})
		require.Equal(t, a.scopes[1:], b.scopes)
		require.LessOrEqual(t, utf8.RuneCountInString(separate), windowSize)
		if size == 20 {
			require.Equal(t, a.inputs, b.inputs)
			require.Equal(t, separate, shared)
		} else {
			require.NotEqual(t, a.inputs, b.inputs)
			require.NotEqual(t, separate, shared)
		}
		t.Logf(
			"size=%d input count=%d/%d runes=%d/%d scopes=%v/%v",
			size,
			len(a.inputs),
			len(b.inputs),
			utf8.RuneCountInString(separate),
			utf8.RuneCountInString(shared),
			a.scopes,
			b.scopes,
		)
	}
	for _, build := range []func(context.Context, []contexty.Message) (string, error){(&probe{deny: true}).separate, (&probe{deny: true}).shared} {
		got, err := build(t.Context(), []contexty.Message{message("one", "text")})
		require.ErrorContains(t, errors.Unwrap(err), "denied")
		require.Empty(t, got)
	}
}
