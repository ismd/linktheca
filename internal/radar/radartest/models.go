// Package radartest has stand-ins for Radar's models, for tests.
package radartest

import (
	"context"
	"hash/fnv"
	"math"
	"math/rand/v2"
	"strings"
	"sync"

	"github.com/ismd/linktheca/internal/radar"
)

// Models is a search model and a judge in one. It knows a few subjects, words
// in capitals such as RUST, and goes by them alone: a topic and an article that
// name the same subject are close, and the judge says yes to them.
//
// An article that names a subject as NEARRUST is as close to RUST, but the
// judge says no: it only shares the word.
type Models struct {
	mu sync.Mutex
	// err is what both models answer with while it is set.
	err error
	// margins are answers that differ from the rule, by a part of the heading.
	margins map[string]float32
	// unreadable are the parts of headings the judge fails on.
	unreadable map[string]error

	embedded []string
	read     []string
}

// Yes and No are the margins the judge answers with by itself.
const (
	Yes float32 = 3
	No  float32 = -3
)

// Fail makes both models answer with err, or work again when err is nil.
func (m *Models) Fail(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.err = err
}

// Answer makes the judge give the articles with title in their heading this
// margin, whatever the topic.
func (m *Models) Answer(title string, margin float32) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.margins == nil {
		m.margins = map[string]float32{}
	}
	m.margins[title] = margin
}

// FailOn makes the judge answer with err about the articles with title in
// their heading.
func (m *Models) FailOn(title string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.unreadable == nil {
		m.unreadable = map[string]error{}
	}
	m.unreadable[title] = err
}

// Embedded returns the texts the search model was given, in order.
func (m *Models) Embedded() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string{}, m.embedded...)
}

// Read returns what the judge was asked, in order, as "topic ← heading".
func (m *Models) Read() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string{}, m.read...)
}

func (m *Models) Embed(_ context.Context, text string) ([]float32, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	m.embedded = append(m.embedded, text)

	if strings.HasPrefix(text, "Instruct:") {
		return TopicVector(text), nil
	}

	return ArticleVector(text), nil
}

func (m *Models) Version() int16 { return 100 }

func (m *Models) Margin(_ context.Context, r radar.Reading) (float32, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return 0, m.err
	}
	for title, err := range m.unreadable {
		if strings.Contains(r.Article.Heading, title) {
			return 0, err
		}
	}
	m.read = append(m.read, r.About+" ← "+r.Article.Heading)

	for title, margin := range m.margins {
		if strings.Contains(r.Article.Heading, title) {
			return margin, nil
		}
	}

	for _, word := range words(r.Article.Heading + " " + r.Article.Opening) {
		for _, about := range words(r.About) {
			if word == about {
				return Yes, nil
			}
		}
	}

	return No, nil
}

// TopicVector is the vector of a topic that names subjects in capitals.
func TopicVector(text string) []float32 { return vector(radar.MeanTopic(), text) }

// ArticleVector is the vector of an article that names subjects in capitals.
func ArticleVector(text string) []float32 { return vector(radar.MeanArticle(), text) }

// vector is a unit vector that differs from mean in the direction of the
// subjects of text. Texts with a subject in common score far above
// radar.ReadCutoff, others about 0.
func vector(mean []float32, text string) []float32 {
	subjects := words(text)
	if len(subjects) == 0 {
		subjects = []string{text} // a subject of its own
	}

	out := make([]float64, len(mean))
	for _, subject := range subjects {
		for i, x := range direction(strings.TrimPrefix(subject, "NEAR")) {
			out[i] += x
		}
	}
	normalize(out)

	for i := range out {
		out[i] += float64(mean[i])
	}
	normalize(out)

	vec := make([]float32, len(out))
	for i, x := range out {
		vec[i] = float32(x)
	}

	return vec
}

// words returns the words of text written in capitals.
func words(text string) []string {
	var out []string
	for _, w := range strings.FieldsFunc(text, func(r rune) bool { return r < 'A' || r > 'z' }) {
		if len(w) > 1 && w == strings.ToUpper(w) {
			out = append(out, w)
		}
	}

	return out
}

func direction(subject string) []float64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(subject))
	r := rand.New(rand.NewPCG(h.Sum64(), 1))

	out := make([]float64, radar.VectorDim)
	for i := range out {
		out[i] = r.NormFloat64()
	}
	normalize(out)

	return out
}

func normalize(v []float64) {
	var sum float64
	for _, x := range v {
		sum += x * x
	}
	if sum == 0 {
		return
	}

	norm := math.Sqrt(sum)
	for i := range v {
		v[i] /= norm
	}
}
