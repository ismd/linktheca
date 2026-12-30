package radar

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/pgvector/pgvector-go"
)

// Reach is what matching looks at: the answers of one judge, and the articles
// found since a moment. Of those from before Fresh a topic only has the closest
// olderRead read, or a long history would keep the judge busy for hours.
type Reach struct {
	Judge int16
	Since time.Time
	Fresh time.Time
}

const (
	olderRead = 100

	// lookback is how far back a topic looks. Many feeds are quiet: what a
	// blog wrote two months ago can still be its latest word on the subject.
	lookback = 90 * 24 * time.Hour
)

// Lookback is how far back a topic looks when articles are fresh for as long as
// fresh.
func Lookback(fresh time.Duration) time.Duration { return max(lookback, fresh) }

func newReach(judge int16, fresh time.Duration) Reach {
	now := time.Now()
	return Reach{Judge: judge, Since: now.Add(-Lookback(fresh)), Fresh: now.Add(-fresh)}
}

// --- Questions ------------------------------------------------------------

// ensureQuestion returns the question for a text, creating it if needed, and
// nil for no text.
func ensureQuestion(ctx context.Context, tx pgx.Tx, about *string) (*int64, error) {
	if about == nil {
		return nil, nil
	}

	var id int64
	if err := tx.QueryRow(ctx, `
		INSERT INTO radar_questions (about) VALUES ($1)
		ON CONFLICT (md5(about)) DO UPDATE SET asked_at = now()
		RETURNING id`, *about).Scan(&id); err != nil {
		return nil, fmt.Errorf("ensure question: %w", err)
	}

	return &id, nil
}

// Question is a text the judge is asked about.
type Question struct {
	ID    int64
	About string
	// Vec is the text's vector, nil until the search model has made it.
	Vec []float32
	// Settled is true once the text has been asked for again a moment later:
	// its author stopped typing.
	Settled bool
	// Watched is true while somebody keeps asking for the text.
	Watched bool
}

const (
	// settleTime is how long a draft must stay the same before the judge
	// reads for it.
	settleTime = time.Second

	// watchTime is how long after it was last asked for a draft is still
	// worked on. The dialog asks every two seconds.
	watchTime = 8 * time.Second
)

// AskQuestion returns the question for a draft's text, creating it if needed,
// and notes that somebody is looking at it.
func (s *Store) AskQuestion(ctx context.Context, about string) (*Question, error) {
	return scanQuestion(s.db.QueryRow(ctx, `
		INSERT INTO radar_questions AS q (about) VALUES ($1)
		ON CONFLICT (md5(about)) DO UPDATE SET asked_at = now()
		RETURNING `+questionColumns, about, settleTime.Seconds(), watchTime.Seconds()))
}

// GetQuestion returns a question by its ID.
func (s *Store) GetQuestion(ctx context.Context, id int64) (*Question, error) {
	return scanQuestion(s.db.QueryRow(ctx,
		`SELECT `+questionColumns+` FROM radar_questions q WHERE id = $1`,
		id, settleTime.Seconds(), watchTime.Seconds()))
}

// questionColumns are what scanQuestion reads. $2 and $3 are settleTime and
// watchTime in seconds.
const questionColumns = `q.id, q.about, q.embedding,
	q.asked_at - q.created_at >= $2 * interval '1 second',
	now() - q.asked_at < $3 * interval '1 second'`

func scanQuestion(row pgx.Row) (*Question, error) {
	var (
		q   Question
		vec *pgvector.Vector
	)
	if err := row.Scan(&q.ID, &q.About, &vec, &q.Settled, &q.Watched); err != nil {
		return nil, wrapPgError(err)
	}
	if vec != nil {
		q.Vec = vec.Slice()
	}

	return &q, nil
}

