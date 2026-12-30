package radar

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ismd/linktheca/internal/core/content"
)

// maxTopicFeedback caps the marks one request may carry.
const maxTopicFeedback = 200

// How long a topic and its exception may be, in characters. Names of things are
// short: "Go", "F1".
const (
	minTopicRunes  = 2
	maxTopicRunes  = 2000
	maxExceptRunes = 500
)

const maxDerivedNameRunes = 60

// nameClauseBreak ends the first clause of a description: sentence-final
// punctuation followed by a space (so "Node.js" and "v1.2" survive), a colon
// or semicolon followed by a space (so "https://" survives), or a spaced dash.
var nameClauseBreak = regexp.MustCompile(`[.!?:;](\s|$)|\s[—–-]\s`)

// deriveTopicName builds a display label from the start of a description: the
// first line, up to its first clause break, cut at a word boundary when it is
// still longer than maxDerivedNameRunes. The caller validates the description,
// so it is never blank here.
func deriveTopicName(description string) string {
	name, _, _ := strings.Cut(strings.TrimSpace(description), "\n")

	if loc := nameClauseBreak.FindStringIndex(name); loc != nil && loc[0] > 0 {
		name = name[:loc[0]]
	}
	name = strings.TrimSpace(name)

	runes := []rune(name)
	if len(runes) <= maxDerivedNameRunes {
		return name
	}

	cut := string(runes[:maxDerivedNameRunes])
	if i := strings.LastIndex(cut, " "); i > 0 {
		cut = cut[:i]
	}
	return strings.TrimRight(cut, " ,-–") + "…"
}

// cleanDescription trims a topic's description and checks its length.
func cleanDescription(desc string) (string, error) {
	desc = strings.TrimSpace(desc)
	if n := utf8.RuneCountInString(desc); n < minTopicRunes || n > maxTopicRunes {
		return "", fmt.Errorf("%w: description must be %d..%d characters", ErrInvalidInput, minTopicRunes, maxTopicRunes)
	}

	return desc, nil
}

// cleanExcept trims what a topic leaves out and checks its length. It returns
// an empty text for one that leaves out nothing, and nil when nothing was sent.
func cleanExcept(except *string) (*string, error) {
	if except == nil {
		return nil, nil
	}

	text := strings.TrimSpace(*except)
	if n := utf8.RuneCountInString(text); n != 0 && (n < minTopicRunes || n > maxExceptRunes) {
		return nil, fmt.Errorf("%w: except must be %d..%d characters", ErrInvalidInput, minTopicRunes, maxExceptRunes)
	}

	return &text, nil
}

type StoreAPI interface {
	CreateTopic(ctx context.Context, p CreateTopicParams) (*Topic, error)
	AddFeed(ctx context.Context, p AddFeedParams) (*Feed, error)
	Subscribe(ctx context.Context, userID, feedID int64) (*Subscription, error)

	// Read-API extensions:
	ListTopicsWithStats(ctx context.Context, userID int64) ([]TopicWithStats, error)
	GetTopicWithStats(ctx context.Context, userID, topicID int64) (*TopicWithStats, error)
	UpdateTopic(ctx context.Context, userID, topicID int64, p UpdateTopicParams) (*Topic, error)
	DeleteTopic(ctx context.Context, userID, topicID int64) error
	ListMatches(ctx context.Context, userID int64, judge int16, p ListMatchesParams) ([]MatchView, int, error)
	GetMatch(ctx context.Context, userID int64, judge int16, matchID int64) (*MatchView, error)
	GetFinding(ctx context.Context, userID, findingID int64) (*MatchFinding, error)
	UpdateMatchState(ctx context.Context, userID, matchID int64, state string) error
	LastSweepAt(ctx context.Context, userID int64) (*time.Time, error)
	ListFeeds(ctx context.Context, userID int64, p ListFeedsParams) ([]FeedListItem, int, error)
	GetGlobalFeedByURL(ctx context.Context, url string) (*Feed, error)
	CountUserFeeds(ctx context.Context, userID int64) (int, error)
	Unsubscribe(ctx context.Context, userID, feedID int64) error
	UpdateFeed(ctx context.Context, feedID int64, owner *int64, p UpdateFeedParams) (*Feed, error)
	DeleteFeed(ctx context.Context, feedID int64, owner *int64) error
	SeedSubscriptions(ctx context.Context, userID int64) (int, error)

	// Matching:
	SettleTopic(ctx context.Context, topicID int64, reach Reach, learn func(Evidence) TopicModel) (changed bool, err error)
	RecheckTopics(ctx context.Context, userID int64) ([]int64, error)
	CountUnread(ctx context.Context, topicID int64, reach Reach) (int, error)
	CountFindingsWithoutEmbedding(ctx context.Context, userID int64, since time.Time) (int, error)
	AskQuestion(ctx context.Context, about string) (*Question, error)
	DraftRows(ctx context.Context, d Draft, vec []float32, offset float32, reach Reach, limit int) ([]DraftRow, int, error)
	ListMargins(ctx context.Context, questionID int64, judge int16, findingIDs []int64) (map[int64]float32, error)

	// The user's marks:
	SetTopicFeedback(ctx context.Context, userID, topicID, findingID int64, verdict string) error
	DeleteTopicFeedback(ctx context.Context, userID, topicID, findingID int64) error
	ListTopicFeedback(ctx context.Context, userID, topicID int64) ([]TopicFeedbackView, error)
}

