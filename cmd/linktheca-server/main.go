package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	linktheca "github.com/ismd/linktheca"
	"github.com/ismd/linktheca/internal/core/config"
	"github.com/ismd/linktheca/internal/core/content"
	"github.com/ismd/linktheca/internal/core/db"
	"github.com/ismd/linktheca/internal/core/llama"
	"github.com/ismd/linktheca/internal/core/logging"
	"github.com/ismd/linktheca/internal/core/netsafe"
	"github.com/ismd/linktheca/internal/radar"
	"github.com/ismd/linktheca/internal/radar/crawler"
	"github.com/ismd/linktheca/internal/radar/jobs"
	"github.com/ismd/linktheca/internal/server"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
)

func main() {
	if err := run(); err != nil {
		slog.Error("startup failed", "err", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	logger := logging.New(os.Stdout, cfg.LogFormat, cfg.LogLevel)
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := db.NewPool(ctx, cfg.DBDSN)
	if err != nil {
		return err
	}
	defer pool.Close()

	if err := migrate(ctx, pool, cfg.RadarEnabled); err != nil {
		return err
	}
	logger.Info("migrations applied")

	var radarDeps *server.RadarDeps
	stopRadar := func() {}
	if cfg.RadarEnabled {
		if radarDeps, stopRadar, err = startRadar(ctx, cfg, pool); err != nil {
			return err
		}
	}

	srv := server.New(server.Deps{
		Config: cfg,
		Logger: logger,
		DB:     pool,
		Radar:  radarDeps,
	})

	errCh := make(chan error, 1)
	go func() {
		logger.Info("http server starting", "addr", cfg.HTTPAddr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutdown signal received")
	case err := <-errCh:
		return err
	}

	// Together the two stay below the ten seconds Docker gives a container.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err = srv.Shutdown(shutdownCtx)
	stopRadar()
	if err != nil {
		return err
	}
	logger.Info("stopped")

	return nil
}

// migrate brings the database up to date. River keeps its own tables.
func migrate(ctx context.Context, pool *pgxpool.Pool, withRiver bool) error {
	return db.WithMigrationLock(ctx, pool, func() error {
		if err := db.Migrate(ctx, pool, linktheca.MigrationsFS, "migrations"); err != nil {
			return err
		}
		if !withRiver {
			return nil
		}

		mig, err := rivermigrate.New(riverpgxv5.New(pool), nil)
		if err != nil {
			return fmt.Errorf("river migrate new: %w", err)
		}
		if _, err := mig.Migrate(ctx, rivermigrate.DirectionUp, nil); err != nil {
			return fmt.Errorf("river migrate: %w", err)
		}

		return nil
	})
}

// startRadar starts the workers of the queues this process works on. The
// function it returns stops them.
func startRadar(ctx context.Context, cfg *config.Config, pool *pgxpool.Pool) (*server.RadarDeps, func(), error) {
	queues, err := jobs.SelectQueues(cfg.RadarQueues, map[string]int{
		jobs.QueueDefault: cfg.RadarMaxWorkers,
		jobs.QueueFetch:   cfg.RadarFetchWorkers,
		jobs.QueueModels:  cfg.RadarModelWorkers,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("LINKTHECA_RADAR_QUEUES: %w", err)
	}

	models := llama.New(cfg.RadarModelsURL, cfg.RadarModelsTimeout)
	var judge radar.Judge = radar.ScoreJudge{}
	if cfg.RadarJudgeEnabled {
		judge = radar.NewLlamaJudge(models)
	}
	if queues[jobs.QueueModels] > 0 {
		checkModels(ctx, cfg, models)
	}

	// Feed URLs and the links inside feeds are untrusted: any user can
	// add a personal feed.
	fetchClient := netsafe.NewClient(netsafe.Options{
		Timeout:      30 * time.Second,
		AllowPrivate: cfg.FetchAllowPrivateNetworks,
	})

	store := radar.NewStore(pool)
	bundle := jobs.Build(jobs.Deps{
		Store:     store,
		Matcher:   radar.NewMatcher(store, radar.NewLlamaEmbedder(models), judge, cfg.RadarContentRetention),
		Fetcher:   crawler.NewHTTPFetcher(fetchClient),
		Contents:  content.NewStore(pool),
		Extractor: content.NewExtractor(fetchClient),
		Robots:    crawler.NewRobots(fetchClient),
		Pacer:     crawler.NewHostPacer(cfg.RadarFetchHostInterval),
	}, jobs.Config{
		SchedulerInterval: cfg.RadarSchedulerInterval,
		FetchContent:      cfg.RadarFetchContent,
		ContentRetention:  cfg.RadarContentRetention,
		ModelsTimeout:     cfg.RadarModelsTimeout,
	})

	client, err := jobs.NewClient(pool, bundle, queues)
	if err != nil {
		return nil, nil, fmt.Errorf("river new client: %w", err)
	}
	bundle.WireInserter(client)

	stop := func() {}
	if len(queues) > 0 {
		// Not the context of the shutdown signal: it would cut off jobs that
		// are about to finish.
		if err := client.Start(context.WithoutCancel(ctx)); err != nil {
			return nil, nil, fmt.Errorf("river start: %w", err)
		}
		stop = func() { stopWorkers(client) }
	}

	return &server.RadarDeps{Queue: jobs.NewQueue(client), Judge: judge}, stop, nil
}

// checkModels warns when the models server is not there or was set up without
// a model Radar needs. Jobs wait for it, so it may as well come up later.
func checkModels(ctx context.Context, cfg *config.Config, models *llama.Client) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	names, err := models.Models(ctx)
	if err != nil {
		slog.Warn("the models server does not answer yet, Radar waits for it", "url", cfg.RadarModelsURL, "err", err)
		return
	}

	needed := []string{radar.SearchModel}
	if cfg.RadarJudgeEnabled {
		needed = append(needed, radar.JudgeModel)
	}
	for _, name := range needed {
		if !slices.Contains(names, name) {
			slog.Warn("the models server lacks a model", "url", cfg.RadarModelsURL, "model", name, "has", names)
		}
	}
}

// stopWorkers lets running jobs finish for a moment and then cuts them off.
// Asking a model can take longer than a shutdown may; such a job goes on after
// the restart.
func stopWorkers(client *river.Client[pgx.Tx]) {
	soft, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := client.Stop(soft); err == nil {
		return
	}

	hard, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if err := client.StopAndCancel(hard); err != nil {
		slog.Warn("river stop", "err", err)
	}
}
