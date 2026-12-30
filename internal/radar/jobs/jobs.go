// Package jobs hosts the River workers that drive the Radar pipeline:
//
//	ScheduleCrawls (periodic) → CrawlFeed → FetchFindingContent → EmbedFinding → CheckTopic
//
// FetchFindingContent is skipped when page downloads are off. CheckTopic is
// also queued by the site when a topic is new or has changed, and CheckDraft
// while somebody writes one. Sweep (periodic) finds what fell through, and
// PruneFindingContent (periodic) drops downloaded pages nobody needs any more.
//
// What is left to read is kept in the database, not in the queue: a job only
// says where to look, so losing one or running it twice does no harm.
package jobs

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/ismd/linktheca/internal/core/content"
	"github.com/ismd/linktheca/internal/radar"
	"github.com/ismd/linktheca/internal/radar/crawler"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivertype"
)

// Queues besides River's default one, which holds crawling and housekeeping.
const (
	QueueDefault = river.QueueDefault

	// QueueFetch is the queue page downloads run in. It has its own
	// workers, so slow sites never hold up crawling. Requests to one site
	// are spaced within a process, so one node should work on it.
	QueueFetch = "radar_fetch"

	// QueueModels is the queue of everything that asks a model. A model
	// works through one request at a time, so more jobs at once only wait
	// for each other, unless the server is set up to run several.
	QueueModels = "radar_models"
)

// Queues lists all queues.
var Queues = []string{QueueDefault, QueueFetch, QueueModels}

// SelectQueues picks from sizes, the number of jobs each queue works on at
// once, the queues a process was told to work on: "all", "none", or a list.
func SelectQueues(names []string, sizes map[string]int) (map[string]int, error) {
	switch {
	case slices.Equal(names, []string{"all"}):
		names = Queues
	case slices.Equal(names, []string{"none"}):
		names = nil
	}

	picked := make(map[string]int, len(names))
	for _, name := range names {
		name = strings.TrimSpace(name)
		if !slices.Contains(Queues, name) {
			return nil, fmt.Errorf("unknown queue %q: want all, none, or some of %s", name, strings.Join(Queues, ", "))
		}
		picked[name] = sizes[name]
	}

	return picked, nil
}

// Priorities within QueueModels. River starts jobs of a lower number first, and
// those of the same number in the order they were queued.
const (
	priorityDraft  = 1 // somebody is watching
	priorityFresh  = 2
	priorityStored = 4 // articles waiting for a vector since an upgrade
)

// unfinished are the states of a job that still has work to do. A job unique
// by them can be queued again as soon as it is done.
var unfinished = []rivertype.JobState{
	rivertype.JobStateAvailable,
	rivertype.JobStatePending,
	rivertype.JobStateRetryable,
	rivertype.JobStateRunning,
	rivertype.JobStateScheduled,
}

// --- Args (one type per worker; River uses Kind() for routing) ---

type ScheduleCrawlsArgs struct{}

func (ScheduleCrawlsArgs) Kind() string { return "radar.schedule_crawls" }

type CrawlFeedArgs struct {
	FeedID int64 `json:"feed_id"`
}

func (CrawlFeedArgs) Kind() string { return "radar.crawl_feed" }

// FetchFindingContentArgs asks for the page behind a finding to be downloaded,
// and for the finding to be embedded from it.
type FetchFindingContentArgs struct {
	FindingID int64 `json:"finding_id"`
}

func (FetchFindingContentArgs) Kind() string { return "radar.fetch_finding_content" }

// InsertOpts gives a failing download two more tries, after which the finding
// is embedded without its page.
func (FetchFindingContentArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{Queue: QueueFetch, MaxAttempts: 3}
}

// EmbedFindingArgs asks for a finding's vector.
type EmbedFindingArgs struct {
	FindingID int64 `json:"finding_id" river:"unique"`
	// Again replaces a vector made before the page was downloaded.
	Again bool `json:"again,omitempty"`
	// Stored is set for findings that have been waiting for a while. There
	// may be thousands of them, so they let new ones go first and do not have
	// topics checked one by one: the next sweep has them all read at once.
	Stored bool `json:"stored,omitempty"`
}

func (EmbedFindingArgs) Kind() string { return "radar.embed_finding" }

func (a EmbedFindingArgs) InsertOpts() river.InsertOpts {
	opts := modelJob(priorityFresh)
	if a.Stored {
		opts.Priority = priorityStored
	}

	return opts
}

// CheckTopicArgs asks for the articles to be read that a topic has not read
// yet.
type CheckTopicArgs struct {
	TopicID int64 `json:"topic_id" river:"unique"`
}

func (CheckTopicArgs) Kind() string { return "radar.check_topic" }

func (CheckTopicArgs) InsertOpts() river.InsertOpts { return modelJob(priorityFresh) }

// CheckDraftArgs asks for the articles to be read that the topic dialog shows.
type CheckDraftArgs struct {
	Draft radar.Draft `json:"draft" river:"unique"`
}

func (CheckDraftArgs) Kind() string { return "radar.check_draft" }

// InsertOpts gives a draft one try: the dialog asks again by itself.
func (CheckDraftArgs) InsertOpts() river.InsertOpts {
	opts := modelJob(priorityDraft)
	opts.MaxAttempts = 1

	return opts
}

func modelJob(priority int) river.InsertOpts {
	return river.InsertOpts{
		Queue:       QueueModels,
		Priority:    priority,
		MaxAttempts: 5,
		UniqueOpts:  river.UniqueOpts{ByArgs: true, ByState: unfinished},
	}
}

