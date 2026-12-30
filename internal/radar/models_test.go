package radar

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/ismd/linktheca/internal/core/llama"
	"github.com/stretchr/testify/require"
)

func TestShorten(t *testing.T) {
	r := rand.New(rand.NewPCG(2, 1))
	long := append(randomUnit(r), randomUnit(r)...)

	got, err := shorten(long)
	require.NoError(t, err)
	require.Len(t, got, VectorDim)
	require.InDelta(t, 1, dot(got, got), 1e-5)
	require.InDelta(t, 1, cosine(got, long[:VectorDim]), 1e-6)

	_, err = shorten(long[:10])
	require.Error(t, err)
	_, err = shorten(make([]float32, 2*VectorDim))
	require.Error(t, err)
}

func TestLlamaJudgeAsksAboutTheArticle(t *testing.T) {
	var in struct {
		Model     string            `json:"model"`
		State     map[string]string `json:"state"`
		Questions map[string]struct {
			Instructions string `json:"instructions"`
		} `json:"questions"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, json.NewDecoder(r.Body).Decode(&in))
		_, _ = w.Write([]byte(`{"answers":{"q":{"noul":0.9}}}`))
	}))
	defer srv.Close()

	m, err := NewLlamaJudge(llama.New(srv.URL, time.Second)).Margin(context.Background(), Reading{
		About:   "Rust",
		Article: Article{Heading: "Title | Site", Opening: "One\ntwo"},
	})
	require.NoError(t, err)
	require.InDelta(t, math.Log(9), m, 1e-5)
	require.Equal(t, "judge", in.Model)
	require.Equal(t, map[string]string{"title": "Title | Site", "text": "One two"}, in.State)
	require.Equal(t, questionText("Rust"), in.Questions["q"].Instructions)
}

// What does not fit a model is cut until it does.
func TestLlamaCutsWhatIsTooLong(t *testing.T) {
	const limit = 1000
	var longest int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		longest = max(longest, len(body))
		switch {
		case len(body) > limit && r.URL.Path == "/v1/embeddings":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"exceed_context_size_error","message":"too long"}}`))
		case len(body) > limit:
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"type":"invalid_request_error","message":"input (3136 tokens) is too large to process"}}`))
		case r.URL.Path == "/v1/embeddings":
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{map[string]any{"embedding": meanArticle}}})
		default:
			_, _ = w.Write([]byte(`{"answers":{"q":{"noul":0.5}}}`))
		}
	}))
	defer srv.Close()
	client := llama.New(srv.URL, 5*time.Second)
	long := strings.Repeat("long text ", 200)

	_, err := NewLlamaEmbedder(client).Embed(context.Background(), long)
	require.NoError(t, err)
	_, err = NewLlamaJudge(client).Margin(context.Background(), Reading{About: long, Article: Article{Opening: long}})
	require.NoError(t, err)
	require.Greater(t, longest, limit)

	// A server that calls everything too long does not hold the job forever.
	_, err = NewLlamaJudge(client).Margin(context.Background(),
		Reading{About: "x", Article: Article{Heading: strings.Repeat("x", limit)}})
	require.ErrorIs(t, err, llama.ErrTooLong)
}

func TestMargins(t *testing.T) {
	require.InDelta(t, 0, marginOf(0.5), 1e-6)
	require.InDelta(t, 13.8, marginOf(1), 0.1)
	require.InDelta(t, minMargin, marginOf(0), 0.1)

	for _, p := range []float64{0.01, 0.3, 0.97} {
		require.InDelta(t, p, Confidence(marginOf(p)), 1e-5)
	}
}

func TestScoreJudge(t *testing.T) {
	ctx := context.Background()
	about := randomUnit(rand.New(rand.NewPCG(2, 2)))

	// An article in the topic's own direction, and the average article.
	near := make([]float32, VectorDim)
	for i := range near {
		near[i] = meanArticle[i] + about[i] - meanTopic[i]
	}

	yes, err := ScoreJudge{}.Margin(ctx, Reading{AboutVec: about, ArticleVec: near})
	require.NoError(t, err)
	require.Positive(t, yes)

	no, err := ScoreJudge{}.Margin(ctx, Reading{AboutVec: about, ArticleVec: meanArticle})
	require.NoError(t, err)
	require.InDelta(t, -scoreJudgeSlope*scoreJudgeEven, no, 1e-3)

	_, err = ScoreJudge{}.Margin(ctx, Reading{AboutVec: about})
	require.Error(t, err, "an article without a vector is not a no")
}
