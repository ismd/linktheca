package radar_test

import (
	"context"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ismd/linktheca/internal/radar"
	"github.com/ismd/linktheca/internal/testing/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pgvector/pgvector-go"
	"github.com/stretchr/testify/require"
)

// testJudge is the judge whose answers count in these tests.
const testJudge int16 = 100

var seedUserCounter atomic.Uint64

func seedUser(t *testing.T, pool *pgxpool.Pool) int64 {
	t.Helper()
	email := fmt.Sprintf("u+%s+%d@example.com", t.Name(), seedUserCounter.Add(1))
	var id int64
	err := pool.QueryRow(context.Background(),
		`INSERT INTO users (email, password_hash, display_name)
		 VALUES ($1, $2, $3) RETURNING id`,
		email, "x", "Tester").Scan(&id)
	require.NoError(t, err)
	return id
}

func TestStore_CreateTopic(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userID := seedUser(t, pool)
	feedID := seedFeed(t, pool, "https://f.example/rss", "F")
	seedSubscription(t, pool, userID, feedID)
	findingID := seedFinding(t, pool, feedID, "https://f.example/1", "t1")

	topic, err := store.CreateTopic(ctx, radar.CreateTopicParams{
		UserID: userID, Name: "AI", Description: "ML research and products",
		Except:   new("tutorials"),
		Feedback: []radar.TopicFeedback{{FindingID: findingID, Verdict: radar.VerdictRelevant}},
	})
	require.NoError(t, err)
	require.NotZero(t, topic.ID)
	require.Equal(t, userID, topic.UserID)
	require.Equal(t, "AI", topic.Name)
	require.Equal(t, "ML research and products", topic.Description)
	require.Equal(t, "tutorials", *topic.Except)
	require.Zero(t, topic.Strictness)
	require.True(t, topic.IsActive)
	require.True(t, topic.Checking, "the stored articles are still to be read")
	require.Equal(t, map[int64]string{findingID: radar.VerdictRelevant}, feedbackRows(t, pool, topic.ID))

	// Another topic with the same words asks the same questions.
	other, err := store.CreateTopic(ctx, radar.CreateTopicParams{
		UserID: seedUser(t, pool), Name: "Mine", Description: "ML research and products",
	})
	require.NoError(t, err)

	first, err := store.GetTopicState(ctx, topic.ID)
	require.NoError(t, err)
	second, err := store.GetTopicState(ctx, other.ID)
	require.NoError(t, err)
	require.Equal(t, first.QuestionID, second.QuestionID)
	require.NotNil(t, first.ExceptID)
	require.Nil(t, second.ExceptID)
	require.ElementsMatch(t, []int64{first.QuestionID, *first.ExceptID}, first.NoVector)
}

func TestStore_UpdateTopic(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()
	userID := seedUser(t, pool)

	// A topic that has been checked and learned something.
	checked := func(t *testing.T, except *string) int64 {
		t.Helper()
		topic, err := store.CreateTopic(ctx, radar.CreateTopicParams{
			UserID: userID, Name: "orig", Description: "orig description", Except: except,
		})
		require.NoError(t, err)
		_, err = pool.Exec(ctx,
			`UPDATE radar_topics SET match_embedding = $2, checked_at = now() WHERE id = $1`, topic.ID, unitVec(1))
		require.NoError(t, err)
		return topic.ID
	}

	tests := []struct {
		name        string
		except      *string
		patch       radar.UpdateTopicParams
		want        radar.Topic
		wantLearned bool
	}{
		{
			name:        "a name changes nothing else",
			patch:       radar.UpdateTopicParams{Name: new("renamed")},
			want:        radar.Topic{Name: "renamed", Description: "orig description", IsActive: true},
			wantLearned: true,
		},
		{
			name:  "other words start the topic over",
			patch: radar.UpdateTopicParams{Description: new("new description")},
			want:  radar.Topic{Name: "orig", Description: "new description", IsActive: true, Checking: true},
		},
		{
			name:        "the same words do not",
			patch:       radar.UpdateTopicParams{Description: new("orig description")},
			want:        radar.Topic{Name: "orig", Description: "orig description", IsActive: true},
			wantLearned: true,
		},
		{
			name:  "a new exception has articles read, but the topic stays what it is",
			patch: radar.UpdateTopicParams{Except: new("beta releases")},
			want: radar.Topic{Name: "orig", Description: "orig description", Except: new("beta releases"),
				IsActive: true, Checking: true},
			wantLearned: true,
		},
		{
			name:        "an empty exception takes it away",
			except:      new("beta releases"),
			patch:       radar.UpdateTopicParams{Except: new("")},
			want:        radar.Topic{Name: "orig", Description: "orig description", IsActive: true, Checking: true},
			wantLearned: true,
		},
		{
			name:        "a paused topic is not being checked",
			patch:       radar.UpdateTopicParams{IsActive: new(false)},
			want:        radar.Topic{Name: "orig", Description: "orig description"},
			wantLearned: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id := checked(t, tt.except)

			got, err := store.UpdateTopic(ctx, userID, id, tt.patch)
			require.NoError(t, err)

			tt.want.ID, tt.want.UserID = id, userID
			tt.want.CreatedAt, tt.want.UpdatedAt = got.CreatedAt, got.UpdatedAt
			require.Equal(t, tt.want, *got)

			state, err := store.GetTopicState(ctx, id)
			require.NoError(t, err)
			require.Equal(t, tt.wantLearned, state.Learned)
		})
	}

	t.Run("a topic that goes on has articles to catch up with", func(t *testing.T) {
		id := checked(t, nil)
		_, err := store.UpdateTopic(ctx, userID, id, radar.UpdateTopicParams{IsActive: new(false)})
		require.NoError(t, err)
		got, err := store.UpdateTopic(ctx, userID, id, radar.UpdateTopicParams{IsActive: new(true)})
		require.NoError(t, err)
		require.True(t, got.Checking)
	})

	t.Run("someone else's topic", func(t *testing.T) {
		_, err := store.UpdateTopic(ctx, seedUser(t, pool), checked(t, nil), radar.UpdateTopicParams{Name: new("hijack")})
		require.ErrorIs(t, err, radar.ErrNotFound)
	})
}

func TestStore_AddFeed(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	feed, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL: "https://example.com/feed.xml", Kind: "rss", FetchIntervalSeconds: 3600,
	})
	require.NoError(t, err)
	require.NotZero(t, feed.ID)
	require.Equal(t, "rss", feed.Kind)
	require.True(t, feed.IsActive)

	_, err = store.AddFeed(ctx, radar.AddFeedParams{
		URL: "https://example.com/feed.xml", Kind: "rss", FetchIntervalSeconds: 3600,
	})
	require.ErrorIs(t, err, radar.ErrDuplicate)
}

