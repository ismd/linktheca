# Radar: a judge reads the articles

**Status:** approved, 2026-12-29.
**Plan:** [`2026-12-29-radar-judge.md`](../plans/2026-12-29-radar-judge.md).
Replaces the matching of
[`2026-11-26-radar-hub-corrected-matching.md`](../plans/2026-11-26-radar-hub-corrected-matching.md)
and the learning of
[`2026-11-27-radar-topic-feedback.md`](../plans/2026-11-27-radar-topic-feedback.md),
and the model choice of
[`2026-05-06-embedding-model-decision.md`](2026-05-06-embedding-model-decision.md).

## Why

The topic "Docker images for pentest" found nothing, although the feeds had
"My CTF setup: BlackArch in Docker". It scored 0.17 against a cutoff of 0.18,
and its Russian version 0.16. No cutoff fixes this: on an exam of 42 English
topics and 1,403 fresh articles, with 304 articles worth showing, today's
matching finds 130 of them and shows 159 that do not belong.

One number per article cannot tell "about the same thing" from "shares its
words". A model that reads the article next to the topic can.

## How it works

1. **Search.** A model turns every article and every topic into a vector.
   Vectors are only used to pick the articles worth reading: a soft cutoff
   that should lose nothing.
2. **Judge.** A second model reads the topic, the article's title, its site
   and its opening, and answers "is this article about the topic?" with a
   probability. What it says yes to is shown.
3. **Learning.** A topic moves towards the articles the judge accepted, so
   the search gets better at picking. The user's ✓ and ✗ move the line between
   yes and no.

Both the public service and self-hosted instances run the same models and the
same rules. Accuracy is not a paid feature.

## Models

Both run in one container, `llama.cpp` in router mode, which loads a model when
it is asked for and can keep one or both in memory. `compose.models.yaml`
describes it for development and production alike.

| | Search | Judge |
|---|---|---|
| Model | F2LLM-v2-1.7B, Q8_0 | NVIDIA-Nemotron-3.5-Decision-8B, Q4_K_M |
| Licence | Apache 2.0 | OpenMDW 1.1 |
| File | 1.83 GB | 5.77 GB |
| Memory while loaded | 2.0 GiB | 5.7 GiB |
| Time on 4 laptop cores | ~2.5 s per article | 9–16 s per question |

The judge file is published by ggml-org, who make llama.cpp. codefuse-ai
publishes F2LLM only as original weights, which llama.cpp cannot open, so the
search file is a conversion by a third party
(`sabafallah/F2LLM-v2-GGUF`). It was checked against our own conversion of the
official weights: all 310 tensors are the same byte for byte, only the names in
the header differ. Both files are pinned by revision and SHA-256.

## Measured

Exam: 42 topics written down before the articles were downloaded, 1,403
articles from 66 English feeds, answers labelled by hand. Errors are articles
missed plus articles shown by mistake; borderline ones do not count.

| | Found of 304 | Shown by mistake | Errors |
|---|---|---|---|
| Today (bge-m3, cutoff 0.18) | 130 | 159 | 333 |
| New search without a judge | 185 | 18 | 137 |
| New search and judge | 284 | 6 | **26** |

Findings that shaped the design:

- **The site's name after the title** ("Title | OpenAI News") takes the errors
  from 34 to 26. It is part of both the article's vector and the question.
- **The mean article is a constant.** The score subtracts what an average
  article scores. Taking that average over the instance's own feeds breaks
  instances whose feeds share one subject: with one LEGO feed, 0 of 28 LEGO
  articles reached the judge; with a constant mean, all 28. On a mixed set of
  feeds both do equally well.
- **Learning must look back.** After a topic learned, articles it passed over
  before may be close enough. Without a second look: 33 errors instead of 26.
- **A cutoff of 0.19 asks 31 questions per 1,000 topic × article pairs.** At
  0.16 it asks 47 and finds nothing more; at 0.24 it asks 19 with 29 errors.
- **✓ and ✗ do not belong in the question.** Telling the judge about marked
  articles did not help. Moving the line does: with four marks on doubtful
  articles, a strict reader's errors go from 75 to 60, a generous one's from
  225 to 199.
- **An exception is a question of its own.** "Not about X" inside a topic works
  badly. Asked separately, it hid 33 of 40 articles it should hide and 1 of 64
  it should not.
- **The judge does not follow orders inside articles** (0 of 40).

The user's own topic, in both languages, accepts exactly the two BlackArch
articles and nothing else.

## Rules

### Texts

- Article: `Title | Site`, a newline, the opening of the page. Where the page
  has fewer than 300 characters of text or was not downloaded, the feed's
  summary stands in. The opening is 800 characters, and at most 1,600 bytes, so
  that scripts with one token per character fit the models' context.
- The search model gets a topic with the prefix it was measured with
  (`Instruct: Given a topic a person follows on a news feed, …`), an article as
  is. Of its 2,048 numbers the first 1,024 are kept and normalised again, which
  the model is trained for.
- Control marks like `<|im_end|>` are removed from every text: articles are
  someone else's input.

### Picking articles to read

    score = (q − c) · (d − m)

`q` is the topic's vector, `d` the article's, `c` the mean of 101 reference
topics and `m` the mean article. `c` and `m` are constants shipped with the
program (`internal/radar/constants.bin`); they belong to the search model. An
article is worth reading for a topic at 0.19.

