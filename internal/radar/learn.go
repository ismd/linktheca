package radar

import "math"

// ReadCutoff is the score from which an article is worth reading for a topic. It
// is soft on purpose: the judge decides.
const ReadCutoff = 0.19

// How a topic learns, measured on the exam of
// docs/superpowers/specs/2026-12-29-radar-judge-design.md.
const (
	// learnWeight is how far a topic moves towards its examples.
	learnWeight = 0.7

	// maxExamples is how many articles a topic learns from.
	maxExamples = 30

	// maybeBand is how far below a topic's line "maybe" reaches.
	maybeBand = 1

	// lineLimit and linePull hold a topic's line back: a few marks move it,
	// they do not throw it to an end. With twice the linePull a single mark on
	// an article the judge is sure about would change the whole topic, and the
	// exam finds it no better.
	lineLimit = 4
	linePull  = 4
)

// Verdicts a user can give a finding for one topic.
const (
	VerdictRelevant   = "relevant"
	VerdictIrrelevant = "irrelevant"
)

func validVerdict(v string) bool {
	return v == VerdictRelevant || v == VerdictIrrelevant
}

// Evidence is everything a topic is learned from.
type Evidence struct {
	// AboutVec is the vector of the topic's own words, nil until it has one.
	AboutVec []float32
	Marks    []Mark
	// Accepted are the articles the judge said yes to, surest first, without
	// those the user marked.
	Accepted []AcceptedArticle
}

// Mark is a user's verdict on an article.
type Mark struct {
	Relevant bool
	// Margin is what the judge says about the article, nil until it read it.
	Margin *float32
	// Vec is the article's vector, nil until it has one.
	Vec []float32
}

type AcceptedArticle struct {
	Margin float32
	Vec    []float32
}

// TopicModel is what a topic is matched with.
type TopicModel struct {
	// Line is the margin from which an article belongs to the topic.
	Line float32
	// An article with vector d scores Vec · d − Offset. Vec is nil while the
	// topic has no vector.
	Vec    []float32
	Offset float32
}

// Learn builds a topic's model from its own words, the user's marks and the
// articles it already accepted.
func Learn(e Evidence) TopicModel {
	m := TopicModel{Line: lineOf(e.Marks)}
	if len(e.AboutVec) == 0 {
		return m
	}

	var examples [][]float32
	for _, mark := range e.Marks {
		if mark.Relevant && len(mark.Vec) > 0 {
			examples = append(examples, mark.Vec)
		}
	}

	// A generous line does not make doubtful articles good examples, a strict
	// one makes them bad ones.
	least := max(m.Line, 0)
	for _, a := range e.Accepted {
		if a.Margin >= least {
			examples = append(examples, a.Vec)
		}
	}
	if len(examples) > maxExamples {
		examples = examples[:maxExamples]
	}

	m.Vec, m.Offset = LearnVector(e.AboutVec, examples)
	return m
}

// LearnVector returns the vector a topic is searched with and the offset of
// its scores. Without examples that is the topic's own vector less the mean
// topic. Examples pull it towards what they have in common beyond the mean
// article, without making it longer: scores stay comparable.
func LearnVector(about []float32, examples [][]float32) ([]float32, float32) {
	v := make([]float64, len(about))
	var before float64
	for i := range about {
		v[i] = float64(about[i]) - float64(meanTopic[i])
		before += v[i] * v[i]
	}

	if len(examples) > 0 {
		weight := learnWeight / float64(len(examples))
		var after float64
		for i := range v {
			for _, d := range examples {
				v[i] += weight * (float64(d[i]) - float64(meanArticle[i]))
			}
			after += v[i] * v[i]
		}

		if after > 0 {
			scale := math.Sqrt(before / after)
			for i := range v {
				v[i] *= scale
			}
		}
	}

	out := make([]float32, len(v))
	var offset float64
	for i := range v {
		out[i] = float32(v[i])
		offset += v[i] * float64(meanArticle[i])
	}

	return out, float32(offset)
}

// lineOf places a topic's line between the articles marked ✓ and those marked
// ✗. It is the least of
//
//	Σ ln(1 + e^(−y · (margin − line))) + line² / linePull    y = 1 for ✓, −1 for ✗
//
// over [−lineLimit, lineLimit]: every mark on the wrong side of the line costs
// the more the further it is, and so does moving the line away from 0.
func lineOf(marks []Mark) float32 {
	// The sum is convex, so its slope crosses zero once.
	slope := func(line float64) float64 {
		s := 2 * line / linePull
		for _, m := range marks {
			if m.Margin == nil {
				continue
			}
			y := -1.0
			if m.Relevant {
				y = 1
			}
			s += y / (1 + math.Exp(y*(float64(*m.Margin)-line)))
		}

		return s
	}

	low, high := -float64(lineLimit), float64(lineLimit)
	for range 50 {
		middle := (low + high) / 2
		if slope(middle) < 0 {
			low = middle
		} else {
			high = middle
		}
	}

	line := (low + high) / 2
	if math.Abs(line) < 1e-6 {
		return 0
	}

	return float32(line)
}

func dot(a, b []float32) float64 {
	var s float64
	for i := range a {
		s += float64(a[i]) * float64(b[i])
	}

	return s
}
