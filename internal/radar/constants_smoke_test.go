//go:build smoke

package radar

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/ismd/linktheca/internal/core/llama"
	"github.com/stretchr/testify/require"
)

// referenceTopics are topics people follow on a news radar, spread over many
// fields. Their mean vector is the first half of constants.bin.
var referenceTopics = []string{
	"Formula 1 racing results", "Climate change and extreme weather", "Startup funding rounds",
	"Bitcoin price", "Space telescopes and astronomy", "Chess", "Electric cars and Tesla",
	"Smartphone reviews", "Video game releases", "Machine learning research papers",
	"Cooking recipes", "Interest rates and the Federal Reserve", "Housing market",
	"Open source licensing", "Database performance tuning", "Web browser updates",
	"Cybersecurity breaches and ransomware", "Privacy regulation and GDPR",
	"Mechanical keyboards", "Photography and cameras", "Music streaming",
	"Movies and box office", "Football transfers", "Olympic games", "Archaeology discoveries",
	"Quantum computing", "Semiconductor manufacturing and TSMC", "Programming language design",
	"Functional programming", "Compilers and interpreters", "Operating systems",
	"Cloud computing pricing", "Email and spam", "Typography and fonts", "Urban planning",
	"Public transport", "Aviation and airlines", "Shipping and logistics",
	"Agriculture technology", "Biology and genetics", "Neuroscience", "Mental health",
	"Sleep research", "Nutrition science", "Education and universities",
	"Job market for software engineers", "Layoffs at tech companies",
	"Antitrust cases against big tech", "Social media moderation", "Wikipedia",
	"Retro computing", "Amateur radio", "3D printing", "Home networking and routers",
	"Self-hosting software", "Personal finance and investing",
	"Productivity and note-taking apps", "Mathematics and proofs", "Physics discoveries",
	"Batteries and energy storage", "Solar power", "Water and drought", "Wildfires",
	"Earthquakes", "Pandemics and vaccines", "Cancer research", "Longevity and aging",
	"Board games", "Japanese culture", "Books and literature", "History of computing",
	"Design systems and UI design", "CSS and frontend development", "JavaScript frameworks",
	"Python packaging", "Go programming language", "Java and the JVM", "Data visualization",
	"Maps and GIS", "Satellite internet", "Drones", "Robotics", "Self-driving cars",
	"AI chatbots and large language models", "Image generation models",
	"Copyright and AI training data", "Elections and politics", "War in Ukraine",
	"China economy", "European Union policy", "India technology sector", "Africa startups",
	"Ocean exploration", "Birds and wildlife", "Dogs and pets", "Coffee", "Wine",
	"Running and fitness", "Cycling races", "Mountaineering", "Sailing",
}

// The shipped constant is what the running model makes of the reference
// topics. When this fails, the model or the text a topic is embedded from has
// changed, and every score with it. It needs the real models (make dev-db).
func TestSmoke_MeanTopicBelongsToTheModel(t *testing.T) {
	url := os.Getenv("LINKTHECA_RADAR_MODELS_URL")
	if url == "" {
		url = "http://localhost:8081"
	}
	embedder := NewLlamaEmbedder(llama.New(url, 3*time.Minute))

	mean := make([]float32, VectorDim)
	for _, topic := range referenceTopics {
		vec, err := embedder.Embed(context.Background(), TopicText(topic))
		require.NoError(t, err)
		for i := range vec {
			mean[i] += vec[i] / float32(len(referenceTopics))
		}
	}

	require.Len(t, referenceTopics, 101)
	require.InDelta(t, 1, cosine(mean, meanTopic), 1e-3)
}
