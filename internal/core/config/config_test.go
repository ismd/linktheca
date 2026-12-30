package config_test

import (
	"testing"
	"time"

	"github.com/ismd/linktheca/internal/core/config"
	"github.com/stretchr/testify/require"
)

func TestLoadFromEnv(t *testing.T) {
	t.Setenv("LINKTHECA_HTTP_ADDR", ":9999")
	t.Setenv("LINKTHECA_DB_DSN", "postgres://u:p@h:5432/db")
	t.Setenv("LINKTHECA_JWT_SECRET", "testsecret-with-enough-bytes-to-pass-checks")
	t.Setenv("LINKTHECA_JWT_ACCESS_TTL", "5m")
	t.Setenv("LINKTHECA_JWT_REFRESH_TTL", "24h")
	t.Setenv("LINKTHECA_REGISTRATION_ENABLED", "false")
	t.Setenv("LINKTHECA_LOG_LEVEL", "debug")
	t.Setenv("LINKTHECA_LOG_FORMAT", "json")
	t.Setenv("LINKTHECA_MEDIA_DIR", "/var/lib/linktheca/media")
	t.Setenv("LINKTHECA_RADAR_MAX_USER_FEEDS", "5")
	t.Setenv("LINKTHECA_FETCH_ALLOW_PRIVATE_NETWORKS", "true")

	cfg, err := config.Load()
	require.NoError(t, err)

	require.Equal(t, "/var/lib/linktheca/media", cfg.MediaDir)

	require.Equal(t, ":9999", cfg.HTTPAddr)
	require.Equal(t, "postgres://u:p@h:5432/db", cfg.DBDSN)
	require.Equal(t, "testsecret-with-enough-bytes-to-pass-checks", cfg.JWTSecret)
	require.Equal(t, 5*time.Minute, cfg.JWTAccessTTL)
	require.Equal(t, 24*time.Hour, cfg.JWTRefreshTTL)
	require.False(t, cfg.RegistrationEnabled)
	require.Equal(t, "debug", cfg.LogLevel)
	require.Equal(t, "json", cfg.LogFormat)
	require.Equal(t, 5, cfg.RadarMaxUserFeeds)
	require.True(t, cfg.FetchAllowPrivateNetworks)
}

func TestLoadRequiresJWTSecret(t *testing.T) {
	// Clear required var and make sure Load fails
	t.Setenv("LINKTHECA_JWT_SECRET", "")
	t.Setenv("LINKTHECA_DB_DSN", "postgres://localhost/x")

	_, err := config.Load()
	require.Error(t, err)
}

func TestLoadDefaults(t *testing.T) {
	t.Setenv("LINKTHECA_JWT_SECRET", "a-strong-secret-at-least-32-bytes-long")
	t.Setenv("LINKTHECA_DB_DSN", "postgres://localhost/x")

	cfg, err := config.Load()
	require.NoError(t, err)

	require.Equal(t, ":8080", cfg.HTTPAddr)
	require.Equal(t, 15*time.Minute, cfg.JWTAccessTTL)
	require.Equal(t, 720*time.Hour, cfg.JWTRefreshTTL)
	require.True(t, cfg.RegistrationEnabled)
	require.Equal(t, "info", cfg.LogLevel)
	require.Equal(t, "text", cfg.LogFormat)
	require.Equal(t, "media", cfg.MediaDir)
	require.False(t, cfg.FetchAllowPrivateNetworks)
}

func TestLoad_RadarDefaults(t *testing.T) {
	t.Setenv("LINKTHECA_DB_DSN", "postgres://x:y@localhost:5432/z?sslmode=disable")
	t.Setenv("LINKTHECA_JWT_SECRET", "dev-only-secret-that-is-at-least-32-bytes-long")

	cfg, err := config.Load()
	require.NoError(t, err)

	require.True(t, cfg.SiteEnabled)
	require.True(t, cfg.RadarEnabled)
	require.Equal(t, []string{"all"}, cfg.RadarQueues)
	require.Equal(t, "http://localhost:8081", cfg.RadarModelsURL)
	require.Equal(t, 3*time.Minute, cfg.RadarModelsTimeout)
	require.Equal(t, 1, cfg.RadarModelWorkers)
	require.True(t, cfg.RadarJudgeEnabled)
	require.Equal(t, 5*time.Minute, cfg.RadarSchedulerInterval)
	require.Equal(t, 5, cfg.RadarMaxWorkers)
	require.Equal(t, 20, cfg.RadarMaxUserFeeds)
	require.True(t, cfg.RadarFetchContent)
	require.Equal(t, 3, cfg.RadarFetchWorkers)
	require.Equal(t, 2*time.Second, cfg.RadarFetchHostInterval)
	require.Equal(t, 14*24*time.Hour, cfg.RadarContentRetention)
}

// A worker node has no users, so it needs no secret for their tokens.
func TestLoad_WorkerNode(t *testing.T) {
	t.Setenv("LINKTHECA_DB_DSN", "postgres://x:y@localhost:5432/z?sslmode=disable")
	t.Setenv("LINKTHECA_JWT_SECRET", "")
	t.Setenv("LINKTHECA_SITE_ENABLED", "false")
	t.Setenv("LINKTHECA_RADAR_QUEUES", "default,radar_models")

	cfg, err := config.Load()
	require.NoError(t, err)
	require.False(t, cfg.SiteEnabled)
	require.Equal(t, []string{"default", "radar_models"}, cfg.RadarQueues)

	t.Setenv("LINKTHECA_RADAR_ENABLED", "false")
	_, err = config.Load()
	require.ErrorContains(t, err, "nothing to run")
}
