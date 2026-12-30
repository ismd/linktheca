package radar

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/ismd/linktheca/internal/core/llama"
)

// Embedder turns a text into a unit vector of VectorDim numbers. Of a text too
// long for the model it takes the beginning.
type Embedder interface {
	Embed(ctx context.Context, text string) ([]float32, error)
}

// Judge says how sure it is that an article is about what someone described,
// as a margin: ln(p / (1 − p)) for a probability p of yes. Above 0 is yes.
type Judge interface {
	// Version tells apart answers that must not be mixed. It changes with the
	// model and with the question it is asked.
	Version() int16
	Margin(ctx context.Context, r Reading) (float32, error)
}

// Reading is one article to be read for one topic or exception.
type Reading struct {
	QuestionID int64
	FindingID  int64
	About      string
	Article    Article
	// AboutVec and ArticleVec are the vectors of the two, nil when there are
	// none yet. Only ScoreJudge needs them.
	AboutVec   []float32
	ArticleVec []float32
}

// Versions of judges, kept with every answer. Never reuse a number.
const (
	answersByScore int16 = 1
	answersByJudge int16 = 2 // NVIDIA-Nemotron-3.5-Decision-8B with judgeQuestion
)

// Names of the models in the llama.cpp router's preset (compose.prod.yaml).
const (
	SearchModel = "search"
	JudgeModel  = "judge"
)

// LlamaEmbedder is the search model behind a llama.cpp server.
type LlamaEmbedder struct{ client *llama.Client }

func NewLlamaEmbedder(client *llama.Client) *LlamaEmbedder {
	return &LlamaEmbedder{client: client}
}

func (e *LlamaEmbedder) Embed(ctx context.Context, text string) ([]float32, error) {
	for {
		vec, err := e.client.Embed(ctx, SearchModel, text)
		switch {
		case err == nil:
			return shorten(vec)
		case errors.Is(err, llama.ErrTooLong) && text != "":
			text = firstHalf(text)
		default:
			return nil, err
		}
	}
}

// shorten keeps the first VectorDim numbers of a vector and makes them a unit
// vector again.
func shorten(vec []float32) ([]float32, error) {
	if len(vec) < VectorDim {
		return nil, fmt.Errorf("the search model returned %d numbers, need at least %d", len(vec), VectorDim)
	}

	norm := math.Sqrt(dot(vec[:VectorDim], vec[:VectorDim]))
	if norm == 0 || math.IsNaN(norm) || math.IsInf(norm, 0) {
		return nil, fmt.Errorf("the search model returned a vector of length %v", norm)
	}

	out := make([]float32, VectorDim)
	for i := range out {
		out[i] = float32(float64(vec[i]) / norm)
	}

	return out, nil
}

// LlamaJudge is the decision model behind a llama.cpp server.
type LlamaJudge struct{ client *llama.Client }

func NewLlamaJudge(client *llama.Client) *LlamaJudge {
	return &LlamaJudge{client: client}
}

func (*LlamaJudge) Version() int16 { return answersByJudge }

func (j *LlamaJudge) Margin(ctx context.Context, r Reading) (float32, error) {
	type article struct {
		Title string `json:"title"`
		Text  string `json:"text"`
	}

	about, opening := r.About, strings.ReplaceAll(r.Article.Opening, "\n", " ")
	for {
		p, err := j.client.Decide(ctx, JudgeModel,
			article{Title: r.Article.Heading, Text: opening}, questionText(about))
		switch {
		case err == nil:
			return marginOf(p), nil
		case errors.Is(err, llama.ErrTooLong) && about+opening != "":
			about, opening = firstHalf(about), firstHalf(opening)
		default:
			return 0, err
		}
	}
}

// ScoreJudge stands in for a judge on servers that cannot hold one: its margin
// follows from how close the two vectors are. Fitted on the exam of
// docs/superpowers/specs/2026-12-29-radar-judge-design.md.
type ScoreJudge struct{}

const (
	scoreJudgeSlope = 28
	scoreJudgeEven  = 0.34 // the score at which yes and no are equally likely
)

func (ScoreJudge) Version() int16 { return answersByScore }

func (ScoreJudge) Margin(_ context.Context, r Reading) (float32, error) {
	if len(r.AboutVec) != VectorDim || len(r.ArticleVec) != VectorDim {
		return 0, errors.New("the topic or the article has no vector")
	}

	vec, offset := LearnVector(r.AboutVec, nil)
	return scoreJudgeSlope * (float32(dot(vec, r.ArticleVec)) - offset - scoreJudgeEven), nil
}

// minMargin is the margin of a certain no, and −minMargin of a certain yes.
const minMargin = -13.8

// marginOf turns a probability into a margin, and back with Confidence.
func marginOf(p float64) float32 {
	const edge = 1e-6
	p = min(max(p, edge), 1-edge)

	return float32(math.Log(p / (1 - p)))
}

// Confidence is the probability a margin stands for.
func Confidence(margin float32) float32 {
	return float32(1 / (1 + math.Exp(-float64(margin))))
}
