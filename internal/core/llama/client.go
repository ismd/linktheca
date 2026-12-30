// Package llama is a client for a llama.cpp server running as a router: one
// address that serves several models and loads each when it is asked for.
package llama

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

var (
	// ErrTooLong means the text does not fit the model. Sending it again will
	// not help.
	ErrTooLong = errors.New("text is too long for the model")

	// ErrUnavailable means the server cannot be reached or is still starting.
	// It is worth trying again later.
	ErrUnavailable = errors.New("model server is not available")
)

// Client talks to one llama.cpp server.
type Client struct {
	baseURL    string
	httpClient *http.Client
}

// New returns a client for the server at baseURL. The timeout covers a whole
// request, including the time the server takes to load the model and to finish
// what others asked for before.
func New(baseURL string, timeout time.Duration) *Client {
	return &Client{
		baseURL:    strings.TrimSuffix(baseURL, "/"),
		httpClient: &http.Client{Timeout: timeout},
	}
}

// Embed returns the vector an embedding model gives a text.
func (c *Client) Embed(ctx context.Context, model, text string) ([]float32, error) {
	var out struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}

	if err := c.post(ctx, "/v1/embeddings", map[string]any{"model": model, "input": text}, &out); err != nil {
		return nil, err
	}

	if len(out.Data) == 0 || len(out.Data[0].Embedding) == 0 {
		return nil, fmt.Errorf("%s returned no vector", model)
	}

	return out.Data[0].Embedding, nil
}

// Decide asks a decision model a yes/no question about state and returns the
// probability of yes. State is any JSON value; its fields are shown to the
// model as they are named.
func (c *Client) Decide(ctx context.Context, model string, state any, question string) (float64, error) {
	const name = "q"

	type decision struct {
		Type         string `json:"type"`
		Instructions string `json:"instructions"`
	}

	in := struct {
		Model     string              `json:"model"`
		State     any                 `json:"state"`
		Questions map[string]decision `json:"questions"`
	}{
		Model:     model,
		State:     state,
		Questions: map[string]decision{name: {Type: "noul", Instructions: question}},
	}

	var out struct {
		Answers map[string]struct {
			Noul *float64 `json:"noul"`
		} `json:"answers"`
	}

	if err := c.post(ctx, "/v1/systemone", in, &out); err != nil {
		return 0, err
	}

	p := out.Answers[name].Noul
	if p == nil {
		return 0, fmt.Errorf("%s returned no answer", model)
	}
	if *p < 0 || *p > 1 {
		return 0, fmt.Errorf("%s returned %v, not a probability", model, *p)
	}

	return *p, nil
}

// Models returns the names of the models the server can load.
func (c *Client) Models(ctx context.Context) ([]string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v1/models", nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}

	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := c.do(req, &out); err != nil {
		return nil, err
	}

	names := make([]string, len(out.Data))
	for i, m := range out.Data {
		names[i] = m.ID
	}

	return names, nil
}

func (c *Client) post(ctx context.Context, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	return c.do(req, out)
}

func (c *Client) do(req *http.Request, out any) error {
	resp, err := c.httpClient.Do(req)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) && !urlErr.Timeout() && req.Context().Err() == nil {
			return fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		return fmt.Errorf("do request: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return statusError(resp)
	}

	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}

	return nil
}

// statusError turns an error answer into one of the package's errors where
// that decides what to do next.
func statusError(resp *http.Response) error {
	snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))

	var body struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"error"`
	}
	msg := strings.TrimSpace(string(snippet))
	if json.Unmarshal(snippet, &body) == nil && body.Error.Message != "" {
		msg = body.Error.Message
	}

	switch {
	case resp.StatusCode == http.StatusServiceUnavailable:
		return fmt.Errorf("%w: %s", ErrUnavailable, msg)
	// A text over the context is refused with a type of its own by embedding
	// models, and only by its message by decision models.
	case body.Error.Type == "exceed_context_size_error",
		strings.Contains(body.Error.Message, "too large to process"):
		return fmt.Errorf("%w: %s", ErrTooLong, msg)
	default:
		return fmt.Errorf("model server answered %d: %s", resp.StatusCode, msg)
	}
}
