package radar_test

import (
	"context"
	"testing"
	"time"

	"github.com/ismd/linktheca/internal/radar"
	"github.com/ismd/linktheca/internal/radar/radartest"
	"github.com/ismd/linktheca/internal/testing/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pgvector/pgvector-go"
	"github.com/stretchr/testify/require"
)

// topicFixture is a user with one topic about RUST and one feed they follow.
type topicFixture struct {
	pool     *pgxpool.Pool
	store    *radar.Store
	user     int64
	feed     int64
	topic    int64
	question int64
	except   int64 // 0 without an exception
}

func newTopicFixture(t *testing.T, except *string) *topicFixture {
	t.Helper()

	pool := testdb.New(t)
	f := &topicFixture{pool: pool, store: radar.NewStore(pool), user: seedUser(t, pool)}
	f.feed = seedFeed(t, pool, "https://f.example/rss", "Feed")
	seedSubscription(t, pool, f.user, f.feed)

	topic, err := f.store.CreateTopic(t.Context(), radar.CreateTopicParams{
		UserID: f.user, Name: "Rust", Description: "RUST", Except: except,
	})
	require.NoError(t, err)
	f.topic = topic.ID

	state, err := f.store.GetTopicState(t.Context(), f.topic)
	require.NoError(t, err)
	f.question = state.QuestionID
	require.NoError(t, f.store.SetQuestionEmbedding(t.Context(), f.question, radartest.TopicVector("RUST")))
	if state.ExceptID != nil {
		f.except = *state.ExceptID
		require.NoError(t, f.store.SetQuestionEmbedding(t.Context(), f.except, radartest.TopicVector(*except)))
	}
	f.settle(t)

	return f
}

const testFresh = 14 * 24 * time.Hour

var testLookback = radar.Lookback(testFresh)

func testReach() radar.Reach {
	now := time.Now()
	return radar.Reach{Judge: testJudge, Since: now.Add(-testLookback), Fresh: now.Add(-testFresh)}
}

func (f *topicFixture) settle(t *testing.T) {
	t.Helper()
	settle(t, f.store, f.topic)
}

func settle(t *testing.T, store *radar.Store, topic int64) {
	t.Helper()
	_, err := store.SettleTopic(t.Context(), topic, testReach(), radar.Learn)
	require.NoError(t, err)

	changed, err := store.SettleTopic(t.Context(), topic, testReach(), radar.Learn)
	require.NoError(t, err)
	require.False(t, changed, "the same evidence settles a topic the same way")
}

// article adds an article with a vector to a feed, found so long ago.
func (f *topicFixture) article(t *testing.T, feed int64, title string, age time.Duration) int64 {
	t.Helper()
	var id int64
	require.NoError(t, f.pool.QueryRow(t.Context(), `
		INSERT INTO radar_findings (feed_id, url, title, embedding, discovered_at)
		VALUES ($1, 'https://a.example/' || $2, $2, $3, $4) RETURNING id`,
		feed, title, pgvector.NewVector(radartest.ArticleVector(title)), time.Now().Add(-age)).Scan(&id))
	return id
}

func (f *topicFixture) answer(t *testing.T, question, finding int64, margin float32) {
	t.Helper()
	require.NoError(t, f.store.SaveAnswer(t.Context(), question, finding, testJudge, margin))
}

func (f *topicFixture) mark(t *testing.T, finding int64, verdict string) {
	t.Helper()
	require.NoError(t, f.store.SetTopicFeedback(t.Context(), f.user, f.topic, finding, verdict))
}

// standings returns where each article stands with a topic, by title.
func standings(t *testing.T, pool *pgxpool.Pool, topic int64) map[string]string {
	t.Helper()
	rows, err := pool.Query(t.Context(), `
		SELECT f.title, m.standing FROM radar_topic_matches m
		JOIN radar_findings f ON f.id = m.finding_id WHERE m.topic_id = $1`, topic)
	require.NoError(t, err)
	defer rows.Close()

	out := map[string]string{}
	for rows.Next() {
		var title, standing string
		require.NoError(t, rows.Scan(&title, &standing))
		out[title] = standing
	}
	require.NoError(t, rows.Err())

	return out
}

