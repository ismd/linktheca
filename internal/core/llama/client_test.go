package llama_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ismd/linktheca/internal/core/llama"
	"github.com/stretchr/testify/require"
)

// serve answers every request with status and body, and hands the request's
// path and body to check when it is set.
func serve(t *testing.T, status int, body string, check func(path string, in map[string]any)) *llama.Client {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if check != nil {
			raw, _ := io.ReadAll(r.Body)
			in := map[string]any{}
			_ = json.Unmarshal(raw, &in)
			check(r.URL.Path, in)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)

	return llama.New(srv.URL+"/", 2*time.Second)
}

func TestEmbed(t *testing.T) {
	c := serve(t, http.StatusOK, `{"data":[{"embedding":[0.5,-0.25]}]}`, func(path string, in map[string]any) {
		require.Equal(t, "/v1/embeddings", path)
		require.Equal(t, map[string]any{"model": "search", "input": "hello"}, in)
	})

	v, err := c.Embed(context.Background(), "search", "hello")
	require.NoError(t, err)
	require.Equal(t, []float32{0.5, -0.25}, v)
}

func TestEmbedWithoutAVectorIsAnError(t *testing.T) {
	for _, body := range []string{`{"data":[]}`, `{"data":[{"embedding":[]}]}`, `not json`} {
		_, err := serve(t, http.StatusOK, body, nil).Embed(context.Background(), "search", "hello")
		require.Error(t, err, body)
	}
}

func TestDecide(t *testing.T) {
	c := serve(t, http.StatusOK, `{"answers":{"q":{"type":"noul","noul":0.875}}}`, func(path string, in map[string]any) {
		require.Equal(t, "/v1/systemone", path)
		require.Equal(t, map[string]any{
			"model": "judge",
			"state": map[string]any{"title": "T"},
			"questions": map[string]any{
				"q": map[string]any{"type": "noul", "instructions": "Is it?"},
			},
		}, in)
	})

	p, err := c.Decide(context.Background(), "judge", map[string]string{"title": "T"}, "Is it?")
	require.NoError(t, err)
	require.InDelta(t, 0.875, p, 1e-9)
}

func TestDecideRefusesWhatIsNotAProbability(t *testing.T) {
	for _, body := range []string{`{"answers":{}}`, `{"answers":{"q":{}}}`, `{"answers":{"q":{"noul":1.5}}}`} {
		_, err := serve(t, http.StatusOK, body, nil).Decide(context.Background(), "judge", "s", "q?")
		require.Error(t, err, body)
	}
}

func TestModels(t *testing.T) {
	c := serve(t, http.StatusOK, `{"data":[{"id":"search"},{"id":"judge"}]}`, nil)

	names, err := c.Models(context.Background())
	require.NoError(t, err)
	require.Equal(t, []string{"search", "judge"}, names)
}

// The bodies are what server-b13709 answers.
func TestErrorsSayWhetherToTryAgain(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		want   error
	}{
		{"embedding text over the context", 400,
			`{"error":{"code":400,"message":"request (6002 tokens) exceeds the available context size (2048 tokens), try increasing it","type":"exceed_context_size_error"}}`,
			llama.ErrTooLong},
		{"question over the context", 400,
			`{"error":{"code":400,"message":"input (3136 tokens) is too large to process. increase the physical batch size (current batch size: 2048)","type":"invalid_request_error"}}`,
			llama.ErrTooLong},
		{"still loading", 503,
			`{"error":{"code":503,"message":"Loading model","type":"unavailable_error"}}`,
			llama.ErrUnavailable},
		{"unknown model", 400,
			`{"error":{"code":400,"message":"model 'nope' not found","type":"invalid_request_error"}}`, nil},
		{"not a decision model", 501,
			`{"error":{"code":501,"message":"This model is not a decision model","type":"not_supported_error"}}`, nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := serve(t, tt.status, tt.body, nil).Embed(context.Background(), "search", "hello")
			require.Error(t, err)
			for _, known := range []error{llama.ErrTooLong, llama.ErrUnavailable} {
				require.Equal(t, known == tt.want, errors.Is(err, known), "%v", err)
			}
		})
	}
}

func TestUnreachableServerIsUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()

	_, err := llama.New(srv.URL, time.Second).Embed(context.Background(), "search", "hello")
	require.ErrorIs(t, err, llama.ErrUnavailable)
}

func TestTimeoutIsNotUnavailable(t *testing.T) {
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-stop }))
	defer srv.Close()
	defer close(stop)

	_, err := llama.New(srv.URL, 30*time.Millisecond).Embed(context.Background(), "search", "hello")
	require.Error(t, err)
	require.NotErrorIs(t, err, llama.ErrUnavailable)
}