### Learning

    v = (q − c) + 0.7 · mean(d − m of the examples), scaled back to |q − c|

The examples are up to 30 articles: those marked ✓ first, then the ones the
judge is surest of. `v` takes the place of `q − c` in the score.

### The line

The judge's probability `p` becomes a margin, `ln(p / (1 − p))`. A topic shows
what has a margin at or above its **line**, 0 to begin with. What falls less
than 1 below the line goes to "Maybe about this topic".

Marks move the line to where

    Σ ln(1 + e^(−y · (margin − line))) + line² / 4

is least, over [−4, 4], with `y` = 1 for ✓ and −1 for ✗. The last term holds the
line back: with `line² / 8` the exam came out the same, but one ✓ on an article
the judge had rejected tripled what the topic showed. No question is asked
again: the margins are kept. An article marked ✓ is always shown and one marked
✗ never, wherever the line is.

### Except

A topic may have an exception, "releases of beta versions". It is asked with
the same question, only about articles that would be shown or be a maybe. Yes
hides the article.

### How far back

Everything close to a topic is read among the articles of the last 14 days
(`LINKTHECA_RADAR_CONTENT_RETENTION`). Of those up to 90 days old, only the 100
closest are: many feeds are quiet, and what a blog wrote two months ago can
still be its latest word on the subject. The two BlackArch articles were a month
old when they were looked for. A long history must not keep the judge busy for
hours, though.

Downloaded pages that no topic shows are deleted after 14 days as before, but
their first 1,200 characters stay (`radar_findings.page_start`), which is more
than the models read. Matches older than 14 days come in as seen: they are not
news, so they are on the topic's page and not in the inbox.

### Without a judge

`LINKTHECA_RADAR_JUDGE_ENABLED=false` is for servers that cannot hold the
judge. The margin is then `28 · (score − 0.34)`, fitted on the exam, and
everything else works the same way. It makes five times the errors it makes with
a judge, and still far fewer than today.

## Data

- **`radar_questions`**: the text of a topic or an exception, once per wording,
  with its vector. Drafts in the topic dialog are questions too.
- **`radar_answers`**: question × article → margin, and which judge gave it.
  Shared by drafts, topics and users with the same wording, so saving a draft
  keeps what was already read, and editing a topic asks anew by itself. An
  answer of another judge counts as missing.
- **`radar_topics`**: its question, its exception, the line, the learned
  vector, and when the check of the stored articles finished.
- **`radar_topic_matches.standing`**: `match`, `maybe` or `hidden`, kept up to
  date by one function that is called after every answer and every mark, and
  when a topic has nothing left to read: others with the same wording may have
  had articles read meanwhile. Lists and counts only read it.

Answers are shared, articles are not: a topic only ever takes articles from the
feeds its owner subscribes to, so another user's personal feed cannot leak
through a topic with the same wording.

Old vectors cannot be compared with new ones and are dropped. The articles of
the last 90 days get new ones in the background, newest first; topics find them
as they come. Matches that were already shown stay, and those from the last 90
days are read by the judge like everything else.

## Work in the background

    crawl_feed → fetch_finding_content → embed_finding → check_topic
                                                         check_draft

- **`check_topic`** does for one topic what is to be done next: gives it a
  vector, asks the closest article not read yet, learns, and starts over. It
  works for ten seconds, or one question if that takes longer, and queues
  itself again, so topics take turns. The database says what is left, not the
  queue: nothing is lost with a job.
- A new or edited topic is checked right away against the stored articles.
- **`embed_finding`** wakes the topics whose score the new article reaches.
- **`check_draft`** does the same for the rows of the topic dialog, only
  while the dialog keeps asking. It works for up to a minute, because somebody
  waits: every time it lets something else go first, both models may have to be
  loaded again.
- A **sweep** every two minutes wakes the topics that were not checked for ten
  and finds articles without a vector.

Everything that needs a model runs in one queue, `radar_models`, one job at a
time by default. Priorities: drafts, then topics and new articles, then the
stored articles that have no vector yet.

The site itself never waits for a model. Creating a topic only queues work, so
it cannot fail because the models are down.

## Several nodes

Any node can take any job; `LINKTHECA_RADAR_QUEUES` says which queues a process
works on: `all`, `none` (a site only), or a list, such as `radar_models` next
to a machine with a graphics card. `LINKTHECA_SITE_ENABLED=false` turns the site
off on worker nodes: they answer only `/healthz` and need no JWT secret.
Migrations take a lock, so nodes may start together. Pauses between requests to
one site are kept per process, so `radar_fetch` belongs on one node.

## Interface

- **Topic dialog:** description from 2 characters, an "Except" field, and the
  closest articles with the judge's answer appearing row by row: per cent,
  "maybe", or "left out" for what is about the topic and its exception. What
  would not match is folded away and can still be marked: articles too far from
  the topic to be read at once, those the judge rejected when it is done. The
  dialog says from what per cent on an article is a match; marks move it. The
  judge reads five articles and, when asked for more, five others: somebody
  waits for every one of them, and a saved topic has all of them read anyway.
- **Topic page:** the found articles, "Maybe about this topic" below them, and a
  note while the stored articles are still being checked.
- Confidence is shown in per cent. Raw scores are gone.

## Not in this step

- A strictness slider. The line makes it easy; marks come first.
- Other judges. The smaller ones measured were less accurate, the bigger ones
  no better.
- Notifications and LLM features.
