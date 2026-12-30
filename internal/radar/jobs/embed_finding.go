package jobs

import (
	"context"
	"fmt"
	"time"

	"github.com/ismd/linktheca/internal/radar"
	"github.com/riverqueue/river"
)

// EmbedFindingWorker gives a finding its vector and has the topics close to it
// checked.
type EmbedFindingWorker struct {
	river.WorkerDefaults[EmbedFindingArgs]
	matcher  *radar.Matcher
	timeout  time.Duration
	inserter Inserter
}

func NewEmbedFindingWorker(matcher *radar.Matcher, modelsTimeout time.Duration) *EmbedFindingWorker {
	return &EmbedFindingWorker{matcher: matcher, timeout: jobTimeout(modelsTimeout)}
}

func (w *EmbedFindingWorker) SetInserter(i Inserter) { w.inserter = i }

func (w *EmbedFindingWorker) Timeout(*river.Job[EmbedFindingArgs]) time.Duration { return w.timeout }

func (w *EmbedFindingWorker) NextRetry(job *river.Job[EmbedFindingArgs]) time.Time {
	return retryAt(job.Attempt)
}

func (w *EmbedFindingWorker) Work(ctx context.Context, job *river.Job[EmbedFindingArgs]) error {
	topics, err := w.matcher.EmbedFinding(ctx, job.Args.FindingID, job.Args.Again)
	if err != nil {
		return outcome(ctx, false, err)
	}
	if w.inserter == nil || job.Args.Stored {
		return nil
	}

	for _, id := range topics {
		if _, err := w.inserter.Insert(ctx, CheckTopicArgs{TopicID: id}, nil); err != nil {
			return fmt.Errorf("queue check of topic %d: %w", id, err)
		}
	}

	return nil
}