// SetQuestionEmbedding stores the vector of a question's text.
func (s *Store) SetQuestionEmbedding(ctx context.Context, id int64, vec []float32) error {
	if _, err := s.db.Exec(ctx,
		`UPDATE radar_questions SET embedding = $2 WHERE id = $1`, id, pgvector.NewVector(vec)); err != nil {
		return fmt.Errorf("set question embedding: %w", err)
	}

	return nil
}

// PruneQuestions deletes drafts nobody has looked at since before and no topic
// was made of, together with what the judge answered about them.
func (s *Store) PruneQuestions(ctx context.Context, before time.Time) (int64, error) {
	cmd, err := s.db.Exec(ctx, `
		DELETE FROM radar_questions q
		WHERE q.asked_at < $1
		  AND NOT EXISTS (SELECT 1 FROM radar_topics t WHERE t.question_id = q.id)
		  AND NOT EXISTS (SELECT 1 FROM radar_topics t WHERE t.except_question_id = q.id)`, before)
	if err != nil {
		return 0, fmt.Errorf("prune questions: %w", err)
	}

	return cmd.RowsAffected(), nil
}

// --- Answers --------------------------------------------------------------

// GetReading returns everything the judge needs to read a finding for a
// question.
func (s *Store) GetReading(ctx context.Context, questionID, findingID int64) (*Reading, error) {
	var (
		r                          = Reading{QuestionID: questionID, FindingID: findingID}
		aboutVec, articleVec       *pgvector.Vector
		url                        string
		title, site, page, summary *string
	)
	err := s.db.QueryRow(ctx, `
		SELECT q.about, q.embedding, f.embedding, f.url, f.title, fd.title, `+pageStartSQL+`, f.summary
		FROM radar_questions q
		JOIN radar_findings f ON f.id = $2
		JOIN radar_feeds fd ON fd.id = f.feed_id
		LEFT JOIN article_contents ac ON ac.id = f.content_id
		WHERE q.id = $1`, questionID, findingID,
	).Scan(&r.About, &aboutVec, &articleVec, &url, &title, &site, &page, &summary)
	if err != nil {
		return nil, wrapPgError(err)
	}

	r.Article = NewArticle(url, title, site, page, summary)
	if aboutVec != nil {
		r.AboutVec = aboutVec.Slice()
	}
	if articleVec != nil {
		r.ArticleVec = articleVec.Slice()
	}

	return &r, nil
}

// SaveAnswer stores what a judge says about a finding, in place of what
// another judge said before. ErrNotFound when the question or the finding is
// gone.
func (s *Store) SaveAnswer(ctx context.Context, questionID, findingID int64, judge int16, margin float32) error {
	cmd, err := s.db.Exec(ctx, `
		INSERT INTO radar_answers (question_id, finding_id, judge, margin)
		SELECT q.id, f.id, $3, $4
		FROM radar_questions q, radar_findings f
		WHERE q.id = $1 AND f.id = $2
		ON CONFLICT (question_id, finding_id)
		DO UPDATE SET judge = EXCLUDED.judge, margin = EXCLUDED.margin, judged_at = now()`,
		questionID, findingID, judge, margin)
	if err != nil {
		return fmt.Errorf("save answer: %w", err)
	}

	if cmd.RowsAffected() == 0 {
		return ErrNotFound
	}

	return nil
}

// ListMargins returns the margins a judge gave the findings for a question,
// without those it has not read.
func (s *Store) ListMargins(ctx context.Context, questionID int64, judge int16, findingIDs []int64) (map[int64]float32, error) {
	rows, err := s.db.Query(ctx, `
		SELECT finding_id, margin
		FROM radar_answers
		WHERE question_id = $1 AND judge = $2 AND finding_id = ANY($3)`, questionID, judge, findingIDs)
	if err != nil {
		return nil, fmt.Errorf("list margins: %w", err)
	}
	defer rows.Close()

	out := make(map[int64]float32, len(findingIDs))
	for rows.Next() {
		var (
			id int64
			m  float32
		)
		if err := rows.Scan(&id, &m); err != nil {
			return nil, fmt.Errorf("scan margin: %w", err)
		}
		out[id] = m
	}

	return out, rows.Err()
}

