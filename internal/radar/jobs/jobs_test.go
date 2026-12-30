package jobs_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/ismd/linktheca/internal/core/content"
	"github.com/ismd/linktheca/internal/core/llama"
	"github.com/ismd/linktheca/internal/core/netsafe"
	"github.com/ismd/linktheca/internal/radar"
	"github.com/ismd/linktheca/internal/radar/crawler"
	"github.com/ismd/linktheca/internal/radar/jobs"
	"github.com/ismd/linktheca/internal/radar/radartest"
	"github.com/ismd/linktheca/internal/testing/testdb"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
	"github.com/riverqueue/river/rivertype"
	"github.com/stretchr/testify/require"
)

// fakeInserter records args and dispatches each one synchronously to the
// matching worker — so a single scheduler.Work call cascades through
// crawl → embed → check in-process.
type fakeInserter struct {
	dispatch map[string]func(ctx context.Context, args river.JobArgs)
	calls    []river.JobArgs
}

func newFakeInserter() *fakeInserter {
	return &fakeInserter{dispatch: map[string]func(context.Context, river.JobArgs){}}
}

func (f *fakeInserter) Insert(ctx context.Context, args river.JobArgs, _ *river.InsertOpts) (*rivertype.JobInsertResult, error) {
	f.calls = append(f.calls, args)
	if fn, ok := f.dispatch[args.Kind()]; ok {
		fn(ctx, args)
	}

	return &rivertype.JobInsertResult{}, nil
}

type fakeFetcher struct{ body []byte }

func (f *fakeFetcher) Fetch(_ context.Context, _, _, _ string) (*crawler.FetchResult, error) {
	return &crawler.FetchResult{StatusCode: 200, Body: f.body, Etag: `"v1"`}, nil
}

const window = 14 * 24 * time.Hour

// fixture is a user who follows one feed.
type fixture struct {
	pool    *pgxpool.Pool
	store   *radar.Store
	models  *radartest.Models
	matcher *radar.Matcher
	user    int64
	feed    int64
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	pool := testdb.New(t)
	fx := &fixture{pool: pool, store: radar.NewStore(pool), models: &radartest.Models{}}
	fx.matcher = radar.NewMatcher(fx.store, fx.models, fx.models, window)
	require.NoError(t, pool.QueryRow(t.Context(),
		`INSERT INTO users (email, password_hash, display_name) VALUES ('u@example.com', 'x', 'Tester') RETURNING id`).Scan(&fx.user))
	feed, err := fx.store.AddFeed(t.Context(), radar.AddFeedParams{
		URL: "https://x.example/feed.xml", Kind: "rss", FetchIntervalSeconds: 3600,
	})
	require.NoError(t, err)
	fx.feed = feed.ID
	_, err = fx.store.Subscribe(t.Context(), fx.user, feed.ID)
	require.NoError(t, err)

	return fx
}

func (fx *fixture) topic(t *testing.T, about string) int64 {
	t.Helper()
	topic, err := fx.store.CreateTopic(t.Context(), radar.CreateTopicParams{UserID: fx.user, Name: about, Description: about})
	require.NoError(t, err)
	return topic.ID
}

func (fx *fixture) finding(t *testing.T, title string) int64 {
	t.Helper()
	f, _, err := fx.store.UpsertFinding(t.Context(), radar.FindingUpsert{
		FeedID: fx.feed, ExternalID: &title, URL: "https://x.example/" + title, Title: &title,
	})
	require.NoError(t, err)
	return f.ID
}

func (fx *fixture) age(t *testing.T, findingID int64, by string) {
	t.Helper()
	_, err := fx.pool.Exec(t.Context(),
		`UPDATE radar_findings SET discovered_at = now() - $2::interval WHERE id = $1`, findingID, by)
	require.NoError(t, err)
}

func (fx *fixture) shown(t *testing.T, topicID int64) []string {
	t.Helper()
	rows, err := fx.pool.Query(t.Context(), `
		SELECT f.title FROM radar_topic_matches m JOIN radar_findings f ON f.id = m.finding_id
		WHERE m.topic_id = $1 AND m.standing = 'match' ORDER BY f.id`, topicID)
	require.NoError(t, err)
	titles, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return titles
}

// row stands in for the part of a job River fills in.
func row(id int64, attempt int) *rivertype.JobRow {
	return &rivertype.JobRow{ID: id, Attempt: attempt, MaxAttempts: 3}
}

