package radar_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/ismd/linktheca/internal/radar"
	"github.com/stretchr/testify/require"
)

// --- mock store ---

type mockStore struct {
	topics         map[int64]*radar.Topic
	feeds          map[int64]*radar.Feed
	feedsByURL     map[string]*radar.Feed
	subs           map[string]*radar.Subscription
	nextTopicID    int64
	nextFeedID     int64
	createTopicErr error
	addFeedErr     error
	subscribeErr   error

	// Read-API recording / overrides:
	listTopicsResult  []radar.TopicWithStats
	listTopicsErr     error
	getTopicResult    *radar.TopicWithStats
	getTopicErr       error
	updateTopicResult *radar.Topic
	updateTopicErr    error
	updateTopicCalled bool
	updateTopicParams radar.UpdateTopicParams
	deleteTopicErr    error
	deleteTopicCalled bool
	listMatchesResult []radar.MatchView
	listMatchesTotal  int
	listMatchesErr    error
	listMatchesCalled bool
	listMatchesParams radar.ListMatchesParams
	updateMatchErr    error
	updateMatchCalled bool
	updateMatchState  string
	lastSweepResult   *time.Time
	lastSweepErr      error
	listFeedsUserID   int64
	listFeedsParams   radar.ListFeedsParams
	listFeedsResult   []radar.FeedListItem
	listFeedsTotal    int
	listFeedsErr      error
	getMatchResult    *radar.MatchView
	getMatchErr       error
	getMatchCalled    bool
	getFindingResult  *radar.MatchFinding
	getFindingErr     error
	getFindingUserID  int64
	getFindingID      int64

	// Matching.
	createTopicParams radar.CreateTopicParams
	settled           []int64
	settleReach       radar.Reach
	settleErr         error
	rechecked         []int64
	recheckErr        error
	unread            int
	preparing         int
	questions         map[string]*radar.Question
	draft             radar.Draft
	draftRows         []radar.DraftRow
	draftClose        int
	draftCalls        int
	margins           map[int64]float32
	matchJudge        int16

	// Marks: topic -> finding -> verdict. Only the findings in visible can be
	// marked.
	feedback          map[int64]map[int64]string
	visible           map[int64]bool
	listFeedbackItems []radar.TopicFeedbackView

	unsubscribeErr   error
	updateFeedCalled bool
	updateFeedParams radar.UpdateFeedParams
	updateFeedOwner  *int64
	updateFeedErr    error
	deleteFeedCalled bool
	deleteFeedOwner  *int64
	deleteFeedErr    error
	seedErr          error
	feedOwners       map[int64]*int64
}

func newMockStore() *mockStore {
	return &mockStore{
		topics:     make(map[int64]*radar.Topic),
		questions:  make(map[string]*radar.Question),
		feedback:   make(map[int64]map[int64]string),
		visible:    make(map[int64]bool),
		feeds:      make(map[int64]*radar.Feed),
		feedsByURL: make(map[string]*radar.Feed),
		feedOwners: make(map[int64]*int64),
		subs:       make(map[string]*radar.Subscription),
	}
}

func (m *mockStore) CreateTopic(_ context.Context, p radar.CreateTopicParams) (*radar.Topic, error) {
	if m.createTopicErr != nil {
		return nil, m.createTopicErr
	}
	m.createTopicParams = p
	m.nextTopicID++
	t := &radar.Topic{
		ID: m.nextTopicID, UserID: p.UserID, Name: p.Name,
		Description: p.Description, Except: p.Except,
		IsActive: true, Checking: true, CreatedAt: time.Now(), UpdatedAt: time.Now(),
	}
	m.topics[t.ID] = t
	return t, nil
}

func (m *mockStore) SettleTopic(_ context.Context, topicID int64, reach radar.Reach, _ func(radar.Evidence) radar.TopicModel) (bool, error) {
	m.settled = append(m.settled, topicID)
	m.settleReach = reach
	return true, m.settleErr
}

func (m *mockStore) RecheckTopics(_ context.Context, _ int64) ([]int64, error) {
	return m.rechecked, m.recheckErr
}

func (m *mockStore) CountUnread(_ context.Context, _ int64, _ radar.Reach) (int, error) {
	return m.unread, nil
}

func (m *mockStore) CountFindingsWithoutEmbedding(_ context.Context, _ int64, _ time.Time) (int, error) {
	return m.preparing, nil
}

func (m *mockStore) AskQuestion(_ context.Context, about string) (*radar.Question, error) {
	if q, ok := m.questions[about]; ok {
		return q, nil
	}
	q := &radar.Question{ID: int64(len(m.questions) + 1), About: about, Watched: true}
	m.questions[about] = q
	return q, nil
}

func (m *mockStore) DraftRows(
	_ context.Context, d radar.Draft, _ []float32, _ float32, _ radar.Reach, _ int,
) ([]radar.DraftRow, int, error) {
	m.draftCalls++
	m.draft = d
	return m.draftRows, m.draftClose, nil
}

func (m *mockStore) ListMargins(_ context.Context, _ int64, _ int16, ids []int64) (map[int64]float32, error) {
	out := map[int64]float32{}
	for _, id := range ids {
		if margin, ok := m.margins[id]; ok {
			out[id] = margin
		}
	}
	return out, nil
}

// fakeQueue remembers what it was asked to do.
type fakeQueue struct {
	topics []int64
	drafts []radar.Draft
	err    error
}

func (q *fakeQueue) CheckTopic(_ context.Context, id int64) error {
	q.topics = append(q.topics, id)
	return q.err
}

func (q *fakeQueue) CheckDraft(_ context.Context, d radar.Draft) error {
	q.drafts = append(q.drafts, d)
	return q.err
}

func (m *mockStore) SetTopicFeedback(_ context.Context, _, topicID, findingID int64, verdict string) error {
	if _, ok := m.topics[topicID]; !ok {
		return radar.ErrNotFound
	}
	if !m.visible[findingID] {
		return radar.ErrNotFound
	}
	if m.feedback[topicID] == nil {
		m.feedback[topicID] = map[int64]string{}
	}
	m.feedback[topicID][findingID] = verdict
	return nil
}