// --- What to read next ----------------------------------------------------

// The three kinds of articles a topic still has to have read, in this order.
// Each query yields question, finding and rank, the highest first. $1 is the
// topic, $2 the judge and $3 the start of the reach; unreadNewSQL also takes
// $4, since when articles are fresh.
var (
	// What the user marked, because it places the topic's line, and what the
	// topic shows although nobody has read it: matches from before there was
	// a judge, and those made for the topic's former words.
	unreadKnownSQL = `
		SELECT t.question_id, f.id AS finding_id, extract(epoch FROM f.discovered_at)::float8 AS rank
		FROM radar_topics t
		JOIN LATERAL (
			SELECT finding_id, bool_or(marked) AS marked
			FROM (
				SELECT fb.finding_id, true AS marked
				FROM radar_topic_feedback fb WHERE fb.topic_id = t.id
				UNION ALL
				SELECT m.finding_id, false
				FROM radar_topic_matches m WHERE m.topic_id = t.id AND m.standing <> 'hidden'
			) k
			GROUP BY finding_id
		) known ON true
		JOIN radar_findings f ON f.id = known.finding_id
		WHERE t.id = $1 AND t.is_active AND f.embedding IS NOT NULL
		  AND (known.marked OR f.discovered_at >= $3)
		  AND NOT EXISTS (
			SELECT 1 FROM radar_answers a
			WHERE a.question_id = t.question_id AND a.finding_id = f.id AND a.judge = $2)`

	// What the topic would show if it is not covered by the topic's exception.
	unreadExceptSQL = fmt.Sprintf(`
		SELECT t.except_question_id AS question_id, f.id AS finding_id, a.margin::float8 AS rank
		FROM radar_topics t
		JOIN radar_answers a
		  ON a.question_id = t.question_id AND a.judge = $2 AND a.margin >= t.strictness - %[1]v
		JOIN radar_findings f ON f.id = a.finding_id
		LEFT JOIN radar_topic_matches m ON m.topic_id = t.id AND m.finding_id = f.id
		WHERE t.id = $1 AND t.is_active AND t.except_question_id IS NOT NULL
		  AND (m.standing <> 'hidden' OR (f.discovered_at >= $3 AND EXISTS (
			SELECT 1 FROM radar_feed_subscriptions rfs
			WHERE rfs.feed_id = f.feed_id AND rfs.user_id = t.user_id)))
		  AND NOT EXISTS (
			SELECT 1 FROM radar_answers x
			WHERE x.question_id = t.except_question_id AND x.finding_id = f.id AND x.judge = $2)
		  AND NOT EXISTS (
			SELECT 1 FROM radar_topic_feedback fb
			WHERE fb.topic_id = t.id AND fb.finding_id = f.id)`, maybeBand)

	// Articles close enough to the topic. The scan is exact: an approximate
	// index would lose some, and a feed list gives thousands of rows, not
	// millions.
	unreadNewSQL = fmt.Sprintf(`
		SELECT near.question_id, near.finding_id, near.rank
		FROM (
			SELECT t.question_id, f.id AS finding_id, s.rank, f.discovered_at >= $4 AS fresh,
			       row_number() OVER (
			           PARTITION BY f.discovered_at >= $4 ORDER BY s.rank DESC, f.id DESC) AS place
			FROM radar_topics t
			JOIN radar_feed_subscriptions rfs ON rfs.user_id = t.user_id
			JOIN radar_findings f ON f.feed_id = rfs.feed_id
			CROSS JOIN LATERAL (
				SELECT -(t.match_embedding <#> f.embedding) - t.match_offset AS rank) s
			WHERE t.id = $1 AND t.is_active
			  AND f.discovered_at >= $3
			  AND s.rank >= %[1]v
		) near
		WHERE (near.fresh OR near.place <= %[2]d)
		  AND NOT EXISTS (
			SELECT 1 FROM radar_answers a
			WHERE a.question_id = near.question_id AND a.finding_id = near.finding_id AND a.judge = $2)`,
		ReadCutoff, olderRead)
)