// cascade passes jobs of the pipeline from worker to worker.
func (fx *fixture) cascade(t *testing.T, feed string, fetch *jobs.FetchFindingContentWorker) *jobs.ScheduleCrawlsWorker {
	t.Helper()
	scheduler := jobs.NewScheduleCrawlsWorker(fx.store)
	crawl := jobs.NewCrawlFeedWorker(fx.store, &fakeFetcher{body: []byte(feed)}, fetch != nil)
	embed := jobs.NewEmbedFindingWorker(fx.matcher, time.Minute)
	check := jobs.NewCheckTopicWorker(fx.matcher, time.Minute)

	inserter := newFakeInserter()
	scheduler.SetInserter(inserter)
	crawl.SetInserter(inserter)
	embed.SetInserter(inserter)
	if fetch != nil {
		fetch.SetInserter(inserter)
	}

	inserter.dispatch[jobs.CrawlFeedArgs{}.Kind()] = func(ctx context.Context, a river.JobArgs) {
		require.NoError(t, crawl.Work(ctx, &river.Job[jobs.CrawlFeedArgs]{Args: a.(jobs.CrawlFeedArgs)}))
	}
	inserter.dispatch[jobs.FetchFindingContentArgs{}.Kind()] = func(ctx context.Context, a river.JobArgs) {
		require.NoError(t, fetch.Work(ctx, &river.Job[jobs.FetchFindingContentArgs]{
			JobRow: row(1, 1), Args: a.(jobs.FetchFindingContentArgs),
		}))
	}
	inserter.dispatch[jobs.EmbedFindingArgs{}.Kind()] = func(ctx context.Context, a river.JobArgs) {
		require.NoError(t, embed.Work(ctx, &river.Job[jobs.EmbedFindingArgs]{Args: a.(jobs.EmbedFindingArgs)}))
	}
	inserter.dispatch[jobs.CheckTopicArgs{}.Kind()] = func(ctx context.Context, a river.JobArgs) {
		var snooze *river.JobSnoozeError
		err := check.Work(ctx, &river.Job[jobs.CheckTopicArgs]{Args: a.(jobs.CheckTopicArgs)})
		for range 20 {
			if !errors.As(err, &snooze) {
				break
			}
			err = check.Work(ctx, &river.Job[jobs.CheckTopicArgs]{Args: a.(jobs.CheckTopicArgs)})
		}
		require.NoError(t, err)
	}

	return scheduler
}

func TestJobs_FullPipeline(t *testing.T) {
	fx := newFixture(t)
	rust, zig := fx.topic(t, "RUST"), fx.topic(t, "ZIG")
	for _, id := range []int64{rust, zig} {
		_, err := fx.matcher.CheckTopic(t.Context(), id)
		require.NoError(t, err)
	}

	scheduler := fx.cascade(t, `<?xml version="1.0"?>
<rss version="2.0"><channel><title>Weekly</title>
<item><title>RUST ships</title><link>https://news.example/post/1</link>
<description>About compilers</description><guid>g1</guid></item>
</channel></rss>`, nil)

	require.NoError(t, scheduler.Work(t.Context(), &river.Job[jobs.ScheduleCrawlsArgs]{}))
	require.Equal(t, []string{"RUST ships"}, fx.shown(t, rust))
	require.Empty(t, fx.shown(t, zig))
	require.Equal(t, []string{"RUST ← RUST ships | Weekly"}, fx.models.Read(),
		"the feed's name is known before its first article is read")

	// Nothing is done twice.
	_, err := fx.pool.Exec(t.Context(), `UPDATE radar_feeds SET last_fetched_at = NULL`)
	require.NoError(t, err)
	require.NoError(t, scheduler.Work(t.Context(), &river.Job[jobs.ScheduleCrawlsArgs]{}))
	require.Len(t, fx.models.Read(), 1)
	require.Equal(t, []string{"RUST ships"}, fx.shown(t, rust))
}

// With page downloads on, a finding goes by the article's text rather than by
// the feed's summary.
func TestJobs_FullPipelineWithPageFetch(t *testing.T) {
	fx := newFixture(t)
	topic := fx.topic(t, "BORROWCK")
	_, err := fx.matcher.CheckTopic(t.Context(), topic)
	require.NoError(t, err)

	s := newSite(t, map[string]page{"/post": htmlPage(articlePage("A release", "BORROWCK "+articleText))})
	client := netsafe.NewClient(netsafe.Options{Timeout: 5 * time.Second, AllowPrivate: true})
	fetch := jobs.NewFetchFindingContentWorker(fx.store, content.NewStore(fx.pool),
		content.NewExtractor(client), crawler.NewRobots(client), crawler.NewHostPacer(0))

	scheduler := fx.cascade(t, `<?xml version="1.0"?>
<rss version="2.0"><channel><title>Weekly</title>
<item><title>A release</title><link>`+s.URL+`/post</link>
<description>Short feed summary</description><guid>g1</guid></item>
</channel></rss>`, fetch)
	require.NoError(t, scheduler.Work(t.Context(), &river.Job[jobs.ScheduleCrawlsArgs]{}))
	require.Equal(t, []string{"A release"}, fx.shown(t, topic))
}