// Queue asks the workers for what needs a model. The site never waits for one:
// it says what is to be read and shows what has been read so far.
type Queue interface {
	// CheckTopic has the stored articles read for a topic.
	CheckTopic(ctx context.Context, topicID int64) error
	// CheckDraft has the articles closest to a draft read.
	CheckDraft(ctx context.Context, d Draft) error
}

// defaultMaxUserFeeds caps personal feeds per account. An open write endpoint
// with no ceiling is a DoS vector for the crawler and for the models.
const defaultMaxUserFeeds = 20

// defaultFresh is how long articles are fresh (see Reach).
const defaultFresh = 14 * 24 * time.Hour

type Service struct {
	store        StoreAPI
	queue        Queue
	judge        int16
	fresh        time.Duration
	maxUserFeeds int
}

// ServiceOption tunes optional Service behaviour.
type ServiceOption func(*Service)

// WithJudge tells the service whose answers count: the judge the workers use.
func WithJudge(j Judge) ServiceOption {
	return func(s *Service) { s.judge = j.Version() }
}

// WithFresh sets how long articles are fresh (see Reach). The workers have to
// use the same.
func WithFresh(d time.Duration) ServiceOption {
	return func(s *Service) {
		if d > 0 {
			s.fresh = d
		}
	}
}

// WithMaxUserFeeds caps how many personal feeds one account may own. Values
// below 1 are ignored so a missing config cannot lock everyone out.
func WithMaxUserFeeds(n int) ServiceOption {
	return func(s *Service) {
		if n > 0 {
			s.maxUserFeeds = n
		}
	}
}

func NewService(store StoreAPI, queue Queue, opts ...ServiceOption) *Service {
	s := &Service{
		store:        store,
		queue:        queue,
		judge:        answersByJudge,
		fresh:        defaultFresh,
		maxUserFeeds: defaultMaxUserFeeds,
	}
	for _, opt := range opts {
		opt(s)
	}

	return s
}

func (s *Service) reach() Reach {
	return newReach(s.judge, s.fresh)
}

// settle applies what is already known to a topic whose words or marks
// changed, so the next request shows it, and has the rest read.
func (s *Service) settle(ctx context.Context, topicID int64) error {
	if _, err := s.store.SettleTopic(ctx, topicID, s.reach(), Learn); err != nil {
		return err
	}

	s.wake(ctx, topicID)
	return nil
}

// wake queues a check of a topic. Should that fail, the next sweep finds the
// topic by itself, so the request does not fail with it.
func (s *Service) wake(ctx context.Context, topicID int64) {
	if err := s.queue.CheckTopic(ctx, topicID); err != nil {
		slog.ErrorContext(ctx, "radar: queue topic check", "topic_id", topicID, "err", err)
	}
}

