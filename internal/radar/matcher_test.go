package radar_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ismd/linktheca/internal/core/llama"
	"github.com/ismd/linktheca/internal/radar"
	"github.com/ismd/linktheca/internal/radar/radartest"
	"github.com/ismd/linktheca/internal/testing/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// matcherFixture is a user with a feed, and the workers' side of Radar.
type matcherFixture struct {
	pool    *pgxpool.Pool
	store   *radar.Store
	models  *radartest.Models
	matcher *radar.Matcher
	user    int64
	feed    int64
}

func newMatcherFixture(t *testing.T) *matcherFixture {
	t.Helper()

	pool := testdb.New(t)
	f := &matcherFixture{pool: pool, store: radar.NewStore(pool), models: &radartest.Models{}, user: seedUser(t, pool)}
	f.matcher = radar.NewMatcher(f.store, f.models, f.models, testFresh)
	f.feed = seedFeed(t, pool, "https://f.example/rss", "Feed")
	seedSubscription(t, pool, f.user, f.feed)

	return f
}

func (f *matcherFixture) topic(t *testing.T, about string, except *string) int64 {
	t.Helper()
	topic, err := f.store.CreateTopic(t.Context(), radar.CreateTopicParams{
		UserID: f.user, Name: about, Description: about, Except: except,
	})
	require.NoError(t, err)
	return topic.ID
}

// embedded adds an article and gives it its vector.
func (f *matcherFixture) embedded(t *testing.T, title string) (id int64, near []int64) {
	t.Helper()
	id = seedFinding(t, f.pool, f.feed, "https://a.example/"+title, title)
	near, err := f.matcher.EmbedFinding(t.Context(), id, false)
	require.NoError(t, err)
	return id, near
}

func (f *matcherFixture) check(t *testing.T, topic int64) {
	t.Helper()
	more, err := f.matcher.CheckTopic(t.Context(), topic)
	require.NoError(t, err)
	require.False(t, more)
}

func TestMatcher_CheckTopic(t *testing.T) {
	f := newMatcherFixture(t)
	f.embedded(t, "RUST 2.0")
	f.embedded(t, "NEARRUST on old iron")
	f.embedded(t, "Gardening")
	topic := f.topic(t, "RUST", nil)

	f.check(t, topic)
	require.Equal(t, map[string]string{"RUST 2.0": "match"}, standings(t, f.pool, topic))
	require.ElementsMatch(t, []string{"RUST ← RUST 2.0 | Feed", "RUST ← NEARRUST on old iron | Feed"}, f.models.Read(),
		"the judge reads what is close, and only that")

	got, err := f.store.GetTopicWithStats(t.Context(), f.user, topic)
	require.NoError(t, err)
	require.False(t, got.Checking)

	// Nothing has changed, so nothing is asked again.
	f.check(t, topic)
	require.Len(t, f.models.Read(), 2)

	// A new article finds the topic.
	_, near := f.embedded(t, "RUST in space")
	require.Equal(t, []int64{topic}, near)
	f.check(t, topic)
	require.Equal(t, map[string]string{"RUST 2.0": "match", "RUST in space": "match"}, standings(t, f.pool, topic))
}