func TestStore_Subscribe(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userID := seedUser(t, pool)
	feed, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL: "https://a.example/feed.xml", Kind: "rss", FetchIntervalSeconds: 3600,
	})
	require.NoError(t, err)

	sub, err := store.Subscribe(ctx, userID, feed.ID)
	require.NoError(t, err)
	require.Equal(t, userID, sub.UserID)
	require.Equal(t, feed.ID, sub.FeedID)

	// Idempotent.
	sub2, err := store.Subscribe(ctx, userID, feed.ID)
	require.NoError(t, err)
	require.Equal(t, sub.CreatedAt, sub2.CreatedAt)

	// Non-existent feed → ErrFeedNotFound.
	_, err = store.Subscribe(ctx, userID, 999999)
	require.ErrorIs(t, err, radar.ErrFeedNotFound)
}

func TestStore_ListDueFeeds(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	a, _ := store.AddFeed(ctx, radar.AddFeedParams{URL: "https://a.example/f", Kind: "rss", FetchIntervalSeconds: 3600})
	b, _ := store.AddFeed(ctx, radar.AddFeedParams{URL: "https://b.example/f", Kind: "rss", FetchIntervalSeconds: 3600})

	// b has been fetched recently; only a should be "due".
	_, err := pool.Exec(ctx, `UPDATE radar_feeds SET last_fetched_at = now() WHERE id = $1`, b.ID)
	require.NoError(t, err)

	due, err := store.ListDueFeeds(ctx, 100)
	require.NoError(t, err)
	ids := make(map[int64]bool)
	for _, id := range due {
		ids[id] = true
	}
	require.True(t, ids[a.ID])
	require.False(t, ids[b.ID])
}

func TestStore_UpsertFinding(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	feed, _ := store.AddFeed(ctx, radar.AddFeedParams{URL: "https://feed.example/f", Kind: "rss", FetchIntervalSeconds: 3600})

	ext := "guid-1"
	title := "hello"
	f1, created, err := store.UpsertFinding(ctx, radar.FindingUpsert{
		FeedID: feed.ID, ExternalID: &ext, URL: "https://post.example/1", Title: &title,
	})
	require.NoError(t, err)
	require.True(t, created)
	require.NotZero(t, f1.ID)

	_, created2, err := store.UpsertFinding(ctx, radar.FindingUpsert{
		FeedID: feed.ID, ExternalID: &ext, URL: "https://post.example/1", Title: &title,
	})
	require.NoError(t, err)
	require.False(t, created2, "second upsert with same (feed_id, external_id) must not create")
}

// unitVec is the 1024-dim vector of the given components, the rest zero.
func unitVec(head ...float32) pgvector.Vector {
	v := make([]float32, 1024)
	copy(v, head)
	return pgvector.NewVector(v)
}

func seedTopic(t *testing.T, pool *pgxpool.Pool, userID int64, name, desc string) int64 {
	t.Helper()
	var id int64
	err := pool.QueryRow(context.Background(), `
		WITH q AS (
			INSERT INTO radar_questions (about) VALUES ($3)
			ON CONFLICT (md5(about)) DO UPDATE SET asked_at = now()
			RETURNING id)
		INSERT INTO radar_topics (user_id, name, description, question_id)
		SELECT $1, $2, $3, q.id FROM q RETURNING id`,
		userID, name, desc).Scan(&id)
	require.NoError(t, err)
	return id
}

func seedFeed(t *testing.T, pool *pgxpool.Pool, url, title string) int64 {
	t.Helper()
	var id int64
	err := pool.QueryRow(context.Background(),
		`INSERT INTO radar_feeds (url, kind, title) VALUES ($1, 'rss', $2) RETURNING id`,
		url, title).Scan(&id)
	require.NoError(t, err)
	return id
}

func seedFinding(t *testing.T, pool *pgxpool.Pool, feedID int64, url, title string) int64 {
	t.Helper()
	var id int64
	err := pool.QueryRow(context.Background(),
		`INSERT INTO radar_findings (feed_id, url, title) VALUES ($1, $2, $3) RETURNING id`,
		feedID, url, title).Scan(&id)
	require.NoError(t, err)
	return id
}

func seedMatch(t *testing.T, pool *pgxpool.Pool, topicID, findingID int64, state string) int64 {
	t.Helper()
	return seedStanding(t, pool, topicID, findingID, radar.StandingMatch, state)
}

func seedStanding(t *testing.T, pool *pgxpool.Pool, topicID, findingID int64, standing, state string) int64 {
	t.Helper()
	var id int64
	err := pool.QueryRow(context.Background(),
		`INSERT INTO radar_topic_matches (topic_id, finding_id, standing, state)
		 VALUES ($1, $2, $3, $4) RETURNING id`,
		topicID, findingID, standing, state).Scan(&id)
	require.NoError(t, err)
	return id
}

func seedSubscription(t *testing.T, pool *pgxpool.Pool, userID, feedID int64) {
	t.Helper()
	_, err := pool.Exec(context.Background(),
		`INSERT INTO radar_feed_subscriptions (user_id, feed_id) VALUES ($1, $2)`,
		userID, feedID)
	require.NoError(t, err)
}

func TestStore_ListTopicsWithStats_empty(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userID := seedUser(t, pool)

	items, err := store.ListTopicsWithStats(ctx, userID)
	require.NoError(t, err)
	require.Empty(t, items)
}

func TestStore_ListTopicsWithStats_aggregates(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userID := seedUser(t, pool)
	topicA := seedTopic(t, pool, userID, "A", "desc-a")
	topicB := seedTopic(t, pool, userID, "B", "desc-b")

	feed1 := seedFeed(t, pool, "https://f1.example/rss", "Feed1")
	feed2 := seedFeed(t, pool, "https://f2.example/rss", "Feed2")
	f1a := seedFinding(t, pool, feed1, "https://x.example/1", "t1")
	f1b := seedFinding(t, pool, feed1, "https://x.example/2", "t2")
	f2a := seedFinding(t, pool, feed2, "https://x.example/3", "t3")

	// topicA: 2 new + 1 seen across 2 feeds
	seedMatch(t, pool, topicA, f1a, "new")
	seedMatch(t, pool, topicA, f1b, "new")
	seedMatch(t, pool, topicA, f2a, "seen")
	// topicB: no matches

	// What may belong to topicA is counted apart, what is hidden not at all.
	maybe := seedFinding(t, pool, feed2, "https://x.example/4", "t4")
	hidden := seedFinding(t, pool, feed2, "https://x.example/5", "t5")
	seedStanding(t, pool, topicA, maybe, radar.StandingMaybe, "new")
	seedStanding(t, pool, topicA, hidden, radar.StandingHidden, "new")

	items, err := store.ListTopicsWithStats(ctx, userID)
	require.NoError(t, err)
	require.Len(t, items, 2)

	byID := make(map[int64]radar.TopicWithStats, len(items))
	for _, it := range items {
		byID[it.ID] = it
	}

	a := byID[topicA]
	require.Equal(t, 2, a.Stats.NewCount)
	require.Equal(t, 3, a.Stats.TotalCount)
	require.Equal(t, 2, a.Stats.SourceCount)
	require.Equal(t, 1, a.Stats.MaybeCount)
	require.NotNil(t, a.Stats.LastMatchAt)

	b := byID[topicB]
	require.Equal(t, 0, b.Stats.NewCount)
	require.Equal(t, 0, b.Stats.TotalCount)
	require.Equal(t, 0, b.Stats.SourceCount)
	require.Nil(t, b.Stats.LastMatchAt)
}