func (m *mockStore) DeleteTopicFeedback(_ context.Context, _, topicID, findingID int64) error {
	if _, ok := m.feedback[topicID][findingID]; !ok {
		return radar.ErrNotFound
	}
	delete(m.feedback[topicID], findingID)
	return nil
}

func (m *mockStore) ListTopicFeedback(_ context.Context, _, _ int64) ([]radar.TopicFeedbackView, error) {
	return m.listFeedbackItems, nil
}

func (m *mockStore) AddFeed(_ context.Context, p radar.AddFeedParams) (*radar.Feed, error) {
	if m.addFeedErr != nil {
		return nil, m.addFeedErr
	}
	key := feedKey(p.URL, p.OwnerUserID)
	if _, ok := m.feedsByURL[key]; ok {
		return nil, radar.ErrDuplicate
	}
	m.nextFeedID++
	f := &radar.Feed{
		ID: m.nextFeedID, URL: p.URL, Kind: p.Kind,
		FetchIntervalSeconds: p.FetchIntervalSeconds, IsActive: true,
		CreatedAt: time.Now(),
	}
	m.feeds[f.ID] = f
	m.feedsByURL[key] = f
	m.feedOwners[f.ID] = p.OwnerUserID
	return f, nil
}

func (m *mockStore) GetGlobalFeedByURL(_ context.Context, url string) (*radar.Feed, error) {
	if f, ok := m.feedsByURL[feedKey(url, nil)]; ok {
		return f, nil
	}

	return nil, radar.ErrNotFound
}

func (m *mockStore) CountUserFeeds(_ context.Context, userID int64) (int, error) {
	n := 0

	for _, owner := range m.feedOwners {
		if owner != nil && *owner == userID {
			n++
		}
	}

	return n, nil
}

// feedKey mirrors the partial unique indexes: one global row per URL, one
// personal row per (URL, owner).
func feedKey(url string, owner *int64) string {
	if owner == nil {
		return "global:" + url
	}
	return fmt.Sprintf("user:%d:%s", *owner, url)
}

func (m *mockStore) Subscribe(_ context.Context, userID, feedID int64) (*radar.Subscription, error) {
	if m.subscribeErr != nil {
		return nil, m.subscribeErr
	}
	if _, ok := m.feeds[feedID]; !ok {
		return nil, radar.ErrFeedNotFound
	}
	key := keyOf(userID, feedID)
	if existing, ok := m.subs[key]; ok {
		return existing, nil
	}
	sub := &radar.Subscription{UserID: userID, FeedID: feedID, CreatedAt: time.Now()}
	m.subs[key] = sub
	return sub, nil
}

func keyOf(u, f int64) string { return string(rune(u)) + ":" + string(rune(f)) }

func (m *mockStore) hasSubscription(userID, feedID int64) bool {
	_, ok := m.subs[keyOf(userID, feedID)]
	return ok
}

// Compile-time check.
var _ radar.StoreAPI = (*mockStore)(nil)

// --- tests ---

func TestService_CreateTopic(t *testing.T) {
	store, queue := newMockStore(), &fakeQueue{}
	svc := radar.NewService(store, queue, radar.WithJudge(radar.ScoreJudge{}), radar.WithFresh(48*time.Hour))

	topic, err := svc.CreateTopic(context.Background(), 7, radar.CreateTopicRequest{
		Name: " AI ", Description: " machine learning research ", Except: new(" tutorials "),
		Feedback: []radar.TopicFeedback{{FindingID: 3, Verdict: radar.VerdictRelevant}},
	})
	require.NoError(t, err)
	require.True(t, topic.Checking)
	require.Equal(t, radar.CreateTopicParams{
		UserID: 7, Name: "AI", Description: "machine learning research", Except: new("tutorials"),
		Feedback: []radar.TopicFeedback{{FindingID: 3, Verdict: radar.VerdictRelevant}},
	}, store.createTopicParams)

	require.Equal(t, []int64{topic.ID}, store.settled, "what is known already counts at once")
	require.Equal(t, radar.ScoreJudge{}.Version(), store.settleReach.Judge)
	require.WithinDuration(t, time.Now().Add(-48*time.Hour), store.settleReach.Fresh, time.Minute)
	require.WithinDuration(t, time.Now().Add(-90*24*time.Hour), store.settleReach.Since, time.Minute)
	require.Equal(t, []int64{topic.ID}, queue.topics, "the rest is read in the background")
}

func TestService_CreateTopic_emptyExceptIsNone(t *testing.T) {
	store := newMockStore()
	svc := radar.NewService(store, &fakeQueue{})

	_, err := svc.CreateTopic(context.Background(), 1, radar.CreateTopicRequest{Description: "Go", Except: new("  ")})
	require.NoError(t, err)
	require.Nil(t, store.createTopicParams.Except)
}

// A topic is saved all the same when the queue does not take it: a sweep finds
// it later.
func TestService_CreateTopic_queueDown(t *testing.T) {
	store := newMockStore()
	svc := radar.NewService(store, &fakeQueue{err: errors.New("boom")})

	_, err := svc.CreateTopic(context.Background(), 1, radar.CreateTopicRequest{Description: "Go"})
	require.NoError(t, err)
	require.Len(t, store.topics, 1)
}