// NextReading returns the article to read next for a topic, nil when
// everything has been read. It is asked for anew after every answer: an
// accepted article changes what is close to the topic.
func (s *Store) NextReading(ctx context.Context, topicID int64, reach Reach) (*Reading, error) {
	args := []any{topicID, reach.Judge, reach.Since}
	for _, unread := range []struct {
		sql  string
		args []any
	}{
		{unreadKnownSQL, args},
		{unreadExceptSQL, args},
		{unreadNewSQL, append(args, reach.Fresh)},
	} {
		var questionID, findingID int64
		err := s.db.QueryRow(ctx, `
			SELECT question_id, finding_id FROM (`+unread.sql+`) unread
			ORDER BY rank DESC, finding_id DESC
			LIMIT 1`, unread.args...).Scan(&questionID, &findingID)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("next reading for topic %d: %w", topicID, err)
		}

		return s.GetReading(ctx, questionID, findingID)
	}

	return nil, nil
}

// CountUnread returns how many articles are left to read for a topic.
func (s *Store) CountUnread(ctx context.Context, topicID int64, reach Reach) (int, error) {
	var n int
	err := s.db.QueryRow(ctx, `
		SELECT count(*) FROM (
			SELECT question_id, finding_id FROM (`+unreadKnownSQL+`) known
			UNION
			SELECT question_id, finding_id FROM (`+unreadExceptSQL+`) excepted
			UNION
			SELECT question_id, finding_id FROM (`+unreadNewSQL+`) near
		) unread`,
		topicID, reach.Judge, reach.Since, reach.Fresh).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("count unread for topic %d: %w", topicID, err)
	}

	return n, nil
}

// --- Topics ---------------------------------------------------------------

// TopicState is what checking a topic starts from.
type TopicState struct {
	Active     bool
	QuestionID int64
	ExceptID   *int64
	// NoVector lists those of the two questions that have no vector yet.
	NoVector []int64
	// Learned is true once the topic can be compared with articles.
	Learned bool
}

func (s *Store) GetTopicState(ctx context.Context, topicID int64) (*TopicState, error) {
	var t TopicState
	err := s.db.QueryRow(ctx, `
		SELECT t.is_active, t.question_id, t.except_question_id, t.match_embedding IS NOT NULL,
		       ARRAY(
			SELECT q.id FROM radar_questions q
			WHERE q.id IN (t.question_id, t.except_question_id) AND q.embedding IS NULL
			ORDER BY q.id)
		FROM radar_topics t WHERE t.id = $1`, topicID,
	).Scan(&t.Active, &t.QuestionID, &t.ExceptID, &t.Learned, &t.NoVector)
	if err != nil {
		return nil, wrapPgError(err)
	}

	return &t, nil
}

// SettleTopic brings a topic in line with all that is known about it, the
// judge's answers and the user's marks: learn makes the topic's model of
// them, and every article gets the standing that follows. It can be called at
// any time and by several processes at once; the topic is locked meanwhile. It
// reports whether any article came, went or moved.
//
// Answers are shared by everyone who described the same thing. So a topic only
// takes in articles from feeds its owner subscribes to: another user's personal
// feed must not show through.
func (s *Store) SettleTopic(ctx context.Context, topicID int64, reach Reach, learn func(Evidence) TopicModel) (changed bool, err error) {
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		evidence, err := topicEvidence(ctx, tx, topicID, reach.Judge)
		if err != nil {
			return err
		}

		model := learn(*evidence)
		var vec *pgvector.Vector
		if model.Vec != nil {
			v := pgvector.NewVector(model.Vec)
			vec = &v
		}

		if _, err := tx.Exec(ctx, `
			UPDATE radar_topics
			SET strictness = $2, match_embedding = $3, match_offset = $4
			WHERE id = $1`, topicID, model.Line, vec, model.Offset); err != nil {
			return fmt.Errorf("save model of topic %d: %w", topicID, err)
		}

		cmd, err := tx.Exec(ctx, settleSQL, topicID, reach.Judge, reach.Since, reach.Fresh)
		if err != nil {
			return fmt.Errorf("settle topic %d: %w", topicID, err)
		}
		changed = cmd.RowsAffected() > 0

		return nil
	})

	return changed, err
}