func TestEmbedFinding(t *testing.T) {
	fx := newFixture(t)
	topic := fx.topic(t, "RUST")
	_, err := fx.matcher.CheckTopic(t.Context(), topic)
	require.NoError(t, err)
	inserter := newFakeInserter()
	w := jobs.NewEmbedFindingWorker(fx.matcher, time.Minute)
	w.SetInserter(inserter)
	embed := func(args jobs.EmbedFindingArgs) []river.JobArgs {
		t.Helper()
		inserter.calls = nil
		require.NoError(t, w.Work(t.Context(), &river.Job[jobs.EmbedFindingArgs]{Args: args}))
		return inserter.calls
	}

	id := fx.finding(t, "RUST 2.0")
	check := []river.JobArgs{jobs.CheckTopicArgs{TopicID: topic}}
	require.Equal(t, check, embed(jobs.EmbedFindingArgs{FindingID: id}), "topics close to it are checked")
	require.Empty(t, embed(jobs.EmbedFindingArgs{FindingID: id}), "it has its vector")
	require.Equal(t, check, embed(jobs.EmbedFindingArgs{FindingID: id, Again: true}))
	require.Empty(t, embed(jobs.EmbedFindingArgs{FindingID: fx.finding(t, "Gardening")}), "no topic is close")
	require.Empty(t, embed(jobs.EmbedFindingArgs{FindingID: fx.finding(t, "RUST 1.0"), Stored: true}),
		"a stored one waits for the next look at the topic")
	require.Empty(t, embed(jobs.EmbedFindingArgs{FindingID: 424242}), "deleted")
}

// What a job that asks a model tells River.
func TestCheckTopic_outcomes(t *testing.T) {
	fx := newFixture(t)
	w := jobs.NewCheckTopicWorker(fx.matcher, time.Minute)
	job := &river.Job[jobs.CheckTopicArgs]{Args: jobs.CheckTopicArgs{TopicID: fx.topic(t, "RUST")}}

	fx.models.Fail(errors.New("boom"))
	err := w.Work(t.Context(), job)
	require.ErrorContains(t, err, "boom")
	var snooze *river.JobSnoozeError
	require.False(t, errors.As(err, &snooze), "a mistake counts as an attempt")

	fx.models.Fail(llama.ErrUnavailable)
	require.ErrorAs(t, w.Work(t.Context(), job), &snooze)
	require.Equal(t, 30*time.Second, snooze.Duration, "the server may still be starting")

	draft := jobs.NewCheckDraftWorker(fx.matcher, time.Minute)
	q, err := fx.store.AskQuestion(t.Context(), "RUST")
	require.NoError(t, err)
	require.NoError(t, draft.Work(t.Context(), &river.Job[jobs.CheckDraftArgs]{
		Args: jobs.CheckDraftArgs{Draft: radar.Draft{UserID: fx.user, QuestionID: q.ID}},
	}), "the dialog asks again")

	fx.models.Fail(nil)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorAs(t, w.Work(ctx, job), &snooze)
	require.Zero(t, snooze.Duration, "a job cut off by a restart goes on after it")

	require.NoError(t, w.Work(t.Context(), job))
	require.Equal(t, 4*time.Minute, w.Timeout(job), "a turn, two requests and some room")
	require.WithinDuration(t, time.Now().Add(5*time.Minute), w.NextRetry(&river.Job[jobs.CheckTopicArgs]{JobRow: row(1, 40)}), time.Second)
}

