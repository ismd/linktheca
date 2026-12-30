// Command radar-sim is a debugging aid for Radar matching: it ranks findings by
// how close they are to a topic or to a text, with what the judge says about
// them, so you can see why something did (or did not) end up in a topic.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/ismd/linktheca/internal/core/db"
	"github.com/ismd/linktheca/internal/core/llama"
	"github.com/ismd/linktheca/internal/radar"
	"github.com/jackc/pgx/v5/pgxpool"
)

type mode string

const (
	modeQuery      mode = "query"
	modeTopic      mode = "topic"
	modeListTopics mode = "list-topics"
)

type options struct {
	mode           mode
	query          string
	judge          bool
	topicID        int64
	subscribedOnly bool
	limit          int
}

func newFlagSet(opts *options) *flag.FlagSet {
	fs := flag.NewFlagSet("radar-sim", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	fs.StringVar(&opts.query, "q", "", "describe a topic and rank findings for it")
	fs.BoolVar(&opts.judge, "judge", false, "with -q: ask the judge about the findings above the cutoff (seconds each)")
	fs.Int64Var(&opts.topicID, "topic", 0, "rank findings for this topic, as it has learned so far")
	fs.BoolVar(&opts.subscribedOnly, "subscribed", false, "with -topic: only findings from feeds the topic owner is subscribed to")
	fs.Bool("topics", false, "list topics with their ids")
	fs.IntVar(&opts.limit, "limit", 20, "how many findings to print")

	return fs
}

// usage documents the modes; the flag descriptions come from newFlagSet.
func usage(w io.Writer) {
	fmt.Fprint(w, `radar-sim — rank Radar findings for a topic.

Usage:
  radar-sim -topics                                list topics and their ids
  radar-sim -topic <id> [-subscribed] [-limit N]   rank findings for a topic
  radar-sim -q "<text>" [-judge] [-limit N]        rank findings for a new text

It only reads the database. -q asks the models server.

Environment:
  LINKTHECA_DB_DSN                required
  LINKTHECA_RADAR_MODELS_URL      default http://localhost:8081
  LINKTHECA_RADAR_MODELS_TIMEOUT  default 3m

Flags:
`)

	fs := newFlagSet(&options{})
	fs.SetOutput(w)
	fs.PrintDefaults()

	fmt.Fprintf(w, `
"score" says how close a finding is to the topic. From %.2f on the judge reads
it. "judge" is how sure the judge is that it is about the topic, "except" that
it is about what the topic leaves out: from 50%% on it is hidden.

"standing" is where the finding ended up: match, maybe or hidden, with the mark
the user gave it. A finding the judge read and rejected has none.

"found" is the day Radar found it. A topic looks 90 days back, and of what is
older than the retention period (14 days) it only reads the closest articles.

"src" is what the models saw: the downloaded page, or the feed's summary when
there was none.
`, radar.ReadCutoff)
}

func parseArgs(args []string) (*options, error) {
	var opts options
	fs := newFlagSet(&opts)

	if err := fs.Parse(args); err != nil {
		return nil, err
	}

	given := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { given[f.Name] = true })

	modes := []struct {
		flag string
		mode mode
	}{
		{"q", modeQuery},
		{"topic", modeTopic},
		{"topics", modeListTopics},
	}
	for _, m := range modes {
		if !given[m.flag] {
			continue
		}
		if opts.mode != "" {
			return nil, errors.New("specify exactly one of -q, -topic, -topics")
		}
		opts.mode = m.mode
	}

	switch {
	case opts.mode == "":
		return nil, errors.New("nothing to do: pass -q <text>, -topic <id> or -topics")
	case opts.subscribedOnly && opts.mode != modeTopic:
		return nil, errors.New("-subscribed only makes sense with -topic")
	case opts.judge && opts.mode != modeQuery:
		return nil, errors.New("-judge only makes sense with -q")
	case opts.limit < 1:
		return nil, fmt.Errorf("limit must be positive, got %d", opts.limit)
	}

	return &opts, nil
}

