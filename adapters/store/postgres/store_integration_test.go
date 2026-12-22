//go:build integration

package postgres

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/mdelapenya/tlscert"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/skosovsky/contexty"
	"github.com/skosovsky/contexty/internal/storetest"
	"github.com/skosovsky/contexty/testutil"
)

const schemaTemplate = `
CREATE TABLE %s (
    thread_id VARCHAR(255) PRIMARY KEY,
    version BIGINT NOT NULL DEFAULT 0,
    segments JSONB NOT NULL DEFAULT '{}'
);
`

var postgresImages = []string{
	"postgres@sha256:e7642ac3e515e24afb33f63eb6a21f3326e4c0ae6110129f5ef206ee48502c93",
	"postgres@sha256:6b82e2d3451fb17269ec8993e3aaad8e02f8d729c8c207a0a3cb83a3e938b6b8",
}

func TestIntegrationStore(t *testing.T) {
	for _, image := range postgresImages {
		t.Run(image[:23], func(t *testing.T) { runIntegrationStore(t, image) })
	}
}

func runIntegrationStore(t *testing.T, image string) {
	requireDocker(t)
	// Arrange.

	ctx := context.Background()
	dir := t.TempDir()
	ca := tlscert.SelfSignedFromRequest(tlscert.Request{Host: "localhost", Name: "ca", IsCA: true, ParentDir: dir})
	require.NotNil(t, ca)
	cert := tlscert.SelfSignedFromRequest(
		tlscert.Request{Host: "localhost", Name: "server", Parent: ca, ParentDir: dir},
	)
	require.NotNil(t, cert)
	config := filepath.Join(dir, "postgresql.conf")
	require.NoError(t, os.WriteFile(config, []byte(`listen_addresses = '*'
ssl = on
ssl_cert_file = '/tmp/testcontainers-go/postgres/server.cert'
ssl_key_file = '/tmp/testcontainers-go/postgres/server.key'
`), 0600))
	container, err := tcpostgres.Run(ctx,

		image,
		testcontainers.WithTmpfs(map[string]string{"/pgdata": "size=512m"}),
		testcontainers.WithEnv(map[string]string{"PGDATA": "/pgdata/data"}),
		tcpostgres.WithConfigFile(config), tcpostgres.WithSSLCert(ca.CertPath, cert.CertPath, cert.KeyPath),
		tcpostgres.WithDatabase("contexty"),
		tcpostgres.WithUsername("postgres"),
		tcpostgres.WithPassword("postgres"),
		tcpostgres.BasicWaitStrategies(),
	)
	testcontainers.CleanupContainer(t, container)
	require.NoError(t, err)

	connStr, err := container.ConnectionString(
		ctx,
		"sslmode=verify-full",
		"sslrootcert="+ca.CertPath,
		"channel_binding=require",
		"require_auth=scram-sha-256",
	)
	require.NoError(t, err)

	cfg, err := pgxpool.ParseConfig(connStr)
	require.NoError(t, err)
	cfg.ConnConfig.TLSConfig.ServerName = "localhost"
	cfg.ConnConfig.ConnectTimeout = 5 * time.Second
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	createTable(ctx, t, pool, "contexty_conversations")
	createTable(ctx, t, pool, "custom_contexty_conversations")
	t.Run("published and authenticated", func(t *testing.T) {
		var version string
		var tls bool
		require.NoError(
			t,
			pool.QueryRow(ctx, "SELECT current_setting('server_version'), ssl FROM pg_stat_ssl WHERE pid=pg_backend_pid()").
				Scan(&version, &tls),
		)
		require.True(t, tls)
		t.Logf("PostgreSQL %s TLS SCRAM PLUS query mode %v", version, cfg.ConnConfig.DefaultQueryExecMode)
		store := New(pool, WithCodec(storetest.Codec()))
		storetest.Published(t, store, func(t *testing.T, id string, v int64, wire []byte) {
			_, writeErr := pool.Exec(
				ctx,
				"INSERT INTO contexty_conversations(thread_id,version,segments) VALUES($1,$2,$3)",
				id,
				v,
				wire,
			)
			require.NoError(t, writeErr)
		})
		peer, openErr := pgxpool.NewWithConfig(ctx, cfg.Copy())
		require.NoError(t, openErr)
		defer peer.Close()
		storetest.Writers(t, store, New(peer))
		storetest.SummaryCAS(t, store, New(peer))
		bad := cfg.Copy()
		bad.ConnConfig.Password = "incorrect-test-value"
		denied, openErr := pgxpool.NewWithConfig(ctx, bad)
		require.NoError(t, openErr)
		defer denied.Close()
		_, readErr := New(denied).LoadState(ctx, "restored-state")
		var pgErr *pgconn.PgError
		require.ErrorAs(t, readErr, &pgErr)
		require.Equal(t, "28P01", pgErr.Code)
	})
	t.Run("clear ignores invalid old payload", func(t *testing.T) {
		// Arrange: JSONB is valid but the checkpoint schema cannot decode.
		id := "clear-undecodable"
		_, insertErr := pool.Exec(
			ctx,
			`INSERT INTO contexty_conversations(thread_id,version,segments) VALUES($1,7,$2)`,
			id,
			[]byte(`{"schema":"retired-host-schema"}`),
		)
		require.NoError(t, insertErr)
		store := New(pool)
		_, loadErr := store.LoadState(ctx, id)
		require.Error(t, loadErr)
		// Act: stale clear conflicts; correct clear depends only on the locked OCC token.
		require.ErrorIs(t, store.ClearState(ctx, id, 6), contexty.ErrConversationVersionConflict)
		require.NoError(t, store.ClearState(ctx, id, 7))
		// Assert: the tombstone is readable with the default codec and cannot be reused at7.
		after, loadErr := store.LoadState(ctx, id)
		require.NoError(t, loadErr)
		require.Equal(t, int64(8), after.Version())
		require.Empty(t, after.SegmentNames())
		require.Empty(t, after.Artifacts())
		require.ErrorIs(
			t,
			store.CommitState(ctx, id, 7, contexty.ConversationDelta{}),
			contexty.ErrConversationVersionConflict,
		)
	})
	t.Run("clear after host codec retirement", func(t *testing.T) {
		// Arrange: replace a builtin wire discriminator with a now-unregistered host type.
		message := contexty.TextMessage(contexty.RoleUser, "payload")
		message.ID = "retired"
		message.Provenance = contexty.UserProvenance{Channel: "fixture", UserID: "host"}
		store := New(pool)
		wire, encodeErr := store.codec.Encode(
			contexty.EmptyState().WithSegment(contexty.SegmentHistory, []contexty.Message{message}),
		)
		require.NoError(t, encodeErr)
		wire = []byte(strings.ReplaceAll(string(wire), `"type_id":"user"`, `"type_id":"retired-host-user"`))
		_, insertErr := pool.Exec(
			ctx,
			`INSERT INTO contexty_conversations(thread_id,version,segments) VALUES($1,1,$2)`,
			"clear-retired-codec",
			wire,
		)
		require.NoError(t, insertErr)
		_, loadErr := store.LoadState(ctx, "clear-retired-codec")
		require.Error(t, loadErr)
		// Act.
		require.NoError(t, store.ClearState(ctx, "clear-retired-codec", 1))
		// Assert: ordinary default codec can read the empty new checkpoint.
		after, loadErr := store.LoadState(ctx, "clear-retired-codec")
		require.NoError(t, loadErr)
		require.Equal(t, int64(2), after.Version())
		require.Empty(t, after.SegmentNames())
	})
	t.Run("exhausted revision", func(t *testing.T) {
		// Arrange: a live row has consumed its final int64 OCC token.
		store := New(pool)
		wire, encodeErr := store.codec.Encode(contexty.EmptyState().WithVersion(math.MaxInt64))
		require.NoError(t, encodeErr)
		_, insertErr := pool.Exec(
			ctx,
			`INSERT INTO contexty_conversations(thread_id,version,segments) VALUES($1,$2,$3)`,
			"exhausted",
			int64(math.MaxInt64),
			wire,
		)
		require.NoError(t, insertErr)
		before, loadErr := store.LoadState(ctx, "exhausted")
		require.NoError(t, loadErr)
		// Act.
		require.ErrorIs(
			t,
			store.CommitState(ctx, "exhausted", before.Version(), contexty.ConversationDelta{}),
			contexty.ErrConversationVersionExhausted,
		)
		require.ErrorIs(
			t,
			store.ClearState(ctx, "exhausted", before.Version()),
			contexty.ErrConversationVersionExhausted,
		)
		// Assert: both transaction failures preserve payload and revision.
		after, loadErr := store.LoadState(ctx, "exhausted")
		require.NoError(t, loadErr)
		require.Equal(t, before, after)
	})

	t.Run("fixture OCC conformance", func(t *testing.T) {
		testutil.CheckStateStore(t, New(pool), "fixture-conformance")
	})

	t.Run("empty load", func(t *testing.T) {
		store := New(pool)
		snap, err := store.LoadState(ctx, "empty")
		require.NoError(t, err)
		assert.Empty(t, snap.Segment(contexty.SegmentHistory))
		assert.Equal(t, int64(0), snap.Version())
	})

	t.Run("append segment and OCC", func(t *testing.T) {
		store := New(pool)
		conversationID := "thread-ordered"
		s0, err := store.LoadState(ctx, conversationID)
		require.NoError(t, err)
		require.NoError(t, appendHistory(ctx, store, conversationID, s0.Version(),
			contexty.TextMessage(contexty.RoleUser, "one"),
			contexty.TextMessage(contexty.RoleAssistant, "two"),
		))
		s1, err := store.LoadState(ctx, conversationID)
		require.NoError(t, err)
		require.NoError(t, appendHistory(ctx, store, conversationID, s1.Version(),
			contexty.TextMessage(contexty.RoleUser, "three")))

		snap, err := store.LoadState(ctx, conversationID)
		require.NoError(t, err)
		msgs := snap.Segment(contexty.SegmentHistory)
		require.Len(t, msgs, 3)
		assert.Equal(t, "one", msgs[0].TextContent())
		assert.Equal(t, int64(2), snap.Version())
	})

	t.Run("update segment overwrite", func(t *testing.T) {
		store := New(pool)
		conversationID := "thread-save"
		s0, err := store.LoadState(ctx, conversationID)
		require.NoError(t, err)
		require.NoError(t, appendHistory(ctx, store, conversationID, s0.Version(),
			contexty.TextMessage(contexty.RoleUser, "old")))
		s1, err := store.LoadState(ctx, conversationID)
		require.NoError(t, err)
		require.NoError(
			t,
			updateSegment(ctx, store, conversationID, s1.Version(), contexty.SegmentHistory, []contexty.Message{
				contexty.TextMessage(contexty.RoleAssistant, "new"),
			}),
		)
		snap, err := store.LoadState(ctx, conversationID)
		require.NoError(t, err)
		assert.Equal(t, "new", snap.Segment(contexty.SegmentHistory)[0].TextContent())
	})

	t.Run("apply delta state and OCC", func(t *testing.T) {
		store := New(pool)
		conversationID := "thread-delta"
		require.NoError(t, store.CommitState(ctx, conversationID, 0, contexty.ConversationDelta{
			Operation: contexty.DeltaReplaceSegment,
			Segment:   contexty.SegmentHistory,
			Messages: []contexty.Message{
				contexty.TextMessage(contexty.RoleUser, "delta"),
			},
		}))
		state, err := store.LoadState(ctx, conversationID)
		require.NoError(t, err)
		assert.Equal(t, int64(1), state.Version())
		assert.Equal(t, "delta", state.Segment(contexty.SegmentHistory)[0].TextContent())

		artifact := contexty.NewMemoryBlock(
			"memory-1",
			contexty.TextPayload("memory"),
		).ContextArtifact
		require.NoError(t, store.CommitState(ctx, conversationID, state.Version(), contexty.ConversationDelta{
			Operation: contexty.DeltaUpsertArtifact,
			Artifact:  &artifact,
		}))
		state, err = store.LoadState(ctx, conversationID)
		require.NoError(t, err)
		require.Len(t, state.Artifacts(), 1)
		assert.Equal(t, "memory-1", state.Artifacts()[0].ID)

		err = store.CommitState(ctx, conversationID, 1, contexty.ConversationDelta{
			Operation: contexty.DeltaAppendMessages,
			Segment:   contexty.SegmentHistory,
			Messages:  []contexty.Message{contexty.TextMessage(contexty.RoleUser, "stale")},
		})
		require.ErrorIs(t, err, contexty.ErrConversationVersionConflict)
	})

	t.Run("clear creates empty OCC tombstone on missing thread", func(t *testing.T) {
		store := New(pool)
		require.NoError(t, store.ClearState(ctx, "missing-thread", 0))
		snap, err := store.LoadState(ctx, "missing-thread")
		require.NoError(t, err)
		assert.Equal(t, int64(1), snap.Version())
		assert.Empty(t, snap.Segment(contexty.SegmentHistory))
	})

	t.Run("clear stale version conflict", func(t *testing.T) {
		store := New(pool)
		conversationID := "thread-clear-stale"
		s0, err := store.LoadState(ctx, conversationID)
		require.NoError(t, err)
		require.NoError(t, appendHistory(ctx, store, conversationID, s0.Version(),
			contexty.TextMessage(contexty.RoleUser, "data")))
		err = store.ClearState(ctx, conversationID, 0)
		require.Error(t, err)
		assert.ErrorIs(t, err, contexty.ErrConversationVersionConflict)
	})

	t.Run("concurrent first write maps to version conflict", func(t *testing.T) {
		store := New(pool)
		conversationID := "thread-concurrent-create"
		var barrier sync.WaitGroup
		barrier.Add(2)
		release := make(chan struct{})
		errCh := make(chan error, 2)
		worker := func() {
			barrier.Done()
			<-release
			errCh <- appendHistory(ctx, store, conversationID, 0,
				contexty.TextMessage(contexty.RoleUser, "race"))
		}
		go worker()
		go worker()
		barrier.Wait()
		close(release)
		var errs []error
		for range 2 {
			if err := <-errCh; err != nil {
				errs = append(errs, err)
			}
		}
		require.Len(t, errs, 1)
		require.ErrorIs(t, errs[0], contexty.ErrConversationVersionConflict)

		snap, err := store.LoadState(ctx, conversationID)
		require.NoError(t, err)
		assert.Equal(t, int64(1), snap.Version())
		assert.Len(t, snap.Segment(contexty.SegmentHistory), 1)
	})

	t.Run("clear and isolation", func(t *testing.T) {
		store := New(pool)
		sa, err := store.LoadState(ctx, "thread-a")
		require.NoError(t, err)
		require.NoError(t, appendHistory(ctx, store, "thread-a", sa.Version(),
			contexty.TextMessage(contexty.RoleUser, "A")))
		sb, err := store.LoadState(ctx, "thread-b")
		require.NoError(t, err)
		require.NoError(t, appendHistory(ctx, store, "thread-b", sb.Version(),
			contexty.TextMessage(contexty.RoleUser, "B")))

		sa2, err := store.LoadState(ctx, "thread-a")
		require.NoError(t, err)
		require.NoError(t, store.ClearState(ctx, "thread-a", sa2.Version()))

		emptyA, err := store.LoadState(ctx, "thread-a")
		require.NoError(t, err)
		assert.Equal(t, sa2.Version()+1, emptyA.Version())
		assert.Empty(t, emptyA.Segment(contexty.SegmentHistory))

		msgsB, err := store.LoadState(ctx, "thread-b")
		require.NoError(t, err)
		assert.Equal(t, "B", msgsB.Segment(contexty.SegmentHistory)[0].TextContent())
	})

	t.Run("stale version returns conflict", func(t *testing.T) {
		store := New(pool)
		conversationID := "thread-conflict"
		s0, err := store.LoadState(ctx, conversationID)
		require.NoError(t, err)
		require.NoError(t, appendHistory(ctx, store, conversationID, s0.Version(),
			contexty.TextMessage(contexty.RoleUser, "first")))
		err = appendHistory(ctx, store, conversationID, s0.Version(),
			contexty.TextMessage(contexty.RoleUser, "stale"))
		require.Error(t, err)
		assert.ErrorIs(t, err, contexty.ErrConversationVersionConflict)
	})

	t.Run("semantic round trip", func(t *testing.T) {
		store := New(pool)
		conversationID := "thread-semantic"
		s0, err := store.LoadState(ctx, conversationID)
		require.NoError(t, err)
		require.NoError(t, updateSegment(ctx, store, conversationID, s0.Version(), contexty.SegmentHistory,
			[]contexty.Message{semanticFixtureMessage()}))
		assertSemanticRoundTrip(t, ctx, store, conversationID)
	})

	t.Run("expanded semantic round trip", func(t *testing.T) {
		store := New(pool, WithCodec(contexty.ConversationCodec{
			Provenance:    contexty.DefaultProvenanceRegistry(),
			OpaqueProfile: contexty.Descriptor{ID: "", Revision: ""},
		}))
		conversationID := "thread-semantic-expanded"
		require.NoError(t, persistExpandedSemanticFixture(ctx, store, conversationID))
		assertExpandedSemanticRoundTrip(t, ctx, store, conversationID)
	})

	// Act / Assert: exercise the contract and check its result.
	t.Run("custom table", func(t *testing.T) {
		store := New(pool, WithTableName("custom_contexty_conversations"))
		conversationID := "thread-custom"
		s0, err := store.LoadState(ctx, conversationID)
		require.NoError(t, err)
		require.NoError(t, appendHistory(ctx, store, conversationID, s0.Version(),
			contexty.TextMessage(contexty.RoleUser, "custom")))
		snap, err := store.LoadState(ctx, conversationID)
		require.NoError(t, err)
		assert.Equal(t, "custom", snap.Segment(contexty.SegmentHistory)[0].TextContent())
	})
}

