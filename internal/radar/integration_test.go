package radar_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	coreauth "github.com/ismd/linktheca/internal/core/auth"
	"github.com/ismd/linktheca/internal/radar"
	"github.com/ismd/linktheca/internal/testing/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// seedUserSeq keeps the generated addresses distinct: a test that seeds two
// accounts would otherwise collide on users.email.
var seedUserSeq atomic.Int64

func seedRadarUser(t *testing.T, pool *pgxpool.Pool, isAdmin bool) int64 {
	t.Helper()
	var id int64
	email := fmt.Sprintf("u+%s-%d@example.com", t.Name(), seedUserSeq.Add(1))
	err := pool.QueryRow(context.Background(),
		`INSERT INTO users (email, password_hash, display_name, is_admin)
		 VALUES ($1, $2, $3, $4) RETURNING id`,
		email, "x", "Tester", isAdmin).Scan(&id)
	require.NoError(t, err)
	return id
}

func TestIntegrationRadarFlow(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	pool := testdb.New(t)
	store := radar.NewStore(pool)
	svc := radar.NewService(store, &fakeQueue{})
	h := radar.NewHTTP(svc)

	userID := seedRadarUser(t, pool, true)
	issuer := coreauth.NewJWTIssuer("test-secret-at-least-32-bytes-long-for-hmac", 15*time.Minute)
	token, err := issuer.Issue(userID, true)
	require.NoError(t, err)
	auth := "Bearer " + token

	r := chi.NewRouter()
	r.Route("/radar", func(r chi.Router) {
		r.Use(coreauth.RequireUser(issuer))
		r.Post("/topics", h.CreateTopicHandler())
		r.Post("/subscriptions", h.SubscribeHandler())
		r.Group(func(r chi.Router) {
			r.Use(coreauth.RequireAdmin)
			r.Post("/feeds", h.AddGlobalFeedHandler())
		})
	})

	// 1. Add a feed (admin).
	feedBody, _ := json.Marshal(radar.AddFeedRequest{URL: "https://hn.example/rss"})
	req := httptest.NewRequest(http.MethodPost, "/radar/feeds", bytes.NewReader(feedBody))
	req.Header.Set("Authorization", auth)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var feed radar.Feed
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&feed))

	// 2. Create a topic (any user).
	topicBody, _ := json.Marshal(radar.CreateTopicRequest{
		Name: "ML", Description: "machine learning and embeddings",
	})
	req = httptest.NewRequest(http.MethodPost, "/radar/topics", bytes.NewReader(topicBody))
	req.Header.Set("Authorization", auth)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var topic radar.Topic
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&topic))
	require.True(t, topic.Checking)

	// 3. Subscribe.
	subBody, _ := json.Marshal(radar.SubscribeRequest{FeedID: feed.ID})
	req = httptest.NewRequest(http.MethodPost, "/radar/subscriptions", bytes.NewReader(subBody))
	req.Header.Set("Authorization", auth)
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// 4. Verify rows in DB.
	var nFeed, nTopic, nSub int
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT count(*) FROM radar_feeds WHERE id=$1`, feed.ID).Scan(&nFeed))
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT count(*) FROM radar_topics WHERE id=$1`, topic.ID).Scan(&nTopic))
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT count(*) FROM radar_feed_subscriptions WHERE user_id=$1 AND feed_id=$2`,
		userID, feed.ID).Scan(&nSub))
	require.Equal(t, 1, nFeed)
	require.Equal(t, 1, nTopic)
	require.Equal(t, 1, nSub)
}

func TestIntegrationUserMayAddPersonalFeed(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	pool := testdb.New(t)
	store := radar.NewStore(pool)
	svc := radar.NewService(store, &fakeQueue{})
	h := radar.NewHTTP(svc)

	userID := seedRadarUser(t, pool, false) // not admin
	issuer := coreauth.NewJWTIssuer("test-secret-at-least-32-bytes-long-for-hmac", 15*time.Minute)
	token, _ := issuer.Issue(userID, false)

	r := chi.NewRouter()
	r.Route("/radar", func(r chi.Router) {
		r.Use(coreauth.RequireUser(issuer))
		r.Post("/feeds", h.AddUserFeedHandler())
	})

	body, _ := json.Marshal(radar.AddFeedRequest{URL: "https://personal.example/f"})
	req := httptest.NewRequest(http.MethodPost, "/radar/feeds", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	var owned int
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT count(*) FROM radar_feeds WHERE owner_user_id = $1`, userID).Scan(&owned))
	require.Equal(t, 1, owned)
}

