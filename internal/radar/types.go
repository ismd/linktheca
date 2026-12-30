// Package radar implements the news-monitoring module: topics, feeds,
// subscriptions, crawled findings, and the articles that belong to a topic.
// Vectors in pgvector pick the articles worth reading for a topic, a judge
// reads them and decides; see
// docs/superpowers/specs/2026-12-29-radar-judge-design.md.
package radar

import (
	"errors"
	"time"
)

var (
	ErrNotFound      = errors.New("not found")
	ErrDuplicate     = errors.New("duplicate")
	ErrFeedNotFound  = errors.New("feed not found")
	ErrInvalidInput  = errors.New("invalid input")
	ErrQuotaExceeded = errors.New("quota exceeded")
)

type Topic struct {
	ID          int64  `json:"id"`
	UserID      int64  `json:"user_id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// Except describes what the topic leaves out, nil when nothing.
	Except *string `json:"except"`
	// Strictness is the judge's margin from which an article belongs to the
	// topic: 0 to begin with, moved by the user's marks (see Learn).
	Strictness float32 `json:"strictness"`
	IsActive   bool    `json:"is_active"`
	// Checking is true while the stored articles are still being read for the
	// topic as it is described now.
	Checking  bool      `json:"checking"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Feed struct {
	ID                   int64      `json:"id"`
	URL                  string     `json:"url"`
	Kind                 string     `json:"kind"`
	Title                *string    `json:"title,omitempty"`
	FetchIntervalSeconds int        `json:"fetch_interval_seconds"`
	IsActive             bool       `json:"is_active"`
	LastFetchedAt        *time.Time `json:"last_fetched_at,omitempty"`
	LastError            *string    `json:"last_error,omitempty"`
	CreatedAt            time.Time  `json:"created_at"`
}

type Subscription struct {
	UserID    int64     `json:"user_id"`
	FeedID    int64     `json:"feed_id"`
	CreatedAt time.Time `json:"created_at"`
}

type Finding struct {
	ID           int64      `json:"id"`
	FeedID       int64      `json:"feed_id"`
	ContentID    *int64     `json:"content_id,omitempty"`
	ExternalID   *string    `json:"external_id,omitempty"`
	URL          string     `json:"url"`
	Title        *string    `json:"title,omitempty"`
	Summary      *string    `json:"summary,omitempty"`
	PublishedAt  *time.Time `json:"published_at,omitempty"`
	DiscoveredAt time.Time  `json:"discovered_at"`
	HasEmbedding bool       `json:"has_embedding"`
}

// Where an article stands with a topic.
const (
	StandingMatch  = "match"  // belongs to the topic
	StandingMaybe  = "maybe"  // just below the topic's line
	StandingHidden = "hidden" // was one of the above and is not any more
)

// DTOs ---------------------------------------------------------------------

// CreateTopicRequest is the payload for POST /radar/topics. Name is optional:
// when empty it is derived from the start of the description.
type CreateTopicRequest struct {
	Name        string  `json:"name,omitempty"`
	Description string  `json:"description"`
	Except      *string `json:"except,omitempty"`
	// Feedback holds the marks given in the topic preview before saving.
	Feedback []TopicFeedback `json:"feedback,omitempty"`
}

// TopicFeedback is the user's verdict on one finding for a topic:
// VerdictRelevant or VerdictIrrelevant.
type TopicFeedback struct {
	FindingID int64  `json:"finding_id"`
	Verdict   string `json:"verdict"`
}

// TopicFeedbackView is a mark with the finding it is on, for
// GET /radar/topics/{id}/feedback.
type TopicFeedbackView struct {
	Verdict   string       `json:"verdict"`
	CreatedAt time.Time    `json:"created_at"`
	Finding   MatchFinding `json:"finding"`
}

// SetTopicFeedbackRequest is the payload for
// PUT /radar/topics/{id}/feedback/{findingId}.
type SetTopicFeedbackRequest struct {
	Verdict string `json:"verdict"`
}

type AddFeedRequest struct {
	URL                  string  `json:"url"`
	Kind                 *string `json:"kind,omitempty"`
	FetchIntervalSeconds *int    `json:"fetch_interval_seconds,omitempty"`
}

// AddFeedResult reports whether a row was created or an existing catalog feed
// was reused, in which case the caller was only subscribed to it. The flag
// travels in the body because the API client does not surface status codes.
type AddFeedResult struct {
	Feed    *Feed `json:"feed"`
	Created bool  `json:"created"`
}

type SubscribeRequest struct {
	FeedID int64 `json:"feed_id"`
}

// Internal params ---------------------------------------------------------

type CreateTopicParams struct {
	UserID      int64
	Name        string
	Description string
	Except      *string
	Feedback    []TopicFeedback
}

type AddFeedParams struct {
	URL                  string
	Kind                 string
	FetchIntervalSeconds int
	OwnerUserID          *int64
}

type FindingUpsert struct {
	FeedID      int64
	ExternalID  *string
	URL         string
	Title       *string
	Summary     *string
	PublishedAt *time.Time
}

// --- Read-API types -------------------------------------------------------

// TopicStats holds aggregated match counts for a topic.
type TopicStats struct {
	NewCount    int        `json:"new_count"`
	TotalCount  int        `json:"total_count"`
	SourceCount int        `json:"source_count"`
	LastMatchAt *time.Time `json:"last_match_at"`
	// MaybeCount is how many articles stand just below the topic's line.
	MaybeCount int `json:"maybe_count"`
	// How many findings the user marked as about the topic and not.
	MarkedRelevant   int `json:"marked_relevant"`
	MarkedIrrelevant int `json:"marked_irrelevant"`
}

// TopicWithStats is a Topic enriched with aggregate match stats.
// Returned by GET /radar/topics and GET /radar/topics/{id}.
type TopicWithStats struct {
	Topic
	Stats TopicStats `json:"stats"`
	// LeftToCheck is how many stored articles are still to be read. Only a
	// single topic carries it, and only while it is Checking.
	LeftToCheck *int `json:"left_to_check,omitempty"`
}

// MatchFinding is the finding portion of a denormalized MatchView.
type MatchFinding struct {
	ID        int64   `json:"id"`
	FeedID    int64   `json:"feed_id"`
	FeedTitle *string `json:"feed_title"`
	URL       string  `json:"url"`
	Title     *string `json:"title"`
	// Summary is the feed's description of the item or, when the feed has
	// none, the excerpt of the downloaded page.
	Summary      *string    `json:"summary"`
	PublishedAt  *time.Time `json:"published_at"`
	DiscoveredAt time.Time  `json:"discovered_at"`
	// Content is the downloaded article. Only a single match carries it, and
	// only while the page is stored.
	Content *FindingContent `json:"content,omitempty"`
}

// FindingContent is the article a finding links to, as Radar downloaded it.
type FindingContent struct {
	HTML            *string `json:"html"`
	Text            *string `json:"text"`
	Byline          *string `json:"byline"`
	SiteName        *string `json:"site_name"`
	ReadingTimeSecs *int    `json:"reading_time_seconds"`
}

// MatchView is an article that belongs to a topic, or may belong to it, with
// the topic's name and the finding's metadata. Returned by GET /radar/matches.
type MatchView struct {
	ID        int64  `json:"id"`
	TopicID   int64  `json:"topic_id"`
	TopicName string `json:"topic_name"`
	Standing  string `json:"standing"`
	// Confidence is how sure the judge is that the article is about the
	// topic, from 0 to 1. Nil when it has not read the article.
	Confidence *float32  `json:"confidence"`
	State      string    `json:"state"`
	MatchedAt  time.Time `json:"matched_at"`
	// Verdict is the user's mark on the finding for this topic, if any.
	Verdict *string      `json:"verdict"`
	Finding MatchFinding `json:"finding"`
}

// ListMatchesParams holds query parameters for GET /radar/matches.
type ListMatchesParams struct {
	UserID   int64
	TopicID  *int64  // nil = any topic owned by UserID
	State    *string // nil = any state
	Standing string  // StandingMatch or StandingMaybe; "" = StandingMatch
	Limit    int
	Offset   int
}

// MatchList holds the paginated response for GET /radar/matches.
type MatchList struct {
	Items []MatchView `json:"items"`
	Total int         `json:"total"`
}

type FeedScope string

const (
	// FeedScopeVisible is what a user may see: the shared catalog plus their
	// own personal feeds.
	FeedScopeVisible FeedScope = "visible"
	// FeedScopeGlobal is the shared catalog alone, for the admin screen.
	FeedScopeGlobal FeedScope = "global"
)

// ListFeedsParams holds query parameters for the feed catalog.
type ListFeedsParams struct {
	Limit  int
	Offset int
	Scope  FeedScope
}

// FeedListItem is one catalog row: the feed plus per-user subscription state,
// how many findings it has produced, and whether the caller owns it.
type FeedListItem struct {
	Feed
	Subscribed   bool `json:"subscribed"`
	FindingCount int  `json:"finding_count"`
	IsOwn        bool `json:"is_own"`
}

// FeedList holds the paginated response for GET /radar/feeds.
type FeedList struct {
	Items []FeedListItem `json:"items"`
	Total int            `json:"total"`
}

// UpdateTopicRequest is the payload for PATCH /radar/topics/{id}.
// All fields are optional; only non-nil fields are updated.
type UpdateTopicRequest struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
	// Except replaces what the topic leaves out; an empty text removes it.
	Except   *string `json:"except,omitempty"`
	IsActive *bool   `json:"is_active,omitempty"`
	// Feedback, when present, replaces the topic's marks; an empty list
	// forgets them.
	Feedback *[]TopicFeedback `json:"feedback,omitempty"`
}

