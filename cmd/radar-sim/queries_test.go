package main

import (
	"bytes"
	"testing"
	"time"

	"github.com/ismd/linktheca/internal/radar"
	"github.com/ismd/linktheca/internal/radar/radartest"
	"github.com/ismd/linktheca/internal/testing/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// fixture is a user who follows one of two feeds.
type fixture struct {
	pool              *pgxpool.Pool
	store             *radar.Store
	models            *radartest.Models
	user              int64
	followed, foreign int64
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	if testing.Short() {
		t.Skip("integration test")
	}

	pool := testdb.New(t)
	fx := &fixture{pool: pool, store: radar.NewStore(pool), models: &radartest.Models{}}
	require.NoError(t, pool.QueryRow(t.Context(),
		`INSERT INTO users (email, password_hash, display_name) VALUES ('a@example.com', 'x', 'A') RETURNING id`).Scan(&fx.user))
	for i, id := range []*int64{&fx.followed, &fx.foreign} {
		feed, err := fx.store.AddFeed(t.Context(), radar.AddFeedParams{
			URL: []string{"https://f.example/1", "https://f.example/2"}[i], Kind: "rss", FetchIntervalSeconds: 3600,
		})
		require.NoError(t, err)
		*id = feed.ID
	}
	_, err := fx.store.Subscribe(t.Context(), fx.user, fx.followed)
	require.NoError(t, err)

	return fx
}

func (fx *fixture) finding(t *testing.T, feed int64, title string, embedded bool) int64 {
	t.Helper()
	f, _, err := fx.store.UpsertFinding(t.Context(), radar.FindingUpsert{
		FeedID: feed, ExternalID: &title, URL: "https://a.example/" + title, Title: &title,
	})
	require.NoError(t, err)
	if embedded {
		require.NoError(t, fx.store.SetFindingEmbedding(t.Context(), f.ID, radartest.ArticleVector(title)))
	}
	return f.ID
}

func (fx *fixture) topic(t *testing.T, about string, except *string) int64 {
	t.Helper()
	topic, err := fx.store.CreateTopic(t.Context(), radar.CreateTopicParams{
		UserID: fx.user, Name: about, Description: about, Except: except,
	})
	require.NoError(t, err)
	return topic.ID
}

func (fx *fixture) check(t *testing.T, topicID int64) {
	t.Helper()
	_, err := radar.NewMatcher(fx.store, fx.models, fx.models, 24*time.Hour).CheckTopic(t.Context(), topicID)
	require.NoError(t, err)
}

func ids(rows []scoredFinding) []int64 {
	out := []int64{}
	for _, r := range rows {
		out = append(out, r.ID)
	}
	return out
}

func TestTopFindingsByTopic(t *testing.T) {
	fx := newFixture(t)
	ctx := t.Context()
	good := fx.finding(t, fx.followed, "RUST 2.0", true)
	excepted := fx.finding(t, fx.followed, "RUST BETA", true)
	near := fx.finding(t, fx.followed, "NEARRUST", true)
	far := fx.finding(t, fx.followed, "Gardening", true)
	foreign := fx.finding(t, fx.foreign, "RUST elsewhere", true)
	fx.finding(t, fx.followed, "RUST without a vector", false)

	topic := fx.topic(t, "RUST", new("BETA"))
	_, err := loadTopic(ctx, fx.pool, topic)
	require.ErrorContains(t, err, "no vector")
	fx.check(t, topic)
	require.NoError(t, fx.store.SetTopicFeedback(ctx, fx.user, topic, near, radar.VerdictIrrelevant))

	rows, err := topFindingsByTopic(ctx, fx.pool, topic, 10, true)
	require.NoError(t, err)
	require.Len(t, rows, 4)
	require.Equal(t, far, rows[3].ID, "the furthest comes last")
	require.Less(t, rows[3].Score, float32(radar.ReadCutoff))
	byID := map[int64]scoredFinding{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	require.Equal(t, "match", byID[good].Standing)
	require.Equal(t, radartest.Yes, *byID[good].Margin)
	require.Equal(t, radartest.No, *byID[good].ExceptMargin)
	require.Equal(t, radartest.Yes, *byID[excepted].ExceptMargin)
	require.Equal(t, radartest.No, *byID[near].Margin)
	require.Equal(t, radar.VerdictIrrelevant, byID[near].Verdict)
	require.Nil(t, byID[far].Margin)

	rows, err = topFindingsByTopic(ctx, fx.pool, topic, 10, false)
	require.NoError(t, err)
	require.Len(t, rows, 5)
	require.Contains(t, ids(rows), foreign)
	rows, err = topFindingsByTopic(ctx, fx.pool, topic, 2, false)
	require.NoError(t, err)
	require.Len(t, rows, 2)
}

func TestListTopics(t *testing.T) {
	fx := newFixture(t)
	fx.finding(t, fx.followed, "RUST 2.0", true)
	checked, fresh := fx.topic(t, "RUST", nil), fx.topic(t, "ZIG", nil)
	fx.check(t, checked)

	rows, err := listTopics(t.Context(), fx.pool)
	require.NoError(t, err)
	require.Equal(t, []topicRow{
		{ID: checked, OwnerEmail: "a@example.com", Name: "RUST", Matches: 1, IsActive: true, HasVector: true, Checked: true},
		{ID: fresh, OwnerEmail: "a@example.com", Name: "ZIG", IsActive: true},
	}, rows)

	topic, err := loadTopic(t.Context(), fx.pool, checked)
	require.NoError(t, err)
	require.Equal(t, "RUST", topic.Name)
	_, err = loadTopic(t.Context(), fx.pool, 424242)
	require.ErrorContains(t, err, "not found")
}

func TestRankForText(t *testing.T) {
	fx := newFixture(t)
	fx.finding(t, fx.followed, "Gardening", true)
	near := fx.finding(t, fx.foreign, "RUST elsewhere", true)
	_, err := fx.pool.Exec(t.Context(), `
		WITH ac AS (INSERT INTO article_contents (url, text) VALUES ('https://a.example/p', 'body') RETURNING id)
		UPDATE radar_findings SET content_id = (SELECT id FROM ac) WHERE id = $1`, near)
	require.NoError(t, err)

	var buf bytes.Buffer
	opts := &options{query: "RUST", limit: 10}
	require.NoError(t, rankForText(t.Context(), fx.pool, fx.models, nil, opts, &buf))
	require.Regexp(t, `–\s+–\s+–\s+\S+\s+\d+\s+page\s+RUST elsewhere\n─+ not read below 0\.19 ─+\n.*Gardening\n$`, buf.String())
	require.Empty(t, fx.models.Read())

	buf.Reset()
	require.NoError(t, rankForText(t.Context(), fx.pool, fx.models, fx.models, opts, &buf))
	require.Regexp(t, `95%\s+–\s+–\s+\S+\s+\d+\s+page\s+RUST elsewhere\n`, buf.String())
	require.Len(t, fx.models.Read(), 1, "only what a topic would have read")
}