func TestService_TopicTexts(t *testing.T) {
	long := func(n int) string { return strings.Repeat("я", n) }

	tests := []struct {
		name   string
		req    radar.CreateTopicRequest
		wantOK bool
	}{
		{name: "two letters are a topic", req: radar.CreateTopicRequest{Description: "Go"}, wantOK: true},
		{name: "one is not", req: radar.CreateTopicRequest{Description: " C "}},
		{name: "characters count, not bytes", req: radar.CreateTopicRequest{Description: long(2000)}, wantOK: true},
		{name: "too long", req: radar.CreateTopicRequest{Description: long(2001)}},
		{name: "except of two letters", req: radar.CreateTopicRequest{Description: "Go", Except: new("AI")}, wantOK: true},
		{name: "except of one", req: radar.CreateTopicRequest{Description: "Go", Except: new("x")}},
		{name: "except too long", req: radar.CreateTopicRequest{Description: "Go", Except: new(long(501))}},
		{name: "name too long", req: radar.CreateTopicRequest{Name: strings.Repeat("x", 201), Description: "Go"}},
		{name: "a mark without a finding", req: radar.CreateTopicRequest{Description: "Go",
			Feedback: []radar.TopicFeedback{{Verdict: radar.VerdictRelevant}}}},
		{name: "a mark without a verdict", req: radar.CreateTopicRequest{Description: "Go",
			Feedback: []radar.TopicFeedback{{FindingID: 1}}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			check := func(err error) {
				t.Helper()
				if tt.wantOK {
					require.NoError(t, err)
					return
				}
				require.ErrorIs(t, err, radar.ErrInvalidInput)
			}

			store := newMockStore()
			svc := radar.NewService(store, &fakeQueue{})
			_, err := svc.CreateTopic(context.Background(), 1, tt.req)
			check(err)

			patch := radar.UpdateTopicRequest{Description: &tt.req.Description, Except: tt.req.Except}
			if tt.req.Name != "" {
				patch.Name = &tt.req.Name
			}
			if tt.req.Feedback != nil {
				patch.Feedback = &tt.req.Feedback
			}
			_, err = svc.UpdateTopic(context.Background(), 1, 7, patch)
			check(err)
			require.Equal(t, tt.wantOK, store.updateTopicCalled)

			if tt.req.Name == "" {
				_, err = svc.PreviewTopic(context.Background(), 1, radar.PreviewTopicRequest{
					Description: tt.req.Description, Except: tt.req.Except, Feedback: tt.req.Feedback,
				})
				check(err)
			}
		})
	}
}

func TestService_CreateTopic_DerivesNameFromDescription(t *testing.T) {
	store := newMockStore()
	svc := radar.NewService(store, &fakeQueue{})

	topic, err := svc.CreateTopic(context.Background(), 1, radar.CreateTopicRequest{
		Description: "  Open-weight LLM releases: Llama, Qwen, Mistral  ",
	})
	require.NoError(t, err)
	require.Equal(t, "Open-weight LLM releases", topic.Name)
	require.Equal(t, "Open-weight LLM releases: Llama, Qwen, Mistral", topic.Description)
}

func TestService_CreateTopic_KeepsExplicitName(t *testing.T) {
	store := newMockStore()
	svc := radar.NewService(store, &fakeQueue{})

	topic, err := svc.CreateTopic(context.Background(), 1, radar.CreateTopicRequest{
		Name: "  LLMs ", Description: "Open-weight LLM releases",
	})
	require.NoError(t, err)
	require.Equal(t, "LLMs", topic.Name)
}

func TestService_AddGlobalFeed_Defaults(t *testing.T) {
	store := newMockStore()
	svc := radar.NewService(store, &fakeQueue{})

	feed, err := svc.AddGlobalFeed(context.Background(), radar.AddFeedRequest{
		URL: "https://example.com/feed.xml",
	})
	require.NoError(t, err)
	require.Equal(t, "rss", feed.Kind)
	require.Equal(t, 3600, feed.FetchIntervalSeconds)
}

func TestService_AddGlobalFeed_Validation(t *testing.T) {
	store := newMockStore()
	svc := radar.NewService(store, &fakeQueue{})

	_, err := svc.AddGlobalFeed(context.Background(), radar.AddFeedRequest{URL: ""})
	require.ErrorIs(t, err, radar.ErrInvalidInput)

	_, err = svc.AddGlobalFeed(context.Background(), radar.AddFeedRequest{URL: "not-a-url"})
	require.ErrorIs(t, err, radar.ErrInvalidInput)

	bad := "weird"
	_, err = svc.AddGlobalFeed(context.Background(), radar.AddFeedRequest{
		URL: "https://x.example/f", Kind: &bad,
	})
	require.ErrorIs(t, err, radar.ErrInvalidInput)

	tooFast := 60
	_, err = svc.AddGlobalFeed(context.Background(), radar.AddFeedRequest{
		URL: "https://x.example/f", FetchIntervalSeconds: &tooFast,
	})
	require.ErrorIs(t, err, radar.ErrInvalidInput)
}

func TestService_AddGlobalFeed_Duplicate(t *testing.T) {
	store := newMockStore()
	svc := radar.NewService(store, &fakeQueue{})

	_, err := svc.AddGlobalFeed(context.Background(), radar.AddFeedRequest{
		URL: "https://x.example/dup",
	})
	require.NoError(t, err)
	_, err = svc.AddGlobalFeed(context.Background(), radar.AddFeedRequest{
		URL: "https://x.example/dup",
	})
	require.ErrorIs(t, err, radar.ErrDuplicate)
}

func TestService_AddUserFeed_ReusesCatalogFeed(t *testing.T) {
	store := newMockStore()
	svc := radar.NewService(store, &fakeQueue{})
	ctx := context.Background()

	// A catalog feed already covers this URL.
	catalog, err := svc.AddGlobalFeed(ctx, radar.AddFeedRequest{URL: "https://shared.example/rss"})
	require.NoError(t, err)

	res, err := svc.AddUserFeed(ctx, 42, radar.AddFeedRequest{URL: "https://shared.example/rss"})
	require.NoError(t, err)
	require.False(t, res.Created, "no personal row is created for a catalog URL")
	require.Equal(t, catalog.ID, res.Feed.ID)
	require.True(t, store.hasSubscription(42, catalog.ID))
}

func TestService_AddUserFeed_CreatesAndSubscribes(t *testing.T) {
	store := newMockStore()
	svc := radar.NewService(store, &fakeQueue{})

	res, err := svc.AddUserFeed(context.Background(), 42,
		radar.AddFeedRequest{URL: "https://mine.example/rss"})
	require.NoError(t, err)
	require.True(t, res.Created)
	require.True(t, store.hasSubscription(42, res.Feed.ID))
}

func TestService_AddUserFeed_QuotaExceeded(t *testing.T) {
	store := newMockStore()
	svc := radar.NewService(store, &fakeQueue{},
		radar.WithMaxUserFeeds(1))
	ctx := context.Background()

	_, err := svc.AddUserFeed(ctx, 42, radar.AddFeedRequest{URL: "https://a.example/rss"})
	require.NoError(t, err)

	_, err = svc.AddUserFeed(ctx, 42, radar.AddFeedRequest{URL: "https://b.example/rss"})
	require.ErrorIs(t, err, radar.ErrQuotaExceeded)
}