func TestStore_SettleTopic_placesArticlesByTheLine(t *testing.T) {
	f := newTopicFixture(t, nil)
	for title, margin := range map[string]float32{"yes": 2, "even": 0, "almost": -0.9, "no": -1.1} {
		f.answer(t, f.question, f.article(t, f.feed, title, 0), margin)
	}

	f.settle(t)
	require.Equal(t, map[string]string{"yes": "match", "even": "match", "almost": "maybe"},
		standings(t, f.pool, f.topic), "an article that was never shown leaves no trace")
}

func TestStore_SettleTopic_takesOnlyWhatTheOwnerFollows(t *testing.T) {
	f := newTopicFixture(t, nil)
	stranger := seedUser(t, f.pool)
	personal := seedFeed(t, f.pool, "https://personal.example/rss", "Personal")
	seedSubscription(t, f.pool, stranger, personal)

	// The stranger has a topic with the same words, so their answers are ours.
	f.answer(t, f.question, f.article(t, personal, "secret", 0), 5)
	old := f.article(t, f.feed, "old", testLookback+time.Hour)
	f.answer(t, f.question, old, 5)

	f.settle(t)
	require.Empty(t, standings(t, f.pool, f.topic))

	// A mark is the user's own word, whatever the age.
	f.mark(t, old, radar.VerdictRelevant)
	f.settle(t)
	require.Equal(t, map[string]string{"old": "match"}, standings(t, f.pool, f.topic))
}

func TestStore_SettleTopic_marksDecideAndMoveTheLine(t *testing.T) {
	f := newTopicFixture(t, nil)
	doubtful := f.article(t, f.feed, "doubtful", 0)
	neighbour := f.article(t, f.feed, "neighbour", 0)
	sure := f.article(t, f.feed, "sure", 0)
	f.answer(t, f.question, doubtful, 0.4)
	f.answer(t, f.question, neighbour, 0.6)
	f.answer(t, f.question, sure, 4)
	f.settle(t)
	require.Equal(t, map[string]string{"doubtful": "match", "neighbour": "match", "sure": "match"},
		standings(t, f.pool, f.topic))

	f.mark(t, doubtful, radar.VerdictIrrelevant)
	f.settle(t)
	require.Equal(t, map[string]string{"doubtful": "hidden", "neighbour": "maybe", "sure": "match"},
		standings(t, f.pool, f.topic), "the line has moved up past the neighbour")

	topic, err := f.store.GetTopicWithStats(t.Context(), f.user, f.topic)
	require.NoError(t, err)
	require.Positive(t, topic.Strictness)

	require.NoError(t, f.store.DeleteTopicFeedback(t.Context(), f.user, f.topic, doubtful))
	f.settle(t)
	require.Equal(t, map[string]string{"doubtful": "match", "neighbour": "match", "sure": "match"},
		standings(t, f.pool, f.topic), "taking the mark back restores everything")

	f.answer(t, f.question, doubtful, -5)
	f.mark(t, doubtful, radar.VerdictRelevant)
	f.settle(t)
	require.Equal(t, "match", standings(t, f.pool, f.topic)["doubtful"], "✓ wins against the judge")
}

func TestStore_SettleTopic_exception(t *testing.T) {
	f := newTopicFixture(t, new("BETA"))
	excepted := f.article(t, f.feed, "excepted", 0)
	kept := f.article(t, f.feed, "kept", 0)
	open := f.article(t, f.feed, "open", 0)
	wanted := f.article(t, f.feed, "wanted", 0)
	for _, id := range []int64{excepted, kept, open, wanted} {
		f.answer(t, f.question, id, 2)
	}
	f.answer(t, f.except, excepted, 0)
	f.answer(t, f.except, kept, -0.1)
	f.answer(t, f.except, wanted, 5)
	f.mark(t, wanted, radar.VerdictRelevant)

	f.settle(t)
	require.Equal(t, map[string]string{"kept": "match", "wanted": "match"}, standings(t, f.pool, f.topic),
		"an article is not shown before its exception has been asked about, and ✓ wins against it")
}