// SweepArgs asks for a look at what other jobs left undone.
type SweepArgs struct{}

func (SweepArgs) Kind() string { return "radar.sweep" }

func (SweepArgs) InsertOpts() river.InsertOpts {
	return river.InsertOpts{UniqueOpts: river.UniqueOpts{ByArgs: true, ByState: unfinished}}
}

type PruneFindingContentArgs struct{}

func (PruneFindingContentArgs) Kind() string { return "radar.prune_finding_content" }

// Inserter is the slice of river.Client that workers actually need.
// Defining an interface lets jobs_test.go run workers without a real client.
type Inserter interface {
	Insert(ctx context.Context, args river.JobArgs, opts *river.InsertOpts) (*rivertype.JobInsertResult, error)
}

// Queue is how the site hands work to the workers. It implements radar.Queue.
type Queue struct{ inserter Inserter }

func NewQueue(i Inserter) *Queue { return &Queue{inserter: i} }

func (q *Queue) CheckTopic(ctx context.Context, topicID int64) error {
	_, err := q.inserter.Insert(ctx, CheckTopicArgs{TopicID: topicID}, nil)
	return err
}

func (q *Queue) CheckDraft(ctx context.Context, d radar.Draft) error {
	_, err := q.inserter.Insert(ctx, CheckDraftArgs{Draft: d}, nil)
	return err
}

// Deps groups everything passed into Build so callers don't drift.
type Deps struct {
	Store   *radar.Store
	Matcher *radar.Matcher
	Fetcher crawler.Fetcher

	// Page downloads.
	Contents  *content.Store
	Extractor content.Extractor
	Robots    RobotsChecker
	Pacer     Pacer
}

// Config tunes the pipeline.
type Config struct {
	SchedulerInterval time.Duration
	// FetchContent downloads the page behind each finding before embedding
	// it. Off, findings are embedded from the feed's title and summary.
	FetchContent bool
	// ContentRetention is how long pages of findings that no topic shows are
	// kept, and how far back topics look.
	ContentRetention time.Duration
	// ModelsTimeout is how long one request to the models may take.
	ModelsTimeout time.Duration
}

// pruneInterval is how often downloaded pages past retention are deleted.
const pruneInterval = 24 * time.Hour

// rescueAfter is how long a job may look as if it were running before River
// gives it to somebody else: its process has died. River leaves alone the jobs
// that are allowed to take longer.
const rescueAfter = 15 * time.Minute

// Bundle is what Build returns: ready-to-mount workers, the periodic-job
// spec, and a setter that the caller invokes after constructing the River
// client so workers can enqueue downstream jobs.
type Bundle struct {
	Workers      *river.Workers
	Periodic     []*river.PeriodicJob
	WireInserter func(Inserter)
}

func Build(d Deps, cfg Config) Bundle {
	scheduler := NewScheduleCrawlsWorker(d.Store)
	crawl := NewCrawlFeedWorker(d.Store, d.Fetcher, cfg.FetchContent)
	fetch := NewFetchFindingContentWorker(d.Store, d.Contents, d.Extractor, d.Robots, d.Pacer)
	embed := NewEmbedFindingWorker(d.Matcher, cfg.ModelsTimeout)
	topic := NewCheckTopicWorker(d.Matcher, cfg.ModelsTimeout)
	draft := NewCheckDraftWorker(d.Matcher, cfg.ModelsTimeout)
	sweep := NewSweepWorker(d.Store, radar.Lookback(cfg.ContentRetention))
	prune := NewPruneFindingContentWorker(d.Store, cfg.ContentRetention)

	// Every process knows all workers, whichever queues it works on: River
	// has one of them look after the jobs of all.
	workers := river.NewWorkers()
	river.AddWorker(workers, scheduler)
	river.AddWorker(workers, crawl)
	river.AddWorker(workers, fetch)
	river.AddWorker(workers, embed)
	river.AddWorker(workers, topic)
	river.AddWorker(workers, draft)
	river.AddWorker(workers, sweep)
	river.AddWorker(workers, prune)

	return Bundle{
		Workers: workers,
		Periodic: []*river.PeriodicJob{
			periodic(cfg.SchedulerInterval, ScheduleCrawlsArgs{}),
			periodic(sweepInterval, SweepArgs{}),
			periodic(pruneInterval, PruneFindingContentArgs{}),
		},
		WireInserter: func(i Inserter) {
			scheduler.SetInserter(i)
			crawl.SetInserter(i)
			fetch.SetInserter(i)
			embed.SetInserter(i)
			sweep.SetInserter(i)
		},
	}
}

func periodic(every time.Duration, args river.JobArgs) *river.PeriodicJob {
	return river.NewPeriodicJob(
		river.PeriodicInterval(every),
		func() (river.JobArgs, *river.InsertOpts) { return args, nil },
		&river.PeriodicJobOpts{RunOnStart: true},
	)
}

// NewClient returns a River client that works on the given queues, each with
// so many jobs at once. Without any it can only queue jobs.
func NewClient(pool *pgxpool.Pool, b Bundle, queues map[string]int) (*river.Client[pgx.Tx], error) {
	cfg := &river.Config{
		Workers:              b.Workers,
		PeriodicJobs:         b.Periodic,
		RescueStuckJobsAfter: rescueAfter,
	}
	if len(queues) > 0 {
		cfg.Queues = make(map[string]river.QueueConfig, len(queues))
		for name, workers := range queues {
			cfg.Queues[name] = river.QueueConfig{MaxWorkers: workers}
		}
	}

	return river.NewClient(riverpgxv5.New(pool), cfg)
}