func TestService_UserFeedWritesCarryOwner(t *testing.T) {
	store := newMockStore()
	svc := radar.NewService(store, &fakeQueue{})
	ctx := context.Background()

	title := "Renamed"
	_, err := svc.UpdateUserFeed(ctx, 42, 1, radar.UpdateFeedRequest{Title: &title})
	require.NoError(t, err)
	require.NotNil(t, store.updateFeedOwner)
	require.Equal(t, int64(42), *store.updateFeedOwner)

	_, err = svc.UpdateGlobalFeed(ctx, 1, radar.UpdateFeedRequest{Title: &title})
	require.NoError(t, err)
	require.Nil(t, store.updateFeedOwner, "the admin scope addresses catalog rows")
}

func TestService_Subscribe_Success(t *testing.T) {
	store := newMockStore()
	svc := radar.NewService(store, &fakeQueue{})

	feed, err := svc.AddGlobalFeed(context.Background(), radar.AddFeedRequest{
		URL: "https://x.example/sub",
	})
	require.NoError(t, err)

	sub, err := svc.Subscribe(context.Background(), 42, radar.SubscribeRequest{FeedID: feed.ID})
	require.NoError(t, err)
	require.Equal(t, int64(42), sub.UserID)
	require.Equal(t, feed.ID, sub.FeedID)
}

func TestService_Subscribe_Idempotent(t *testing.T) {
	store := newMockStore()
	svc := radar.NewService(store, &fakeQueue{})

	feed, _ := svc.AddGlobalFeed(context.Background(), radar.AddFeedRequest{URL: "https://x.example/i"})

	sub1, _ := svc.Subscribe(context.Background(), 1, radar.SubscribeRequest{FeedID: feed.ID})
	sub2, err := svc.Subscribe(context.Background(), 1, radar.SubscribeRequest{FeedID: feed.ID})
	require.NoError(t, err)
	require.Equal(t, sub1.CreatedAt, sub2.CreatedAt)
}

func TestService_Subscribe_FeedMissing(t *testing.T) {
	store := newMockStore()
	svc := radar.NewService(store, &fakeQueue{})

	_, err := svc.Subscribe(context.Background(), 1, radar.SubscribeRequest{FeedID: 999})
	require.ErrorIs(t, err, radar.ErrFeedNotFound)
}

func TestService_Subscribe_Validation(t *testing.T) {
	store := newMockStore()
	svc := radar.NewService(store, &fakeQueue{})

	_, err := svc.Subscribe(context.Background(), 1, radar.SubscribeRequest{FeedID: 0})
	require.ErrorIs(t, err, radar.ErrInvalidInput)
}

func (m *mockStore) ListTopicsWithStats(_ context.Context, _ int64) ([]radar.TopicWithStats, error) {
	return m.listTopicsResult, m.listTopicsErr
}

func (m *mockStore) GetTopicWithStats(_ context.Context, _, _ int64) (*radar.TopicWithStats, error) {
	if m.getTopicErr != nil {
		return nil, m.getTopicErr
	}
	if m.getTopicResult == nil {
		return nil, radar.ErrNotFound
	}
	return m.getTopicResult, nil
}

func (m *mockStore) UpdateTopic(_ context.Context, _, _ int64, p radar.UpdateTopicParams) (*radar.Topic, error) {
	m.updateTopicCalled = true
	m.updateTopicParams = p
	if m.updateTopicErr != nil {
		return nil, m.updateTopicErr
	}
	if m.updateTopicResult != nil {
		m.topics[m.updateTopicResult.ID] = m.updateTopicResult
		return m.updateTopicResult, nil
	}
	// Default: synthesize a Topic reflecting params.
	t := radar.Topic{ID: 1, Name: "default"}
	if p.Name != nil {
		t.Name = *p.Name
	}
	if p.Description != nil {
		t.Description = *p.Description
	}
	t.Except = p.Except
	if p.IsActive != nil {
		t.IsActive = *p.IsActive
	}
	m.topics[t.ID] = &t
	return &t, nil
}

func (m *mockStore) DeleteTopic(_ context.Context, _, _ int64) error {
	m.deleteTopicCalled = true
	return m.deleteTopicErr
}

func (m *mockStore) ListMatches(_ context.Context, _ int64, judge int16, p radar.ListMatchesParams) ([]radar.MatchView, int, error) {
	m.matchJudge = judge
	m.listMatchesCalled = true
	m.listMatchesParams = p
	return m.listMatchesResult, m.listMatchesTotal, m.listMatchesErr
}

func (m *mockStore) GetMatch(_ context.Context, _ int64, judge int16, _ int64) (*radar.MatchView, error) {
	m.matchJudge = judge
	m.getMatchCalled = true
	return m.getMatchResult, m.getMatchErr
}

func (m *mockStore) GetFinding(_ context.Context, userID, findingID int64) (*radar.MatchFinding, error) {
	m.getFindingUserID = userID
	m.getFindingID = findingID
	return m.getFindingResult, m.getFindingErr
}

func (m *mockStore) UpdateMatchState(_ context.Context, _, _ int64, state string) error {
	m.updateMatchCalled = true
	m.updateMatchState = state
	return m.updateMatchErr
}

func (m *mockStore) LastSweepAt(_ context.Context, _ int64) (*time.Time, error) {
	return m.lastSweepResult, m.lastSweepErr
}

func (m *mockStore) ListFeeds(_ context.Context, userID int64, p radar.ListFeedsParams) ([]radar.FeedListItem, int, error) {
	m.listFeedsUserID = userID
	m.listFeedsParams = p
	return m.listFeedsResult, m.listFeedsTotal, m.listFeedsErr
}

func TestService_ListTopics_passesThrough(t *testing.T) {
	store := newMockStore()
	store.listTopicsResult = []radar.TopicWithStats{
		{Topic: radar.Topic{ID: 1, Name: "A"}},
		{Topic: radar.Topic{ID: 2, Name: "B"}},
	}
	svc := radar.NewService(store, &fakeQueue{})

	got, err := svc.ListTopics(context.Background(), 42)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, int64(1), got[0].ID)
}