func TestStore_SettleTopic_forgetsNothingItCannotJudge(t *testing.T) {
	f := newTopicFixture(t, nil)

	// A match from before there was a judge, and an answer of another one.
	before := f.article(t, f.feed, "before", testLookback+time.Hour)
	seedMatch(t, f.pool, f.topic, before, "seen")
	other := f.article(t, f.feed, "other judge", 0)
	require.NoError(t, f.store.SaveAnswer(t.Context(), f.question, other, testJudge+1, 5))

	f.settle(t)
	require.Equal(t, map[string]string{"before": "match"}, standings(t, f.pool, f.topic))
}

func TestStore_SettleTopic_aMaybeThatBecomesAMatchIsNew(t *testing.T) {
	f := newTopicFixture(t, nil)
	id := f.article(t, f.feed, "a", 0)
	f.answer(t, f.question, id, -0.5)
	f.settle(t)

	past := time.Now().Add(-48 * time.Hour)
	_, err := f.pool.Exec(t.Context(), `UPDATE radar_topic_matches SET matched_at = $1`, past)
	require.NoError(t, err)

	f.mark(t, id, radar.VerdictRelevant)
	f.settle(t)

	var matchedAt time.Time
	require.NoError(t, f.pool.QueryRow(t.Context(), `SELECT matched_at FROM radar_topic_matches`).Scan(&matchedAt))
	require.WithinDuration(t, time.Now(), matchedAt, time.Minute)
}

func (f *topicFixture) unread(t *testing.T) int {
	t.Helper()
	n, err := f.store.CountUnread(t.Context(), f.topic, testReach())
	require.NoError(t, err)
	return n
}

// Everything the topic has to have read, in the order it is read, answering
// each article with what margin says.
func (f *topicFixture) readAll(t *testing.T, margin func(title string) float32) []string {
	t.Helper()
	var order []string
	for range 20 {
		r, err := f.store.NextReading(t.Context(), f.topic, testReach())
		require.NoError(t, err)
		if r == nil {
			return order
		}
		order = append(order, r.About+" ← "+r.Article.Heading)
		f.answer(t, r.QuestionID, r.FindingID, margin(r.Article.Heading))
		f.settle(t)
	}
	t.Fatal("the topic never ends")
	return nil
}

func TestStore_NextReading_order(t *testing.T) {
	f := newTopicFixture(t, new("BETA"))
	unread := f.article(t, f.feed, "RUST and more CARGO", time.Hour)
	f.article(t, f.feed, "RUST", 2*time.Hour)
	f.article(t, f.feed, "BETA of RUST", 3*time.Hour)
	f.article(t, f.feed, "Gardening", time.Hour)
	f.article(t, f.feed, "old RUST", testLookback+time.Hour)
	f.article(t, seedFeed(t, f.pool, "https://other.example/rss", "Other"), "other RUST", time.Hour)
	shown := f.article(t, f.feed, "shown before", 24*time.Hour)
	seedMatch(t, f.pool, f.topic, shown, "new")
	marked := f.article(t, f.feed, "marked", testLookback+48*time.Hour)
	f.mark(t, marked, radar.VerdictRelevant)

	require.Equal(t, 5, f.unread(t))

	order := f.readAll(t, func(title string) float32 {
		if title == "shown before | Feed" {
			return -5
		}
		return 2
	})
	require.Equal(t, []string{
		"RUST ← shown before | Feed", // what the topic shows and what is marked, newest first
		"RUST ← marked | Feed",
		"RUST ← RUST | Feed", // then the closest article,
		"BETA ← RUST | Feed", // and at once its exception
	}, order[:4])
	require.ElementsMatch(t, []string{
		"RUST ← RUST and more CARGO | Feed", "BETA ← RUST and more CARGO | Feed",
		"RUST ← BETA of RUST | Feed", "BETA ← BETA of RUST | Feed",
	}, order[4:], "nothing far from the topic, too old or from another feed is read")

	require.Zero(t, f.unread(t))

	// An article without a vector waits for it.
	_, err := f.pool.Exec(t.Context(), `UPDATE radar_findings SET embedding = NULL WHERE id = $1`, unread)
	require.NoError(t, err)
	_, err = f.pool.Exec(t.Context(), `DELETE FROM radar_answers`)
	require.NoError(t, err)
	require.Equal(t, 3, f.unread(t), "the marked one and the two others about RUST")
}