// settleSQL says where every article with an answer or a mark stands with a
// topic. The user's word comes first, then the exception, then the line. An
// article whose exception has not been asked about yet stays where it is. Old
// articles are not news: they come in as seen.
var settleSQL = fmt.Sprintf(`
	INSERT INTO radar_topic_matches AS m (topic_id, finding_id, standing, state)
	SELECT s.topic_id, s.finding_id, s.standing, CASE WHEN s.fresh THEN 'new' ELSE 'seen' END
	FROM (
		SELECT t.id AS topic_id, f.id AS finding_id,
		       old.id IS NOT NULL AS known,
		       fb.verdict IS NOT DISTINCT FROM 'relevant' AS wanted,
		       f.discovered_at >= $3 AND rfs.feed_id IS NOT NULL AS in_reach,
		       f.discovered_at >= $4 AS fresh,
		       CASE
		           WHEN fb.verdict = 'relevant' THEN 'match'
		           WHEN fb.verdict = 'irrelevant' THEN 'hidden'
		           WHEN a.margin < t.strictness - %[1]v THEN 'hidden'
		           WHEN t.except_question_id IS NOT NULL AND x.margin IS NULL THEN NULL
		           WHEN x.margin >= 0 THEN 'hidden'
		           WHEN a.margin < t.strictness THEN 'maybe'
		           ELSE 'match'
		       END AS standing
		FROM radar_topics t
		JOIN LATERAL (
			SELECT finding_id FROM radar_answers WHERE question_id = t.question_id AND judge = $2
			UNION
			SELECT finding_id FROM radar_topic_feedback WHERE topic_id = t.id
		) seen ON true
		JOIN radar_findings f ON f.id = seen.finding_id
		LEFT JOIN radar_feed_subscriptions rfs ON rfs.feed_id = f.feed_id AND rfs.user_id = t.user_id
		LEFT JOIN radar_answers a
		  ON a.question_id = t.question_id AND a.finding_id = f.id AND a.judge = $2
		LEFT JOIN radar_answers x
		  ON x.question_id = t.except_question_id AND x.finding_id = f.id AND x.judge = $2
		LEFT JOIN radar_topic_feedback fb ON fb.topic_id = t.id AND fb.finding_id = f.id
		LEFT JOIN radar_topic_matches old ON old.topic_id = t.id AND old.finding_id = f.id
		WHERE t.id = $1
	) s
	WHERE s.standing IS NOT NULL
	  AND (s.known OR s.wanted OR (s.in_reach AND s.standing <> 'hidden'))
	ON CONFLICT (topic_id, finding_id) DO UPDATE
	SET standing   = EXCLUDED.standing,
	    matched_at = CASE WHEN m.standing = 'maybe' THEN now() ELSE m.matched_at END
	WHERE m.standing <> EXCLUDED.standing`, maybeBand)