func TestIntegrationGlobalFeedsRequireAdmin(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	pool := testdb.New(t)
	store := radar.NewStore(pool)
	svc := radar.NewService(store, &fakeQueue{})
	h := radar.NewHTTP(svc)

	userID := seedRadarUser(t, pool, false) // not admin
	issuer := coreauth.NewJWTIssuer("test-secret-at-least-32-bytes-long-for-hmac", 15*time.Minute)
	token, _ := issuer.Issue(userID, false)

	r := chi.NewRouter()
	r.Route("/admin/radar", func(r chi.Router) {
		r.Use(coreauth.RequireUser(issuer))
		r.Use(coreauth.RequireAdmin)
		r.Post("/feeds", h.AddGlobalFeedHandler())
	})

	body, _ := json.Marshal(radar.AddFeedRequest{URL: "https://x.example/f"})
	req := httptest.NewRequest(http.MethodPost, "/admin/radar/feeds", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusForbidden, rec.Code)
}

func TestIntegrationRadarReadAPI(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	pool := testdb.New(t)
	store := radar.NewStore(pool)
	svc := radar.NewService(store, &fakeQueue{})
	h := radar.NewHTTP(svc)

	userID := seedRadarUser(t, pool, true)
	issuer := coreauth.NewJWTIssuer("test-secret-at-least-32-bytes-long-for-hmac", 15*time.Minute)
	token, err := issuer.Issue(userID, true)
	require.NoError(t, err)
	auth := "Bearer " + token

	r := chi.NewRouter()
	r.Route("/radar", func(r chi.Router) {
		r.Use(coreauth.RequireUser(issuer))
		r.Post("/topics", h.CreateTopicHandler())
		r.Get("/topics", h.ListTopicsHandler())
		r.Get("/topics/{id}", h.GetTopicHandler())
		r.Patch("/topics/{id}", h.UpdateTopicHandler())
		r.Delete("/topics/{id}", h.DeleteTopicHandler())
		r.Post("/subscriptions", h.SubscribeHandler())
		r.Get("/matches", h.ListMatchesHandler())
		r.Get("/matches/{id}", h.GetMatchHandler())
		r.Patch("/matches/{id}", h.UpdateMatchHandler())
		r.Get("/status", h.StatusHandler())
		r.Group(func(r chi.Router) {
			r.Use(coreauth.RequireAdmin)
			r.Post("/feeds", h.AddGlobalFeedHandler())
			r.Get("/feeds", h.ListFeedsHandler())
		})
	})

	doJSON := func(method, path string, payload any) (*httptest.ResponseRecorder, []byte) {
		t.Helper()
		var body []byte
		if payload != nil {
			body, _ = json.Marshal(payload)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		req.Header.Set("Authorization", auth)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec, rec.Body.Bytes()
	}

	// 1. Admin: add feed.
	rec, _ := doJSON(http.MethodPost, "/radar/feeds",
		radar.AddFeedRequest{URL: "https://news.example/rss"})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var feed radar.Feed
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &feed))

	// 2. Create topic + subscribe.
	rec, _ = doJSON(http.MethodPost, "/radar/topics",
		radar.CreateTopicRequest{Name: "ML", Description: "machine learning research and products"})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())
	var topic radar.Topic
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &topic))

	rec, _ = doJSON(http.MethodPost, "/radar/subscriptions",
		radar.SubscribeRequest{FeedID: feed.ID})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// 3. Seed a finding + match directly (bypass crawler).
	var findingID int64
	require.NoError(t, pool.QueryRow(context.Background(),
		`INSERT INTO radar_findings (feed_id, url, title) VALUES ($1, $2, $3) RETURNING id`,
		feed.ID, "https://news.example/a", "title-a").Scan(&findingID))
	var matchID int64
	require.NoError(t, pool.QueryRow(context.Background(),
		`INSERT INTO radar_topic_matches (topic_id, finding_id, state)
		 VALUES ($1, $2, 'new') RETURNING id`,
		topic.ID, findingID).Scan(&matchID))

	// Also stamp last_fetched_at so /status returns it.
	_, err = pool.Exec(context.Background(),
		`UPDATE radar_feeds SET last_fetched_at = now() WHERE id = $1`, feed.ID)
	require.NoError(t, err)

	// 4. GET /radar/topics returns aggregate stats.
	rec, _ = doJSON(http.MethodGet, "/radar/topics", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var topicsResp struct {
		Items []radar.TopicWithStats `json:"items"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &topicsResp))
	require.Len(t, topicsResp.Items, 1)
	require.Equal(t, 1, topicsResp.Items[0].Stats.NewCount)
	require.Equal(t, 1, topicsResp.Items[0].Stats.TotalCount)
	require.Equal(t, 1, topicsResp.Items[0].Stats.SourceCount)

	// 5. GET /radar/matches?state=new
	rec, _ = doJSON(http.MethodGet, "/radar/matches?state=new", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var matchesResp radar.MatchList
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &matchesResp))
	require.Len(t, matchesResp.Items, 1)
	require.Equal(t, "ML", matchesResp.Items[0].TopicName)
	require.Equal(t, "https://news.example/a", matchesResp.Items[0].Finding.URL)

	// Single-match fetch by id (new endpoint).
	rec, _ = doJSON(http.MethodGet, fmt.Sprintf("/radar/matches/%d", matchID), nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var single radar.MatchView
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &single))
	require.Equal(t, matchID, single.ID)
	require.NotEmpty(t, single.TopicName)
	require.NotEmpty(t, single.Finding.URL)

	// 6. PATCH match state → seen.
	rec, _ = doJSON(http.MethodPatch,
		fmt.Sprintf("/radar/matches/%d", matchID),
		radar.UpdateMatchRequest{State: "seen"})
	require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())

	// 7. GET /radar/topics shows new_count=0 now.
	rec, _ = doJSON(http.MethodGet, "/radar/topics", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &topicsResp))
	require.Equal(t, 0, topicsResp.Items[0].Stats.NewCount)
	require.Equal(t, 1, topicsResp.Items[0].Stats.TotalCount)

	// 8. GET /radar/status returns last_sweep_at.
	rec, _ = doJSON(http.MethodGet, "/radar/status", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	var status radar.RadarStatus
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &status))
	require.NotNil(t, status.LastSweepAt)

	// 9. PATCH topic (rename).
	newName := "Machine Learning"
	rec, _ = doJSON(http.MethodPatch,
		fmt.Sprintf("/radar/topics/%d", topic.ID),
		radar.UpdateTopicRequest{Name: &newName})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// 10. DELETE topic; subsequent GET /radar/matches is empty (CASCADE).
	rec, _ = doJSON(http.MethodDelete,
		fmt.Sprintf("/radar/topics/%d", topic.ID), nil)
	require.Equal(t, http.StatusNoContent, rec.Code)

	rec, _ = doJSON(http.MethodGet, "/radar/matches", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &matchesResp))
	require.Empty(t, matchesResp.Items)
}

// workshop is a whole Radar without River: what the site queues is done by
// calling work.
type workshop struct {
	*matcherFixture
	svc    *radar.Service
	topics []int64
	drafts []radar.Draft
}

func newWorkshop(t *testing.T) *workshop {
	t.Helper()
	w := &workshop{matcherFixture: newMatcherFixture(t)}
	w.svc = radar.NewService(w.store, w, radar.WithJudge(w.models), radar.WithFresh(testFresh))
	return w
}

func (w *workshop) CheckTopic(_ context.Context, id int64) error {
	w.topics = append(w.topics, id)
	return nil
}

func (w *workshop) CheckDraft(_ context.Context, d radar.Draft) error {
	w.drafts = append(w.drafts, d)
	return nil
}

func (w *workshop) work(t *testing.T) {
	t.Helper()
	for _, d := range w.drafts {
		_, err := w.matcher.CheckDraft(t.Context(), d)
		require.NoError(t, err)
	}
	for _, id := range w.topics {
		w.check(t, id)
	}
	w.topics, w.drafts = nil, nil
}

// find has the crawler find an article in a feed.
func (w *workshop) find(t *testing.T, feedID int64, title string) int64 {
	t.Helper()
	f, _, err := w.store.UpsertFinding(t.Context(), radar.FindingUpsert{
		FeedID: feedID, ExternalID: &title, URL: "https://feed.example/" + title, Title: &title,
	})
	require.NoError(t, err)
	near, err := w.matcher.EmbedFinding(t.Context(), f.ID, false)
	require.NoError(t, err)
	w.topics = append(w.topics, near...)
	return f.ID
}

func TestIntegrationUnsubscribeStopsNewMatchesOnly(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	w := newWorkshop(t)
	ctx := t.Context()
	topic, err := w.svc.CreateTopic(ctx, w.user, radar.CreateTopicRequest{Description: "RUST"})
	require.NoError(t, err)
	w.work(t)

	w.find(t, w.feed, "RUST before")
	w.work(t)
	require.NoError(t, w.svc.Unsubscribe(ctx, w.user, w.feed))
	w.find(t, w.feed, "RUST after")
	w.topics = append(w.topics, topic.ID)
	w.work(t)
	require.Equal(t, map[string]string{"RUST before": "match"}, standings(t, w.pool, topic.ID))

	// Coming back brings what was missed.
	_, err = w.svc.Subscribe(ctx, w.user, radar.SubscribeRequest{FeedID: w.feed})
	require.NoError(t, err)
	w.work(t)
	require.Equal(t, map[string]string{"RUST before": "match", "RUST after": "match"}, standings(t, w.pool, topic.ID))
}

func TestIntegrationDeleteFeedCascades(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	w := newWorkshop(t)
	ctx := t.Context()
	topic, err := w.svc.CreateTopic(ctx, w.user, radar.CreateTopicRequest{Description: "RUST"})
	require.NoError(t, err)
	w.work(t)
	finding := w.find(t, w.feed, "RUST 2.0")
	w.work(t)
	require.Len(t, standings(t, w.pool, topic.ID), 1)

	require.NoError(t, w.svc.DeleteGlobalFeed(ctx, w.feed))
	require.Empty(t, standings(t, w.pool, topic.ID))
	for _, table := range []string{"radar_findings WHERE id", "radar_answers WHERE finding_id"} {
		var n int
		require.NoError(t, w.pool.QueryRow(ctx, `SELECT count(*) FROM `+table+` = $1`, finding).Scan(&n))
		require.Zero(t, n, table)
	}
	require.ErrorIs(t, w.svc.DeleteGlobalFeed(ctx, w.feed), radar.ErrNotFound)
}

// Topics with the same words share what the judge says, but not the articles.
func TestIntegrationPersonalFeedMatchesOnlyItsOwner(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	w := newWorkshop(t)
	ctx := t.Context()
	other := seedRadarUser(t, w.pool, false)

	mine, err := w.svc.CreateTopic(ctx, w.user, radar.CreateTopicRequest{Description: "RUST"})
	require.NoError(t, err)
	theirs, err := w.svc.CreateTopic(ctx, other, radar.CreateTopicRequest{Description: "RUST"})
	require.NoError(t, err)
	res, err := w.svc.AddUserFeed(ctx, w.user, radar.AddFeedRequest{URL: "https://personal.example/only.xml"})
	require.NoError(t, err)
	require.True(t, res.Created)
	w.work(t)

	w.find(t, res.Feed.ID, "RUST at my company")
	w.topics = []int64{mine.ID, theirs.ID}
	w.work(t)
	require.Equal(t, map[string]string{"RUST at my company": "match"}, standings(t, w.pool, mine.ID))
	require.Empty(t, standings(t, w.pool, theirs.ID), "a personal feed must not reach another account's topics")
}

// From the first letter in the dialog to a topic that learned from its marks.
func TestIntegrationTopicFromDraftToMarks(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	w := newWorkshop(t)
	ctx := t.Context()
	w.models.Answer("doubtful", 0.3)
	w.models.Answer("also so", 0.5)
	w.find(t, w.feed, "RUST 2.0")
	doubtful := w.find(t, w.feed, "RUST doubtful")
	w.find(t, w.feed, "RUST also so")
	w.find(t, w.feed, "Gardening")

	req := radar.PreviewTopicRequest{Description: "RUST"}
	preview := func() *radar.TopicPreview {
		t.Helper()
		p, err := w.svc.PreviewTopic(ctx, w.user, req)
		require.NoError(t, err)
		return p
	}
	titles := func(p *radar.TopicPreview) map[string]string {
		out := map[string]string{}
		for _, r := range p.Items {
			out[*r.Finding.Title] = r.Standing
		}
		return out
	}

	require.Equal(t, radar.PreviewReading, preview().Status)
	w.work(t)
	p := preview()
	require.Equal(t, radar.PreviewChecking, p.Status)
	require.Equal(t, 3, p.Close)
	require.Equal(t, map[string]string{"RUST 2.0": "pending", "RUST doubtful": "pending", "RUST also so": "pending",
		"Gardening": "no"}, titles(p))
	for _, r := range p.Items {
		require.Equal(t, *r.Finding.Title == "Gardening", r.Far, *r.Finding.Title)
	}
	require.Empty(t, w.drafts, "the author may still be typing")

	_, err := w.pool.Exec(ctx, `UPDATE radar_questions SET created_at = created_at - interval '2 seconds'`)
	require.NoError(t, err)
	preview()
	w.work(t)
	p = preview()
	require.Equal(t, radar.PreviewDone, p.Status)
	require.Equal(t, map[string]string{"RUST 2.0": "match", "RUST doubtful": "match", "RUST also so": "match",
		"Gardening": "no"}, titles(p))

	req.Feedback = []radar.TopicFeedback{{FindingID: doubtful, Verdict: radar.VerdictIrrelevant}}
	want := map[string]string{"RUST 2.0": "match", "RUST doubtful": "no", "RUST also so": "maybe", "Gardening": "no"}
	require.Equal(t, want, titles(preview()))

	// The topic is saved as previewed, before any worker has seen it.
	topic, err := w.svc.CreateTopic(ctx, w.user, radar.CreateTopicRequest{Description: "RUST", Feedback: req.Feedback})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"RUST 2.0": "match", "RUST also so": "maybe"}, standings(t, w.pool, topic.ID))

	read := len(w.models.Read())
	w.work(t)
	require.Len(t, w.models.Read(), read, "everything has been read for the draft")
	got, err := w.svc.GetTopic(ctx, w.user, topic.ID)
	require.NoError(t, err)
	require.False(t, got.Checking)
	require.Equal(t, 1, got.Stats.TotalCount)
	require.Equal(t, 1, got.Stats.MaybeCount)

	// Taking the mark back takes effect with the request.
	require.NoError(t, w.svc.DeleteTopicFeedback(ctx, w.user, topic.ID, doubtful))
	list, err := w.svc.ListMatches(ctx, radar.ListMatchesParams{UserID: w.user})
	require.NoError(t, err)
	require.Equal(t, 3, list.Total)
}