func createTable(ctx context.Context, t *testing.T, pool *pgxpool.Pool, table string) {
	t.Helper()
	_, err := pool.Exec(ctx, fmt.Sprintf("DROP TABLE IF EXISTS %s", table))
	require.NoError(t, err)
	_, err = pool.Exec(ctx, fmt.Sprintf(schemaTemplate, table))
	require.NoError(t, err)
}

func semanticFixtureMessage() contexty.Message {
	ts := time.Date(2025, 6, 1, 12, 0, 0, 0, time.UTC)
	return contexty.Message{
		Role: contexty.RoleAssistant,
		Parts: []contexty.ContentPart{
			contexty.ToolCallPart{ID: "tc-1", Name: "search", Arguments: contexty.JSONPayload(`{"q":"go"}`)},
			contexty.ToolResultPart{ToolCallID: "tc-1", Payload: contexty.TextPayload("result")},
		},
		Annotations: contexty.Annotations{Timestamp: &ts},
		SourceRefs: []contexty.SourceRef{{
			Namespace: "messages",
			Kind:      "external",
			ID:        "turn-1",
		}},
		Provenance: contexty.UserProvenance{Channel: "api", UserID: "u1"},
	}
}

//nolint:revive // testing.T must precede context in test helpers
func assertSemanticRoundTrip(t *testing.T, ctx context.Context, store *Store, conversationID string) {
	t.Helper()
	snap, err := store.LoadState(ctx, conversationID)
	require.NoError(t, err)
	msgs := snap.Segment(contexty.SegmentHistory)
	require.Len(t, msgs, 1)
	got := msgs[0]
	require.Len(t, got.ToolCallParts(), 1)
	require.Len(t, got.ToolResultParts(), 1)
	prov, ok := got.Provenance.(contexty.UserProvenance)
	require.True(t, ok)
	assert.Equal(t, "api", prov.Channel)
	require.Len(t, got.SourceRefs, 1)
	assert.Equal(t, "turn-1", got.SourceRefs[0].ID)
}