func TestStore_ListTopicsWithStats_isolation(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userA := seedUser(t, pool)
	userB := seedUser(t, pool)
	seedTopic(t, pool, userB, "OtherB", "other-desc")

	items, err := store.ListTopicsWithStats(ctx, userA)
	require.NoError(t, err)
	require.Empty(t, items)
}

func TestStore_GetTopicWithStats_notFound(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userA := seedUser(t, pool)
	userB := seedUser(t, pool)
	otherTopic := seedTopic(t, pool, userB, "OtherB", "other-desc")

	_, err := store.GetTopicWithStats(ctx, userA, otherTopic)
	require.ErrorIs(t, err, radar.ErrNotFound)
}

func TestStore_DeleteTopic_cascades(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userID := seedUser(t, pool)
	topicID := seedTopic(t, pool, userID, "doomed", "to be deleted")
	feedID := seedFeed(t, pool, "https://x.example/rss", "X")
	findingID := seedFinding(t, pool, feedID, "https://x.example/a", "a")
	matchID := seedMatch(t, pool, topicID, findingID, "new")

	require.NoError(t, store.DeleteTopic(ctx, userID, topicID))

	// match is gone via CASCADE
	var count int
	err := pool.QueryRow(ctx,
		`SELECT count(*) FROM radar_topic_matches WHERE id=$1`, matchID).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 0, count)
}

func TestStore_DeleteTopic_otherUser(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userA := seedUser(t, pool)
	userB := seedUser(t, pool)
	topicID := seedTopic(t, pool, userB, "B's", "B's desc")

	err := store.DeleteTopic(ctx, userA, topicID)
	require.ErrorIs(t, err, radar.ErrNotFound)
}

func TestStore_ListMatches_filters(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userID := seedUser(t, pool)
	topicA := seedTopic(t, pool, userID, "A", "desc-a")
	topicB := seedTopic(t, pool, userID, "B", "desc-b")
	feedID := seedFeed(t, pool, "https://x.example/rss", "X-feed")
	f1 := seedFinding(t, pool, feedID, "https://x.example/1", "title-1")
	f2 := seedFinding(t, pool, feedID, "https://x.example/2", "title-2")
	f3 := seedFinding(t, pool, feedID, "https://x.example/3", "title-3")
	seedMatch(t, pool, topicA, f1, "new")
	seedMatch(t, pool, topicA, f2, "seen")
	seedMatch(t, pool, topicB, f3, "new")

	// No filters → all 3
	items, total, err := store.ListMatches(ctx, userID, testJudge, radar.ListMatchesParams{Standing: radar.StandingMatch, Limit: 50})
	require.NoError(t, err)
	require.Len(t, items, 3)
	require.Equal(t, 3, total)

	// Filter by topic A → 2
	items, total, err = store.ListMatches(ctx, userID, testJudge,
		radar.ListMatchesParams{Standing: radar.StandingMatch, TopicID: &topicA, Limit: 50})
	require.NoError(t, err)
	require.Len(t, items, 2)
	require.Equal(t, 2, total)

	// Filter by state=new → 2 (topicA-f1 + topicB-f3)
	stateNew := "new"
	items, total, err = store.ListMatches(ctx, userID, testJudge,
		radar.ListMatchesParams{Standing: radar.StandingMatch, State: &stateNew, Limit: 50})
	require.NoError(t, err)
	require.Len(t, items, 2)
	require.Equal(t, 2, total)

	// Combined: topic A + state=seen → 1
	stateSeen := "seen"
	items, total, err = store.ListMatches(ctx, userID, testJudge,
		radar.ListMatchesParams{Standing: radar.StandingMatch, TopicID: &topicA, State: &stateSeen, Limit: 50})
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, 1, total)
}

func TestStore_ListMatches_denormalization(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userID := seedUser(t, pool)
	topicID := seedTopic(t, pool, userID, "Local-first", "local-first software")
	feedID := seedFeed(t, pool, "https://hn.example/rss", "Hacker News")
	findingID := seedFinding(t, pool, feedID, "https://hn.example/a", "article-title")
	seedMatch(t, pool, topicID, findingID, "new")

	items, _, err := store.ListMatches(ctx, userID, testJudge, radar.ListMatchesParams{Standing: radar.StandingMatch, Limit: 50})
	require.NoError(t, err)
	require.Len(t, items, 1)
	m := items[0]
	require.Equal(t, "Local-first", m.TopicName)
	require.Equal(t, findingID, m.Finding.ID)
	require.Equal(t, feedID, m.Finding.FeedID)
	require.NotNil(t, m.Finding.FeedTitle)
	require.Equal(t, "Hacker News", *m.Finding.FeedTitle)
	require.NotNil(t, m.Finding.Title)
	require.Equal(t, "article-title", *m.Finding.Title)
}

func TestStore_ListMatches_isolation(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userA := seedUser(t, pool)
	userB := seedUser(t, pool)
	topicB := seedTopic(t, pool, userB, "B's topic", "B's desc")
	feedID := seedFeed(t, pool, "https://x.example/rss", "X")
	findingID := seedFinding(t, pool, feedID, "https://x.example/a", "a")
	seedMatch(t, pool, topicB, findingID, "new")

	// userA sees nothing globally
	items, total, err := store.ListMatches(ctx, userA, testJudge, radar.ListMatchesParams{Standing: radar.StandingMatch, Limit: 50})
	require.NoError(t, err)
	require.Empty(t, items)
	require.Equal(t, 0, total)

	// userA cannot peek into B's topic by passing topic_id
	items, total, err = store.ListMatches(ctx, userA, testJudge,
		radar.ListMatchesParams{Standing: radar.StandingMatch, TopicID: &topicB, Limit: 50})
	require.NoError(t, err)
	require.Empty(t, items)
	require.Equal(t, 0, total)
}