// A topic reads all the fresh articles close to it, but only the closest of the
// older ones, and those are not news.
func TestStore_NextReading_olderArticles(t *testing.T) {
	f := newTopicFixture(t, nil)
	ctx := t.Context()
	draft := radar.Draft{UserID: f.user, QuestionID: f.question}
	vec, offset := radar.LearnVector(radartest.TopicVector("RUST"), nil)

	f.article(t, f.feed, "RUST and CARGO", testFresh-time.Hour)
	f.article(t, f.feed, "older RUST and CARGO", testFresh+time.Hour)
	require.Equal(t, 2, f.unread(t))

	// A hundred older ones that are closer.
	_, err := f.pool.Exec(ctx, `
		INSERT INTO radar_findings (feed_id, url, title, embedding, discovered_at)
		SELECT $1, 'https://a.example/' || n, 'older ' || n, $2, $3
		FROM generate_series(1, 100) n`,
		f.feed, pgvector.NewVector(radartest.ArticleVector("RUST")), time.Now().Add(-testFresh-time.Hour))
	require.NoError(t, err)
	require.Equal(t, 101, f.unread(t))
	_, near, err := f.store.DraftRows(ctx, draft, vec, offset, testReach(), 10)
	require.NoError(t, err)
	require.Equal(t, 101, near, "a draft promises what its topic will read")

	// What has been read still counts, or the topic would go on for ever.
	_, err = f.pool.Exec(ctx, `
		INSERT INTO radar_answers (question_id, finding_id, judge, margin)
		SELECT $1, id, $2, CASE WHEN title = 'older 1' THEN 3 ELSE -3 END
		FROM radar_findings WHERE title ~ '^older [0-9]'`, f.question, testJudge)
	require.NoError(t, err)
	require.Equal(t, []string{"RUST ← RUST and CARGO | Feed"},
		f.readAll(t, func(string) float32 { return 3 }))

	var states map[string]string
	require.NoError(t, f.pool.QueryRow(ctx, `
		SELECT jsonb_object_agg(f.title, m.state)
		FROM radar_topic_matches m JOIN radar_findings f ON f.id = m.finding_id
		WHERE m.standing = 'match'`).Scan(&states))
	require.Equal(t, map[string]string{"RUST and CARGO": "new", "older 1": "seen"}, states)
}

func TestStore_NextReading_pausedTopic(t *testing.T) {
	f := newTopicFixture(t, nil)
	f.article(t, f.feed, "RUST", 0)
	_, err := f.store.UpdateTopic(t.Context(), f.user, f.topic, radar.UpdateTopicParams{IsActive: new(false)})
	require.NoError(t, err)

	r, err := f.store.NextReading(t.Context(), f.topic, testReach())
	require.NoError(t, err)
	require.Nil(t, r)
}