// UpdateTopicParams is the store-level analogue of UpdateTopicRequest.
type UpdateTopicParams struct {
	Name        *string
	Description *string
	Except      *string
	IsActive    *bool
	Feedback    *[]TopicFeedback
}

// PreviewTopicRequest is the payload for POST /radar/topics/preview: the topic
// as the user has described it so far.
type PreviewTopicRequest struct {
	Description string  `json:"description"`
	Except      *string `json:"except,omitempty"`
	// More asks for more than the first few articles to be read.
	More bool `json:"more,omitempty"`
	// Feedback holds the marks given so far. They move the draft's line the
	// way they would move the topic's.
	Feedback []TopicFeedback `json:"feedback,omitempty"`
}

// How far the preview of a draft has got.
const (
	PreviewReading  = "reading"  // the draft has no vector yet: no rows
	PreviewChecking = "checking" // rows are there, the judge is still reading
	PreviewDone     = "done"
)

// Where a preview row stands, besides StandingMatch and StandingMaybe.
const (
	StandingNo       = "no"
	StandingExcepted = "excepted" // about the topic, but also about its exception
	StandingPending  = "pending"  // the judge has not read it yet
)

// TopicPreview is the response for POST /radar/topics/preview: the stored
// articles closest to the draft, closest first. It answers at once with what
// is known; until Status is PreviewDone the client asks again.
type TopicPreview struct {
	Status string       `json:"status"`
	Items  []PreviewRow `json:"items"`
	// Close is how many stored articles are close enough to be read for this
	// topic once it is saved.
	Close int `json:"close"`
	// Line is the confidence from which an article is a match, 0 while Status
	// is PreviewReading.
	Line float32 `json:"line"`
}