func persistExpandedSemanticFixture(ctx context.Context, store *Store, conversationID string) error {
	s0, err := store.LoadState(ctx, conversationID)
	if err != nil {
		return err
	}
	if err = updateSegment(ctx, store, conversationID, s0.Version(), contexty.SegmentSystem,
		[]contexty.Message{expandedSystemMessage()}); err != nil {
		return err
	}
	s1, err := store.LoadState(ctx, conversationID)
	if err != nil {
		return err
	}
	if err = updateSegment(ctx, store, conversationID, s1.Version(), contexty.SegmentHistory,
		[]contexty.Message{expandedHistoryMessage()}); err != nil {
		return err
	}
	s2, err := store.LoadState(ctx, conversationID)
	if err != nil {
		return err
	}
	return updateSegment(ctx, store, conversationID, s2.Version(), contexty.SegmentTools,
		[]contexty.Message{semanticFixtureMessage()})
}

func expandedSystemMessage() contexty.Message {
	return contexty.Message{
		Role:       contexty.RoleSystem,
		Parts:      []contexty.ContentPart{contexty.TextPart{Text: "system prompt"}},
		Provenance: contexty.SystemProvenance{Component: "bootstrap"},
	}
}

func expandedHistoryMessage() contexty.Message {
	ts := time.Date(2025, 6, 2, 9, 0, 0, 0, time.UTC)
	return contexty.Message{
		ID:   "msg-expanded-hist",
		Role: contexty.RoleUser,
		Parts: []contexty.ContentPart{
			contexty.TextPart{Text: "see image"},
			contexty.ImagePart{URL: "https://example.com/a.png", Detail: "low"},
		},
		Annotations: contexty.Annotations{Timestamp: &ts},
		SourceRefs: []contexty.SourceRef{{
			Namespace:    "tenant",
			Kind:         "profile",
			ID:           "premium",
			CheckpointID: "2",
		}},
		Origin:     &contexty.MessageOrigin{TemplateID: "agents/sales", LayerID: "persona"},
		LLMCache:   &contexty.CachePolicyRef{Type: "ephemeral"},
		Provenance: contexty.UserProvenance{Channel: "web", UserID: "u2"},
	}
}