// Whoever follows the same thing shares what the judge has read, whichever
// topic had it read.
func TestMatcher_CheckTopic_sameWords(t *testing.T) {
	f := newMatcherFixture(t)
	f.embedded(t, "RUST 2.0")
	topic := f.topic(t, "RUST", new("BETA"))
	f.check(t, topic)

	neighbour := seedUser(t, f.pool)
	seedSubscription(t, f.pool, neighbour, f.feed)
	created, err := f.store.CreateTopic(t.Context(), radar.CreateTopicParams{
		UserID: neighbour, Name: "Rust", Description: "RUST", Except: new("BETA"),
	})
	require.NoError(t, err)
	twin := created.ID
	f.check(t, twin)
	require.Equal(t, map[string]string{"RUST 2.0": "match"}, standings(t, f.pool, twin))
	read := len(f.models.Read())
	require.Equal(t, 2, read, "the article and the exception, once each")

	// New articles are read for one of the two and reach both.
	f.embedded(t, "RUST in space")
	f.embedded(t, "RUST 3.0 BETA")
	f.check(t, topic)
	f.check(t, twin)
	want := map[string]string{"RUST 2.0": "match", "RUST in space": "match"}
	require.Equal(t, want, standings(t, f.pool, topic))
	require.Equal(t, want, standings(t, f.pool, twin))
	require.Len(t, f.models.Read(), read+4)

	// So do those of a feed that only one of them followed so far.
	own := seedFeed(t, f.pool, "https://own.example/rss", "Own")
	seedSubscription(t, f.pool, f.user, own)
	id := seedFinding(t, f.pool, own, "https://a.example/own", "RUST at home")
	_, err = f.matcher.EmbedFinding(t.Context(), id, false)
	require.NoError(t, err)
	f.check(t, topic)
	f.check(t, twin)
	require.Equal(t, want, standings(t, f.pool, twin), "it is not in a feed of theirs")

	seedSubscription(t, f.pool, neighbour, own)
	f.check(t, twin)
	require.Equal(t, "match", standings(t, f.pool, twin)["RUST at home"])
	require.Len(t, f.models.Read(), read+6)
}

// meanwhile is a judge during whose reading something else happens.
type meanwhile struct {
	*radartest.Models
	do func()
}

func (j meanwhile) Margin(ctx context.Context, r radar.Reading) (float32, error) {
	j.do()
	return j.Models.Margin(ctx, r)
}

// The judge takes seconds, and people delete things. That is no error.
func TestMatcher_deletedMeanwhile(t *testing.T) {
	f := newMatcherFixture(t)
	topic := f.topic(t, "RUST", nil)
	f.embedded(t, "RUST 1.0")
	gone, _ := f.embedded(t, "RUST 2.0")

	f.matcher = radar.NewMatcher(f.store, f.models, meanwhile{f.models, func() {
		_, err := f.pool.Exec(t.Context(), `DELETE FROM radar_findings WHERE id = $1`, gone)
		require.NoError(t, err)
	}}, testFresh)
	f.check(t, topic)
	require.Equal(t, map[string]string{"RUST 1.0": "match"}, standings(t, f.pool, topic))

	f.embedded(t, "RUST 3.0")
	f.matcher = radar.NewMatcher(f.store, f.models, meanwhile{f.models, func() {
		require.NoError(t, f.store.DeleteTopic(t.Context(), f.user, topic))
	}}, testFresh)
	f.check(t, topic)
}

func TestMatcher_CheckTopic_exception(t *testing.T) {
	f := newMatcherFixture(t)
	f.embedded(t, "RUST 2.0")
	f.embedded(t, "RUST 2.0 BETA")
	topic := f.topic(t, "RUST", new("BETA"))

	f.check(t, topic)
	require.Equal(t, map[string]string{"RUST 2.0": "match"}, standings(t, f.pool, topic))

	// Without the exception the article is back, and nobody has to read it.
	read := len(f.models.Read())
	_, err := f.store.UpdateTopic(t.Context(), f.user, topic, radar.UpdateTopicParams{Except: new("")})
	require.NoError(t, err)
	settle(t, f.store, topic)
	require.Equal(t, map[string]string{"RUST 2.0": "match", "RUST 2.0 BETA": "match"}, standings(t, f.pool, topic))
	f.check(t, topic)
	require.Len(t, f.models.Read(), read)
}

// Edited words are other words: what the topic shows is read again, and what
// does not belong any more goes.
func TestMatcher_CheckTopic_reworded(t *testing.T) {
	f := newMatcherFixture(t)
	f.embedded(t, "RUST 2.0")
	f.embedded(t, "RUST and GO")
	f.embedded(t, "GO 1.30")
	topic := f.topic(t, "RUST", nil)
	f.check(t, topic)

	_, err := f.store.UpdateTopic(t.Context(), f.user, topic, radar.UpdateTopicParams{Description: new("GO")})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"RUST 2.0": "match", "RUST and GO": "match"}, standings(t, f.pool, topic),
		"until then the topic shows what it had")

	f.check(t, topic)
	require.Equal(t, map[string]string{"RUST 2.0": "hidden", "RUST and GO": "match", "GO 1.30": "match"},
		standings(t, f.pool, topic))
}

