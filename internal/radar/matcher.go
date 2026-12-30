package radar

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/ismd/linktheca/internal/core/llama"
)

// Matcher does the part of matching that takes a model. What is left to do is
// in the database, not in the Matcher: any number of processes can share the
// work, and one that stops half way loses nothing.
type Matcher struct {
	store    *Store
	embedder Embedder
	judge    Judge
	fresh    time.Duration
}

// NewMatcher returns a Matcher for which articles are fresh for as long as
// fresh (see Reach).
func NewMatcher(store *Store, embedder Embedder, judge Judge, fresh time.Duration) *Matcher {
	return &Matcher{store: store, embedder: embedder, judge: judge, fresh: fresh}
}

func (m *Matcher) reach() Reach { return newReach(m.judge.Version(), m.fresh) }

// How long one topic or draft is worked on before the others have their turn. A
// question that takes longer is still answered to the end.
//
// Between two turns something else is taken from the queue, often an article to
// embed, and where only one model fits in memory both are loaded anew. Somebody
// waits for a draft, so its turn is long enough for most to be read in one go,
// and short enough for the authors of other drafts to wait for.
const (
	topicTurn = 10 * time.Second
	draftTurn = time.Minute
)

// EmbedFinding gives a finding its vector and returns the topics that are close
// to it, to be checked next. A finding that has a vector keeps it unless again
// is set: its page has been downloaded since.
func (m *Matcher) EmbedFinding(ctx context.Context, findingID int64, again bool) ([]int64, error) {
	f, err := m.store.GetFindingForEmbed(ctx, findingID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil // deleted with its feed
	}
	if err != nil {
		return nil, fmt.Errorf("get finding %d: %w", findingID, err)
	}
	if f.HasEmbedding && !again {
		return nil, nil
	}

	vec, err := m.embedder.Embed(ctx, f.Article.searchText())
	if err != nil {
		return nil, fmt.Errorf("embed finding %d: %w", findingID, err)
	}
	if err := m.store.SetFindingEmbedding(ctx, findingID, vec); errors.Is(err, ErrNotFound) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("save vector of finding %d: %w", findingID, err)
	}

	return m.store.ListTopicsNear(ctx, findingID, m.reach().Since)
}

// CheckTopic works on a topic for one turn and reports whether there is more to
// do. It gives the topic a vector, then has the judge read the closest article
// it has not read yet, and learns from the answer, over and over: what it
// learns decides which article is the closest.
func (m *Matcher) CheckTopic(ctx context.Context, topicID int64) (more bool, err error) {
	more, err = takeTurn(topicTurn, func() (bool, error) { return m.topicStep(ctx, topicID) })
	if err != nil {
		return false, fmt.Errorf("check topic %d: %w", topicID, err)
	}

	return more, nil
}

func (m *Matcher) topicStep(ctx context.Context, topicID int64) (more bool, err error) {
	topic, err := m.store.GetTopicState(ctx, topicID)
	if errors.Is(err, ErrNotFound) || (err == nil && !topic.Active) {
		return false, nil // deleted or paused since
	}
	if err != nil {
		return false, err
	}

	for _, id := range topic.NoVector {
		if err := m.embedQuestion(ctx, id); err != nil {
			return false, err
		}
	}
	if !topic.Learned {
		_, err := m.store.SettleTopic(ctx, topicID, m.reach(), Learn)
		return true, err
	}

	next, err := m.store.NextReading(ctx, topicID, m.reach())
	if err != nil {
		return false, err
	}
	if next != nil {
		if err := m.read(ctx, *next); err != nil {
			return false, err
		}
	}

	// Also when there was nothing to read: others who follow the same thing
	// may have had articles read that this topic has yet to take in. What
	// comes in can bring more within reach.
	changed, err := m.store.SettleTopic(ctx, topicID, m.reach(), Learn)
	if err != nil || changed || next != nil {
		return true, err
	}

	checked, err := m.store.MarkTopicChecked(ctx, topicID, *topic)
	return !checked, err
}