//nolint:revive // testing.T must precede context in test helpers
func assertExpandedSemanticRoundTrip(t *testing.T, ctx context.Context, store *Store, conversationID string) {
	t.Helper()
	snap, err := store.LoadState(ctx, conversationID)
	require.NoError(t, err)
	sys := snap.Segment(contexty.SegmentSystem)
	require.Len(t, sys, 1)
	sysProv, ok := sys[0].Provenance.(contexty.SystemProvenance)
	require.True(t, ok)
	assert.Equal(t, "bootstrap", sysProv.Component)

	history := snap.Segment(contexty.SegmentHistory)
	require.Len(t, history, 1)
	assert.Equal(t, "msg-expanded-hist", history[0].ID)
	require.Len(t, history[0].SourceRefs, 1)
	assert.Equal(t, "tenant", history[0].SourceRefs[0].Namespace)
	assert.Equal(t, "profile", history[0].SourceRefs[0].Kind)
	assert.Equal(t, "premium", history[0].SourceRefs[0].ID)
	assert.Equal(t, "2", history[0].SourceRefs[0].CheckpointID)
	require.NotNil(t, history[0].Origin)
	assert.Equal(t, "agents/sales", history[0].Origin.TemplateID)
	assert.Equal(t, "persona", history[0].Origin.LayerID)
	require.NotNil(t, history[0].LLMCache)
	assert.Equal(t, "ephemeral", history[0].LLMCache.Type)
	require.Len(t, history[0].Parts, 2)
	_, hasImage := history[0].Parts[1].(contexty.ImagePart)
	require.True(t, hasImage)
	userProv, ok := history[0].Provenance.(contexty.UserProvenance)
	require.True(t, ok)
	assert.Equal(t, "web", userProv.Channel)

	tools := snap.Segment(contexty.SegmentTools)
	require.Len(t, tools, 1)
	require.Len(t, tools[0].ToolCallParts(), 1)
}