func TestMatcher_CheckTopic_pausedOrDeleted(t *testing.T) {
	f := newMatcherFixture(t)
	f.embedded(t, "RUST 2.0")
	topic := f.topic(t, "RUST", nil)
	_, err := f.store.UpdateTopic(t.Context(), f.user, topic, radar.UpdateTopicParams{IsActive: new(false)})
	require.NoError(t, err)

	f.check(t, topic)
	f.check(t, 424242)
	require.Empty(t, f.models.Read())
}

func TestMatcher_modelsDown(t *testing.T) {
	f := newMatcherFixture(t)
	topic := f.topic(t, "RUST", nil)
	id, _ := f.embedded(t, "RUST 2.0")

	down := fmt.Errorf("%w: connection refused", llama.ErrUnavailable)
	f.models.Fail(down)
	_, err := f.matcher.CheckTopic(t.Context(), topic)
	require.ErrorIs(t, err, llama.ErrUnavailable)
	_, err = f.matcher.EmbedFinding(t.Context(), id, true)
	require.ErrorIs(t, err, llama.ErrUnavailable)

	f.models.Fail(nil)
	f.check(t, topic)
	require.Equal(t, map[string]string{"RUST 2.0": "match"}, standings(t, f.pool, topic))
}

// timeout is an error like the one of a request that took too long.
type timeout struct{}

func (timeout) Error() string { return "took too long" }
func (timeout) Timeout() bool { return true }

func TestMatcher_anArticleTheJudgeCannotRead(t *testing.T) {
	f := newMatcherFixture(t)
	f.embedded(t, "RUST poison")
	f.embedded(t, "RUST and MORE")
	topic := f.topic(t, "RUST", nil)

	f.models.FailOn("poison", timeout{})
	_, err := f.matcher.CheckTopic(t.Context(), topic)
	require.ErrorAs(t, err, &timeout{}, "a slow server is no reason to give up on an article")

	f.models.FailOn("poison", errors.New("model server answered 500: cannot tokenize"))
	f.check(t, topic)
	require.Equal(t, map[string]string{"RUST and MORE": "match"}, standings(t, f.pool, topic),
		"one bad article does not hold up the others")
}

func TestMatcher_EmbedFinding(t *testing.T) {
	f := newMatcherFixture(t)
	ctx := t.Context()
	topic := f.topic(t, "RUST", nil)
	f.check(t, topic)

	id, near := f.embedded(t, "News of the week")
	require.Empty(t, near)
	require.Equal(t, "News of the week | Feed", f.models.Embedded()[1])

	// Once is enough, unless the page came later.
	near, err := f.matcher.EmbedFinding(ctx, id, false)
	require.NoError(t, err)
	require.Empty(t, near)
	require.Len(t, f.models.Embedded(), 2)

	content := seedPage(t, f.pool, "https://a.example/news", 0)
	_, err = f.pool.Exec(ctx, `UPDATE article_contents SET text = $2 WHERE id = $1`,
		content, "RUST has a new release. "+strings.Repeat("And so on. ", 30))
	require.NoError(t, err)
	require.NoError(t, f.store.SetFindingContent(ctx, id, content))
	near, err = f.matcher.EmbedFinding(ctx, id, true)
	require.NoError(t, err)
	require.Equal(t, []int64{topic}, near)

	near, err = f.matcher.EmbedFinding(ctx, 424242, false)
	require.NoError(t, err, "deleted with its feed")
	require.Empty(t, near)
}

