//go:build smoke

package jobs_test

import (
	"os"
	"testing"
	"time"

	"github.com/ismd/linktheca/internal/core/llama"
	"github.com/ismd/linktheca/internal/radar"
	"github.com/ismd/linktheca/internal/radar/jobs"
	"github.com/riverqueue/river"
	"github.com/stretchr/testify/require"
)

// TestSmoke_Pipeline takes a feed through the pipeline with the real models
// (make dev-db). The topic is the one the judge was brought in for: a post
// about BlackArch in Docker is about Docker images for pentest without naming
// them, one about smaller images only shares the word.
func TestSmoke_Pipeline(t *testing.T) {
	fx := newFixture(t)
	url := os.Getenv("LINKTHECA_RADAR_MODELS_URL")
	if url == "" {
		url = "http://localhost:8081"
	}
	models := llama.New(url, 3*time.Minute)
	fx.matcher = radar.NewMatcher(fx.store, radar.NewLlamaEmbedder(models), radar.NewLlamaJudge(models), window)

	topic := fx.topic(t, "Docker images for pentest")
	_, err := fx.matcher.CheckTopic(t.Context(), topic)
	require.NoError(t, err)

	scheduler := fx.cascade(t, `<?xml version="1.0"?>
<rss version="2.0"><channel><title>Coding Overhead</title>
<item><title>My CTF setup: BlackArch in Docker</title><link>https://news.example/post/1</link><guid>g1</guid>
<description>BlackArch is an Arch Linux based distribution with thousands of tools for penetration testers. I keep it
in a container, so that the tools I use for capture the flag games stay apart from my system. In this post I show
the Dockerfile, how to add tools to it, and how to share a folder with the host.</description></item>
<item><title>Making container images ten times smaller</title><link>https://news.example/post/2</link><guid>g2</guid>
<description>Our web shop is built from forty services, and pulling their Docker images took minutes on every deploy.
Here is how multi-stage builds, a smaller base image and fewer layers brought the largest one from two gigabytes to
under two hundred megabytes, and what that did to our deploy times.</description></item>
</channel></rss>`, nil)
	require.NoError(t, scheduler.Work(t.Context(), &river.Job[jobs.ScheduleCrawlsArgs]{}))
	require.Equal(t, []string{"My CTF setup: BlackArch in Docker"}, fx.shown(t, topic))
}
