package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pgvector/pgvector-go"
)

// topicRow is a topic as printed by -topics.
type topicRow struct {
	ID         int64
	OwnerEmail string
	Name       string
	// Line is the judge's margin from which the topic shows a finding.
	Line      float32
	Matches   int
	Maybes    int
	IsActive  bool
	HasVector bool
	// Checked is true once the topic has seen the stored articles.
	Checked bool
}

// topFindingsByVector ranks every finding for a topic with this vector and
// offset. It has no owner, so feed subscriptions play no part.
func topFindingsByVector(ctx context.Context, pool *pgxpool.Pool, vec []float32, offset float32, limit int) ([]scoredFinding, error) {
	rows, err := pool.Query(ctx, `
		SELECT f.id, f.title, f.discovered_at, f.content_id IS NOT NULL OR f.page_start IS NOT NULL,
		       -(f.embedding <#> $1) - $2 AS score,
		       NULL::real, NULL::real, '', ''
		FROM radar_findings f
		WHERE f.embedding IS NOT NULL
		ORDER BY score DESC, f.id DESC
		LIMIT $3`, pgvector.NewVector(vec), offset, limit)
	if err != nil {
		return nil, fmt.Errorf("query findings: %w", err)
	}

	return collectScored(rows)
}

// topFindingsByTopic ranks findings for a topic with the vector it has learned.
// With subscribedOnly it leaves out the feeds its owner does not follow, which
// tells "too far" apart from "not subscribed".
func topFindingsByTopic(ctx context.Context, pool *pgxpool.Pool, topicID int64, limit int, subscribedOnly bool) ([]scoredFinding, error) {
	rows, err := pool.Query(ctx, `
		SELECT f.id, f.title, f.discovered_at, f.content_id IS NOT NULL OR f.page_start IS NOT NULL,
		       -(t.match_embedding <#> f.embedding) - t.match_offset AS score,
		       a.margin, x.margin, COALESCE(m.standing, ''), COALESCE(fb.verdict, '')
		FROM radar_topics t
		JOIN radar_findings f ON f.embedding IS NOT NULL
		LEFT JOIN radar_answers a ON a.question_id = t.question_id AND a.finding_id = f.id
		LEFT JOIN radar_answers x ON x.question_id = t.except_question_id AND x.finding_id = f.id
		LEFT JOIN radar_topic_matches m ON m.topic_id = t.id AND m.finding_id = f.id
		LEFT JOIN radar_topic_feedback fb ON fb.topic_id = t.id AND fb.finding_id = f.id
		WHERE t.id = $1 AND t.match_embedding IS NOT NULL
		  AND (NOT $3 OR EXISTS (
			SELECT 1 FROM radar_feed_subscriptions rfs
			WHERE rfs.user_id = t.user_id AND rfs.feed_id = f.feed_id))
		ORDER BY score DESC, f.id DESC
		LIMIT $2`, topicID, limit, subscribedOnly)
	if err != nil {
		return nil, fmt.Errorf("query findings for topic %d: %w", topicID, err)
	}

	return collectScored(rows)
}

func collectScored(rows pgx.Rows) ([]scoredFinding, error) {
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (scoredFinding, error) {
		var f scoredFinding
		err := row.Scan(&f.ID, &f.Title, &f.Found, &f.HasPage, &f.Score,
			&f.Margin, &f.ExceptMargin, &f.Standing, &f.Verdict)
		return f, err
	})
	if err != nil {
		return nil, fmt.Errorf("read findings: %w", err)
	}

	return out, nil
}

const topicSQL = `
	SELECT t.id, u.email, t.name, t.strictness,
	       (SELECT count(*) FROM radar_topic_matches m WHERE m.topic_id = t.id AND m.standing = 'match'),
	       (SELECT count(*) FROM radar_topic_matches m WHERE m.topic_id = t.id AND m.standing = 'maybe'),
	       t.is_active, t.match_embedding IS NOT NULL, t.checked_at IS NOT NULL
	FROM radar_topics t
	JOIN users u ON u.id = t.user_id`

func scanTopic(row pgx.CollectableRow) (topicRow, error) {
	var t topicRow
	err := row.Scan(&t.ID, &t.OwnerEmail, &t.Name, &t.Line, &t.Matches, &t.Maybes, &t.IsActive, &t.HasVector, &t.Checked)
	return t, err
}

// loadTopic reads a topic and fails when it cannot be compared with findings.
func loadTopic(ctx context.Context, pool *pgxpool.Pool, topicID int64) (*topicRow, error) {
	rows, err := pool.Query(ctx, topicSQL+` WHERE t.id = $1`, topicID)
	if err != nil {
		return nil, fmt.Errorf("load topic %d: %w", topicID, err)
	}

	t, err := pgx.CollectExactlyOneRow(rows, scanTopic)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, fmt.Errorf("topic %d not found", topicID)
	}
	if err != nil {
		return nil, fmt.Errorf("load topic %d: %w", topicID, err)
	}
	if !t.HasVector {
		return nil, fmt.Errorf("topic %d has no vector yet — is a worker running?", topicID)
	}

	return &t, nil
}

func listTopics(ctx context.Context, pool *pgxpool.Pool) ([]topicRow, error) {
	rows, err := pool.Query(ctx, topicSQL+` ORDER BY t.id`)
	if err != nil {
		return nil, fmt.Errorf("list topics: %w", err)
	}

	out, err := pgx.CollectRows(rows, scanTopic)
	if err != nil {
		return nil, fmt.Errorf("read topics: %w", err)
	}

	return out, nil
}