func TestService_GetTopic_notFound(t *testing.T) {
	store := newMockStore()
	store.getTopicErr = radar.ErrNotFound
	svc := radar.NewService(store, &fakeQueue{})

	_, err := svc.GetTopic(context.Background(), 1, 999)
	require.ErrorIs(t, err, radar.ErrNotFound)
}

func TestService_DeleteTopic_passesThrough(t *testing.T) {
	store := newMockStore()
	svc := radar.NewService(store, &fakeQueue{})

	require.NoError(t, svc.DeleteTopic(context.Background(), 1, 7))
	require.True(t, store.deleteTopicCalled)

	store.deleteTopicErr = radar.ErrNotFound
	store.deleteTopicCalled = false
	require.ErrorIs(t, svc.DeleteTopic(context.Background(), 1, 7), radar.ErrNotFound)
	require.True(t, store.deleteTopicCalled)
}

func TestService_UpdateTopic_noFields(t *testing.T) {
	store := newMockStore()
	svc := radar.NewService(store, &fakeQueue{})

	_, err := svc.UpdateTopic(context.Background(), 1, 7, radar.UpdateTopicRequest{})
	require.ErrorIs(t, err, radar.ErrInvalidInput)
	require.False(t, store.updateTopicCalled)
}

func TestService_UpdateTopic(t *testing.T) {
	tests := []struct {
		name string
		req  radar.UpdateTopicRequest
		want radar.UpdateTopicParams
		// settles is whether the topic has to be looked at again.
		settles bool
	}{
		{
			name: "a new name finds nothing new",
			req:  radar.UpdateTopicRequest{Name: new(" new name ")},
			want: radar.UpdateTopicParams{Name: new("new name")},
		},
		{
			name:    "other words",
			req:     radar.UpdateTopicRequest{Description: new(" Go ")},
			want:    radar.UpdateTopicParams{Description: new("Go")},
			settles: true,
		},
		{
			name:    "an exception taken away",
			req:     radar.UpdateTopicRequest{Except: new(" ")},
			want:    radar.UpdateTopicParams{Except: new("")},
			settles: true,
		},
		{
			name:    "a topic that goes on",
			req:     radar.UpdateTopicRequest{IsActive: new(true)},
			want:    radar.UpdateTopicParams{IsActive: new(true)},
			settles: true,
		},
		{
			name:    "marks taken back",
			req:     radar.UpdateTopicRequest{Feedback: &[]radar.TopicFeedback{}},
			want:    radar.UpdateTopicParams{Feedback: &[]radar.TopicFeedback{}},
			settles: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, queue := newMockStore(), &fakeQueue{}
			store.updateTopicResult = &radar.Topic{ID: 7}
			svc := radar.NewService(store, queue)

			_, err := svc.UpdateTopic(context.Background(), 1, 7, tt.req)
			require.NoError(t, err)
			require.Equal(t, tt.want, store.updateTopicParams)

			var want []int64
			if tt.settles {
				want = []int64{7}
			}
			require.Equal(t, want, store.settled)
			require.Equal(t, want, queue.topics)
		})
	}
}

func TestService_GetTopic_saysHowMuchIsLeft(t *testing.T) {
	store := newMockStore()
	store.unread = 12
	svc := radar.NewService(store, &fakeQueue{})

	store.getTopicResult = &radar.TopicWithStats{Topic: radar.Topic{ID: 7}}
	got, err := svc.GetTopic(context.Background(), 1, 7)
	require.NoError(t, err)
	require.Nil(t, got.LeftToCheck)

	store.getTopicResult = &radar.TopicWithStats{Topic: radar.Topic{ID: 7, Checking: true}}
	got, err = svc.GetTopic(context.Background(), 1, 7)
	require.NoError(t, err)
	require.Equal(t, 12, *got.LeftToCheck)
}

func TestService_TopicFeedback_settlesTheTopic(t *testing.T) {
	store, queue := newMockStore(), &fakeQueue{}
	store.topics[7] = &radar.Topic{ID: 7}
	store.visible[3] = true
	svc := radar.NewService(store, queue)
	ctx := context.Background()

	require.ErrorIs(t, svc.SetTopicFeedback(ctx, 1, 7, 3, "maybe"), radar.ErrInvalidInput)
	require.ErrorIs(t, svc.SetTopicFeedback(ctx, 1, 7, 0, radar.VerdictRelevant), radar.ErrInvalidInput)
	require.ErrorIs(t, svc.SetTopicFeedback(ctx, 1, 7, 99, radar.VerdictRelevant), radar.ErrNotFound)
	require.ErrorIs(t, svc.DeleteTopicFeedback(ctx, 1, 7, 3), radar.ErrNotFound)
	require.Empty(t, store.settled)

	require.NoError(t, svc.SetTopicFeedback(ctx, 1, 7, 3, radar.VerdictRelevant))
	require.Equal(t, "relevant", store.feedback[7][3])
	require.NoError(t, svc.DeleteTopicFeedback(ctx, 1, 7, 3))
	require.Empty(t, store.feedback[7])
	require.Equal(t, []int64{7, 7}, store.settled)
	require.Equal(t, []int64{7, 7}, queue.topics)
}

func TestService_ListTopicFeedback_checksTheTopic(t *testing.T) {
	store := newMockStore()
	store.listFeedbackItems = []radar.TopicFeedbackView{{Verdict: radar.VerdictRelevant}}
	svc := radar.NewService(store, &fakeQueue{})

	_, err := svc.ListTopicFeedback(context.Background(), 1, 7)
	require.ErrorIs(t, err, radar.ErrNotFound)

	store.getTopicResult = &radar.TopicWithStats{Topic: radar.Topic{ID: 7}}
	got, err := svc.ListTopicFeedback(context.Background(), 1, 7)
	require.NoError(t, err)
	require.Len(t, got, 1)
}