// topicEvidence locks a topic and reads what it is learned from.
func topicEvidence(ctx context.Context, tx pgx.Tx, topicID int64, judge int16) (*Evidence, error) {
	var (
		e     Evidence
		about *pgvector.Vector
	)
	if err := tx.QueryRow(ctx, `
		SELECT q.embedding
		FROM radar_topics t
		JOIN radar_questions q ON q.id = t.question_id
		WHERE t.id = $1
		FOR UPDATE OF t`, topicID).Scan(&about); err != nil {
		return nil, wrapPgError(err)
	}
	if about != nil {
		e.AboutVec = about.Slice()
	}

	marks, err := tx.Query(ctx, `
		SELECT fb.verdict = 'relevant', a.margin, f.embedding
		FROM radar_topic_feedback fb
		JOIN radar_topics t ON t.id = fb.topic_id
		JOIN radar_findings f ON f.id = fb.finding_id
		LEFT JOIN radar_answers a
		  ON a.question_id = t.question_id AND a.finding_id = f.id AND a.judge = $2
		WHERE fb.topic_id = $1
		ORDER BY fb.created_at DESC, fb.finding_id DESC`, topicID, judge)
	if err != nil {
		return nil, fmt.Errorf("list marks: %w", err)
	}
	e.Marks, err = pgx.CollectRows(marks, func(row pgx.CollectableRow) (Mark, error) {
		var (
			m   Mark
			vec *pgvector.Vector
		)
		err := row.Scan(&m.Relevant, &m.Margin, &vec)
		if vec != nil {
			m.Vec = vec.Slice()
		}
		return m, err
	})
	if err != nil {
		return nil, fmt.Errorf("collect marks: %w", err)
	}

	accepted, err := tx.Query(ctx, `
		SELECT a.margin, f.embedding
		FROM radar_topics t
		JOIN radar_answers a ON a.question_id = t.question_id AND a.judge = $2 AND a.margin >= 0
		JOIN radar_findings f ON f.id = a.finding_id AND f.embedding IS NOT NULL
		JOIN radar_feed_subscriptions rfs ON rfs.feed_id = f.feed_id AND rfs.user_id = t.user_id
		LEFT JOIN radar_answers x
		  ON x.question_id = t.except_question_id AND x.finding_id = f.id AND x.judge = $2
		WHERE t.id = $1
		  AND (t.except_question_id IS NULL OR x.margin < 0)
		  AND NOT EXISTS (
			SELECT 1 FROM radar_topic_feedback fb
			WHERE fb.topic_id = t.id AND fb.finding_id = f.id)
		ORDER BY a.margin DESC, f.id DESC
		LIMIT $3`, topicID, judge, maxExamples)
	if err != nil {
		return nil, fmt.Errorf("list accepted articles: %w", err)
	}
	e.Accepted, err = pgx.CollectRows(accepted, func(row pgx.CollectableRow) (AcceptedArticle, error) {
		var (
			a   AcceptedArticle
			vec pgvector.Vector
		)
		err := row.Scan(&a.Margin, &vec)
		a.Vec = vec.Slice()
		return a, err
	})
	if err != nil {
		return nil, fmt.Errorf("collect accepted articles: %w", err)
	}

	return &e, nil
}

// MarkTopicChecked notes that everything has been read for a topic. It reports
// false when the topic is not what it was in t any more: there is more to do.
func (s *Store) MarkTopicChecked(ctx context.Context, topicID int64, t TopicState) (bool, error) {
	cmd, err := s.db.Exec(ctx, `
		UPDATE radar_topics SET checked_at = now()
		WHERE id = $1 AND question_id = $2 AND except_question_id IS NOT DISTINCT FROM $3
		  AND match_embedding IS NOT NULL`,
		topicID, t.QuestionID, t.ExceptID)
	if err != nil {
		return false, fmt.Errorf("mark topic %d checked: %w", topicID, err)
	}

	return cmd.RowsAffected() > 0, nil
}

// RecheckTopics starts the user's topics over with the stored articles, after
// the feeds they follow changed. It returns the topics.
func (s *Store) RecheckTopics(ctx context.Context, userID int64) ([]int64, error) {
	rows, err := s.db.Query(ctx, `
		UPDATE radar_topics SET checked_at = NULL
		WHERE user_id = $1 AND is_active
		RETURNING id`, userID)
	if err != nil {
		return nil, fmt.Errorf("recheck topics: %w", err)
	}

	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, fmt.Errorf("collect topics to recheck: %w", err)
	}

	return ids, nil
}

