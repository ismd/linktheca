# Radar: search with F2LLM, answers from a judge

**Status:** done, 2026-12-29.
**Spec:** [`2026-12-29-radar-judge-design.md`](../specs/2026-12-29-radar-judge-design.md).

## Steps

1. **Models client** (`internal/core/llama`): `Embed` over `/v1/embeddings` and
   `Decide` over `/v1/systemone` of a llama.cpp router. Errors tell apart "the
   text is too long" from "try again later". Replaces
   `internal/core/embeddings`.
2. **What the models are asked** (`internal/radar`, pure functions): article
   and topic texts, the judge's question, the score with the shipped constants,
   `LearnTopic` (the vector) and `Line` (the marks). Unit tests against the
   formulas; a smoke test checks the constant `c` against the real model.
3. **Migration 020.**
   - `radar_questions`, `radar_answers`; `radar_topics` gets `question_id`,
     `except_text`, `except_question_id`, `strictness`, `checked_at` and loses
     `embedding`, `match_threshold`, `match_cutoff`.
   - `radar_findings.embedding` is emptied, `match_embedding` and its index go.
   - `radar_topic_matches` gets `standing` and loses `similarity`.
   - Unfinished River jobs move to the new queue; those of removed kinds go.
4. **Store.** Questions and answers; the next articles to read for a topic and
   for a draft; settling a topic in one transaction (line, vector, standings);
   matches by standing; what the sweep needs.
5. **Matcher** (`internal/radar/matcher.go`): `EmbedFinding`, `CheckTopic`,
   `CheckDraft`, used by the workers, tested with fake models. `ScoreJudge`
   stands in when there is no judge.
6. **Jobs.** `embed_finding`, `check_topic`, `check_draft`, `sweep` in the
   queue `radar_models` and `default`; the match and backfill jobs go. The feed
   title is saved before its findings are queued, because it is part of their
   text.
7. **Service and API.**
   - Topics: `except`, `strictness`, `checking`, `left_to_check`; no
     thresholds. Description from 2 characters. Creating and editing queue
     work instead of calling a model.
   - `POST /radar/topics/preview` answers at once with what is known; the
     client asks again while `status` is not `done`.
   - `GET /radar/matches` takes `standing=match|maybe`; matches carry
     `confidence`.
   - Marks settle the topic before the request returns.
8. **Settings and roles.** `LINKTHECA_RADAR_MODELS_URL`, `…_MODELS_TIMEOUT`,
   `…_MODEL_WORKERS`, `…_JUDGE_ENABLED`, `…_QUEUES`, `LINKTHECA_SITE_ENABLED`;
   the TEI ones go. A lock around migrations. Running jobs are cancelled on
   shutdown and go on after the restart.
9. **Compose.** A `models` service that downloads the two files on its first
   start, checks their SHA-256, and runs the router. The same service in dev and
   prod.
10. **Tools.** `radar-sim` shows scores and the judge's answers;
    `radar-backfill-content` loses `-match`; `reembed-topics` goes, since
    vectors now fill themselves in.
11. **Frontend.** Dialogs (short topics, Except, answers row by row), the topic
    page (maybe section, progress), confidence instead of scores.
12. **Docs:** README, AGENTS.md, `.env.example`, Makefile.
13. **Check.** Vectors and margins from Go against the exam's; the topic from
    the spec on a copy of the dev database with the real models; Radar off; two
    nodes with different roles.

## As built

What came out differently:

- **How far back.** The plan was to look at the last 14 days. The check on real
  data showed that the two BlackArch articles were a month old, so topics look
  90 days back: at everything close to them from the last 14 days, and at the
  100 closest older articles. Pruning a page keeps its first lines
  (`radar_findings.page_start`).
- **`compose.models.yaml`** holds the `models` service. `extends` reads every
  variable of the file it extends, so development would have needed the
  production settings.
- **The preview tells "not about the topic" from "about its exception"**
  (`excepted`, "left out" in the dialog).
- **One priority for all checks of topics.** They take turns every ten seconds,
  so a new topic waits for the others' turns, not for the end of their work.
- **Saving a new topic opens its page**, where the stored articles come in while
  Radar reads them.
- **Marks move the line more gently** than in the study: `line² / 4` instead of
  `line² / 8`. One ✓ on an article the judge was sure is not about the topic
  took a topic from 4 articles to 20. The exam finds both equally good.
- **A topic also settles when it has nothing left to read.** Otherwise it would
  miss what the judge had already read for another topic with the same words.