// PreviewRow is one article in the preview of a draft.
type PreviewRow struct {
	Standing string `json:"standing"`
	// Confidence is how sure the judge is that the article is about the
	// topic, nil until it has read it.
	Confidence *float32 `json:"confidence"`
	// Far is true for an article that is among the closest there are but too
	// far from the topic for the judge to read it.
	Far bool `json:"far"`
	// Rejected is true for an article that would not match, whatever the
	// user's mark on this very article says. The dialog folds such rows away,
	// and a row must not fold under the hand that marks it.
	Rejected bool         `json:"rejected"`
	Finding  MatchFinding `json:"finding"`
}

// UpdateMatchRequest is the payload for PATCH /radar/matches/{id}.
type UpdateMatchRequest struct {
	State string `json:"state"`
}

// RadarStatus is the response for GET /radar/status.
type RadarStatus struct {
	LastSweepAt  *time.Time `json:"last_sweep_at"`
	MaxUserFeeds int        `json:"max_user_feeds"`
	// Preparing is how many articles from the user's feeds, as far back as
	// topics look, have no vector yet and so cannot be found: a few after a
	// crawl, thousands after an upgrade that changed the search model.
	Preparing int `json:"preparing"`
}

// UpdateFeedRequest is the payload for PATCH /radar/feeds/{id} and
// PATCH /admin/radar/feeds/{id}.
// All fields are optional; only non-nil fields are updated. An empty title
// clears the manual override and lets the crawler fill it in again.
type UpdateFeedRequest struct {
	Title                *string `json:"title,omitempty"`
	FetchIntervalSeconds *int    `json:"fetch_interval_seconds,omitempty"`
	IsActive             *bool   `json:"is_active,omitempty"`
}

// UpdateFeedParams is the store-level analogue of UpdateFeedRequest.
type UpdateFeedParams struct {
	Title                *string
	FetchIntervalSeconds *int
	IsActive             *bool
}
