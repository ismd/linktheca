package config

import (
	"errors"
	"fmt"
	"time"

	"github.com/caarlos0/env/v11"
)

type Config struct {
	HTTPAddr string `env:"LINKTHECA_HTTP_ADDR" envDefault:":8080"`
	// SiteEnabled serves the API. Off, the process only works on Radar's
	// queues and answers /healthz: a worker node next to one with the site.
	SiteEnabled bool `env:"LINKTHECA_SITE_ENABLED" envDefault:"true"`

	LogLevel  string `env:"LINKTHECA_LOG_LEVEL" envDefault:"info"`
	LogFormat string `env:"LINKTHECA_LOG_FORMAT" envDefault:"text"`

	DBDSN string `env:"LINKTHECA_DB_DSN,required"`

	// JWTSecret is required for the site and unused without it.
	JWTSecret     string        `env:"LINKTHECA_JWT_SECRET"`
	JWTAccessTTL  time.Duration `env:"LINKTHECA_JWT_ACCESS_TTL" envDefault:"15m"`
	JWTRefreshTTL time.Duration `env:"LINKTHECA_JWT_REFRESH_TTL" envDefault:"720h"`

	RegistrationEnabled bool `env:"LINKTHECA_REGISTRATION_ENABLED" envDefault:"true"`

	CORSOrigins []string `env:"LINKTHECA_CORS_ORIGINS" envSeparator:","`

	// MediaDir holds downloaded article assets. Images go to <MediaDir>/images.
	MediaDir string `env:"LINKTHECA_MEDIA_DIR" envDefault:"media"`

	// FetchAllowPrivateNetworks lets saved pages, feeds and images be fetched
	// from loopback, private and link-local addresses. Off by default: those
	// URLs come from users and feeds, and could otherwise probe the server's
	// own network.
	FetchAllowPrivateNetworks bool `env:"LINKTHECA_FETCH_ALLOW_PRIVATE_NETWORKS" envDefault:"false"`

	RadarEnabled           bool          `env:"LINKTHECA_RADAR_ENABLED" envDefault:"true"`
	RadarSchedulerInterval time.Duration `env:"LINKTHECA_RADAR_SCHEDULER_INTERVAL" envDefault:"5m"`
	RadarMaxWorkers        int           `env:"LINKTHECA_RADAR_MAX_WORKERS" envDefault:"5"`
	RadarMaxUserFeeds      int           `env:"LINKTHECA_RADAR_MAX_USER_FEEDS" envDefault:"20"`

	// RadarQueues are the queues this process works on: "all", "none", or
	// some of the names in jobs.Queues.
	RadarQueues []string `env:"LINKTHECA_RADAR_QUEUES" envSeparator:"," envDefault:"all"`

	// RadarModelsURL is the llama.cpp server that holds the search model and
	// the judge.
	RadarModelsURL string `env:"LINKTHECA_RADAR_MODELS_URL" envDefault:"http://localhost:8081"`
	// RadarModelsTimeout is how long one request to it may take, including
	// the time it needs to load a model.
	RadarModelsTimeout time.Duration `env:"LINKTHECA_RADAR_MODELS_TIMEOUT" envDefault:"3m"`
	// RadarModelWorkers is how many requests are sent to it at once. A model
	// works through one at a time; raise it for a server set up for more.
	RadarModelWorkers int `env:"LINKTHECA_RADAR_MODEL_WORKERS" envDefault:"1"`
	// RadarJudgeEnabled has a second model read the articles before they are
	// shown. Off, Radar takes far less memory and makes far more mistakes.
	RadarJudgeEnabled bool `env:"LINKTHECA_RADAR_JUDGE_ENABLED" envDefault:"true"`

	// RadarFetchContent downloads the page behind each finding, so that topics
	// go by its text instead of the feed's summary.
	RadarFetchContent bool `env:"LINKTHECA_RADAR_FETCH_CONTENT" envDefault:"true"`
	// RadarFetchWorkers is how many pages are downloaded at once.
	RadarFetchWorkers int `env:"LINKTHECA_RADAR_FETCH_WORKERS" envDefault:"3"`
	// RadarFetchHostInterval is the least time between two downloads from
	// the same site.
	RadarFetchHostInterval time.Duration `env:"LINKTHECA_RADAR_FETCH_HOST_INTERVAL" envDefault:"2s"`
	// RadarContentRetention is how long downloaded pages of findings that no
	// topic shows are kept, and for how long a topic reads every article close
	// to it (see radar.Reach). Pages of matches and saved pages are kept for
	// good.
	RadarContentRetention time.Duration `env:"LINKTHECA_RADAR_CONTENT_RETENTION" envDefault:"336h"`
}

func Load() (*Config, error) {
	var cfg Config

	if err := env.Parse(&cfg); err != nil {
		return nil, fmt.Errorf("parse env: %w", err)
	}

	if cfg.SiteEnabled && len(cfg.JWTSecret) < 32 {
		return nil, errors.New("LINKTHECA_JWT_SECRET must be at least 32 bytes")
	}
	if !cfg.SiteEnabled && !cfg.RadarEnabled {
		return nil, errors.New("nothing to run: both LINKTHECA_SITE_ENABLED and LINKTHECA_RADAR_ENABLED are off")
	}

	return &cfg, nil
}