// recheck has all topics of a user read the articles of a feed they just
// subscribed to.
func (s *Service) recheck(ctx context.Context, userID int64) {
	ids, err := s.store.RecheckTopics(ctx, userID)
	if err != nil {
		slog.ErrorContext(ctx, "radar: recheck topics", "user_id", userID, "err", err)
		return
	}

	for _, id := range ids {
		s.wake(ctx, id)
	}
}

// validateFeedback checks marks sent by a client and drops repeats of a
// finding, keeping the last verdict given for it.
func validateFeedback(feedback []TopicFeedback) ([]TopicFeedback, error) {
	if len(feedback) > maxTopicFeedback {
		return nil, fmt.Errorf("%w: at most %d marks", ErrInvalidInput, maxTopicFeedback)
	}

	last := make(map[int64]int, len(feedback))
	for i, f := range feedback {
		if f.FindingID <= 0 {
			return nil, fmt.Errorf("%w: finding_id must be positive", ErrInvalidInput)
		}
		if !validVerdict(f.Verdict) {
			return nil, fmt.Errorf("%w: verdict must be relevant|irrelevant", ErrInvalidInput)
		}
		last[f.FindingID] = i
	}

	out := make([]TopicFeedback, 0, len(last))
	for i, f := range feedback {
		if last[f.FindingID] == i {
			out = append(out, f)
		}
	}

	return out, nil
}

// MaxUserFeeds exposes the personal-feed quota so the UI can show "n / max".
func (s *Service) MaxUserFeeds() int { return s.maxUserFeeds }

// CreateTopic saves a topic and has the stored articles read for it. What the
// judge read while the topic was a draft counts at once. An empty name is
// derived from the start of the description.
func (s *Service) CreateTopic(ctx context.Context, userID int64, req CreateTopicRequest) (*Topic, error) {
	name := strings.TrimSpace(req.Name)
	if len(name) > 200 {
		return nil, fmt.Errorf("%w: name must be at most 200 chars", ErrInvalidInput)
	}

	desc, err := cleanDescription(req.Description)
	if err != nil {
		return nil, err
	}
	if name == "" {
		name = deriveTopicName(desc)
	}

	except, err := cleanExcept(req.Except)
	if err != nil {
		return nil, err
	}
	if except != nil && *except == "" {
		except = nil
	}

	feedback, err := validateFeedback(req.Feedback)
	if err != nil {
		return nil, err
	}

	topic, err := s.store.CreateTopic(ctx, CreateTopicParams{
		UserID: userID, Name: name, Description: desc, Except: except, Feedback: feedback,
	})
	if err != nil {
		return nil, err
	}

	if err := s.settle(ctx, topic.ID); err != nil {
		return nil, err
	}

	return topic, nil
}

const (
	defaultFetchIntervalSeconds = 3600
	minFetchIntervalSeconds     = 300
	maxFetchIntervalSeconds     = 86400
)

// validateAddFeed normalises and checks the shared part of both add paths.
func validateAddFeed(req AddFeedRequest) (url, kind string, interval int, err error) {
	url = strings.TrimSpace(req.URL)

	if url == "" || len(url) > 2000 {
		return "", "", 0, fmt.Errorf("%w: url must be 1..2000 chars", ErrInvalidInput)
	}

	if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
		return "", "", 0, fmt.Errorf("%w: url must be http(s)", ErrInvalidInput)
	}

	kind = "rss"
	if req.Kind != nil {
		kind = *req.Kind
		if kind != "rss" && kind != "atom" {
			return "", "", 0, fmt.Errorf("%w: kind must be rss|atom", ErrInvalidInput)
		}
	}

	interval = defaultFetchIntervalSeconds
	if req.FetchIntervalSeconds != nil {
		interval = *req.FetchIntervalSeconds
		if err := validateFetchInterval(interval); err != nil {
			return "", "", 0, err
		}
	}

	return url, kind, interval, nil
}

// AddGlobalFeed creates a catalog feed everyone may subscribe to. Admin scope;
// the /admin/radar route enforces it. Existing users are not auto-subscribed.
func (s *Service) AddGlobalFeed(ctx context.Context, req AddFeedRequest) (*Feed, error) {
	url, kind, interval, err := validateAddFeed(req)
	if err != nil {
		return nil, err
	}

	return s.store.AddFeed(ctx, AddFeedParams{
		URL: url, Kind: kind, FetchIntervalSeconds: interval,
	})
}

