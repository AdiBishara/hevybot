package main

import (
	"context"
	"log/slog"
	"os"

	"github.com/joho/godotenv"

	"github.com/AdiBishara/hevybot/internal/config"
	"github.com/AdiBishara/hevybot/internal/db"
	"github.com/AdiBishara/hevybot/internal/sync"
)

func main() {
	_ = godotenv.Load() // local .env, same as cmd/bot and cmd/worker

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	logger.Info("starting historical data sync...")

	// 1. Load configuration (uses Koyeb env vars)
	cfg, err := config.Load()
	if err != nil {
		logger.Error("failed to load config", "error", err)
		os.Exit(1)
	}
	if cfg.HevyAPIKey == "" {
		logger.Error("HEVY_API_KEY is required for the backfill")
		os.Exit(1)
	}

	// 2. Connect to Database
	store, err := db.NewTursoStore(cfg.TursoDBURL, cfg.TursoAuthToken)
	if err != nil {
		logger.Error("failed to connect to turso", "error", err)
		os.Exit(1)
	}
	logger.Info("connected to turso database successfully")

	ctx := context.Background()
	// 3. Paginate through Hevy API via shared sync logic
	totalSynced, err := sync.HevyBackfill(ctx, logger, cfg.HevyAPIKey, store)
	if err != nil {
		logger.Error("backfill failed", "error", err)
		os.Exit(1)
	}

	logger.Info("sync finished successfully", "total_workouts_synced", totalSynced)
}