func TestMatcher_CheckDraft(t *testing.T) {
	f := newMatcherFixture(t)
	ctx := t.Context()
	f.embedded(t, "RUST 2.0")
	f.embedded(t, "RUST BETA")
	f.embedded(t, "NEARRUST on old iron")
	f.embedded(t, "Gardening")

	ask := func(about string) *radar.Question {
		t.Helper()
		q, err := f.store.AskQuestion(ctx, about)
		require.NoError(t, err)
		return q
	}
	// later makes it look as if the drafts were asked for some time ago.
	later := func(d time.Duration) {
		t.Helper()
		_, err := f.pool.Exec(ctx, `UPDATE radar_questions
			SET created_at = created_at - $1::interval, asked_at = asked_at - $1::interval`, d)
		require.NoError(t, err)
	}
	draft := radar.Draft{UserID: f.user, QuestionID: ask("RUST").ID, ExceptID: ask("BETA").ID}
	check := func() {
		t.Helper()
		more, err := f.matcher.CheckDraft(ctx, draft)
		require.NoError(t, err)
		require.False(t, more)
	}

	check()
	require.Len(t, f.models.Embedded(), 6, "both texts have a vector")
	require.Empty(t, f.models.Read(), "but their author may still be typing")

	later(2 * time.Second)
	ask("RUST")
	check()
	require.Empty(t, f.models.Read(), "the exception is part of the draft")

	ask("BETA")
	check()
	require.ElementsMatch(t, []string{
		"RUST ← RUST 2.0 | Feed", "BETA ← RUST 2.0 | Feed",
		"RUST ← RUST BETA | Feed", "BETA ← RUST BETA | Feed",
		"RUST ← NEARRUST on old iron | Feed", // not about RUST, so the exception does not matter
	}, f.models.Read())

	// What was read for the draft counts for the topic.
	topic := f.topic(t, "RUST", new("BETA"))
	settle(t, f.store, topic)
	require.Equal(t, map[string]string{"RUST 2.0": "match"}, standings(t, f.pool, topic))
	f.check(t, topic)
	require.Len(t, f.models.Read(), 5)

	// Nobody looks at the draft any more.
	f.embedded(t, "RUST in space")
	later(time.Minute)
	check()
	require.Len(t, f.models.Read(), 5)

	_, err := f.matcher.CheckDraft(ctx, radar.Draft{UserID: f.user, QuestionID: 424242})
	require.NoError(t, err)
}

func TestMatcher_CheckDraft_more(t *testing.T) {
	f := newMatcherFixture(t)
	ctx := t.Context()
	for i := range 7 {
		f.embedded(t, fmt.Sprintf("RUST %d", i))
	}
	q, err := f.store.AskQuestion(ctx, "RUST")
	require.NoError(t, err)
	_, err = f.pool.Exec(ctx, `UPDATE radar_questions SET created_at = created_at - interval '2 seconds'`)
	require.NoError(t, err)

	draft := radar.Draft{UserID: f.user, QuestionID: q.ID}
	check := func() {
		t.Helper()
		// The first turn may end with the vector.
		for range 2 {
			_, err := f.store.AskQuestion(ctx, "RUST")
			require.NoError(t, err)
			_, err = f.matcher.CheckDraft(ctx, draft)
			require.NoError(t, err)
		}
	}

	check()
	require.Len(t, f.models.Read(), 5)

	draft.More = true
	check()
	require.Len(t, f.models.Read(), 7, "only what has not been read yet")
}

// Without a judge the scores decide, by the same rules.
func TestMatcher_ScoreJudge(t *testing.T) {
	f := newMatcherFixture(t)
	f.matcher = radar.NewMatcher(f.store, f.models, radar.ScoreJudge{}, testFresh)
	f.embedded(t, "RUST 2.0")
	f.embedded(t, "RUST BETA")
	f.embedded(t, "Gardening")
	topic := f.topic(t, "RUST", new("BETA"))

	f.check(t, topic)
	require.Empty(t, f.models.Read())
	require.Equal(t, map[string]string{"RUST 2.0": "match"}, standings(t, f.pool, topic))
}

func TestMatcher_stopsWithItsContext(t *testing.T) {
	f := newMatcherFixture(t)
	topic := f.topic(t, "RUST", nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	_, err := f.matcher.CheckTopic(ctx, topic)
	require.ErrorIs(t, err, context.Canceled)
}
