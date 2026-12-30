package jobs

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/ismd/linktheca/internal/radar"
	"github.com/riverqueue/river"
)

const (
	sweepInterval = 2 * time.Minute

	// recheckAfter is how long after its last check a topic is checked again
	// without a reason: articles came in that no job announced.
	recheckAfter = 10 * time.Minute

	// embedAfter is how long a new finding may take to get its vector before
	// a sweep sees to it.
	embedAfter = time.Hour

	// draftRetention is how long a draft nobody saved is kept, with the
	// answers about it.
	draftRetention = 24 * time.Hour

	// Per sweep. What does not fit is taken by the next ones.
	sweepTopics   = 200
	sweepFindings = 500
)

// SweepWorker finds what other jobs left undone: topics that have not been
// checked for a while, and findings without a vector, be it because a job was
// lost or because an upgrade changed the search model.
type SweepWorker struct {
	river.WorkerDefaults[SweepArgs]
	store    *radar.Store
	lookback time.Duration
	inserter Inserter
}

func NewSweepWorker(store *radar.Store, lookback time.Duration) *SweepWorker {
	return &SweepWorker{store: store, lookback: lookback}
}

func (w *SweepWorker) SetInserter(i Inserter) { w.inserter = i }

func (w *SweepWorker) Work(ctx context.Context, _ *river.Job[SweepArgs]) error {
	now := time.Now()

	drafts, err := w.store.PruneQuestions(ctx, now.Add(-draftRetention))
	if err != nil {
		return err
	}
	if drafts > 0 {
		slog.InfoContext(ctx, "radar: forgot drafts of topics", "count", drafts)
	}

	if w.inserter == nil {
		return nil
	}

	topics, err := w.store.ListTopicsToCheck(ctx, now.Add(-recheckAfter), sweepTopics)
	if err != nil {
		return err
	}
	for _, id := range topics {
		if _, err := w.inserter.Insert(ctx, CheckTopicArgs{TopicID: id}, nil); err != nil {
			return fmt.Errorf("queue check of topic %d: %w", id, err)
		}
	}

	findings, err := w.store.ListFindingsWithoutEmbedding(ctx, now.Add(-w.lookback), now.Add(-embedAfter), sweepFindings)
	if err != nil {
		return err
	}
	for _, id := range findings {
		if _, err := w.inserter.Insert(ctx, EmbedFindingArgs{FindingID: id, Stored: true}, nil); err != nil {
			return fmt.Errorf("queue vector of finding %d: %w", id, err)
		}
	}

	return nil
}