// A feed the user starts to follow may have articles for the topics they have.
func TestService_Subscribe_rechecksTopics(t *testing.T) {
	store, queue := newMockStore(), &fakeQueue{}
	store.rechecked = []int64{4, 5}
	svc := radar.NewService(store, queue)
	ctx := context.Background()

	feed, err := svc.AddGlobalFeed(ctx, radar.AddFeedRequest{URL: "https://x.example/f"})
	require.NoError(t, err)
	require.Empty(t, queue.topics)
	_, err = svc.Subscribe(ctx, 1, radar.SubscribeRequest{FeedID: feed.ID})
	require.NoError(t, err)
	require.Equal(t, []int64{4, 5}, queue.topics)

	_, err = svc.AddUserFeed(ctx, 1, radar.AddFeedRequest{URL: "https://x.example/f"})
	require.NoError(t, err)
	require.Equal(t, []int64{4, 5, 4, 5}, queue.topics, "a feed from the catalog comes with its articles")

	store.recheckErr = errors.New("boom")
	_, err = svc.Subscribe(ctx, 2, radar.SubscribeRequest{FeedID: feed.ID})
	require.NoError(t, err, "the subscription stands, the next sweep finds the topics")
}

func draftRow(id int64, score float32, margin, except *float32) radar.DraftRow {
	return radar.DraftRow{Score: score, Margin: margin, ExceptMargin: except, Finding: radar.MatchFinding{ID: id}}
}

func TestService_PreviewTopic_follows(t *testing.T) {
	store, queue := newMockStore(), &fakeQueue{}
	svc := radar.NewService(store, queue)
	ctx := context.Background()
	preview := func() *radar.TopicPreview {
		t.Helper()
		got, err := svc.PreviewTopic(ctx, 7, radar.PreviewTopicRequest{Description: " Go ", Except: new("AI")})
		require.NoError(t, err)
		return got
	}

	// The search model has not seen the draft yet.
	got := preview()
	require.Equal(t, &radar.TopicPreview{Status: radar.PreviewReading, Items: []radar.PreviewRow{}}, got)
	draft := radar.Draft{UserID: 7, QuestionID: 1, ExceptID: 2}
	require.Equal(t, []radar.Draft{draft}, queue.drafts)
	require.Zero(t, store.draftCalls)

	// It has, but the author may still be typing: rows without answers.
	store.questions["Go"].Vec = unitVec(1).Slice()
	store.draftRows = []radar.DraftRow{draftRow(1, 0.5, nil, nil), draftRow(2, 0.1, nil, nil)}
	store.draftClose = 1
	got = preview()
	require.Equal(t, radar.PreviewChecking, got.Status)
	require.Equal(t, 1, got.Close)
	require.Equal(t, []string{"pending", "no"}, rowStandings(got), "far articles are not read")
	require.Equal(t, draft, store.draft)
	require.Len(t, queue.drafts, 1, "the judge waits for the text to settle")

	store.questions["Go"].Settled = true
	preview()
	require.Len(t, queue.drafts, 1, "and for the exception")
	store.questions["AI"].Settled = true
	preview()
	require.Len(t, queue.drafts, 2)

	store.draftRows[0].Margin = new(float32(2))
	require.Equal(t, radar.PreviewChecking, preview().Status, "the exception is still to be asked")
	store.draftRows[0].ExceptMargin = new(float32(-2))
	got = preview()
	require.Equal(t, radar.PreviewDone, got.Status)
	require.Equal(t, []string{"match", "no"}, rowStandings(got))
	require.InDelta(t, 0.88, *got.Items[0].Confidence, 0.01)
	require.Nil(t, got.Items[1].Confidence)
	require.Len(t, queue.drafts, 3)
}

func TestService_PreviewTopic_more(t *testing.T) {
	store, queue := newMockStore(), &fakeQueue{}
	store.questions["Go"] = &radar.Question{ID: 1, Vec: unitVec(1).Slice(), Settled: true}
	for i := range 7 {
		store.draftRows = append(store.draftRows, draftRow(int64(i+1), 0.5, new(float32(2)), nil))
	}
	store.draftRows[6].Margin = nil
	store.draftRows = append(store.draftRows, draftRow(8, 0.1, nil, nil))
	store.draftClose = 7
	svc := radar.NewService(store, queue)

	got, err := svc.PreviewTopic(t.Context(), 1, radar.PreviewTopicRequest{Description: "Go"})
	require.NoError(t, err)
	require.Equal(t, []string{"match", "match", "match", "match", "match", "no"}, rowStandings(got))
	require.True(t, got.Items[5].Far, "what is too far costs nothing to show")
	require.Equal(t, radar.PreviewDone, got.Status)
	require.Equal(t, 7, got.Close)
	require.Empty(t, queue.drafts)

	got, err = svc.PreviewTopic(t.Context(), 1, radar.PreviewTopicRequest{Description: "Go", More: true})
	require.NoError(t, err)
	require.Len(t, got.Items, 8)
	require.Equal(t, radar.PreviewChecking, got.Status)
	require.Equal(t, []radar.Draft{{UserID: 1, QuestionID: 1, More: true}}, queue.drafts)
}

func rowStandings(p *radar.TopicPreview) []string {
	out := []string{}
	for _, r := range p.Items {
		out = append(out, r.Standing)
	}
	return out
}