func TestStore_ListMatches_pagination(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userID := seedUser(t, pool)
	topicID := seedTopic(t, pool, userID, "T", "desc-t")
	feedID := seedFeed(t, pool, "https://x.example/rss", "X")
	for i := 0; i < 5; i++ {
		fid := seedFinding(t, pool, feedID,
			fmt.Sprintf("https://x.example/a%d", i),
			fmt.Sprintf("title-%d", i))
		seedMatch(t, pool, topicID, fid, "new")
	}

	items, total, err := store.ListMatches(ctx, userID, testJudge,
		radar.ListMatchesParams{Standing: radar.StandingMatch, Limit: 2, Offset: 0})
	require.NoError(t, err)
	require.Len(t, items, 2)
	require.Equal(t, 5, total)

	items, _, err = store.ListMatches(ctx, userID, testJudge,
		radar.ListMatchesParams{Standing: radar.StandingMatch, Limit: 2, Offset: 4})
	require.NoError(t, err)
	require.Len(t, items, 1)
}

func TestStore_UpdateMatchState_ownership(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userA := seedUser(t, pool)
	userB := seedUser(t, pool)
	topicB := seedTopic(t, pool, userB, "B", "B's desc")
	feedID := seedFeed(t, pool, "https://x.example/rss", "X")
	findingID := seedFinding(t, pool, feedID, "https://x.example/a", "a")
	matchID := seedMatch(t, pool, topicB, findingID, "new")

	err := store.UpdateMatchState(ctx, userA, matchID, "seen")
	require.ErrorIs(t, err, radar.ErrNotFound)

	// B can update
	err = store.UpdateMatchState(ctx, userB, matchID, "seen")
	require.NoError(t, err)
}

func TestStore_UpdateMatchState_idempotent(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userID := seedUser(t, pool)
	topicID := seedTopic(t, pool, userID, "T", "desc")
	feedID := seedFeed(t, pool, "https://x.example/rss", "X")
	findingID := seedFinding(t, pool, feedID, "https://x.example/a", "a")
	matchID := seedMatch(t, pool, topicID, findingID, "seen")

	require.NoError(t, store.UpdateMatchState(ctx, userID, matchID, "seen"))
	require.NoError(t, store.UpdateMatchState(ctx, userID, matchID, "seen"))
}

func TestStore_LastSweepAt_noSubs(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userID := seedUser(t, pool)

	last, err := store.LastSweepAt(ctx, userID)
	require.NoError(t, err)
	require.Nil(t, last)
}

func TestStore_LastSweepAt_picksMax(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userID := seedUser(t, pool)
	feed1 := seedFeed(t, pool, "https://f1.example/rss", "F1")
	feed2 := seedFeed(t, pool, "https://f2.example/rss", "F2")
	seedSubscription(t, pool, userID, feed1)
	seedSubscription(t, pool, userID, feed2)

	// Set distinct fetch timestamps; feed2 is most recent.
	_, err := pool.Exec(ctx,
		`UPDATE radar_feeds SET last_fetched_at = $1 WHERE id = $2`,
		time.Date(2026, 5, 14, 10, 0, 0, 0, time.UTC), feed1)
	require.NoError(t, err)
	_, err = pool.Exec(ctx,
		`UPDATE radar_feeds SET last_fetched_at = $1 WHERE id = $2`,
		time.Date(2026, 5, 14, 12, 0, 0, 0, time.UTC), feed2)
	require.NoError(t, err)

	last, err := store.LastSweepAt(ctx, userID)
	require.NoError(t, err)
	require.NotNil(t, last)
	require.Equal(t, 12, last.UTC().Hour())
}

func TestStore_ListFeeds_pagination(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userID := seedUser(t, pool)
	for i := 0; i < 4; i++ {
		seedFeed(t, pool,
			fmt.Sprintf("https://feed-%d.example/rss", i),
			fmt.Sprintf("Feed %d", i))
	}

	items, total, err := store.ListFeeds(ctx, userID, radar.ListFeedsParams{Limit: 2, Offset: 0})
	require.NoError(t, err)
	require.Len(t, items, 2)
	require.Equal(t, 4, total)

	items, _, err = store.ListFeeds(ctx, userID, radar.ListFeedsParams{Limit: 2, Offset: 3})
	require.NoError(t, err)
	require.Len(t, items, 1)
}

func TestStore_GetMatch_ok(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userID := seedUser(t, pool)
	topicID := seedTopic(t, pool, userID, "A", "desc")
	feedID := seedFeed(t, pool, "https://f.example/rss", "F1")
	findingID := seedFinding(t, pool, feedID, "https://x.example/1", "t1")
	matchID := seedMatch(t, pool, topicID, findingID, "new")

	mv, err := store.GetMatch(ctx, userID, testJudge, matchID)
	require.NoError(t, err)
	require.Equal(t, matchID, mv.ID)
	require.Equal(t, topicID, mv.TopicID)
	require.Equal(t, "A", mv.TopicName)
	require.Equal(t, radar.StandingMatch, mv.Standing)
	require.Nil(t, mv.Confidence, "nobody has read the article yet")
	require.Equal(t, "new", mv.State)
	require.Equal(t, findingID, mv.Finding.ID)
	require.Equal(t, "https://x.example/1", mv.Finding.URL)
	require.NotNil(t, mv.Finding.FeedTitle)
	require.Equal(t, "F1", *mv.Finding.FeedTitle)
}

func TestStore_GetMatch_withContent(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userID := seedUser(t, pool)
	topicID := seedTopic(t, pool, userID, "A", "desc")
	feedID := seedFeed(t, pool, "https://f.example/rss", "F1")
	findingID := seedFinding(t, pool, feedID, "https://x.example/1", "t1")
	matchID := seedMatch(t, pool, topicID, findingID, "new")

	mv, err := store.GetMatch(ctx, userID, testJudge, matchID)
	require.NoError(t, err)
	require.Nil(t, mv.Finding.Content, "no page downloaded")

	_, err = pool.Exec(ctx, `
		WITH ac AS (
		  INSERT INTO article_contents (url, html, text, excerpt, byline, site_name, reading_time_seconds)
		  VALUES ('https://x.example/1', '<p>Body</p>', 'Body', 'Page excerpt', 'Ann', 'X', 120)
		  RETURNING id)
		UPDATE radar_findings SET content_id = (SELECT id FROM ac) WHERE id = $1`, findingID)
	require.NoError(t, err)

	mv, err = store.GetMatch(ctx, userID, testJudge, matchID)
	require.NoError(t, err)
	require.NotNil(t, mv.Finding.Content)
	require.Equal(t, "<p>Body</p>", *mv.Finding.Content.HTML)
	require.Equal(t, "Body", *mv.Finding.Content.Text)
	require.Equal(t, "Ann", *mv.Finding.Content.Byline)
	require.Equal(t, "X", *mv.Finding.Content.SiteName)
	require.Equal(t, 120, *mv.Finding.Content.ReadingTimeSecs)
	require.Equal(t, "Page excerpt", *mv.Finding.Summary, "the page excerpt stands in for a missing summary")
}