// ListTopicsToCheck returns up to limit active topics that have not been
// checked since before, those never checked first.
func (s *Store) ListTopicsToCheck(ctx context.Context, before time.Time, limit int) ([]int64, error) {
	rows, err := s.db.Query(ctx, `
		SELECT id FROM radar_topics
		WHERE is_active AND (checked_at IS NULL OR checked_at < $1)
		ORDER BY checked_at NULLS FIRST, id
		LIMIT $2`, before, limit)
	if err != nil {
		return nil, fmt.Errorf("list topics to check: %w", err)
	}

	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, fmt.Errorf("collect topics to check: %w", err)
	}

	return ids, nil
}

// --- Findings -------------------------------------------------------------

// SetFindingEmbedding stores a finding's vector. Replacing one means that the
// article's text has changed, so what was answered about the old text goes.
func (s *Store) SetFindingEmbedding(ctx context.Context, findingID int64, vec []float32) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var had bool
		if err := tx.QueryRow(ctx,
			`SELECT embedding IS NOT NULL FROM radar_findings WHERE id = $1 FOR UPDATE`, findingID,
		).Scan(&had); err != nil {
			return wrapPgError(err)
		}

		if _, err := tx.Exec(ctx, `UPDATE radar_findings SET embedding = $2 WHERE id = $1`,
			findingID, pgvector.NewVector(vec)); err != nil {
			return fmt.Errorf("set embedding of finding %d: %w", findingID, err)
		}

		if had {
			if _, err := tx.Exec(ctx, `DELETE FROM radar_answers WHERE finding_id = $1`, findingID); err != nil {
				return fmt.Errorf("forget answers about finding %d: %w", findingID, err)
			}
		}

		return nil
	})
}

// ListTopicsNear returns the active topics a finding is close enough to be read
// for, among the users who subscribe to its feed.
func (s *Store) ListTopicsNear(ctx context.Context, findingID int64, since time.Time) ([]int64, error) {
	rows, err := s.db.Query(ctx, `
		SELECT t.id
		FROM radar_findings f
		JOIN radar_feed_subscriptions rfs ON rfs.feed_id = f.feed_id
		JOIN radar_topics t ON t.user_id = rfs.user_id
		WHERE f.id = $1 AND f.discovered_at >= $2
		  AND t.is_active AND t.match_embedding IS NOT NULL
		  AND -(t.match_embedding <#> f.embedding) - t.match_offset >= $3
		ORDER BY t.id`, findingID, since, ReadCutoff)
	if err != nil {
		return nil, fmt.Errorf("list topics near finding %d: %w", findingID, err)
	}

	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, fmt.Errorf("collect topics near finding %d: %w", findingID, err)
	}

	return ids, nil
}

// ListFindingsWithoutEmbedding returns up to limit findings that should have a
// vector by now and have none, newest first: those found between since and
// before, and any that a user marked, because topics learn from them.
func (s *Store) ListFindingsWithoutEmbedding(ctx context.Context, since, before time.Time, limit int) ([]int64, error) {
	rows, err := s.db.Query(ctx, `
		SELECT f.id FROM radar_findings f
		WHERE f.embedding IS NULL
		  AND f.discovered_at < $2
		  AND (f.discovered_at >= $1
		       OR EXISTS (SELECT 1 FROM radar_topic_feedback fb WHERE fb.finding_id = f.id))
		ORDER BY f.discovered_at DESC
		LIMIT $3`, since, before, limit)
	if err != nil {
		return nil, fmt.Errorf("list findings without embedding: %w", err)
	}

	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, fmt.Errorf("collect findings without embedding: %w", err)
	}

	return ids, nil
}

