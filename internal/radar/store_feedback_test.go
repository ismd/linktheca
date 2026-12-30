package radar_test

import (
	"context"
	"testing"

	"github.com/ismd/linktheca/internal/radar"
	"github.com/ismd/linktheca/internal/testing/testdb"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
)

// feedbackFixture is a user with a topic, a subscribed feed and an
// unsubscribed one, and a finding in each.
type feedbackFixture struct {
	user, topic         int64
	visible, invisible  int64
	subscribed, foreign int64
}

func seedFeedbackFixture(t *testing.T, pool *pgxpool.Pool) feedbackFixture {
	t.Helper()

	var f feedbackFixture
	f.user = seedUser(t, pool)
	f.subscribed = seedFeed(t, pool, "https://f.example/"+t.Name()+"/sub", "Subscribed")
	f.foreign = seedFeed(t, pool, "https://f.example/"+t.Name()+"/other", "Other")
	seedSubscription(t, pool, f.user, f.subscribed)
	f.topic = seedTopic(t, pool, f.user, "t", "topic")
	f.visible = seedFinding(t, pool, f.subscribed, "https://p.example/visible", "Visible")
	f.invisible = seedFinding(t, pool, f.foreign, "https://p.example/invisible", "Invisible")
	seedFindingEmbedding(t, pool, f.visible, 0)
	seedFindingEmbedding(t, pool, f.invisible, 1)

	return f
}

func TestStore_TopicFeedback_setListDelete(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()
	f := seedFeedbackFixture(t, pool)
	stranger := seedUser(t, pool)

	require.NoError(t, store.SetTopicFeedback(ctx, f.user, f.topic, f.visible, radar.VerdictRelevant))
	require.NoError(t, store.SetTopicFeedback(ctx, f.user, f.topic, f.visible, radar.VerdictIrrelevant),
		"marking again changes the verdict")

	require.ErrorIs(t, store.SetTopicFeedback(ctx, f.user, f.topic, f.invisible, radar.VerdictRelevant),
		radar.ErrNotFound, "findings outside the user's feeds cannot be marked")
	require.ErrorIs(t, store.SetTopicFeedback(ctx, stranger, f.topic, f.visible, radar.VerdictRelevant),
		radar.ErrNotFound, "nor can someone else's topic")

	items, err := store.ListTopicFeedback(ctx, f.user, f.topic)
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, radar.VerdictIrrelevant, items[0].Verdict)
	require.Equal(t, f.visible, items[0].Finding.ID)
	require.Equal(t, "Visible", *items[0].Finding.Title)
	require.Equal(t, "Subscribed", *items[0].Finding.FeedTitle)

	none, err := store.ListTopicFeedback(ctx, stranger, f.topic)
	require.NoError(t, err)
	require.Empty(t, none)

	topic, err := store.GetTopicWithStats(ctx, f.user, f.topic)
	require.NoError(t, err)
	require.Equal(t, 0, topic.Stats.MarkedRelevant)
	require.Equal(t, 1, topic.Stats.MarkedIrrelevant)

	require.ErrorIs(t, store.DeleteTopicFeedback(ctx, stranger, f.topic, f.visible), radar.ErrNotFound)
	require.NoError(t, store.DeleteTopicFeedback(ctx, f.user, f.topic, f.visible))
	require.ErrorIs(t, store.DeleteTopicFeedback(ctx, f.user, f.topic, f.visible), radar.ErrNotFound)
}

func TestStore_UpdateTopic_replacesTheMarksTheUserSees(t *testing.T) {
	pool := testdb.New(t)
	store := radar.NewStore(pool)
	ctx := context.Background()
	f := seedFeedbackFixture(t, pool)
	another := seedFinding(t, pool, f.subscribed, "https://p.example/another", "Another")

	// A mark made while the user still subscribed to the other feed.
	_, err := pool.Exec(ctx,
		`INSERT INTO radar_topic_feedback (topic_id, finding_id, verdict) VALUES ($1, $2, 'irrelevant')`,
		f.topic, f.invisible)
	require.NoError(t, err)
	require.NoError(t, store.SetTopicFeedback(ctx, f.user, f.topic, f.visible, radar.VerdictIrrelevant))

	replace := func(user int64, marks ...radar.TopicFeedback) error {
		_, err := store.UpdateTopic(ctx, user, f.topic, radar.UpdateTopicParams{Feedback: &marks})
		return err
	}

	require.NoError(t, replace(f.user,
		radar.TopicFeedback{FindingID: another, Verdict: radar.VerdictRelevant},
		radar.TopicFeedback{FindingID: f.invisible, Verdict: radar.VerdictRelevant}))
	require.Equal(t, map[int64]string{another: "relevant", f.invisible: "irrelevant"}, feedbackRows(t, pool, f.topic),
		"the visible mark is replaced, the hidden one is neither dropped nor changed")

	require.NoError(t, replace(f.user))
	require.Equal(t, map[int64]string{f.invisible: "irrelevant"}, feedbackRows(t, pool, f.topic))

	// Someone else's topic is left alone.
	stranger := seedUser(t, pool)
	seedSubscription(t, pool, stranger, f.subscribed)
	require.ErrorIs(t, replace(stranger, radar.TopicFeedback{FindingID: another, Verdict: radar.VerdictRelevant}),
		radar.ErrNotFound)
	require.Equal(t, map[int64]string{f.invisible: "irrelevant"}, feedbackRows(t, pool, f.topic))
}

func feedbackRows(t *testing.T, pool *pgxpool.Pool, topicID int64) map[int64]string {
	t.Helper()

	rows, err := pool.Query(context.Background(),
		`SELECT finding_id, verdict FROM radar_topic_feedback WHERE topic_id = $1`, topicID)
	require.NoError(t, err)
	defer rows.Close()

	out := map[int64]string{}
	for rows.Next() {
		var (
			id      int64
			verdict string
		)
		require.NoError(t, rows.Scan(&id, &verdict))
		out[id] = verdict
	}
	require.NoError(t, rows.Err())

	return out
}