// Aggregator feeds such as HN carry no description; once the page is
// downloaded, its excerpt shows on the card instead.
func TestStore_SummaryFallsBackToPageExcerpt(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userID := seedUser(t, pool)
	topicID := seedTopic(t, pool, userID, "A", "desc")
	feedID := seedFeed(t, pool, "https://f.example/rss", "F1")
	seedSubscription(t, pool, userID, feedID)

	bare := seedFinding(t, pool, feedID, "https://x.example/bare", "bare")
	withSummary := seedFinding(t, pool, feedID, "https://x.example/summary", "summary")
	_, err := pool.Exec(ctx, `UPDATE radar_findings SET summary = 'Feed summary' WHERE id = $1`, withSummary)
	require.NoError(t, err)

	for _, f := range []int64{bare, withSummary} {
		_, err := pool.Exec(ctx, `
			WITH ac AS (
			  INSERT INTO article_contents (url, excerpt) SELECT url, 'Page excerpt' FROM radar_findings WHERE id = $1
			  RETURNING id)
			UPDATE radar_findings SET content_id = (SELECT id FROM ac) WHERE id = $1`, f)
		require.NoError(t, err)
		seedFindingEmbedding(t, pool, f, 0)
		seedMatch(t, pool, topicID, f, "new")
	}

	want := map[int64]string{bare: "Page excerpt", withSummary: "Feed summary"}

	items, _, err := store.ListMatches(ctx, userID, testJudge, radar.ListMatchesParams{Standing: radar.StandingMatch, Limit: 10})
	require.NoError(t, err)
	require.Len(t, items, 2)
	for _, m := range items {
		require.Equal(t, want[m.Finding.ID], *m.Finding.Summary)
		require.Nil(t, m.Finding.Content, "lists do not carry the article")
	}

	preview, _, err := store.DraftRows(ctx, radar.Draft{UserID: userID}, unitVec(1).Slice(), 0, testReach(), 10)
	require.NoError(t, err)
	require.Len(t, preview, 2)
	for _, p := range preview {
		require.Equal(t, want[p.Finding.ID], *p.Finding.Summary)
	}
}

func TestStore_GetMatch_notFound(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userID := seedUser(t, pool)

	_, err := store.GetMatch(ctx, userID, testJudge, 99999)
	require.ErrorIs(t, err, radar.ErrNotFound)
}

func TestStore_GetMatch_otherUser(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userA := seedUser(t, pool)
	userB := seedUser(t, pool)
	topicB := seedTopic(t, pool, userB, "B", "desc-b")
	feedID := seedFeed(t, pool, "https://f.example/rss2", "F2")
	findingID := seedFinding(t, pool, feedID, "https://x.example/2", "t2")
	matchID := seedMatch(t, pool, topicB, findingID, "new")

	_, err := store.GetMatch(ctx, userA, testJudge, matchID)
	require.ErrorIs(t, err, radar.ErrNotFound)
}

func TestStore_GetFinding_withContent(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userID := seedUser(t, pool)
	feedID := seedFeed(t, pool, "https://f.example/rss", "F1")
	seedSubscription(t, pool, userID, feedID)
	findingID := seedFinding(t, pool, feedID, "https://x.example/1", "t1")

	f, err := store.GetFinding(ctx, userID, findingID)
	require.NoError(t, err)
	require.Equal(t, findingID, f.ID)
	require.Equal(t, "https://x.example/1", f.URL)
	require.Equal(t, "F1", *f.FeedTitle)
	require.Nil(t, f.Content, "no page downloaded")

	_, err = pool.Exec(ctx, `
		WITH ac AS (
		  INSERT INTO article_contents (url, html, text, excerpt, byline, site_name, reading_time_seconds)
		  VALUES ('https://x.example/1', '<p>Body</p>', 'Body', 'Page excerpt', 'Ann', 'X', 120)
		  RETURNING id)
		UPDATE radar_findings SET content_id = (SELECT id FROM ac) WHERE id = $1`, findingID)
	require.NoError(t, err)

	f, err = store.GetFinding(ctx, userID, findingID)
	require.NoError(t, err)
	require.NotNil(t, f.Content)
	require.Equal(t, "<p>Body</p>", *f.Content.HTML)
	require.Equal(t, "Body", *f.Content.Text)
	require.Equal(t, 120, *f.Content.ReadingTimeSecs)
	require.Equal(t, "Page excerpt", *f.Summary)
}

// A finding is readable only through a subscription to its feed, the same
// scope a topic preview draws from.
func TestStore_GetFinding_requiresSubscription(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	subscriber := seedUser(t, pool)
	outsider := seedUser(t, pool)
	feedID := seedFeed(t, pool, "https://f.example/rss", "F1")
	seedSubscription(t, pool, subscriber, feedID)
	findingID := seedFinding(t, pool, feedID, "https://x.example/1", "t1")

	_, err := store.GetFinding(ctx, outsider, findingID)
	require.ErrorIs(t, err, radar.ErrNotFound)

	_, err = store.GetFinding(ctx, subscriber, 99999)
	require.ErrorIs(t, err, radar.ErrNotFound)
}

// seedFindingEmbedding sets a finding's embedding and match vector to the unit
// vector pointing along axis, so its score against another axis is exactly 0
// or 1.
func seedFindingEmbedding(t *testing.T, pool *pgxpool.Pool, findingID int64, axis int) {
	t.Helper()
	vec := make([]float32, 1024)
	vec[axis] = 1
	_, err := pool.Exec(context.Background(),
		`UPDATE radar_findings SET embedding = $1 WHERE id = $2`,
		pgvector.NewVector(vec), findingID)
	require.NoError(t, err)
}

func TestStore_ListFeeds_SubscribedAndCounts(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userID := seedUser(t, pool)

	subscribed, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL: fmt.Sprintf("https://a.example/%d.xml", userID), Kind: "rss", FetchIntervalSeconds: 3600,
	})
	require.NoError(t, err)
	other, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL: fmt.Sprintf("https://b.example/%d.xml", userID), Kind: "rss", FetchIntervalSeconds: 3600,
	})
	require.NoError(t, err)

	_, err = store.Subscribe(ctx, userID, subscribed.ID)
	require.NoError(t, err)

	for i := 0; i < 3; i++ {
		ext := fmt.Sprintf("ext-%d", i)
		_, _, err = store.UpsertFinding(ctx, radar.FindingUpsert{
			FeedID: subscribed.ID, ExternalID: &ext,
			URL: fmt.Sprintf("https://a.example/post/%d", i),
		})
		require.NoError(t, err)
	}

	items, total, err := store.ListFeeds(ctx, userID, radar.ListFeedsParams{Limit: 100})
	require.NoError(t, err)
	require.GreaterOrEqual(t, total, 2)

	byID := map[int64]radar.FeedListItem{}
	for _, it := range items {
		byID[it.ID] = it
	}

	require.True(t, byID[subscribed.ID].Subscribed)
	require.Equal(t, 3, byID[subscribed.ID].FindingCount)
	require.False(t, byID[other.ID].Subscribed)
	require.Equal(t, 0, byID[other.ID].FindingCount)
}