// CountFindingsWithoutEmbedding returns how many findings since a moment from
// the user's feeds cannot be compared with topics yet.
func (s *Store) CountFindingsWithoutEmbedding(ctx context.Context, userID int64, since time.Time) (int, error) {
	var n int
	if err := s.db.QueryRow(ctx, `
		SELECT count(*)
		FROM radar_findings f
		JOIN radar_feed_subscriptions rfs ON rfs.feed_id = f.feed_id AND rfs.user_id = $1
		WHERE f.embedding IS NULL AND f.discovered_at >= $2`, userID, since).Scan(&n); err != nil {
		return 0, fmt.Errorf("count findings without embedding: %w", err)
	}

	return n, nil
}

// --- Drafts ---------------------------------------------------------------

// DraftRow is one of the stored articles closest to a draft.
type DraftRow struct {
	Score   float32
	Finding MatchFinding
	// Margin and ExceptMargin are what the judge says about the article for
	// the draft and for its exception, nil until it has read it.
	Margin       *float32
	ExceptMargin *float32
}

// Draft is a topic that has not been saved yet, as its author sees it.
type Draft struct {
	UserID     int64 `json:"user_id"`
	QuestionID int64 `json:"question_id"`
	// ExceptID is the question of the draft's exception, 0 without one.
	ExceptID int64 `json:"except_id,omitempty"`
	// More is true when the author wants more than the first few articles read.
	More bool `json:"more,omitempty"`
}

// DraftRows returns the stored articles closest to a draft with vector vec and
// offset, closest first, and how many are close enough to be read for it.
func (s *Store) DraftRows(ctx context.Context, d Draft, vec []float32, offset float32, reach Reach, limit int) ([]DraftRow, int, error) {
	rows, err := s.db.Query(ctx, `
		WITH closest AS (
			SELECT id, score,
			       count(*) FILTER (WHERE score >= $5 AND fresh) OVER ()
			       + least(count(*) FILTER (WHERE score >= $5 AND NOT fresh) OVER (), $11) AS near
			FROM (
				SELECT f.id, -(f.embedding <#> $2) - $3 AS score, f.discovered_at >= $10 AS fresh
				FROM radar_findings f
				JOIN radar_feed_subscriptions rfs ON rfs.feed_id = f.feed_id AND rfs.user_id = $1
				WHERE f.embedding IS NOT NULL AND f.discovered_at >= $4
			) scored
			ORDER BY score DESC, id DESC
			LIMIT $6
		)
		SELECT c.score, c.near, a.margin, x.margin,
		       f.id, f.feed_id, fd.title,
		       f.url, f.title, COALESCE(f.summary, ac.excerpt),
		       f.published_at, f.discovered_at
		FROM closest c
		JOIN radar_findings f ON f.id = c.id
		JOIN radar_feeds fd ON fd.id = f.feed_id
		LEFT JOIN article_contents ac ON ac.id = f.content_id
		LEFT JOIN radar_answers a ON a.question_id = $7 AND a.finding_id = f.id AND a.judge = $9
		LEFT JOIN radar_answers x ON x.question_id = $8 AND x.finding_id = f.id AND x.judge = $9
		ORDER BY c.score DESC, c.id DESC`,
		d.UserID, pgvector.NewVector(vec), float64(offset), reach.Since, ReadCutoff, limit,
		d.QuestionID, d.ExceptID, reach.Judge, reach.Fresh, olderRead)
	if err != nil {
		return nil, 0, fmt.Errorf("draft rows: %w", err)
	}
	defer rows.Close()

	var near int
	out := []DraftRow{}
	for rows.Next() {
		var r DraftRow
		if err := rows.Scan(&r.Score, &near, &r.Margin, &r.ExceptMargin,
			&r.Finding.ID, &r.Finding.FeedID, &r.Finding.FeedTitle,
			&r.Finding.URL, &r.Finding.Title, &r.Finding.Summary,
			&r.Finding.PublishedAt, &r.Finding.DiscoveredAt); err != nil {
			return nil, 0, fmt.Errorf("scan draft row: %w", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("rows: %w", err)
	}

	return out, near, nil
}