// An accepted article shows the topic what else it is about.
func TestStore_SettleTopic_learnsFromAcceptedArticles(t *testing.T) {
	f := newTopicFixture(t, nil)
	bridge := f.article(t, f.feed, "RUST with CARGO", 0)
	f.article(t, f.feed, "CARGO", 0)

	r, err := f.store.NextReading(t.Context(), f.topic, testReach())
	require.NoError(t, err)
	require.Equal(t, bridge, r.FindingID)
	f.answer(t, f.question, bridge, 3)

	r, err = f.store.NextReading(t.Context(), f.topic, testReach())
	require.NoError(t, err)
	require.Nil(t, r, "the topic does not know CARGO yet")

	f.settle(t)
	r, err = f.store.NextReading(t.Context(), f.topic, testReach())
	require.NoError(t, err)
	require.NotNil(t, r)
	require.Equal(t, "CARGO | Feed", r.Article.Heading)
}

func TestStore_MarkTopicChecked(t *testing.T) {
	f := newTopicFixture(t, nil)
	ctx := t.Context()
	state, err := f.store.GetTopicState(ctx, f.topic)
	require.NoError(t, err)

	checking := func() bool {
		t.Helper()
		topic, err := f.store.GetTopicWithStats(ctx, f.user, f.topic)
		require.NoError(t, err)
		return topic.Checking
	}
	require.True(t, checking())

	ok, err := f.store.MarkTopicChecked(ctx, f.topic, *state)
	require.NoError(t, err)
	require.True(t, ok)
	require.False(t, checking())

	due, err := f.store.ListTopicsToCheck(ctx, time.Now().Add(-10*time.Minute), 10)
	require.NoError(t, err)
	require.Empty(t, due)
	due, err = f.store.ListTopicsToCheck(ctx, time.Now().Add(time.Minute), 10)
	require.NoError(t, err)
	require.Equal(t, []int64{f.topic}, due)

	ids, err := f.store.RecheckTopics(ctx, f.user)
	require.NoError(t, err)
	require.Equal(t, []int64{f.topic}, ids)
	require.True(t, checking())

	// The topic was given other words while it was being checked.
	_, err = f.store.UpdateTopic(ctx, f.user, f.topic, radar.UpdateTopicParams{Description: new("GO")})
	require.NoError(t, err)
	ok, err = f.store.MarkTopicChecked(ctx, f.topic, *state)
	require.NoError(t, err)
	require.False(t, ok)
	require.True(t, checking())
}

func TestStore_SetFindingEmbedding(t *testing.T) {
	f := newTopicFixture(t, nil)
	ctx := t.Context()
	id := seedFinding(t, f.pool, f.feed, "https://a.example/1", "RUST")
	hour := time.Now().Add(time.Hour)

	waiting, err := f.store.ListFindingsWithoutEmbedding(ctx, time.Now().Add(-testLookback), hour, 10)
	require.NoError(t, err)
	require.Equal(t, []int64{id}, waiting)
	n, err := f.store.CountFindingsWithoutEmbedding(ctx, f.user, time.Now().Add(-testLookback))
	require.NoError(t, err)
	require.Equal(t, 1, n)

	require.NoError(t, f.store.SetFindingEmbedding(ctx, id, radartest.ArticleVector("RUST")))
	near, err := f.store.ListTopicsNear(ctx, id, time.Now().Add(-testLookback))
	require.NoError(t, err)
	require.Equal(t, []int64{f.topic}, near)
	waiting, err = f.store.ListFindingsWithoutEmbedding(ctx, time.Now().Add(-testLookback), hour, 10)
	require.NoError(t, err)
	require.Empty(t, waiting)

	// Another vector means another text: it has to be read again.
	f.answer(t, f.question, id, 3)
	require.NoError(t, f.store.SetFindingEmbedding(ctx, id, radartest.ArticleVector("GO")))
	margins, err := f.store.ListMargins(ctx, f.question, testJudge, []int64{id})
	require.NoError(t, err)
	require.Empty(t, margins)
	near, err = f.store.ListTopicsNear(ctx, id, time.Now().Add(-testLookback))
	require.NoError(t, err)
	require.Empty(t, near)

	require.ErrorIs(t, f.store.SetFindingEmbedding(ctx, 424242, radartest.ArticleVector("GO")), radar.ErrNotFound)
}