func TestStore_Unsubscribe(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userID := seedUser(t, pool)
	feed, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL: fmt.Sprintf("https://unsub.example/%d.xml", userID), Kind: "rss", FetchIntervalSeconds: 3600,
	})
	require.NoError(t, err)
	_, err = store.Subscribe(ctx, userID, feed.ID)
	require.NoError(t, err)

	require.NoError(t, store.Unsubscribe(ctx, userID, feed.ID))

	items, _, err := store.ListFeeds(ctx, userID, radar.ListFeedsParams{Limit: 100})
	require.NoError(t, err)
	for _, it := range items {
		if it.ID == feed.ID {
			require.False(t, it.Subscribed)
		}
	}

	// Idempotent: a second call is not an error.
	require.NoError(t, store.Unsubscribe(ctx, userID, feed.ID))
}

func TestStore_UpdateFeed_PartialAndClearTitle(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	feed, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL:  fmt.Sprintf("https://patch.example/%d.xml", time.Now().UnixNano()),
		Kind: "rss", FetchIntervalSeconds: 3600,
	})
	require.NoError(t, err)

	title := "The Verge"
	updated, err := store.UpdateFeed(ctx, feed.ID, nil, radar.UpdateFeedParams{Title: &title})
	require.NoError(t, err)
	require.Equal(t, "The Verge", *updated.Title)
	require.Equal(t, 3600, updated.FetchIntervalSeconds, "untouched field keeps its value")

	empty := ""
	cleared, err := store.UpdateFeed(ctx, feed.ID, nil, radar.UpdateFeedParams{Title: &empty})
	require.NoError(t, err)
	require.Nil(t, cleared.Title)

	_, err = store.UpdateFeed(ctx, 999999, nil, radar.UpdateFeedParams{Title: &title})
	require.ErrorIs(t, err, radar.ErrNotFound)
}

func TestStore_SeedSubscriptions_ActiveOnlyAndIdempotent(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	stamp := time.Now().UnixNano()
	active, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL: fmt.Sprintf("https://seed-a.example/%d.xml", stamp), Kind: "rss", FetchIntervalSeconds: 3600,
	})
	require.NoError(t, err)
	paused, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL: fmt.Sprintf("https://seed-b.example/%d.xml", stamp), Kind: "rss", FetchIntervalSeconds: 3600,
	})
	require.NoError(t, err)
	off := false
	_, err = store.UpdateFeed(ctx, paused.ID, nil, radar.UpdateFeedParams{IsActive: &off})
	require.NoError(t, err)

	userID := seedUser(t, pool)
	n, err := store.SeedSubscriptions(ctx, userID)
	require.NoError(t, err)
	require.GreaterOrEqual(t, n, 1)

	items, _, err := store.ListFeeds(ctx, userID, radar.ListFeedsParams{Limit: 100})
	require.NoError(t, err)
	byID := map[int64]radar.FeedListItem{}
	for _, it := range items {
		byID[it.ID] = it
	}
	require.True(t, byID[active.ID].Subscribed)
	require.False(t, byID[paused.ID].Subscribed)

	again, err := store.SeedSubscriptions(ctx, userID)
	require.NoError(t, err)
	require.Equal(t, 0, again, "second seeding inserts nothing")
}

func TestStore_FillFeedTitle(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	feed, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL:  fmt.Sprintf("https://title.example/%d.xml", time.Now().UnixNano()),
		Kind: "rss", FetchIntervalSeconds: 3600,
	})
	require.NoError(t, err)

	title := func() *string {
		t.Helper()
		items, _, err := store.ListFeeds(ctx, 0, radar.ListFeedsParams{Limit: 100})
		require.NoError(t, err)
		return findFeed(t, items, feed.ID).Title
	}

	require.NoError(t, store.FillFeedTitle(ctx, feed.ID, "  "))
	require.Nil(t, title(), "a channel without a name leaves the feed without one")

	require.NoError(t, store.FillFeedTitle(ctx, feed.ID, "Auto Title"))
	require.Equal(t, "Auto Title", *title())

	manual := "Manual Title"
	_, err = store.UpdateFeed(ctx, feed.ID, nil, radar.UpdateFeedParams{Title: &manual})
	require.NoError(t, err)
	require.NoError(t, store.FillFeedTitle(ctx, feed.ID, "Auto Again"))
	require.Equal(t, "Manual Title", *title())
}

func findFeed(t *testing.T, items []radar.FeedListItem, id int64) radar.FeedListItem {
	t.Helper()
	for _, it := range items {
		if it.ID == id {
			return it
		}
	}
	t.Fatalf("feed %d not in catalog", id)
	return radar.FeedListItem{}
}

func TestStore_AddFeed_OwnershipAndPartialUniqueness(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userA := seedUser(t, pool)
	userB := seedUser(t, pool)
	url := fmt.Sprintf("https://own.example/%d.xml", time.Now().UnixNano())

	// The same URL is fine for two different owners.
	a, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL: url, Kind: "rss", FetchIntervalSeconds: 3600, OwnerUserID: &userA,
	})
	require.NoError(t, err)
	b, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL: url, Kind: "rss", FetchIntervalSeconds: 3600, OwnerUserID: &userB,
	})
	require.NoError(t, err)
	require.NotEqual(t, a.ID, b.ID)

	// The same owner may not add it twice.
	_, err = store.AddFeed(ctx, radar.AddFeedParams{
		URL: url, Kind: "rss", FetchIntervalSeconds: 3600, OwnerUserID: &userA,
	})
	require.ErrorIs(t, err, radar.ErrDuplicate)

	// A global row with that URL is still allowed…
	_, err = store.AddFeed(ctx, radar.AddFeedParams{
		URL: url, Kind: "rss", FetchIntervalSeconds: 3600,
	})
	require.NoError(t, err)

	// …but only one of it.
	_, err = store.AddFeed(ctx, radar.AddFeedParams{
		URL: url, Kind: "rss", FetchIntervalSeconds: 3600,
	})
	require.ErrorIs(t, err, radar.ErrDuplicate)
}

