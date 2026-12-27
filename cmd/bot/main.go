package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/joho/godotenv"

	"github.com/AdiBishara/hevybot/internal/ai"
	"github.com/AdiBishara/hevybot/internal/config"
	"github.com/AdiBishara/hevybot/internal/db"
	"github.com/AdiBishara/hevybot/internal/handlers"
	"github.com/AdiBishara/hevybot/internal/models"
	"github.com/AdiBishara/hevybot/internal/queue"
	"github.com/AdiBishara/hevybot/internal/telegram"
)

func main() {
	// Attempt to load .env file for local development (will silently ignore if not found on Koyeb)
	_ = godotenv.Load()

	// ── Structured logger (JSON in production, text locally via LOG_FORMAT=text) ──
	logger := newLogger()

	// ── Load and validate configuration from environment ──
	cfg, err := config.Load()
	if err != nil {
		logger.Error("failed to load config", "error", err)
		os.Exit(1)
	}

	// Without these secrets the webhooks accept requests from anyone.
	if cfg.HevyWebhookSecret == "" {
		logger.Warn("HEVY_WEBHOOK_SECRET not set — /webhooks/hevy accepts unsigned requests from anyone")
	}
	if cfg.TelegramWebhookSecret == "" {
		logger.Warn("TELEGRAM_WEBHOOK_SECRET not set — /webhooks/telegram accepts requests from anyone")
	}

	// ── Database Init & Migrations ──
	if err := db.RunMigrations(context.Background(), cfg.TursoDBURL, cfg.TursoAuthToken); err != nil {
		logger.Error("failed to run database migrations", "error", err)
		os.Exit(1)
	}
	store, err := db.NewTursoStore(cfg.TursoDBURL, cfg.TursoAuthToken)
	if err != nil {
		logger.Error("failed to connect to database", "error", err)
		os.Exit(1)
	}
	logger.Info("connected to turso database successfully")

	// ── AI & Telegram Clients ──
	aiClient := ai.NewGeminiClient(cfg.GeminiAPIKey, cfg.GeminiModel)
	tgClient := telegram.NewTelegramClient(cfg.TelegramBotToken)

	err = tgClient.SetMyCommands(context.Background(), []models.BotCommand{
		{Command: "start", Description: "Start the bot and sync history"},
		{Command: "stats", Description: "View your lifetime workout stats"},
		{Command: "lastworkout", Description: "View detailed stats of your last workout"},
		{Command: "musclegroup", Description: "Select a muscle to view your 1RM records"},
	})
	if err != nil {
		logger.Warn("failed to set telegram menu commands", "error", err)
	}

	// ── Redis Broker ──
	broker, err := queue.NewRedisBroker(cfg.RedisURL, logger)
	if err != nil {
		logger.Error("failed to connect to redis", "error", err)
		os.Exit(1)
	}
	defer broker.Close()
	logger.Info("connected to redis successfully", "url", cfg.RedisURL)

	if err := broker.EnsureGroup(context.Background()); err != nil {
		logger.Error("failed to create redis consumer group", "error", err)
		os.Exit(1)
	}

	// ── Optional in-process consumer ──
	// By default the bot is a pure publisher and the standalone `cmd/worker`
	// process consumes the queue (true separation of concerns). For a cheap
	// single-container deploy (e.g. Koyeb free tier) set RUN_WORKER_IN_PROCESS=true
	// to also run the consumer here. Don't enable this AND run a separate worker,
	// or you'll have two consumers splitting (and effectively halving) the throttle.
	consumerCancel := func() {}
	if os.Getenv("RUN_WORKER_IN_PROCESS") == "true" {
		processor := handlers.NewProcessor(logger, store, aiClient, tgClient, cfg.HevyAPIKey, cfg.TelegramChatID)
		var consumerCtx context.Context
		consumerCtx, consumerCancel = context.WithCancel(context.Background())
		go func() {
			// 12s throttle matches the Gemini free-tier rate limit (5 RPM = 1 req/12s)
			if err := broker.Consume(consumerCtx, processor.Handle, 12*time.Second); err != nil && consumerCtx.Err() == nil {
				logger.Error("consumer loop exited unexpectedly", "error", err)
			}
		}()
		logger.Info("redis consumer started (in-process)")
	} else {
		logger.Info("in-process consumer disabled; run cmd/worker to process jobs (set RUN_WORKER_IN_PROCESS=true to co-locate)")
	}

	// ── Instantiate handlers (thin publishers) ──
	hevyH := handlers.NewHevyHandler(logger, cfg.HevyWebhookSecret, broker)
	telegramH := handlers.NewTelegramHandler(logger, cfg.TelegramWebhookSecret, tgClient, store, aiClient, broker, cfg.AuthorizedChatIDs)

	// ── Router ──
	r := chi.NewRouter()

	// Global middleware
	r.Use(middleware.RequestID)                 // Injects X-Request-Id for tracing
	r.Use(middleware.RealIP)                    // Reads X-Forwarded-For (set by Koyeb's proxy)
	r.Use(middleware.Logger)                    // Structured access log per request
	r.Use(middleware.Recoverer)                 // Catches panics, returns 500, logs stack trace
	r.Use(middleware.Timeout(10 * time.Second)) // Hard deadline per request

	// Health-check — required by Koyeb's readiness probe
	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	// Webhook endpoints
	r.Post("/webhooks/hevy", hevyH.HandleWorkoutEvent)
	r.Post("/webhooks/telegram", telegramH.HandleUpdate)

	// ── HTTP server with graceful shutdown ──
	srv := &http.Server{
		Addr:         ":" + cfg.Port,
		Handler:      r,
		ReadTimeout:  5 * time.Second,
		WriteTimeout: 10 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	// Start in background goroutine
	go func() {
		logger.Info("server starting", "port", cfg.Port)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server error", "error", err)
			os.Exit(1)
		}
	}()

	// Block until SIGINT or SIGTERM (Koyeb sends SIGTERM on scale-to-zero)
	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	logger.Info("shutdown signal received — draining connections")

	// Stop the consumer first so no new jobs are picked up during shutdown.
	consumerCancel()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := srv.Shutdown(ctx); err != nil {
		logger.Error("forced shutdown", "error", err)
		os.Exit(1)
	}

	logger.Info("server stopped cleanly")
}

// newLogger returns a JSON logger for production and a human-readable one locally.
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