// Marked articles are learned from, so they get a vector whatever their age.
func TestStore_ListFindingsWithoutEmbedding_oldOnes(t *testing.T) {
	f := newTopicFixture(t, nil)
	old := func(title string) int64 {
		id := f.article(t, f.feed, title, 2*testLookback)
		_, err := f.pool.Exec(t.Context(), `UPDATE radar_findings SET embedding = NULL WHERE id = $1`, id)
		require.NoError(t, err)
		return id
	}
	old("nobody needs it")
	marked := old("marked")
	f.mark(t, marked, radar.VerdictIrrelevant)

	ids, err := f.store.ListFindingsWithoutEmbedding(t.Context(), time.Now().Add(-testLookback), time.Now(), 10)
	require.NoError(t, err)
	require.Equal(t, []int64{marked}, ids)
}

func TestStore_Questions(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := t.Context()

	first, err := store.AskQuestion(ctx, "Docker im")
	require.NoError(t, err)
	require.False(t, first.Settled, "its author may still be typing")
	require.True(t, first.Watched)
	require.Nil(t, first.Vec)

	_, err = pool.Exec(ctx, `UPDATE radar_questions SET created_at = created_at - interval '2 seconds'`)
	require.NoError(t, err)
	again, err := store.AskQuestion(ctx, "Docker im")
	require.NoError(t, err)
	require.Equal(t, first.ID, again.ID)
	require.True(t, again.Settled)

	require.NoError(t, store.SetQuestionEmbedding(ctx, first.ID, unitVec(1).Slice()))
	_, err = pool.Exec(ctx, `UPDATE radar_questions SET asked_at = asked_at - interval '1 minute'`)
	require.NoError(t, err)
	left, err := store.GetQuestion(ctx, first.ID)
	require.NoError(t, err)
	require.False(t, left.Watched)
	require.Equal(t, unitVec(1).Slice(), left.Vec)

	_, err = store.GetQuestion(ctx, 424242)
	require.ErrorIs(t, err, radar.ErrNotFound)

	// Drafts nobody saved go, questions of topics stay.
	topic, err := store.CreateTopic(ctx, radar.CreateTopicParams{
		UserID: seedUser(t, pool), Name: "t", Description: "Docker images", Except: new("news"),
	})
	require.NoError(t, err)
	n, err := store.PruneQuestions(ctx, time.Now().Add(-time.Hour))
	require.NoError(t, err)
	require.Zero(t, n, "looked at a minute ago")
	n, err = store.PruneQuestions(ctx, time.Now().Add(time.Hour))
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	state, err := store.GetTopicState(ctx, topic.ID)
	require.NoError(t, err)
	for _, id := range []int64{state.QuestionID, *state.ExceptID} {
		_, err = store.GetQuestion(ctx, id)
		require.NoError(t, err)
	}
}

func TestStore_DraftRows(t *testing.T) {
	f := newTopicFixture(t, new("BETA"))
	ctx := t.Context()
	best := f.article(t, f.feed, "RUST", 0)
	good := f.article(t, f.feed, "RUST and CARGO", 0)
	far := f.article(t, f.feed, "Gardening", 0)
	f.article(t, f.feed, "old RUST", testLookback+time.Hour)
	f.article(t, seedFeed(t, f.pool, "https://other.example/rss", "Other"), "other RUST", 0)
	f.answer(t, f.question, best, 2)
	f.answer(t, f.except, best, -3)

	draft := radar.Draft{UserID: f.user, QuestionID: f.question, ExceptID: f.except}
	vec, offset := radar.LearnVector(radartest.TopicVector("RUST"), nil)

	rows, near, err := f.store.DraftRows(ctx, draft, vec, offset, testReach(), 10)
	require.NoError(t, err)
	require.Equal(t, 2, near)
	require.Len(t, rows, 3)
	require.Equal(t, []int64{best, good, far}, []int64{rows[0].Finding.ID, rows[1].Finding.ID, rows[2].Finding.ID})
	require.Equal(t, float32(2), *rows[0].Margin)
	require.Equal(t, float32(-3), *rows[0].ExceptMargin)
	require.Nil(t, rows[1].Margin)
	require.Nil(t, rows[1].ExceptMargin)
	require.Greater(t, rows[0].Score, rows[1].Score)
	require.Equal(t, "Feed", *rows[0].Finding.FeedTitle)

	rows, near, err = f.store.DraftRows(ctx, draft, vec, offset, testReach(), 1)
	require.NoError(t, err)
	require.Equal(t, 2, near, "the limit is on the rows, not on the count")
	require.Len(t, rows, 1)
}