func TestStore_DeletingUserRemovesTheirFeeds(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	owner := seedUser(t, pool)
	feed, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL:                  fmt.Sprintf("https://cascade.example/%d.xml", time.Now().UnixNano()),
		Kind:                 "rss",
		FetchIntervalSeconds: 3600,
		OwnerUserID:          &owner,
	})
	require.NoError(t, err)

	_, err = pool.Exec(ctx, `DELETE FROM users WHERE id = $1`, owner)
	require.NoError(t, err)

	var left int
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT count(*) FROM radar_feeds WHERE id = $1`, feed.ID).Scan(&left))
	require.Equal(t, 0, left, "a deleted user's feeds go with them, they are not promoted")
}

func TestStore_ListFeeds_Visibility(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userA := seedUser(t, pool)
	userB := seedUser(t, pool)
	stamp := time.Now().UnixNano()

	global, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL: fmt.Sprintf("https://vis-g.example/%d.xml", stamp), Kind: "rss", FetchIntervalSeconds: 3600,
	})
	require.NoError(t, err)
	mine, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL: fmt.Sprintf("https://vis-a.example/%d.xml", stamp), Kind: "rss", FetchIntervalSeconds: 3600,
		OwnerUserID: &userA,
	})
	require.NoError(t, err)
	theirs, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL: fmt.Sprintf("https://vis-b.example/%d.xml", stamp), Kind: "rss", FetchIntervalSeconds: 3600,
		OwnerUserID: &userB,
	})
	require.NoError(t, err)

	items, total, err := store.ListFeeds(ctx, userA, radar.ListFeedsParams{
		Limit: 100, Scope: radar.FeedScopeVisible,
	})
	require.NoError(t, err)

	byID := map[int64]radar.FeedListItem{}
	for _, it := range items {
		byID[it.ID] = it
	}
	require.Contains(t, byID, global.ID)
	require.Contains(t, byID, mine.ID)
	require.NotContains(t, byID, theirs.ID, "another account's personal feed must be invisible")
	require.Equal(t, len(items), total, "total must be scoped like the page")

	require.True(t, byID[mine.ID].IsOwn)
	require.False(t, byID[global.ID].IsOwn)

	// The admin catalog view hides personal feeds entirely.
	adminItems, _, err := store.ListFeeds(ctx, userA, radar.ListFeedsParams{
		Limit: 100, Scope: radar.FeedScopeGlobal,
	})
	require.NoError(t, err)
	for _, it := range adminItems {
		require.False(t, it.IsOwn)
		require.NotEqual(t, mine.ID, it.ID)
	}
}

func TestStore_Subscribe_RejectsForeignPersonalFeed(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userA := seedUser(t, pool)
	userB := seedUser(t, pool)
	stamp := time.Now().UnixNano()

	theirs, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL: fmt.Sprintf("https://sub-b.example/%d.xml", stamp), Kind: "rss",
		FetchIntervalSeconds: 3600, OwnerUserID: &userB,
	})
	require.NoError(t, err)

	_, err = store.Subscribe(ctx, userA, theirs.ID)
	require.ErrorIs(t, err, radar.ErrFeedNotFound)

	// The owner still can, and it stays idempotent.
	_, err = store.Subscribe(ctx, userB, theirs.ID)
	require.NoError(t, err)
	_, err = store.Subscribe(ctx, userB, theirs.ID)
	require.NoError(t, err)
}

func TestStore_SeedSubscriptions_GlobalOnly(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	owner := seedUser(t, pool)
	stamp := time.Now().UnixNano()

	global, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL: fmt.Sprintf("https://seed-g.example/%d.xml", stamp), Kind: "rss", FetchIntervalSeconds: 3600,
	})
	require.NoError(t, err)
	personal, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL: fmt.Sprintf("https://seed-p.example/%d.xml", stamp), Kind: "rss",
		FetchIntervalSeconds: 3600, OwnerUserID: &owner,
	})
	require.NoError(t, err)

	newcomer := seedUser(t, pool)
	n, err := store.SeedSubscriptions(ctx, newcomer)
	require.NoError(t, err)
	require.GreaterOrEqual(t, n, 1)

	items, _, err := store.ListFeeds(ctx, newcomer, radar.ListFeedsParams{
		Limit: 100, Scope: radar.FeedScopeVisible,
	})
	require.NoError(t, err)
	byID := map[int64]radar.FeedListItem{}
	for _, it := range items {
		byID[it.ID] = it
	}
	require.True(t, byID[global.ID].Subscribed)
	require.NotContains(t, byID, personal.ID, "someone else's personal feed is not seeded")
}

func TestStore_UpdateDeleteFeed_ScopedToOwner(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userA := seedUser(t, pool)
	userB := seedUser(t, pool)
	stamp := time.Now().UnixNano()

	global, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL: fmt.Sprintf("https://scope-g.example/%d.xml", stamp), Kind: "rss", FetchIntervalSeconds: 3600,
	})
	require.NoError(t, err)
	mine, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL: fmt.Sprintf("https://scope-a.example/%d.xml", stamp), Kind: "rss",
		FetchIntervalSeconds: 3600, OwnerUserID: &userA,
	})
	require.NoError(t, err)

	title := "Renamed"

	// A user may patch their own feed…
	updated, err := store.UpdateFeed(ctx, mine.ID, &userA, radar.UpdateFeedParams{Title: &title})
	require.NoError(t, err)
	require.Equal(t, "Renamed", *updated.Title)

	// …but not a catalog feed, and not someone else's.
	_, err = store.UpdateFeed(ctx, global.ID, &userA, radar.UpdateFeedParams{Title: &title})
	require.ErrorIs(t, err, radar.ErrNotFound)
	_, err = store.UpdateFeed(ctx, mine.ID, &userB, radar.UpdateFeedParams{Title: &title})
	require.ErrorIs(t, err, radar.ErrNotFound)

	// The admin scope reaches catalog rows only.
	_, err = store.UpdateFeed(ctx, global.ID, nil, radar.UpdateFeedParams{Title: &title})
	require.NoError(t, err)
	_, err = store.UpdateFeed(ctx, mine.ID, nil, radar.UpdateFeedParams{Title: &title})
	require.ErrorIs(t, err, radar.ErrNotFound)

	// Same rules for deletion.
	require.ErrorIs(t, store.DeleteFeed(ctx, mine.ID, nil), radar.ErrNotFound)
	require.ErrorIs(t, store.DeleteFeed(ctx, global.ID, &userA), radar.ErrNotFound)
	require.NoError(t, store.DeleteFeed(ctx, mine.ID, &userA))
	require.NoError(t, store.DeleteFeed(ctx, global.ID, nil))
}

func TestStore_GetGlobalFeedByURL_And_CountUserFeeds(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	owner := seedUser(t, pool)
	stamp := time.Now().UnixNano()
	personalURL := fmt.Sprintf("https://count-p.example/%d.xml", stamp)
	globalURL := fmt.Sprintf("https://count-g.example/%d.xml", stamp)

	_, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL: personalURL, Kind: "rss", FetchIntervalSeconds: 3600, OwnerUserID: &owner,
	})
	require.NoError(t, err)

	// A personal-only URL is not a catalog feed.
	_, err = store.GetGlobalFeedByURL(ctx, personalURL)
	require.ErrorIs(t, err, radar.ErrNotFound)

	global, err := store.AddFeed(ctx, radar.AddFeedParams{
		URL: globalURL, Kind: "rss", FetchIntervalSeconds: 3600,
	})
	require.NoError(t, err)
	found, err := store.GetGlobalFeedByURL(ctx, globalURL)
	require.NoError(t, err)
	require.Equal(t, global.ID, found.ID)

	n, err := store.CountUserFeeds(ctx, owner)
	require.NoError(t, err)
	require.Equal(t, 1, n, "catalog feeds do not count against a user's quota")
}

// seedPage stores a downloaded page fetched age ago and links the findings to it.
func seedPage(t *testing.T, pool *pgxpool.Pool, url string, age time.Duration, findingIDs ...int64) int64 {
	t.Helper()
	ctx := context.Background()

	var id int64
	require.NoError(t, pool.QueryRow(ctx,
		`INSERT INTO article_contents (url, text, fetched_at)
		 VALUES ($1, 'article text', now() - make_interval(secs => $2)) RETURNING id`,
		url, age.Seconds()).Scan(&id))

	for _, f := range findingIDs {
		_, err := pool.Exec(ctx, `UPDATE radar_findings SET content_id = $1 WHERE id = $2`, id, f)
		require.NoError(t, err)
	}

	return id
}

func TestStore_PruneFindingContent(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	userID := seedUser(t, pool)
	feedID := seedFeed(t, pool, "https://f.example/rss", "F")
	topicID := seedTopic(t, pool, userID, "T", "d")

	const day = 24 * time.Hour
	finding := func(path string) int64 {
		return seedFinding(t, pool, feedID, "https://a.example"+path, path)
	}

	unmatched := finding("/unmatched")
	seedFindingEmbedding(t, pool, unmatched, 0)
	prunable := seedPage(t, pool, "https://a.example/unmatched", 30*day, unmatched)

	// A topic that shows an article no more does not need its page either.
	hidden := finding("/hidden")
	seedStanding(t, pool, topicID, hidden, radar.StandingHidden, "new")
	prunableHidden := seedPage(t, pool, "https://a.example/hidden", 30*day, hidden)

	matched := finding("/matched")
	seedMatch(t, pool, topicID, matched, "seen")
	keptMatched := seedPage(t, pool, "https://a.example/matched", 30*day, matched)

	saved := finding("/saved")
	keptSaved := seedPage(t, pool, "https://a.example/saved", 30*day, saved)
	_, err := pool.Exec(ctx, `INSERT INTO library_items (user_id, content_id) VALUES ($1, $2)`, userID, keptSaved)
	require.NoError(t, err)

	fresh := finding("/fresh")
	keptFresh := seedPage(t, pool, "https://a.example/fresh", day, fresh)

	// Two feeds link the same page; one of the findings matched.
	sharedA, sharedB := finding("/shared-a"), finding("/shared-b")
	seedMatch(t, pool, topicID, sharedB, "new")
	keptShared := seedPage(t, pool, "https://a.example/shared", 30*day, sharedA, sharedB)

	// A page only the Library knows about is none of Radar's business.
	keptLibraryOnly := seedPage(t, pool, "https://a.example/library-only", 30*day)

	n, err := store.PruneFindingContent(ctx, time.Now().Add(-14*day))
	require.NoError(t, err)
	require.Equal(t, int64(2), n)

	exists := func(id int64) bool {
		var ok bool
		require.NoError(t, pool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM article_contents WHERE id = $1)`, id).Scan(&ok))
		return ok
	}
	require.False(t, exists(prunable))
	require.False(t, exists(prunableHidden))
	for _, id := range []int64{keptMatched, keptSaved, keptFresh, keptShared, keptLibraryOnly} {
		require.True(t, exists(id), "content %d must be kept", id)
	}

	// The finding outlives its page, with what the models read of it.
	var contentID *int64
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT content_id FROM radar_findings WHERE id = $1`, unmatched).Scan(&contentID))
	require.Nil(t, contentID)
	f, err := store.GetFindingForEmbed(ctx, unmatched)
	require.NoError(t, err)
	require.True(t, f.HasEmbedding)
	require.Equal(t, "article text", f.Article.Opening)

	var started int
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT count(*) FROM radar_findings WHERE page_start IS NOT NULL`).Scan(&started))
	require.Equal(t, 2, started, "a page that is there needs no copy")
}