// titleWidth caps the printed title so rows stay on one terminal line.
const titleWidth = 70

// scoredFinding is a finding with its score and, for a stored topic, what came
// of it.
type scoredFinding struct {
	ID    int64
	Title *string
	Found time.Time
	// HasPage tells whether the downloaded article is stored.
	HasPage bool
	Score   float32

	// Margin and ExceptMargin are the judge's answers, nil without one.
	Margin       *float32
	ExceptMargin *float32
	Standing     string
	Verdict      string
}

// table prints findings, best first, and draws a line where the judge stops
// reading.
type table struct {
	w     io.Writer
	rows  int
	lined bool
}

func (t *table) print(r scoredFinding) {
	if t.rows == 0 {
		fmt.Fprintf(t.w, "%7s  %5s  %6s  %-8s  %-10s  %6s  %4s  %s\n",
			"score", "judge", "except", "standing", "found", "id", "src", "title")
	}
	if !t.lined && r.Score < radar.ReadCutoff {
		fmt.Fprintf(t.w, "%s not read below %.2f %s\n", strings.Repeat("─", 8), radar.ReadCutoff, strings.Repeat("─", 40))
		t.lined = true
	}
	t.rows++

	fmt.Fprintf(t.w, "%7.4f  %5s  %6s  %-8s  %-10s  %6d  %4s  %s\n",
		r.Score, percent(r.Margin), percent(r.ExceptMargin), standing(r),
		r.Found.Format(time.DateOnly), r.ID, textSource(r.HasPage), displayTitle(r.Title))
}

// percent shows a margin as the probability it stands for.
func percent(margin *float32) string {
	if margin == nil {
		return "–"
	}

	return fmt.Sprintf("%.0f%%", 100*radar.Confidence(*margin))
}

func standing(r scoredFinding) string {
	s := r.Standing
	if s == "" {
		s = "–"
	}

	switch r.Verdict {
	case radar.VerdictRelevant:
		s += " ✓"
	case radar.VerdictIrrelevant:
		s += " ✗"
	}

	return s
}

func textSource(hasPage bool) string {
	if hasPage {
		return "page"
	}

	return "feed"
}

func displayTitle(t *string) string {
	if t == nil || strings.TrimSpace(*t) == "" {
		return "(no title)"
	}

	s := strings.Join(strings.Fields(*t), " ")

	runes := []rune(s)
	if len(runes) > titleWidth {
		return string(runes[:titleWidth-1]) + "…"
	}

	return s
}

// renderTopics prints the topics to pick an id for -topic from. "from" is how
// sure the judge must be for a topic to show a finding.
func renderTopics(w io.Writer, topics []topicRow) {
	if len(topics) == 0 {
		fmt.Fprintln(w, "no topics")
		return
	}

	fmt.Fprintf(w, "%6s  %5s  %5s  %5s  %-30s  %s\n", "id", "from", "match", "maybe", "name", "owner")
	for _, t := range topics {
		notes := ""
		if !t.HasVector {
			notes += "  [no vector yet]"
		}
		if !t.IsActive {
			notes += "  [inactive]"
		} else if !t.Checked {
			notes += "  [reading stored articles]"
		}
		fmt.Fprintf(w, "%6d  %5s  %5d  %5d  %-30s  %s%s\n",
			t.ID, percent(&t.Line), t.Matches, t.Maybes, displayTitle(&t.Name), t.OwnerEmail, notes)
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "radar-sim:", err)
		os.Exit(1)
	}
}