// AddUserFeed creates a personal feed for the caller and subscribes them to it.
// If the URL is already in the shared catalog no row is created: the caller is
// simply subscribed to the catalog feed, so a popular feed is not duplicated
// once per account.
func (s *Service) AddUserFeed(ctx context.Context, userID int64, req AddFeedRequest) (*AddFeedResult, error) {
	url, kind, interval, err := validateAddFeed(req)
	if err != nil {
		return nil, err
	}

	switch existing, err := s.store.GetGlobalFeedByURL(ctx, url); {
	case err == nil:
		if _, err := s.Subscribe(ctx, userID, SubscribeRequest{FeedID: existing.ID}); err != nil {
			return nil, err
		}

		return &AddFeedResult{Feed: existing, Created: false}, nil
	case !errors.Is(err, ErrNotFound):
		return nil, err
	}

	// Best-effort ceiling: two concurrent adds can land one feed over the
	// limit. A transaction here would buy nothing worth its cost.
	n, err := s.store.CountUserFeeds(ctx, userID)
	if err != nil {
		return nil, err
	}

	if n >= s.maxUserFeeds {
		return nil, fmt.Errorf("%w: at most %d personal feeds", ErrQuotaExceeded, s.maxUserFeeds)
	}

	feed, err := s.store.AddFeed(ctx, AddFeedParams{
		URL: url, Kind: kind, FetchIntervalSeconds: interval, OwnerUserID: &userID,
	})
	if err != nil {
		return nil, err
	}

	if _, err := s.store.Subscribe(ctx, userID, feed.ID); err != nil {
		return nil, err
	}

	return &AddFeedResult{Feed: feed, Created: true}, nil
}

// Subscribe adds a feed to the ones a user follows and has their topics read
// what is already stored from it.
func (s *Service) Subscribe(ctx context.Context, userID int64, req SubscribeRequest) (*Subscription, error) {
	if req.FeedID <= 0 {
		return nil, fmt.Errorf("%w: feed_id must be positive", ErrInvalidInput)
	}

	sub, err := s.store.Subscribe(ctx, userID, req.FeedID)
	if err != nil {
		return nil, err
	}

	s.recheck(ctx, userID)
	return sub, nil
}

// ListTopics returns all topics of a user with aggregate match stats.
func (s *Service) ListTopics(ctx context.Context, userID int64) ([]TopicWithStats, error) {
	return s.store.ListTopicsWithStats(ctx, userID)
}

// GetTopic returns a single topic with aggregate match stats and, while the
// stored articles are still being read for it, how many are left.
func (s *Service) GetTopic(ctx context.Context, userID, topicID int64) (*TopicWithStats, error) {
	topic, err := s.store.GetTopicWithStats(ctx, userID, topicID)
	if err != nil || !topic.Checking {
		return topic, err
	}

	left, err := s.store.CountUnread(ctx, topicID, s.reach())
	if err != nil {
		return nil, err
	}

	topic.LeftToCheck = &left
	return topic, nil
}

// DeleteTopic removes a topic and CASCADEs its matches.
func (s *Service) DeleteTopic(ctx context.Context, userID, topicID int64) error {
	return s.store.DeleteTopic(ctx, userID, topicID)
}

// UpdateTopic applies a partial patch and brings the topic in line with it.
// A topic described in other words has the stored articles read again.
func (s *Service) UpdateTopic(ctx context.Context, userID, topicID int64, req UpdateTopicRequest) (*Topic, error) {
	p := UpdateTopicParams{IsActive: req.IsActive}
	if req.Name == nil && req.Description == nil && req.Except == nil && req.IsActive == nil && req.Feedback == nil {
		return nil, fmt.Errorf("%w: no fields to update", ErrInvalidInput)
	}

	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if name == "" || len(name) > 200 {
			return nil, fmt.Errorf("%w: name must be 1..200 chars", ErrInvalidInput)
		}
		p.Name = &name
	}

	if req.Description != nil {
		desc, err := cleanDescription(*req.Description)
		if err != nil {
			return nil, err
		}
		p.Description = &desc
	}

	var err error
	if p.Except, err = cleanExcept(req.Except); err != nil {
		return nil, err
	}

	if req.Feedback != nil {
		feedback, err := validateFeedback(*req.Feedback)
		if err != nil {
			return nil, err
		}
		p.Feedback = &feedback
	}

	topic, err := s.store.UpdateTopic(ctx, userID, topicID, p)
	if err != nil {
		return nil, err
	}

	// A new name changes nothing about what the topic finds.
	if p.Description == nil && p.Except == nil && p.IsActive == nil && p.Feedback == nil {
		return topic, nil
	}

	if err := s.settle(ctx, topicID); err != nil {
		return nil, err
	}

	return topic, nil
}