func TestService_PreviewTopic_standings(t *testing.T) {
	yes, doubt, no := new(float32(0.4)), new(float32(-0.5)), new(float32(-3))
	rows := []radar.DraftRow{
		draftRow(1, 0.9, new(float32(5)), no),
		draftRow(2, 0.8, yes, no),
		draftRow(3, 0.7, doubt, no),
		draftRow(4, 0.6, no, nil), // the exception does not matter for a no
		draftRow(5, 0.5, yes, new(float32(0))),
	}

	tests := []struct {
		name     string
		marks    []radar.TopicFeedback
		want     []string
		rejected []int64
		line     float64
	}{
		{
			name:     "without marks",
			want:     []string{"match", "match", "maybe", "no", "excepted"},
			rejected: []int64{4},
			line:     0.5,
		},
		{
			name:  "✗ makes the draft stricter",
			marks: []radar.TopicFeedback{{FindingID: 2, Verdict: radar.VerdictIrrelevant}},
			want:  []string{"match", "no", "no", "no", "excepted"},
			// Not 2: without its mark it would match.
			rejected: []int64{3, 4},
			line:     0.69,
		},
		{
			name:     "✓ makes it more generous, and wins against the exception",
			marks:    []radar.TopicFeedback{{FindingID: 5, Verdict: radar.VerdictRelevant}},
			want:     []string{"match", "match", "match", "no", "match"},
			rejected: []int64{4},
			line:     0.365,
		},
		{
			name:     "a mark on an article nobody has read moves nothing",
			marks:    []radar.TopicFeedback{{FindingID: 77, Verdict: radar.VerdictIrrelevant}},
			want:     []string{"match", "match", "maybe", "no", "excepted"},
			rejected: []int64{4},
			line:     0.5,
		},
		{
			name:     "a no that is marked ✗ stays rejected",
			marks:    []radar.TopicFeedback{{FindingID: 4, Verdict: radar.VerdictIrrelevant}},
			want:     []string{"match", "match", "maybe", "no", "excepted"},
			rejected: []int64{4},
			line:     0.52,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := newMockStore()
			store.draftRows = rows
			store.questions["Go"] = &radar.Question{ID: 1, Vec: unitVec(1).Slice(), Settled: true}
			store.margins = map[int64]float32{2: *yes, 4: *no, 5: *yes}
			queue := &fakeQueue{}
			svc := radar.NewService(store, queue)

			got, err := svc.PreviewTopic(context.Background(), 1, radar.PreviewTopicRequest{
				Description: "Go", Except: new("AI"), Feedback: tt.marks,
			})
			require.NoError(t, err)
			require.Equal(t, radar.PreviewDone, got.Status)
			require.Equal(t, tt.want, rowStandings(got))
			var rejected []int64
			for _, r := range got.Items {
				if r.Rejected {
					rejected = append(rejected, r.Finding.ID)
				}
			}
			require.Equal(t, tt.rejected, rejected)
			require.InDelta(t, tt.line, got.Line, 0.01)
			require.Empty(t, queue.drafts, "there is nothing left to read")
		})
	}
}

func TestService_ListMatches_clampLimit(t *testing.T) {
	store := newMockStore()
	svc := radar.NewService(store, &fakeQueue{})

	_, err := svc.ListMatches(context.Background(), radar.ListMatchesParams{UserID: 1, Limit: 200})
	require.NoError(t, err)
	require.Equal(t, 100, store.listMatchesParams.Limit)
	require.Equal(t, radar.StandingMatch, store.listMatchesParams.Standing, "maybes have to be asked for")

	store.listMatchesCalled = false
	_, err = svc.ListMatches(context.Background(), radar.ListMatchesParams{UserID: 1, Limit: 0})
	require.NoError(t, err)
	require.Equal(t, 50, store.listMatchesParams.Limit)

	store.listMatchesCalled = false
	_, err = svc.ListMatches(context.Background(), radar.ListMatchesParams{UserID: 1, Limit: 25, Offset: -3})
	require.NoError(t, err)
	require.Equal(t, 25, store.listMatchesParams.Limit)
	require.Equal(t, 0, store.listMatchesParams.Offset)
}

func TestService_ListMatches_returnsResult(t *testing.T) {
	store := newMockStore()
	store.listMatchesResult = []radar.MatchView{{ID: 1}, {ID: 2}}
	store.listMatchesTotal = 2
	svc := radar.NewService(store, &fakeQueue{})

	got, err := svc.ListMatches(context.Background(), radar.ListMatchesParams{UserID: 1, Limit: 10})
	require.NoError(t, err)
	require.Len(t, got.Items, 2)
	require.Equal(t, 2, got.Total)
}

func TestService_GetMatch_passesThrough(t *testing.T) {
	store := newMockStore()
	want := &radar.MatchView{ID: 7, TopicID: 3, TopicName: "T"}
	store.getMatchResult = want
	svc := radar.NewService(store, &fakeQueue{})

	got, err := svc.GetMatch(context.Background(), 1, 7)
	require.NoError(t, err)
	require.Equal(t, want, got)
	require.True(t, store.getMatchCalled)
}

func TestService_GetMatch_sanitizesArticleHTML(t *testing.T) {
	store := newMockStore()
	html := `<p>Article</p><script>alert(1)</script><img src="https://x.example/a.png" onerror="alert(2)">`
	text := "Article"
	store.getMatchResult = &radar.MatchView{ID: 7, Finding: radar.MatchFinding{
		Content: &radar.FindingContent{HTML: &html, Text: &text},
	}}
	svc := radar.NewService(store, &fakeQueue{})

	got, err := svc.GetMatch(context.Background(), 1, 7)
	require.NoError(t, err)

	require.Equal(t, `<p>Article</p><img src="https://x.example/a.png">`, *got.Finding.Content.HTML)
	require.Equal(t, "Article", *got.Finding.Content.Text)
}

func TestService_GetMatch_dropsHTMLThatSanitizesToNothing(t *testing.T) {
	store := newMockStore()
	html := `<script>alert(1)</script>`
	store.getMatchResult = &radar.MatchView{ID: 7, Finding: radar.MatchFinding{
		Content: &radar.FindingContent{HTML: &html},
	}}
	svc := radar.NewService(store, &fakeQueue{})

	got, err := svc.GetMatch(context.Background(), 1, 7)
	require.NoError(t, err)
	require.Nil(t, got.Finding.Content.HTML)
}

func TestService_GetMatch_notFound(t *testing.T) {
	store := newMockStore()
	store.getMatchErr = radar.ErrNotFound
	svc := radar.NewService(store, &fakeQueue{})

	_, err := svc.GetMatch(context.Background(), 1, 7)
	require.True(t, errors.Is(err, radar.ErrNotFound))
}

func TestService_GetFinding_scopesToUser(t *testing.T) {
	store := newMockStore()
	want := &radar.MatchFinding{ID: 100, URL: "https://x.example/a"}
	store.getFindingResult = want
	svc := radar.NewService(store, &fakeQueue{})

	got, err := svc.GetFinding(context.Background(), 3, 100)
	require.NoError(t, err)
	require.Equal(t, want, got)
	require.Equal(t, int64(3), store.getFindingUserID)
	require.Equal(t, int64(100), store.getFindingID)
}

