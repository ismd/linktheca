package radar

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/stretchr/testify/require"
)

// randomUnit is a vector of length 1 in a random direction.
func randomUnit(r *rand.Rand) []float32 {
	out := make([]float32, VectorDim)
	var norm float64
	for i := range out {
		x := r.NormFloat64()
		out[i] = float32(x)
		norm += x * x
	}
	for i := range out {
		out[i] /= float32(math.Sqrt(norm))
	}

	return out
}

func cosine(a, b []float32) float64 {
	return dot(a, b) / math.Sqrt(dot(a, a)*dot(b, b))
}

func margin(x float32) *float32 { return &x }

func TestLearnVectorWithoutExamples(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 1))
	q, d := randomUnit(r), randomUnit(r)

	vec, offset := LearnVector(q, nil)

	var want float64
	for i := range q {
		want += (float64(q[i]) - float64(meanTopic[i])) * (float64(d[i]) - float64(meanArticle[i]))
	}
	require.InDelta(t, want, dot(vec, d)-float64(offset), 1e-5, "the score is (q − c) · (d − m)")
}

func TestLearnVectorMovesTowardsExamplesAndKeepsItsLength(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	q, a, b := randomUnit(r), randomUnit(r), randomUnit(r)
	score := func(vec []float32, offset float32, d []float32) float64 { return dot(vec, d) - float64(offset) }

	plain, plainOffset := LearnVector(q, nil)
	learned, offset := LearnVector(q, [][]float32{a, b})

	require.InDelta(t, dot(plain, plain), dot(learned, learned), 1e-5)
	require.Greater(t, score(learned, offset, a), score(plain, plainOffset, a))
	require.Greater(t, score(learned, offset, b), score(plain, plainOffset, b))
	require.InDelta(t, 0, score(learned, offset, meanArticle), 1e-5, "an average article always scores 0")

	// v = (q − c) + 0.7 · mean(d − m), up to its length.
	want := make([]float32, VectorDim)
	for i := range want {
		want[i] = q[i] - meanTopic[i] + 0.7*((a[i]+b[i])/2-meanArticle[i])
	}
	require.InDelta(t, 1, cosine(want, learned), 1e-6)
}

func TestLearnPicksExamples(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 3))
	q := randomUnit(r)
	marked, rejected, sure, doubtful := randomUnit(r), randomUnit(r), randomUnit(r), randomUnit(r)

	t.Run("marked and accepted articles teach, rejected ones do not", func(t *testing.T) {
		got := Learn(Evidence{
			AboutVec: q,
			Marks: []Mark{
				{Relevant: true, Vec: marked},
				{Relevant: false, Vec: rejected},
				{Relevant: true},
			},
			Accepted: []AcceptedArticle{{Margin: 3, Vec: sure}, {Margin: 0.1, Vec: doubtful}},
		})

		want, offset := LearnVector(q, [][]float32{marked, sure, doubtful})
		require.Equal(t, want, got.Vec)
		require.Equal(t, offset, got.Offset)
	})

	t.Run("a strict line leaves doubtful articles out", func(t *testing.T) {
		got := Learn(Evidence{
			AboutVec: q,
			Marks:    []Mark{{Margin: margin(0.5)}, {Margin: margin(0.5)}, {Margin: margin(0.5)}},
			Accepted: []AcceptedArticle{{Margin: 3, Vec: sure}, {Margin: 0.1, Vec: doubtful}},
		})

		require.Greater(t, got.Line, float32(0.1))
		want, _ := LearnVector(q, [][]float32{sure})
		require.Equal(t, want, got.Vec)
	})

	t.Run("at most maxExamples", func(t *testing.T) {
		var accepted []AcceptedArticle
		var vecs [][]float32
		for range maxExamples + 5 {
			v := randomUnit(r)
			accepted = append(accepted, AcceptedArticle{Margin: 1, Vec: v})
			vecs = append(vecs, v)
		}

		got := Learn(Evidence{AboutVec: q, Accepted: accepted})
		want, _ := LearnVector(q, vecs[:maxExamples])
		require.Equal(t, want, got.Vec)
	})
}

func TestLearnWithoutAVectorStillPlacesTheLine(t *testing.T) {
	got := Learn(Evidence{Marks: []Mark{{Relevant: false, Margin: margin(2)}}})
	require.Nil(t, got.Vec)
	require.Positive(t, got.Line)
}

func TestLineOf(t *testing.T) {
	yes := func(m float32) Mark { return Mark{Relevant: true, Margin: margin(m)} }
	no := func(m float32) Mark { return Mark{Relevant: false, Margin: margin(m)} }

	require.Zero(t, lineOf(nil))
	require.Zero(t, lineOf([]Mark{{Relevant: true}, {Relevant: false}}), "articles nobody read say nothing")

	require.Greater(t, lineOf([]Mark{no(1), no(0.5)}), float32(0.5), "rejected articles push the line above them")
	require.Less(t, lineOf([]Mark{yes(-1), yes(-0.5)}), float32(-0.5), "wanted articles pull it below them")

	one := lineOf([]Mark{yes(-3.2)})
	require.Less(t, one, float32(-1), "a single mark counts,")
	require.Greater(t, one, float32(-2), "but does not open the topic to everything")

	between := lineOf([]Mark{yes(2), yes(1.5), no(-1), no(0.2)})
	require.Greater(t, between, float32(0.2))
	require.Less(t, between, float32(1.5))

	strict := make([]Mark, 200)
	for i := range strict {
		strict[i] = no(13.8)
	}
	require.InDelta(t, lineLimit, lineOf(strict), 1e-3, "it never goes further than its limit")

	// The least of the sum, found by trying every line.
	marks := []Mark{yes(0.4), yes(-1.2), no(0.9), no(-0.3), yes(3)}
	cost := func(line float64) float64 {
		s := line * line / 4
		for _, m := range marks {
			y := -1.0
			if m.Relevant {
				y = 1
			}
			s += math.Log(1 + math.Exp(-y*(float64(*m.Margin)-line)))
		}
		return s
	}
	best := -4.0
	for l := -4.0; l <= 4; l += 0.001 {
		if cost(l) < cost(best) {
			best = l
		}
	}
	require.InDelta(t, best, lineOf(marks), 2e-3)
}