// SetTopicFeedback records the user's verdict on a finding for one of their
// topics. It decides about that finding and moves the topic's line, so others
// near the line may come or go with it.
func (s *Service) SetTopicFeedback(ctx context.Context, userID, topicID, findingID int64, verdict string) error {
	if findingID <= 0 {
		return fmt.Errorf("%w: finding id must be positive", ErrInvalidInput)
	}
	if !validVerdict(verdict) {
		return fmt.Errorf("%w: verdict must be relevant|irrelevant", ErrInvalidInput)
	}

	if err := s.store.SetTopicFeedback(ctx, userID, topicID, findingID, verdict); err != nil {
		return err
	}

	return s.settle(ctx, topicID)
}

// DeleteTopicFeedback takes back the user's verdict on a finding for one of
// their topics.
func (s *Service) DeleteTopicFeedback(ctx context.Context, userID, topicID, findingID int64) error {
	if err := s.store.DeleteTopicFeedback(ctx, userID, topicID, findingID); err != nil {
		return err
	}

	return s.settle(ctx, topicID)
}

// ListTopicFeedback returns the marks on one of the user's topics.
func (s *Service) ListTopicFeedback(ctx context.Context, userID, topicID int64) ([]TopicFeedbackView, error) {
	if _, err := s.store.GetTopicWithStats(ctx, userID, topicID); err != nil {
		return nil, err
	}

	return s.store.ListTopicFeedback(ctx, userID, topicID)
}

// PreviewTopic shows the stored articles closest to a draft and what the judge
// says about them so far, and has the rest read. It answers at once: the
// client asks again until the preview is done. The judge starts once the draft
// has stayed the same for a moment, so it does not read for half a word.
func (s *Service) PreviewTopic(ctx context.Context, userID int64, req PreviewTopicRequest) (*TopicPreview, error) {
	desc, err := cleanDescription(req.Description)
	if err != nil {
		return nil, err
	}
	except, err := cleanExcept(req.Except)
	if err != nil {
		return nil, err
	}
	feedback, err := validateFeedback(req.Feedback)
	if err != nil {
		return nil, err
	}

	question, err := s.store.AskQuestion(ctx, desc)
	if err != nil {
		return nil, err
	}
	draft := Draft{UserID: userID, QuestionID: question.ID, More: req.More}
	settled := question.Settled
	if except != nil && *except != "" {
		q, err := s.store.AskQuestion(ctx, *except)
		if err != nil {
			return nil, err
		}
		draft.ExceptID = q.ID
		settled = settled && q.Settled
	}

	preview := &TopicPreview{Status: PreviewReading, Items: []PreviewRow{}}
	if question.Vec == nil {
		return preview, s.queue.CheckDraft(ctx, draft)
	}

	vec, offset := LearnVector(question.Vec, nil)
	rows, near, err := s.store.DraftRows(ctx, draft, vec, offset, s.reach(), previewLimit)
	if err != nil {
		return nil, err
	}
	ids, _ := splitFeedback(feedback)
	margins, err := s.store.ListMargins(ctx, question.ID, s.judge, ids)
	if err != nil {
		return nil, err
	}
	line := draftLine(feedback, margins, 0)

	verdicts := make(map[int64]string, len(feedback))
	for _, f := range feedback {
		verdicts[f.FindingID] = f.Verdict
	}

	preview.Status, preview.Close, preview.Line = PreviewDone, near, Confidence(line)
	for _, r := range draft.visible(rows) {
		row := PreviewRow{
			Standing:   r.standing(draft, line),
			Confidence: confidenceOf(r.Margin),
			Far:        r.far(),
			Finding:    r.Finding,
		}
		if row.Standing == StandingPending {
			preview.Status = PreviewChecking
		}
		row.Rejected = row.Standing == StandingNo
		if verdict, marked := verdicts[r.Finding.ID]; marked {
			row.Rejected = r.standing(draft, draftLine(feedback, margins, r.Finding.ID)) == StandingNo
			row.Standing = StandingNo
			if verdict == VerdictRelevant {
				row.Standing = StandingMatch
			}
		}
		preview.Items = append(preview.Items, row)
	}

	if preview.Status == PreviewChecking && settled {
		return preview, s.queue.CheckDraft(ctx, draft)
	}

	return preview, nil
}

