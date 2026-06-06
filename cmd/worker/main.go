// cmd/worker is a standalone consumer binary that reads jobs from the Redis
// stream and processes them. It shares the same Processor logic as the in-process
// consumer in cmd/bot, but runs as a separate process for independent scaling.
//
// Deployment: build with `go build -o /worker ./cmd/worker` and run alongside
// the bot, or use docker-compose to run both services.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/joho/godotenv"

	"github.com/AdiBishara/hevybot/internal/ai"
	"github.com/AdiBishara/hevybot/internal/config"
	"github.com/AdiBishara/hevybot/internal/db"
	"github.com/AdiBishara/hevybot/internal/handlers"
	"github.com/AdiBishara/hevybot/internal/queue"
	"github.com/AdiBishara/hevybot/internal/telegram"
)

func main() {
	_ = godotenv.Load()

	logger := newLogger()

	cfg, err := config.Load()
	if err != nil {
		logger.Error("failed to load config", "error", err)
		os.Exit(1)
	}

	// ── Database ──
	store, err := db.NewTursoStore(cfg.TursoDBURL, cfg.TursoAuthToken)
	if err != nil {
		logger.Error("failed to connect to database", "error", err)
		os.Exit(1)
	}
	logger.Info("connected to turso database")

	// ── Clients ──
	aiClient := ai.NewGeminiClient(cfg.GeminiAPIKey, cfg.GeminiModel)
	tgClient := telegram.NewTelegramClient(cfg.TelegramBotToken)

	// ── Redis Broker ──
	broker, err := queue.NewRedisBroker(cfg.RedisURL, logger)
	if err != nil {
		logger.Error("failed to connect to redis", "error", err)
		os.Exit(1)
	}
	defer broker.Close()

	if err := broker.EnsureGroup(context.Background()); err != nil {
		logger.Error("failed to create consumer group", "error", err)
		os.Exit(1)
	}

	// ── Processor ──
	processor := handlers.NewProcessor(logger, store, aiClient, tgClient, cfg.HevyAPIKey, cfg.TelegramChatID)

	// ── Run consumer until shutdown ──
	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		quit := make(chan os.Signal, 1)
		signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
		<-quit
		logger.Info("shutdown signal received")
		cancel()
	}()

	logger.Info("worker consumer starting")
	if err := broker.Consume(ctx, processor.Handle, 12*time.Second); err != nil && ctx.Err() == nil {
		logger.Error("consumer loop exited unexpectedly", "error", err)
		os.Exit(1)
	}

	logger.Info("worker stopped cleanly")
}

func newLogger() *slog.Logger {
	if os.Getenv("LOG_FORMAT") == "text" {
		return slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
			Level: slog.LevelDebug,
		}))
	}
	return slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
}