func TestService_GetFinding_sanitizesArticleHTML(t *testing.T) {
	store := newMockStore()
	html := `<p>Article</p><script>alert(1)</script>`
	store.getFindingResult = &radar.MatchFinding{
		Content: &radar.FindingContent{HTML: &html},
	}
	svc := radar.NewService(store, &fakeQueue{})

	got, err := svc.GetFinding(context.Background(), 1, 100)
	require.NoError(t, err)
	require.Equal(t, `<p>Article</p>`, *got.Content.HTML)
}

func TestService_GetFinding_notFound(t *testing.T) {
	store := newMockStore()
	store.getFindingErr = radar.ErrNotFound
	svc := radar.NewService(store, &fakeQueue{})

	_, err := svc.GetFinding(context.Background(), 1, 100)
	require.ErrorIs(t, err, radar.ErrNotFound)
}

func TestService_SetMatchState_validation(t *testing.T) {
	store := newMockStore()
	svc := radar.NewService(store, &fakeQueue{})

	err := svc.SetMatchState(context.Background(), 1, 9, "foo")
	require.ErrorIs(t, err, radar.ErrInvalidInput)
	require.False(t, store.updateMatchCalled)

	require.NoError(t, svc.SetMatchState(context.Background(), 1, 9, "new"))
	require.NoError(t, svc.SetMatchState(context.Background(), 1, 9, "seen"))
	require.True(t, store.updateMatchCalled)
}

func TestService_SetMatchState_propagatesNotFound(t *testing.T) {
	store := newMockStore()
	store.updateMatchErr = radar.ErrNotFound
	svc := radar.NewService(store, &fakeQueue{})

	err := svc.SetMatchState(context.Background(), 1, 9, "seen")
	require.ErrorIs(t, err, radar.ErrNotFound)
}

func TestService_LastSweep_passesThrough(t *testing.T) {
	store := newMockStore()
	when := time.Date(2026, 5, 14, 12, 0, 0, 0, time.UTC)
	store.lastSweepResult = &when
	svc := radar.NewService(store, &fakeQueue{})

	got, err := svc.LastSweep(context.Background(), 1)
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, when, *got)
}

func TestService_ListFeeds_clampsPagination(t *testing.T) {
	store := newMockStore()
	store.listFeedsResult = []radar.FeedListItem{{Feed: radar.Feed{ID: 1}}}
	store.listFeedsTotal = 1
	svc := radar.NewService(store, &fakeQueue{})

	got, err := svc.ListFeeds(context.Background(), 1, radar.ListFeedsParams{Limit: 0, Offset: -1})
	require.NoError(t, err)
	require.Len(t, got.Items, 1)
	require.Equal(t, 1, got.Total)
}

func (m *mockStore) Unsubscribe(_ context.Context, userID, feedID int64) error {
	if m.unsubscribeErr != nil {
		return m.unsubscribeErr
	}

	delete(m.subs, keyOf(userID, feedID))
	return nil
}

func (m *mockStore) UpdateFeed(_ context.Context, feedID int64, owner *int64, p radar.UpdateFeedParams) (*radar.Feed, error) {
	m.updateFeedCalled = true
	m.updateFeedParams = p
	m.updateFeedOwner = owner

	if m.updateFeedErr != nil {
		return nil, m.updateFeedErr
	}

	f, ok := m.feeds[feedID]
	if !ok {
		return &radar.Feed{ID: feedID}, nil
	}

	if p.Title != nil {
		f.Title = p.Title
	}

	if p.FetchIntervalSeconds != nil {
		f.FetchIntervalSeconds = *p.FetchIntervalSeconds
	}

	if p.IsActive != nil {
		f.IsActive = *p.IsActive
	}

	return f, nil
}

func (m *mockStore) DeleteFeed(_ context.Context, feedID int64, owner *int64) error {
	m.deleteFeedCalled = true
	m.deleteFeedOwner = owner

	if m.deleteFeedErr != nil {
		return m.deleteFeedErr
	}

	f, ok := m.feeds[feedID]
	if !ok {
		return radar.ErrNotFound
	}

	delete(m.feedsByURL, feedKey(f.URL, m.feedOwners[feedID]))
	delete(m.feedOwners, feedID)
	delete(m.feeds, feedID)

	return nil
}

func (m *mockStore) SeedSubscriptions(_ context.Context, userID int64) (int, error) {
	if m.seedErr != nil {
		return 0, m.seedErr
	}

	n := 0
	for id, f := range m.feeds {
		if !f.IsActive {
			continue
		}
		key := keyOf(userID, id)
		if _, ok := m.subs[key]; ok {
			continue
		}
		m.subs[key] = &radar.Subscription{UserID: userID, FeedID: id, CreatedAt: time.Now()}
		n++
	}

	return n, nil
}

func TestService_UpdateGlobalFeed_Validation(t *testing.T) {
	store := newMockStore()
	svc := radar.NewService(store, &fakeQueue{})
	ctx := context.Background()

	_, err := svc.UpdateGlobalFeed(ctx, 1, radar.UpdateFeedRequest{})
	require.ErrorIs(t, err, radar.ErrInvalidInput)

	tooFast := 60
	_, err = svc.UpdateGlobalFeed(ctx, 1, radar.UpdateFeedRequest{FetchIntervalSeconds: &tooFast})
	require.ErrorIs(t, err, radar.ErrInvalidInput)

	tooSlow := 999999
	_, err = svc.UpdateGlobalFeed(ctx, 1, radar.UpdateFeedRequest{FetchIntervalSeconds: &tooSlow})
	require.ErrorIs(t, err, radar.ErrInvalidInput)

	ok := 1800
	paused := false
	_, err = svc.UpdateGlobalFeed(ctx, 1, radar.UpdateFeedRequest{
		FetchIntervalSeconds: &ok, IsActive: &paused,
	})
	require.NoError(t, err)
	require.Equal(t, 1800, *store.updateFeedParams.FetchIntervalSeconds)
	require.False(t, *store.updateFeedParams.IsActive)
}