// draftLine is where the marks given in the dialog put a draft's line, the mark
// on the finding except aside. margins are the judge's answers about the marked
// findings it has read.
func draftLine(feedback []TopicFeedback, margins map[int64]float32, except int64) float32 {
	marks := make([]Mark, 0, len(feedback))
	for _, f := range feedback {
		if m, ok := margins[f.FindingID]; ok && f.FindingID != except {
			marks = append(marks, Mark{Relevant: f.Verdict == VerdictRelevant, Margin: &m})
		}
	}

	return lineOf(marks)
}

// ListMatches returns paginated matches for a user, optionally filtered by
// topic and/or state, or what may belong to their topics when Standing asks for
// it. Clamps Limit to [1,100] (default 50) and Offset to >=0.
func (s *Service) ListMatches(ctx context.Context, p ListMatchesParams) (*MatchList, error) {
	if p.Limit <= 0 || p.Limit > 100 {
		if p.Limit > 100 {
			p.Limit = 100
		} else {
			p.Limit = 50
		}
	}
	if p.Offset < 0 {
		p.Offset = 0
	}

	if p.Standing == "" {
		p.Standing = StandingMatch
	}

	items, total, err := s.store.ListMatches(ctx, p.UserID, s.judge, p)
	if err != nil {
		return nil, err
	}
	return &MatchList{Items: items, Total: total}, nil
}

// SetMatchState updates a match's state. Valid states: "new", "seen".
func (s *Service) SetMatchState(ctx context.Context, userID, matchID int64, state string) error {
	if state != "new" && state != "seen" {
		return fmt.Errorf("%w: state must be new|seen", ErrInvalidInput)
	}
	return s.store.UpdateMatchState(ctx, userID, matchID, state)
}

// GetMatch returns a single denormalized match owned by the user.
// The article HTML is sanitized here: the frontend renders it as is.
func (s *Service) GetMatch(ctx context.Context, userID, matchID int64) (*MatchView, error) {
	mv, err := s.store.GetMatch(ctx, userID, s.judge, matchID)
	if err != nil {
		return nil, err
	}

	sanitizeFindingContent(&mv.Finding)
	return mv, nil
}

// GetFinding returns a finding from one of the user's subscribed feeds, with
// its article, so a topic preview row can be read before it becomes a match.
func (s *Service) GetFinding(ctx context.Context, userID, findingID int64) (*MatchFinding, error) {
	f, err := s.store.GetFinding(ctx, userID, findingID)
	if err != nil {
		return nil, err
	}

	sanitizeFindingContent(f)
	return f, nil
}

// sanitizeFindingContent cleans the stored article HTML, which the frontend
// renders as is, and drops it when nothing survives.
func sanitizeFindingContent(f *MatchFinding) {
	c := f.Content
	if c == nil || c.HTML == nil {
		return
	}

	clean := content.SanitizeHTML(*c.HTML)
	c.HTML = &clean
	if clean == "" {
		c.HTML = nil
	}
}

// LastSweep returns the latest fetch timestamp across the user's active
// subscribed feeds, or nil if there are no subscriptions.
func (s *Service) LastSweep(ctx context.Context, userID int64) (*time.Time, error) {
	return s.store.LastSweepAt(ctx, userID)
}

// Preparing returns how many articles from the user's feeds cannot be
// found yet, because the search model has not got to them.
func (s *Service) Preparing(ctx context.Context, userID int64) (int, error) {
	return s.store.CountFindingsWithoutEmbedding(ctx, userID, s.reach().Since)
}