func TestStore_ListMatches_standings(t *testing.T) {
	f := newTopicFixture(t, nil)
	ctx := t.Context()
	older := f.article(t, f.feed, "older", 48*time.Hour)
	newer := f.article(t, f.feed, "newer", time.Hour)
	doubtful := f.article(t, f.feed, "doubtful", 0)
	rejected := f.article(t, f.feed, "rejected", 0)
	f.answer(t, f.question, newer, 2)
	f.answer(t, f.question, doubtful, 0.5)
	f.answer(t, f.question, rejected, 0.1) // ✗ moves the line to about 1
	f.mark(t, rejected, radar.VerdictIrrelevant)
	f.settle(t)
	f.answer(t, f.question, older, 3) // read last, though it is the older one
	f.settle(t)

	list := func(standing string) []string {
		t.Helper()
		items, total, err := f.store.ListMatches(ctx, f.user, testJudge,
			radar.ListMatchesParams{Standing: standing, Limit: 10})
		require.NoError(t, err)
		require.Len(t, items, total)
		var titles []string
		for _, m := range items {
			require.Equal(t, standing, m.Standing)
			require.NotNil(t, m.Confidence)
			titles = append(titles, *m.Finding.Title)
		}
		return titles
	}
	require.Equal(t, []string{"newer", "older"}, list(radar.StandingMatch))
	require.Equal(t, []string{"doubtful"}, list(radar.StandingMaybe))

	// The reader can still open a hidden article, to take the mark back.
	var id int64
	require.NoError(t, f.pool.QueryRow(ctx,
		`SELECT id FROM radar_topic_matches WHERE finding_id = $1`, newer).Scan(&id))
	f.mark(t, newer, radar.VerdictIrrelevant)
	f.settle(t)
	require.Equal(t, []string{"older"}, list(radar.StandingMatch))
	m, err := f.store.GetMatch(ctx, f.user, testJudge, id)
	require.NoError(t, err)
	require.Equal(t, radar.StandingHidden, m.Standing)
	require.Equal(t, radar.VerdictIrrelevant, *m.Verdict)
	require.InDelta(t, radar.Confidence(2), *m.Confidence, 1e-6)

	// Another judge has not read anything.
	m, err = f.store.GetMatch(ctx, f.user, testJudge+1, id)
	require.NoError(t, err)
	require.Nil(t, m.Confidence)
}

// Two processes that settle one topic at once must not trip over each other.
func TestStore_SettleTopic_atOnce(t *testing.T) {
	f := newTopicFixture(t, nil)
	for _, title := range []string{"RUST a", "RUST b", "RUST c"} {
		f.answer(t, f.question, f.article(t, f.feed, title, 0), 2)
	}

	errs := make(chan error)
	for range 8 {
		go func() {
			_, err := f.store.SettleTopic(context.Background(), f.topic, testReach(), radar.Learn)
			errs <- err
		}()
	}
	for range 8 {
		require.NoError(t, <-errs)
	}
	require.Len(t, standings(t, f.pool, f.topic), 3)
}