// run reads its connection settings straight from the environment instead of
// config.Load(): demanding a JWT secret to print scores would be pure friction.
func run(ctx context.Context, args []string, out io.Writer) error {
	opts, err := parseArgs(args)
	if errors.Is(err, flag.ErrHelp) {
		usage(out)
		return nil
	}
	if err != nil {
		return err
	}

	dsn := os.Getenv("LINKTHECA_DB_DSN")
	if dsn == "" {
		return errors.New("LINKTHECA_DB_DSN is not set")
	}

	pool, err := db.NewPool(ctx, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()

	switch opts.mode {
	case modeListTopics:
		topics, err := listTopics(ctx, pool)
		if err != nil {
			return err
		}
		renderTopics(out, topics)
		return nil

	case modeTopic:
		return rankForTopic(ctx, pool, opts, out)

	case modeQuery:
		models := llama.New(modelsURL(), modelsTimeout())
		var judge radar.Judge
		if opts.judge {
			judge = radar.NewLlamaJudge(models)
		}
		return rankForText(ctx, pool, radar.NewLlamaEmbedder(models), judge, opts, out)
	}

	return fmt.Errorf("unknown mode %q", opts.mode)
}

func rankForTopic(ctx context.Context, pool *pgxpool.Pool, opts *options, out io.Writer) error {
	topic, err := loadTopic(ctx, pool, opts.topicID)
	if err != nil {
		return err
	}

	rows, err := topFindingsByTopic(ctx, pool, opts.topicID, opts.limit, opts.subscribedOnly)
	if err != nil {
		return err
	}

	scope := "all findings"
	if opts.subscribedOnly {
		scope = "findings from subscribed feeds"
	}
	fmt.Fprintf(out, "topic %d %q (owner %s) vs %s, shows what the judge is %s sure of\n\n",
		topic.ID, topic.Name, topic.OwnerEmail, scope, percent(&topic.Line))

	return renderFindings(out, rows, nil)
}

// rankForText ranks findings for a text as a new topic would. judge may be nil.
func rankForText(
	ctx context.Context, pool *pgxpool.Pool, embedder radar.Embedder, judge radar.Judge, opts *options, out io.Writer,
) error {
	vec, err := embedder.Embed(ctx, radar.TopicText(opts.query))
	if err != nil {
		return fmt.Errorf("embed the text: %w", err)
	}

	probe, offset := radar.LearnVector(vec, nil)
	rows, err := topFindingsByVector(ctx, pool, probe, offset, opts.limit)
	if err != nil {
		return err
	}

	fmt.Fprintf(out, "text %q\n\n", opts.query)
	if judge == nil {
		return renderFindings(out, rows, nil)
	}

	store := radar.NewStore(pool)
	return renderFindings(out, rows, func(r *scoredFinding) error {
		if r.Score < radar.ReadCutoff {
			return nil
		}

		f, err := store.GetFindingForEmbed(ctx, r.ID)
		if err != nil {
			return fmt.Errorf("get finding %d: %w", r.ID, err)
		}
		margin, err := judge.Margin(ctx, radar.Reading{About: opts.query, Article: f.Article})
		if err != nil {
			return fmt.Errorf("ask the judge about finding %d: %w", r.ID, err)
		}
		r.Margin = &margin

		return nil
	})
}

// renderFindings prints rows, each after fill has added to it. fill may be nil.
func renderFindings(out io.Writer, rows []scoredFinding, fill func(*scoredFinding) error) error {
	if len(rows) == 0 {
		fmt.Fprintln(out, "no findings with a vector — is a worker running?")
		return nil
	}

	t := table{w: out}
	for _, r := range rows {
		if fill != nil {
			if err := fill(&r); err != nil {
				return err
			}
		}
		t.print(r)
	}

	return nil
}

func modelsURL() string {
	if url := os.Getenv("LINKTHECA_RADAR_MODELS_URL"); url != "" {
		return url
	}

	return "http://localhost:8081"
}

func modelsTimeout() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("LINKTHECA_RADAR_MODELS_TIMEOUT")); err == nil {
		return d
	}

	return 3 * time.Minute
}