// ListFeeds returns the instance feed catalog with the caller's subscription
// state on every row.
func (s *Service) ListFeeds(ctx context.Context, userID int64, p ListFeedsParams) (*FeedList, error) {
	if p.Limit <= 0 || p.Limit > 100 {
		if p.Limit > 100 {
			p.Limit = 100
		} else {
			p.Limit = 50
		}
	}

	if p.Offset < 0 {
		p.Offset = 0
	}

	if p.Scope == "" {
		p.Scope = FeedScopeVisible
	}

	items, total, err := s.store.ListFeeds(ctx, userID, p)
	if err != nil {
		return nil, err
	}

	return &FeedList{Items: items, Total: total}, nil
}

func (s *Service) Unsubscribe(ctx context.Context, userID, feedID int64) error {
	if feedID <= 0 {
		return fmt.Errorf("%w: feed_id must be positive", ErrInvalidInput)
	}

	return s.store.Unsubscribe(ctx, userID, feedID)
}

func validateFetchInterval(seconds int) error {
	if seconds < minFetchIntervalSeconds || seconds > maxFetchIntervalSeconds {
		return fmt.Errorf("%w: fetch_interval_seconds must be %d..%d",
			ErrInvalidInput, minFetchIntervalSeconds, maxFetchIntervalSeconds)
	}
	return nil
}

// updateFeed patches one feed inside a single ownership scope. Callers pick the
// scope by choosing UpdateUserFeed or UpdateGlobalFeed, so a handler cannot
// reach outside the namespace it is mounted on.
func (s *Service) updateFeed(ctx context.Context, owner *int64, feedID int64, req UpdateFeedRequest) (*Feed, error) {
	if feedID <= 0 {
		return nil, fmt.Errorf("%w: feed id must be positive", ErrInvalidInput)
	}
	if req.Title == nil && req.FetchIntervalSeconds == nil && req.IsActive == nil {
		return nil, fmt.Errorf("%w: no fields to update", ErrInvalidInput)
	}
	if req.FetchIntervalSeconds != nil {
		if err := validateFetchInterval(*req.FetchIntervalSeconds); err != nil {
			return nil, err
		}
	}
	if req.Title != nil {
		trimmed := strings.TrimSpace(*req.Title)
		if len(trimmed) > 500 {
			return nil, fmt.Errorf("%w: title must be at most 500 chars", ErrInvalidInput)
		}
		req.Title = &trimmed
	}

	return s.store.UpdateFeed(ctx, feedID, owner, UpdateFeedParams{
		Title:                req.Title,
		FetchIntervalSeconds: req.FetchIntervalSeconds,
		IsActive:             req.IsActive,
	})
}

// UpdateUserFeed patches one of the caller's own personal feeds.
func (s *Service) UpdateUserFeed(ctx context.Context, userID, feedID int64, req UpdateFeedRequest) (*Feed, error) {
	return s.updateFeed(ctx, &userID, feedID, req)
}

// UpdateGlobalFeed patches a catalog feed. Admin scope.
func (s *Service) UpdateGlobalFeed(ctx context.Context, feedID int64, req UpdateFeedRequest) (*Feed, error) {
	return s.updateFeed(ctx, nil, feedID, req)
}

func (s *Service) deleteFeed(ctx context.Context, owner *int64, feedID int64) error {
	if feedID <= 0 {
		return fmt.Errorf("%w: feed id must be positive", ErrInvalidInput)
	}

	return s.store.DeleteFeed(ctx, feedID, owner)
}

// DeleteUserFeed removes one of the caller's own personal feeds.
func (s *Service) DeleteUserFeed(ctx context.Context, userID, feedID int64) error {
	return s.deleteFeed(ctx, &userID, feedID)
}

// DeleteGlobalFeed removes a catalog feed for everyone. Admin scope.
func (s *Service) DeleteGlobalFeed(ctx context.Context, feedID int64) error {
	return s.deleteFeed(ctx, nil, feedID)
}

// SeedSubscriptions is called from the auth module's OnUserCreated hook.
func (s *Service) SeedSubscriptions(ctx context.Context, userID int64) error {
	_, err := s.store.SeedSubscriptions(ctx, userID)
	return err
}