func TestStore_ListFindingsWithoutPage(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	feedID := seedFeed(t, pool, "https://f.example/rss", "F")
	older := seedFinding(t, pool, feedID, "https://a.example/older", "older")
	newer := seedFinding(t, pool, feedID, "https://a.example/newer", "newer")
	withPage := seedFinding(t, pool, feedID, "https://a.example/page", "page")
	tooOld := seedFinding(t, pool, feedID, "https://a.example/too-old", "too old")
	seedPage(t, pool, "https://a.example/page", 0, withPage)

	for id, age := range map[int64]string{older: "2 days", newer: "1 day", withPage: "1 day", tooOld: "30 days"} {
		_, err := pool.Exec(ctx,
			`UPDATE radar_findings SET discovered_at = now() - $2::interval WHERE id = $1`, id, age)
		require.NoError(t, err)
	}

	ids, err := store.ListFindingsWithoutPage(ctx, time.Now().Add(-7*24*time.Hour))
	require.NoError(t, err)
	require.Equal(t, []int64{newer, older}, ids)
}

func TestStore_FindingContent(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()

	feedID := seedFeed(t, pool, "https://f.example/rss", "F")
	findingID := seedFinding(t, pool, feedID, "https://a.example/post", "Title")

	f, err := store.GetFindingForFetch(ctx, findingID)
	require.NoError(t, err)
	require.Equal(t, "https://a.example/post", f.URL)
	require.Nil(t, f.ContentID)

	e, err := store.GetFindingForEmbed(ctx, findingID)
	require.NoError(t, err)
	require.Equal(t, &radar.FindingForEmbed{Article: radar.Article{Heading: "Title | F"}}, e)

	contentID := seedPage(t, pool, "https://a.example/post", 0)
	require.NoError(t, store.SetFindingContent(ctx, findingID, contentID))

	f, err = store.GetFindingForFetch(ctx, findingID)
	require.NoError(t, err)
	require.Equal(t, &contentID, f.ContentID)

	e, err = store.GetFindingForEmbed(ctx, findingID)
	require.NoError(t, err)
	require.Equal(t, "article text", e.Article.Opening)

	require.ErrorIs(t, store.SetFindingContent(ctx, 424242, contentID), radar.ErrNotFound)
	_, err = store.GetFindingForFetch(ctx, 424242)
	require.ErrorIs(t, err, radar.ErrNotFound)
}
