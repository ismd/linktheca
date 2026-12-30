package jobs

import (
	"context"
	"fmt"

	"github.com/ismd/linktheca/internal/radar"
	"github.com/ismd/linktheca/internal/radar/crawler"
	"github.com/riverqueue/river"
)

type CrawlFeedWorker struct {
	river.WorkerDefaults[CrawlFeedArgs]
	store        *radar.Store
	fetcher      crawler.Fetcher
	fetchContent bool
	inserter     Inserter // set after River client is built; see SetInserter
}

// NewCrawlFeedWorker returns a worker that reads a feed and passes each new
// finding on: to FetchFindingContent when fetchContent is set, straight to
// EmbedFinding otherwise.
func NewCrawlFeedWorker(store *radar.Store, fetcher crawler.Fetcher, fetchContent bool) *CrawlFeedWorker {
	return &CrawlFeedWorker{store: store, fetcher: fetcher, fetchContent: fetchContent}
}

func (w *CrawlFeedWorker) SetInserter(i Inserter) { w.inserter = i }

func (w *CrawlFeedWorker) Work(ctx context.Context, job *river.Job[CrawlFeedArgs]) error {
	feedID := job.Args.FeedID

	state, err := w.store.GetFeedForFetch(ctx, feedID)
	if err != nil {
		return fmt.Errorf("get feed %d: %w", feedID, err)
	}

	etag, lastMod := "", ""
	if state.Etag != nil {
		etag = *state.Etag
	}
	if state.LastModified != nil {
		lastMod = *state.LastModified
	}

	res, err := w.fetcher.Fetch(ctx, state.URL, etag, lastMod)
	if err != nil {
		_ = w.store.MarkFeedError(ctx, feedID, err.Error())
		return fmt.Errorf("fetch feed %d: %w", feedID, err)
	}
	if res.NotModified {
		return w.store.MarkFeedFetched(ctx, feedID, ptrOrNil(res.Etag), ptrOrNil(res.LastModified))
	}

	parsed, err := crawler.Parse(res.Body)
	if err != nil {
		_ = w.store.MarkFeedError(ctx, feedID, err.Error())
		return fmt.Errorf("parse feed %d: %w", feedID, err)
	}

	// The feed's name is part of what its findings are embedded from, so it
	// has to be there before the first of them.
	if err := w.store.FillFeedTitle(ctx, feedID, parsed.Title); err != nil {
		return err
	}

	for _, up := range crawler.ToUpserts(feedID, parsed.Items) {
		f, created, err := w.store.UpsertFinding(ctx, up)
		if err != nil {
			return fmt.Errorf("upsert finding for feed %d: %w", feedID, err)
		}

		if !created {
			continue
		}

		if w.inserter == nil {
			continue
		}

		var next river.JobArgs = EmbedFindingArgs{FindingID: f.ID}
		if w.fetchContent {
			next = FetchFindingContentArgs{FindingID: f.ID}
		}

		if _, err := w.inserter.Insert(ctx, next, nil); err != nil {
			return fmt.Errorf("enqueue %s for finding %d: %w", next.Kind(), f.ID, err)
		}
	}

	return w.store.MarkFeedFetched(ctx, feedID, ptrOrNil(res.Etag), ptrOrNil(res.LastModified))
}

func ptrOrNil(s string) *string {
	if s == "" {
		return nil
	}

	return &s
}