func TestSweep(t *testing.T) {
	fx := newFixture(t)
	ctx := t.Context()
	inserter := newFakeInserter()
	w := jobs.NewSweepWorker(fx.store, radar.Lookback(window))
	w.SetInserter(inserter)
	sweep := func() []river.JobArgs {
		t.Helper()
		inserter.calls = nil
		require.NoError(t, w.Work(ctx, &river.Job[jobs.SweepArgs]{}))
		return inserter.calls
	}

	topic := fx.topic(t, "RUST")
	fresh, forgotten := fx.finding(t, "RUST 4.0"), fx.finding(t, "RUST 3.0")
	older, ancient := fx.finding(t, "RUST 2.0"), fx.finding(t, "RUST 1.0")
	fx.age(t, forgotten, "2 hours")
	fx.age(t, older, "80 days")
	fx.age(t, ancient, "100 days")
	require.Equal(t, []river.JobArgs{
		jobs.CheckTopicArgs{TopicID: topic},
		jobs.EmbedFindingArgs{FindingID: forgotten, Stored: true},
		jobs.EmbedFindingArgs{FindingID: older, Stored: true},
	}, sweep(), "a new article has its own job, an ancient one is nobody's business")

	for _, id := range []int64{fresh, forgotten, older} {
		_, err := fx.matcher.EmbedFinding(ctx, id, false)
		require.NoError(t, err)
	}
	_, err := fx.matcher.CheckTopic(ctx, topic)
	require.NoError(t, err)
	require.Empty(t, sweep())

	// Articles may have come in without a word.
	_, err = fx.pool.Exec(ctx, `UPDATE radar_topics SET checked_at = now() - interval '11 minutes'`)
	require.NoError(t, err)
	require.Equal(t, []river.JobArgs{jobs.CheckTopicArgs{TopicID: topic}}, sweep())

	// Drafts are forgotten after a day, with their answers. Topics' words are not.
	draft, err := fx.store.AskQuestion(ctx, "RUST for beginners")
	require.NoError(t, err)
	_, err = fx.pool.Exec(ctx, `UPDATE radar_questions SET asked_at = now() - interval '23 hours'`)
	require.NoError(t, err)
	sweep()
	_, err = fx.store.GetQuestion(ctx, draft.ID)
	require.NoError(t, err)
	_, err = fx.pool.Exec(ctx, `UPDATE radar_questions SET asked_at = now() - interval '25 hours'`)
	require.NoError(t, err)
	sweep()
	_, err = fx.store.GetQuestion(ctx, draft.ID)
	require.ErrorIs(t, err, radar.ErrNotFound)
	require.ElementsMatch(t, []string{"RUST 2.0", "RUST 3.0", "RUST 4.0"}, fx.shown(t, topic))
}

func testBundle(fx *fixture) jobs.Bundle {
	return jobs.Build(jobs.Deps{
		Store: fx.store, Matcher: fx.matcher, Fetcher: &fakeFetcher{}, Contents: content.NewStore(fx.pool),
		Extractor: content.NewExtractor(http.DefaultClient), Robots: crawler.NewRobots(http.DefaultClient),
		Pacer: crawler.NewHostPacer(0),
	}, jobs.Config{SchedulerInterval: time.Hour, ContentRetention: window, ModelsTimeout: time.Minute})
}

func migrateRiver(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	m, err := rivermigrate.New(riverpgxv5.New(pool), nil)
	require.NoError(t, err)
	_, err = m.Migrate(t.Context(), rivermigrate.DirectionUp, nil)
	require.NoError(t, err)
}

// Asking for the same thing twice makes one job, until it is done.
func TestQueue_jobsAreUnique(t *testing.T) {
	fx := newFixture(t)
	ctx := t.Context()
	migrateRiver(t, fx.pool)
	client, err := jobs.NewClient(fx.pool, testBundle(fx), nil)
	require.NoError(t, err)
	queue := jobs.NewQueue(client)

	for range 2 {
		require.NoError(t, queue.CheckTopic(ctx, 1))
		require.NoError(t, queue.CheckTopic(ctx, 2))
		require.NoError(t, queue.CheckDraft(ctx, radar.Draft{UserID: 1, QuestionID: 5}))
		require.NoError(t, queue.CheckDraft(ctx, radar.Draft{UserID: 1, QuestionID: 5, ExceptID: 6}))
		require.NoError(t, queue.CheckDraft(ctx, radar.Draft{UserID: 2, QuestionID: 5}))
		_, err = client.Insert(ctx, jobs.EmbedFindingArgs{FindingID: 9}, nil)
		require.NoError(t, err)
		_, err = client.Insert(ctx, jobs.EmbedFindingArgs{FindingID: 9, Stored: true}, nil)
		require.NoError(t, err)
		_, err = client.Insert(ctx, jobs.SweepArgs{}, nil)
		require.NoError(t, err)
	}

	count := func() map[string]int {
		t.Helper()
		rows, err := fx.pool.Query(ctx, `SELECT kind, priority, queue FROM river_job WHERE state = 'available'`)
		require.NoError(t, err)
		defer rows.Close()
		out := map[string]int{}
		for rows.Next() {
			var kind, queue string
			var priority int
			require.NoError(t, rows.Scan(&kind, &priority, &queue))
			out[kind]++
			want := map[string]int{"radar.check_draft": 1, "radar.sweep": 1}[kind]
			if want == 0 {
				want = 2
			}
			require.Equal(t, want, priority, kind)
			require.Equal(t, kind != "radar.sweep", queue == jobs.QueueModels, kind)
		}
		require.NoError(t, rows.Err())
		return out
	}
	require.Equal(t, map[string]int{
		"radar.check_topic": 2, "radar.check_draft": 3, "radar.embed_finding": 1, "radar.sweep": 1,
	}, count())

	_, err = fx.pool.Exec(ctx, `UPDATE river_job SET state = 'completed', finalized_at = now() WHERE kind = 'radar.check_topic'`)
	require.NoError(t, err)
	require.NoError(t, queue.CheckTopic(ctx, 1))
	require.Equal(t, 1, count()["radar.check_topic"], "a topic can be checked again once it was")
}