// CheckDraft works on a draft in the topic dialog for one turn and reports
// whether there is more to do. It has the judge read the articles the dialog
// shows, and stops when nobody looks at the draft any more.
func (m *Matcher) CheckDraft(ctx context.Context, d Draft) (more bool, err error) {
	more, err = takeTurn(draftTurn, func() (bool, error) { return m.draftStep(ctx, d) })
	if err != nil {
		return false, fmt.Errorf("check draft %d: %w", d.QuestionID, err)
	}

	return more, nil
}

func (m *Matcher) draftStep(ctx context.Context, d Draft) (more bool, err error) {
	questions := []int64{d.QuestionID}
	if d.ExceptID != 0 {
		questions = append(questions, d.ExceptID)
	}

	var about []float32
	embedded, settled := false, true
	for i, id := range questions {
		q, err := m.store.GetQuestion(ctx, id)
		if errors.Is(err, ErrNotFound) || (err == nil && !q.Watched) {
			return false, nil
		}
		if err != nil {
			return false, err
		}

		if q.Vec == nil {
			if err := m.embedQuestion(ctx, id); err != nil {
				return false, err
			}
			embedded = true
		}
		if i == 0 {
			about = q.Vec
		}
		settled = settled && q.Settled
	}
	if embedded {
		return true, nil // the text may have settled meanwhile
	}
	if !settled {
		return false, nil // the dialog will ask again
	}

	vec, offset := LearnVector(about, nil)
	rows, _, err := m.store.DraftRows(ctx, d, vec, offset, m.reach(), previewLimit)
	if err != nil {
		return false, err
	}
	for _, row := range d.visible(rows) {
		question := row.unread(d)
		if question == 0 {
			continue
		}

		next, err := m.store.GetReading(ctx, question, row.Finding.ID)
		if err != nil {
			return false, err
		}

		return true, m.read(ctx, *next)
	}

	return false, nil
}

// takeTurn repeats a step until there is nothing more to do or the turn is over
// after length. What a step works on may be deleted meanwhile; the next one sees what
// is left.
func takeTurn(length time.Duration, step func() (more bool, err error)) (more bool, err error) {
	for end := time.Now().Add(length); time.Now().Before(end); {
		more, err = step()
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil || !more {
			return false, err
		}
	}

	return true, nil
}

func (m *Matcher) embedQuestion(ctx context.Context, id int64) error {
	q, err := m.store.GetQuestion(ctx, id)
	if err != nil {
		return fmt.Errorf("get question %d: %w", id, err)
	}

	vec, err := m.embedder.Embed(ctx, TopicText(q.About))
	if err != nil {
		return fmt.Errorf("embed question %d: %w", id, err)
	}

	return m.store.SetQuestionEmbedding(ctx, id, vec)
}

// read asks the judge about one article and keeps the answer.
func (m *Matcher) read(ctx context.Context, r Reading) error {
	margin, err := m.judge.Margin(ctx, r)
	if err != nil {
		if !m.worksOtherwise(ctx, err) {
			return fmt.Errorf("read finding %d for question %d: %w", r.FindingID, r.QuestionID, err)
		}

		// The article would be the closest next time too and hold up all the
		// others, so it counts as read.
		slog.WarnContext(ctx, "radar: the judge cannot read an article",
			"finding_id", r.FindingID, "question_id", r.QuestionID, "err", err)
		margin = minMargin
	}

	return m.store.SaveAnswer(ctx, r.QuestionID, r.FindingID, m.judge.Version(), margin)
}

// worksOtherwise reports whether err is about one article only: the judge is
// there and answers about another.
func (m *Matcher) worksOtherwise(ctx context.Context, err error) bool {
	var late interface{ Timeout() bool }
	if errors.Is(err, llama.ErrUnavailable) || (errors.As(err, &late) && late.Timeout()) || ctx.Err() != nil {
		return false
	}

	_, err = m.judge.Margin(ctx, Reading{
		About:   "Weather",
		Article: Article{Heading: "Weather forecast", Opening: "Rain in the morning, sun in the afternoon."},
	})

	return err == nil
}
