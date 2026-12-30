package jobs

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/ismd/linktheca/internal/core/llama"
	"github.com/ismd/linktheca/internal/radar"
	"github.com/riverqueue/river"
)

// CheckTopicWorker has the articles read that a topic has not read yet. It
// works on a topic for one turn and goes to the end of the queue with the
// rest, so that topics take turns.
type CheckTopicWorker struct {
	river.WorkerDefaults[CheckTopicArgs]
	matcher *radar.Matcher
	timeout time.Duration
}

func NewCheckTopicWorker(matcher *radar.Matcher, modelsTimeout time.Duration) *CheckTopicWorker {
	return &CheckTopicWorker{matcher: matcher, timeout: jobTimeout(modelsTimeout)}
}

func (w *CheckTopicWorker) Timeout(*river.Job[CheckTopicArgs]) time.Duration { return w.timeout }

func (w *CheckTopicWorker) NextRetry(job *river.Job[CheckTopicArgs]) time.Time {
	return retryAt(job.Attempt)
}

func (w *CheckTopicWorker) Work(ctx context.Context, job *river.Job[CheckTopicArgs]) error {
	more, err := w.matcher.CheckTopic(ctx, job.Args.TopicID)
	return outcome(ctx, more, err)
}

// CheckDraftWorker has the articles read that the topic dialog shows.
type CheckDraftWorker struct {
	river.WorkerDefaults[CheckDraftArgs]
	matcher *radar.Matcher
	timeout time.Duration
}

func NewCheckDraftWorker(matcher *radar.Matcher, modelsTimeout time.Duration) *CheckDraftWorker {
	return &CheckDraftWorker{matcher: matcher, timeout: jobTimeout(modelsTimeout)}
}

func (w *CheckDraftWorker) Timeout(*river.Job[CheckDraftArgs]) time.Duration { return w.timeout }

func (w *CheckDraftWorker) Work(ctx context.Context, job *river.Job[CheckDraftArgs]) error {
	more, err := w.matcher.CheckDraft(ctx, job.Args.Draft)
	if errors.Is(err, llama.ErrUnavailable) {
		warnUnavailable(ctx, err)
		return nil // the dialog asks again in a moment
	}

	return outcome(ctx, more, err)
}

// unavailablePause is how long a job waits for a models server that is down or
// still starting.
const unavailablePause = 30 * time.Second

// outcome tells River what to do with a job that asked a model.
func outcome(ctx context.Context, more bool, err error) error {
	switch {
	// The process is stopping. The job goes on after the restart, or on
	// another node, as if nothing had happened.
	case errors.Is(ctx.Err(), context.Canceled):
		return river.JobSnooze(0)
	case errors.Is(err, llama.ErrUnavailable):
		warnUnavailable(ctx, err)
		return river.JobSnooze(unavailablePause)
	case err != nil:
		return err
	case more:
		return river.JobSnooze(0)
	default:
		return nil
	}
}

// jobTimeout leaves room for a turn and the two requests a job may make in the
// step that ends it.
func jobTimeout(modelsTimeout time.Duration) time.Duration {
	return 2*modelsTimeout + 2*time.Minute
}

// retryAt is when a job that failed is tried again. River's own pauses grow to
// days, and what stops a model is over in minutes.
func retryAt(attempt int) time.Time {
	return time.Now().Add(min(time.Duration(attempt)*time.Minute, 5*time.Minute))
}

// lastWarned is when warnUnavailable last wrote to the log, in Unix seconds.
var lastWarned atomic.Int64

// warnUnavailable says that the models server does not answer, at most once a
// minute: all jobs that wait for it find out by themselves.
func warnUnavailable(ctx context.Context, err error) {
	now, last := time.Now().Unix(), lastWarned.Load()
	if now-last < 60 || !lastWarned.CompareAndSwap(last, now) {
		return
	}

	slog.WarnContext(ctx, "radar: waiting for the models server", "err", err)
}