// Two processes with different roles: the site queues, the worker works.
func TestNodes(t *testing.T) {
	fx := newFixture(t)
	ctx := t.Context()
	migrateRiver(t, fx.pool)

	site, err := jobs.NewClient(fx.pool, testBundle(fx), nil)
	require.NoError(t, err)
	bundle := testBundle(fx)
	worker, err := jobs.NewClient(fx.pool, bundle, map[string]int{jobs.QueueModels: 1})
	require.NoError(t, err)
	bundle.WireInserter(worker)

	require.NoError(t, fx.store.SetFindingEmbedding(ctx, fx.finding(t, "RUST 2.0"), radartest.ArticleVector("RUST")))
	topic := fx.topic(t, "RUST")
	require.NoError(t, jobs.NewQueue(site).CheckTopic(ctx, topic))
	require.NoError(t, worker.Start(ctx))
	t.Cleanup(func() { _ = worker.StopAndCancel(context.Background()) })

	require.Eventually(t, func() bool { return len(fx.shown(t, topic)) == 1 }, 20*time.Second, 50*time.Millisecond)
	var crawls int
	require.NoError(t, fx.pool.QueryRow(ctx,
		`SELECT count(*) FROM river_job WHERE queue = 'default' AND state <> 'available'`).Scan(&crawls))
	require.Zero(t, crawls, "what is not its job is left to others")
}

func TestSelectQueues(t *testing.T) {
	sizes := map[string]int{jobs.QueueDefault: 5, jobs.QueueFetch: 3, jobs.QueueModels: 1}

	tests := []struct {
		names []string
		want  map[string]int
	}{
		{names: []string{"all"}, want: sizes},
		{names: []string{"none"}, want: map[string]int{}},
		{names: []string{"default", " radar_fetch"}, want: map[string]int{"default": 5, "radar_fetch": 3}},
	}
	for _, tt := range tests {
		got, err := jobs.SelectQueues(tt.names, sizes)
		require.NoError(t, err)
		require.Equal(t, tt.want, got)
	}

	for _, names := range [][]string{{"radar_embed"}, {""}, {"all", "default"}} {
		_, err := jobs.SelectQueues(names, sizes)
		require.ErrorContains(t, err, "want all, none, or some of default, radar_fetch, radar_models", names)
	}
}

// River validates queue names, worker registrations and periodic jobs when
// the client is built; no database connection is made yet.
func TestNewClient_AcceptsThePipeline(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://nobody@127.0.0.1:1/none")
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	bundle := jobs.Build(jobs.Deps{}, jobs.Config{
		SchedulerInterval: time.Minute, FetchContent: true, ContentRetention: time.Hour, ModelsTimeout: time.Minute,
	})

	_, err = jobs.NewClient(pool, bundle, map[string]int{jobs.QueueDefault: 5, jobs.QueueFetch: 3, jobs.QueueModels: 2})
	require.NoError(t, err)

	opts := jobs.FetchFindingContentArgs{}.InsertOpts()
	require.Equal(t, jobs.QueueFetch, opts.Queue)
	require.Equal(t, 3, opts.MaxAttempts)

	require.Equal(t, 4, jobs.EmbedFindingArgs{Stored: true}.InsertOpts().Priority, "stored articles wait behind new ones")
}
