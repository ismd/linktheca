-- Radar gets a judge (docs/superpowers/specs/2026-12-29-radar-judge-design.md):
-- vectors only pick the articles worth reading, and a second model reads them
-- next to the topic and says yes or no.
--
-- What is asked and what was answered is kept apart from the topics:
--
--   radar_questions  the text of a topic, of its exception, or of a draft in
--                    the topic dialog, once per wording
--   radar_answers    question × article → margin, ln(p / (1 − p)) of a yes
--
-- so saving a draft keeps what was read for it, and a topic whose words change
-- is asked about anew by itself. An answer of another judge does not count.
--
-- A topic has a line: an article belongs to it from that margin on. The user's
-- marks move the line, and no question has to be asked again.
--
-- radar_topic_matches.standing says where an article stands with a topic now.
-- radar.Store.SettleTopic keeps it up to date; everything else only reads it.
--
-- The search model changes too, and vectors of two models cannot be compared:
-- the old ones go, and the workers fill in new ones in the background.

-- +goose Up
CREATE TABLE radar_questions (
    id         BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    about      TEXT NOT NULL,
    embedding  vector(1024),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- When a dialog last showed this draft. Drafts nobody saved are pruned.
    asked_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- By hash, because a text can be longer than an index entry may be.
CREATE UNIQUE INDEX radar_questions_about_idx ON radar_questions (md5(about));

CREATE TABLE radar_answers (
    question_id BIGINT NOT NULL REFERENCES radar_questions(id) ON DELETE CASCADE,
    finding_id  BIGINT NOT NULL REFERENCES radar_findings(id) ON DELETE CASCADE,
    judge       SMALLINT NOT NULL,
    margin      REAL NOT NULL,
    judged_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (question_id, finding_id)
);
CREATE INDEX radar_answers_finding_idx ON radar_answers (finding_id);

INSERT INTO radar_questions (about) SELECT DISTINCT description FROM radar_topics;

ALTER TABLE radar_topics
    ADD COLUMN except_text        TEXT,
    ADD COLUMN question_id        BIGINT REFERENCES radar_questions(id),
    ADD COLUMN except_question_id BIGINT REFERENCES radar_questions(id),
    ADD COLUMN strictness         REAL NOT NULL DEFAULT 0,
    -- When the stored articles were last read to the end; NULL while the first
    -- reading goes on.
    ADD COLUMN checked_at         TIMESTAMPTZ;
UPDATE radar_topics t
SET question_id = q.id, match_embedding = NULL, match_offset = 0
FROM radar_questions q
WHERE md5(q.about) = md5(t.description);
ALTER TABLE radar_topics
    ALTER COLUMN question_id SET NOT NULL,
    DROP COLUMN embedding,
    DROP COLUMN match_threshold,
    DROP COLUMN match_cutoff;
CREATE INDEX radar_topics_question_idx ON radar_topics (question_id);
CREATE INDEX radar_topics_except_question_idx ON radar_topics (except_question_id);

-- Emptied rather than dropped, so the space of the old vectors is used again.
DROP INDEX radar_findings_match_embedding_hnsw;
UPDATE radar_findings
SET embedding = NULL, match_embedding = NULL
WHERE embedding IS NOT NULL OR match_embedding IS NOT NULL;
ALTER TABLE radar_findings
    DROP COLUMN match_embedding,
    -- The start of the downloaded page, kept when the page itself is pruned.
    ADD COLUMN page_start TEXT;
-- Topics look through the recent articles of the feeds their owner follows.
CREATE INDEX radar_findings_feed_discovered_idx ON radar_findings (feed_id, discovered_at DESC);

ALTER TABLE radar_topic_matches
    ADD COLUMN standing TEXT NOT NULL DEFAULT 'match'
        CHECK (standing IN ('match', 'maybe', 'hidden')),
    DROP COLUMN similarity;
UPDATE radar_topic_matches m
SET standing = 'hidden'
FROM radar_topic_feedback fb
WHERE fb.topic_id = m.topic_id
  AND fb.finding_id = m.finding_id
  AND fb.verdict = 'irrelevant';
DROP INDEX radar_topic_matches_topic_state_idx;
CREATE INDEX radar_topic_matches_topic_standing_idx ON radar_topic_matches (topic_id, standing, state);

-- Jobs left from before: the queue has a new name and some kinds are gone.
-- River creates its table after these migrations, so it may not be there.
-- +goose StatementBegin
DO $$
BEGIN
    IF to_regclass('river_job') IS NOT NULL THEN
        DELETE FROM river_job
        WHERE kind IN ('radar.match_finding', 'radar.backfill_match_vectors', 'radar.embed_finding_title')
          AND state NOT IN ('completed', 'cancelled', 'discarded');
        UPDATE river_job SET queue = 'radar_models' WHERE queue = 'radar_embed';
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
-- Topics and findings are left without vectors: the older version fills in
-- those of topics with `reembed-topics` and those of new findings by itself.
DROP INDEX radar_topic_matches_topic_standing_idx;
DELETE FROM radar_topic_matches m
WHERE standing <> 'match'
  AND NOT EXISTS (
      SELECT 1 FROM radar_topic_feedback fb
      WHERE fb.topic_id = m.topic_id AND fb.finding_id = m.finding_id AND fb.verdict = 'irrelevant');
ALTER TABLE radar_topic_matches
    DROP COLUMN standing,
    ADD COLUMN similarity REAL NOT NULL DEFAULT 0;
ALTER TABLE radar_topic_matches ALTER COLUMN similarity DROP DEFAULT;
CREATE INDEX radar_topic_matches_topic_state_idx ON radar_topic_matches (topic_id, state, matched_at DESC);

DROP INDEX radar_findings_feed_discovered_idx;
UPDATE radar_findings SET embedding = NULL WHERE embedding IS NOT NULL;
ALTER TABLE radar_findings
    DROP COLUMN page_start,
    ADD COLUMN match_embedding vector(1024);
CREATE INDEX radar_findings_match_embedding_hnsw
    ON radar_findings USING hnsw (match_embedding vector_ip_ops);

UPDATE radar_topics SET match_embedding = NULL, match_offset = 0;
ALTER TABLE radar_topics
    DROP COLUMN checked_at,
    DROP COLUMN strictness,
    DROP COLUMN except_question_id,
    DROP COLUMN question_id,
    DROP COLUMN except_text,
    ADD COLUMN embedding vector(1024),
    ADD COLUMN match_threshold real NOT NULL DEFAULT 0.18,
    ADD COLUMN match_cutoff real NOT NULL DEFAULT 0.18;

DROP TABLE radar_answers;
DROP TABLE radar_questions;
