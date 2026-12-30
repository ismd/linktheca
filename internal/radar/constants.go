package radar

import (
	_ "embed"
	"encoding/binary"
	"math"
)

// VectorDim is how many numbers a vector has. The search model gives 2,048 and
// is trained so that the first 1,024 stand on their own.
const VectorDim = 1024

// constants.bin holds two vectors of little-endian float32, one after the
// other. They belong to the search model and to the texts it is given; another
// model needs its own.
//
//   - The mean of 101 reference topics, from Formula 1 to functional
//     programming: "a topic in general". Subtracting it from a topic discounts
//     articles that are close to every topic. The list is in
//     constants_smoke_test.go, which checks this vector against the model.
//   - The mean of about 3,100 articles from 100 feeds. Subtracting it from an
//     article discounts what all articles have in common. It is not taken from
//     the instance's own feeds: when they share one subject, that subject would
//     be subtracted too, and its articles would no longer be found.
//
//go:embed constants.bin
var constantsFile []byte

var (
	meanTopic   = readVector(constantsFile, 0)
	meanArticle = readVector(constantsFile, 1)
)

func readVector(b []byte, n int) []float32 {
	const size = 4

	out := make([]float32, VectorDim)
	for i := range out {
		at := (n*VectorDim + i) * size
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[at : at+size]))
	}

	return out
}

// MeanTopic returns the vector of a topic in general.
func MeanTopic() []float32 { return append([]float32(nil), meanTopic...) }

// MeanArticle returns the vector of an average article.
func MeanArticle() []float32 { return append([]float32(nil), meanArticle...) }
