package handlers

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/AdiBishara/hevybot/internal/ai"
	"github.com/AdiBishara/hevybot/internal/ai/prompts"
	"github.com/AdiBishara/hevybot/internal/db"
	"github.com/AdiBishara/hevybot/internal/models"
	"github.com/AdiBishara/hevybot/internal/sync"
	"github.com/AdiBishara/hevybot/internal/telegram"
)

type tgJob struct {
	ctx    context.Context
	chatID int64
	cmd    string
}

// TelegramHandler groups all dependencies needed by Telegram webhook handlers.
type TelegramHandler struct {
	logger        *slog.Logger
	webhookSecret string
	tgClient      telegram.Client
	dbStore       db.Store
	aiClient      ai.Client
	apiKey        string
	authorized    map[int64]bool
	jobQueue      chan tgJob
}

// NewTelegramHandler constructs a TelegramHandler with its dependencies.
// authorizedChatIDs restricts who can use the bot; an empty/nil slice leaves it open to all.
func NewTelegramHandler(logger *slog.Logger, webhookSecret string, tgClient telegram.Client, dbStore db.Store, aiClient ai.Client, apiKey string, authorizedChatIDs []int64) *TelegramHandler {
	authorized := make(map[int64]bool, len(authorizedChatIDs))
	for _, id := range authorizedChatIDs {
		authorized[id] = true
	}
	if len(authorized) == 0 {
		logger.Warn("telegram: no AUTHORIZED_CHAT_IDS configured — bot is open to ALL users (set AUTHORIZED_CHAT_IDS to restrict access)")
	}

	h := &TelegramHandler{
		logger:        logger,
		webhookSecret: webhookSecret,
		tgClient:      tgClient,
		dbStore:       dbStore,
		aiClient:      aiClient,
		apiKey:        apiKey,
		authorized:    authorized,
		jobQueue:      make(chan tgJob, 100),
	}
	go h.startWorker()
	return h
}

// isAuthorized reports whether the given chat may use the bot.
// When no allowlist is configured the bot is open to everyone.
func (h *TelegramHandler) isAuthorized(chatID int64) bool {
	if len(h.authorized) == 0 {
		return true
	}
	return h.authorized[chatID]
}

func (h *TelegramHandler) startWorker() {
	h.logger.Info("starting telegram throttling worker queue")
	for job := range h.jobQueue {
		h.logger.Info("worker picked up job", "chat_id", job.chatID)
		h.routeCommand(job.ctx, job.chatID, job.cmd)
		// Strict throttling: wait 12 seconds between jobs to enforce 5 Requests-Per-Minute limit
		// (5 RPM = 1 request per 12 seconds)
		time.Sleep(12 * time.Second)
	}
}

func (h *TelegramHandler) HandleUpdate(w http.ResponseWriter, r *http.Request) {
	if h.webhookSecret != "" {
		received := r.Header.Get("X-Telegram-Bot-Api-Secret-Token")
		// Constant-time comparison to avoid leaking the secret via timing.
		if subtle.ConstantTimeCompare([]byte(received), []byte(h.webhookSecret)) != 1 {
			h.logger.Warn("telegram: invalid webhook secret token")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}

	var update models.TelegramUpdate
	if err := json.NewDecoder(r.Body).Decode(&update); err != nil {
		h.logger.Error("telegram: failed to decode update", "error", err)
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	if update.CallbackQuery != nil {
		if update.CallbackQuery.From != nil && !h.isAuthorized(update.CallbackQuery.From.ID) {
			h.logger.Warn("telegram: rejected callback from unauthorized chat", "chat_id", update.CallbackQuery.From.ID)
			w.WriteHeader(http.StatusOK)
			return
		}
		ctx := context.Background()
		go h.handleCallbackQuery(ctx, update.CallbackQuery)
		w.WriteHeader(http.StatusOK)
		return
	}

	if update.Message == nil {
		w.WriteHeader(http.StatusOK)
		return
	}

	if !h.isAuthorized(update.Message.Chat.ID) {
		h.logger.Warn("telegram: rejected message from unauthorized chat", "chat_id", update.Message.Chat.ID)
		w.WriteHeader(http.StatusOK)
		return
	}

	h.logger.Info("telegram: received message",
		"update_id", update.UpdateID,
		"chat_id", update.Message.Chat.ID,
		"text", update.Message.Text,
		"has_video", update.Message.Video != nil,
	)

	chatID := update.Message.Chat.ID

	// Telegram bots can only download files up to 20 MB via getFile.
	const maxVideoBytes = 20 * 1024 * 1024

	if update.Message.Video != nil {
		if update.Message.Video.FileSize > maxVideoBytes {
			go h.tgClient.SendMessage(context.Background(), chatID, "That video is larger than 20MB, which is the limit I can download. Please send a shorter clip.")
		} else {
			go h.handleVideoFormCheck(context.Background(), chatID, update.Message.Video.FileID)
		}
		w.WriteHeader(http.StatusOK)
		return
	}

	if update.Message.Document != nil && strings.HasPrefix(update.Message.Document.MimeType, "video/") {
		if update.Message.Document.FileSize > maxVideoBytes {
			go h.tgClient.SendMessage(context.Background(), chatID, "That video is larger than 20MB, which is the limit I can download. Please send a shorter clip.")
		} else {
			go h.handleVideoFormCheck(context.Background(), chatID, update.Message.Document.FileID)
		}
		w.WriteHeader(http.StatusOK)
		return
	}

	text := strings.TrimSpace(update.Message.Text)

	if text == "" {
		w.WriteHeader(http.StatusOK)
		return
	}

	// Push text messages to the background queue to prevent 429 quota crashes.
	// Non-blocking: if the queue is full we tell the user instead of holding the
	// HTTP request open until the middleware timeout fires.
	select {
	case h.jobQueue <- tgJob{ctx: context.Background(), chatID: chatID, cmd: text}:
	default:
		h.logger.Warn("telegram: job queue full, dropping request", "chat_id", chatID)
		go h.tgClient.SendMessage(context.Background(), chatID, "I'm a bit busy right now — please try again in a moment.")
	}
	w.WriteHeader(http.StatusOK)
}

func (h *TelegramHandler) routeCommand(ctx context.Context, chatID int64, cmd string) {
	switch {
	case strings.HasPrefix(cmd, "/start"):
		h.handleStart(ctx, chatID)
	case strings.HasPrefix(cmd, "/stats"):
		h.handleStats(ctx, chatID)
	case strings.HasPrefix(cmd, "/backfill"):
		h.handleBackfill(ctx, chatID)
	case strings.HasPrefix(cmd, "/lastworkout"):
		h.handleLastWorkout(ctx, chatID)
	case strings.HasPrefix(cmd, "/musclegroup"):
		h.handleMuscleGroup(ctx, chatID)
	default:
		h.handleFreeText(ctx, chatID, cmd)
	}
}

func (h *TelegramHandler) handleStart(ctx context.Context, chatID int64) {
	h.tgClient.SendMessage(ctx, chatID, "Welcome to HevyBot! Your workout data is actively syncing.\n\nTry /stats or /lastworkout, or ask me a fitness question!")
}

func (h *TelegramHandler) handleStats(ctx context.Context, chatID int64) {
	stats, err := h.dbStore.GetStats(ctx)
	if err != nil {
		h.logger.Error("failed to get stats", "error", err)
		h.tgClient.SendMessage(ctx, chatID, "Sorry, I couldn't fetch your stats right now.")
		return
	}
	
	var b strings.Builder
	b.WriteString(fmt.Sprintf("*Lifetime Stats*\n\nTotal Workouts: *%d*\nTotal Volume: *%.1f kg*\n\n", stats.TotalWorkouts, stats.TotalVolume))
	b.WriteString("*Muscle Group Training Frequency:*\n")
	for muscle, count := range stats.MuscleCounts {
		if count > 0 {
			b.WriteString(fmt.Sprintf("- %s: %d exercises logged\n", muscle, count))
		}
	}
	h.tgClient.SendMessage(ctx, chatID, b.String())
}

func (h *TelegramHandler) handleBackfill(ctx context.Context, chatID int64) {
	h.tgClient.SendMessage(ctx, chatID, "Starting historical backfill... this might take a minute.")
	totalSynced, err := sync.HevyBackfill(ctx, h.logger, h.apiKey, h.dbStore)
	if err != nil {
		h.logger.Error("backfill failed", "error", err)
		h.tgClient.SendMessage(ctx, chatID, "Backfill encountered an error. Check logs for details.")
	} else {
		h.tgClient.SendMessage(ctx, chatID, fmt.Sprintf("Backfill complete! Synced %d historical workouts.", totalSynced))
	}
}

func (h *TelegramHandler) handleLastWorkout(ctx context.Context, chatID int64) {
	stats, err := h.dbStore.GetLastWorkoutDetailed(ctx)
	if err != nil {
		h.logger.Error("failed to get last workout", "error", err)
		h.tgClient.SendMessage(ctx, chatID, "Sorry, I couldn't fetch your last workout.")
		return
	}
	if stats == nil {
		h.tgClient.SendMessage(ctx, chatID, "You haven't logged any workouts yet!")
		return
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("*Last Workout: %s*\n", stats.Title))
	b.WriteString(fmt.Sprintf("Date: %s\n", stats.StartTime))
	b.WriteString(fmt.Sprintf("Volume: *%.1f kg*\n", stats.Volume))
	b.WriteString(fmt.Sprintf("Sets: %d\n\n", stats.Sets))
	b.WriteString("*Exercises Performed:*\n")
	for _, ex := range stats.Exercises {
		b.WriteString(fmt.Sprintf("- %s\n", ex))
	}

	aiPrompt := fmt.Sprintf(prompts.NextWorkoutSuggestion, stats.Volume, stats.Sets, strings.Join(stats.Exercises, ", "))
	suggestion, aiErr := h.aiClient.Chat(ctx, aiPrompt)
	if aiErr == nil && suggestion != "" {
		b.WriteString("\n*Coach's Suggestion for Next Time:*\n")
		b.WriteString(suggestion)
	}

	h.tgClient.SendMessage(ctx, chatID, b.String())
}

func (h *TelegramHandler) handleMuscleGroup(ctx context.Context, chatID int64) {
	keyboard := map[string]interface{}{
		"inline_keyboard": [][]map[string]string{
			{
				{"text": "Chest", "callback_data": "muscle:Chest"},
				{"text": "Back", "callback_data": "muscle:Back"},
			},
			{
				{"text": "Legs", "callback_data": "muscle:Legs"},
				{"text": "Arms", "callback_data": "muscle:Arms"},
			},
			{
				{"text": "Shoulders", "callback_data": "muscle:Shoulders"},
				{"text": "Core", "callback_data": "muscle:Core"},
			},
		},
	}
	h.tgClient.SendKeyboard(ctx, chatID, "Select a muscle group to view your total lifetime volume:", keyboard)
}

func (h *TelegramHandler) handleFreeText(ctx context.Context, chatID int64, cmd string) {
	h.logger.Info("routing free text to intent classifier", "text", cmd)

	intent, err := h.aiClient.ClassifyIntent(ctx, cmd)
	if err != nil {
		h.logger.Error("failed to classify intent", "error", err)
		intent = "GENERAL"
	}
	h.logger.Info("intent classified", "intent", intent)

	var prompt string
	switch intent {
	case "ROUTINE_GEN":
		recentWorkouts, _ := h.dbStore.GetRecentWorkoutsDetailed(ctx, 10)
		var hist strings.Builder
		if len(recentWorkouts) > 0 {
			for _, w := range recentWorkouts {
				hist.WriteString(fmt.Sprintf("- %s (%s): %s\n", w.Title, w.StartTime, strings.Join(w.Exercises, ", ")))
			}
		} else {
			hist.WriteString("(No recent workouts found in database)\n")
		}
		prompt = fmt.Sprintf(prompts.SystemRoutineGen, hist.String())
	case "AUDIBLE":
		recentWorkouts, _ := h.dbStore.GetRecentWorkoutsDetailed(ctx, 10)
		var hist strings.Builder
		if len(recentWorkouts) > 0 {
			for _, w := range recentWorkouts {
				hist.WriteString(fmt.Sprintf("- %s (%s): %s\n", w.Title, w.StartTime, strings.Join(w.Exercises, ", ")))
			}
		} else {
			hist.WriteString("(No recent workouts found in database)\n")
		}
		prompt = fmt.Sprintf(prompts.SystemAudible, hist.String())
	case "ANALYTICS":
		stats, _ := h.dbStore.GetStats(ctx)
		var hist strings.Builder
		if stats != nil {
			hist.WriteString(fmt.Sprintf("Total Workouts: %d\nTotal Volume: %.1f kg\n", stats.TotalWorkouts, stats.TotalVolume))
			for m, c := range stats.MuscleCounts {
				if c > 0 {
					hist.WriteString(fmt.Sprintf("- %s exercises logged: %d\n", m, c))
				}
			}
		}
		prompt = fmt.Sprintf(prompts.SystemAnalytics, hist.String())
	case "FORM_CHECK":
		prompt = prompts.SystemFormCheck
	case "NUTRITION":
		prompt = prompts.SystemNutrition
	case "MOTIVATION":
		prompt = prompts.SystemMotivation
	default:
		prompt = prompts.SystemGeneral
	}

	prompt += "\n\nUser's Message: " + cmd
	
	h.logger.Info("sending generated prompt to gemini chat", "intent", intent, "prompt_length", len(prompt))

	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		port := os.Getenv("PORT")
		if port == "" {
			port = "8080"
		}
		for {
			select {
			case <-ticker.C:
				if resp, err := http.Get(fmt.Sprintf("http://localhost:%s/health", port)); err == nil {
					resp.Body.Close()
				}
			case <-done:
				return
			}
		}
	}()

	response, err := h.aiClient.Chat(ctx, prompt)
	close(done)
	
	h.logger.Info("received response from gemini chat", "error_present", err != nil, "response_length", len(response))
	
	if err != nil {
		h.logger.Error("failed to generate answer from gemini", "error", err)
		h.tgClient.SendMessage(ctx, chatID, "I'm having trouble thinking right now. Try again later.")
		return
	}
	h.tgClient.SendMessage(ctx, chatID, response)
}

func (h *TelegramHandler) handleCallbackQuery(ctx context.Context, cb *models.TelegramCallbackQuery) {
	h.logger.Info("processing callback query", "callback_id", cb.ID, "data", cb.Data)

	if cb.From == nil {
		h.logger.Error("callback query missing From field")
		return
	}

	if err := h.tgClient.AnswerCallbackQuery(ctx, cb.ID); err != nil {
		h.logger.Error("failed to answer callback query", "error", err)
	}

	chatID := cb.From.ID

	if strings.HasPrefix(cb.Data, "muscle:") {
		muscle := strings.TrimPrefix(cb.Data, "muscle:")
		rms, err := h.dbStore.GetMuscleGroup1RM(ctx, muscle)
		if err != nil {
			h.logger.Error("failed to get muscle 1rm", "muscle", muscle, "error", err)
			h.tgClient.SendMessage(ctx, chatID, fmt.Sprintf("Sorry, I couldn't calculate the 1RM for %s right now.", muscle))
			return
		}

		if len(rms) == 0 {
			h.tgClient.SendMessage(ctx, chatID, fmt.Sprintf("*%s 1RM Records*\n\nYou haven't logged any %s exercises yet!", muscle, muscle))
			return
		}

		var b strings.Builder
		b.WriteString(fmt.Sprintf("*%s 1RM Records*\n\n", muscle))
		for _, rm := range rms {
			b.WriteString(fmt.Sprintf("• %s: *%.1f kg* (1RM) | *%.1f kg* (Max)\n", rm.Title, rm.OneRM, rm.MaxWeight))
		}

		h.tgClient.SendMessage(ctx, chatID, b.String())
	}
}

func (h *TelegramHandler) handleVideoFormCheck(ctx context.Context, chatID int64, fileID string) {
	h.tgClient.SendMessage(ctx, chatID, "Downloading video from Telegram...")
	
	// Get file path from Telegram
	filePath, err := h.tgClient.GetFileURL(ctx, fileID)
	if err != nil {
		h.logger.Error("failed to get file url", "error", err)
		h.tgClient.SendMessage(ctx, chatID, "Failed to fetch video from Telegram.")
		return
	}

	// Stream video directly from Telegram to Gemini (no full buffer in memory)
	videoStream, videoSize, err := h.tgClient.DownloadFile(ctx, filePath)
	if err != nil {
		h.logger.Error("failed to download video", "error", err)
		h.tgClient.SendMessage(ctx, chatID, "Failed to download the video. Is it larger than 20MB?")
		return
	}
	defer videoStream.Close()

	h.tgClient.SendMessage(ctx, chatID, "Streaming video to AI for analysis (this takes ~15 seconds)...")

	// Upload to Gemini — bytes flow straight from the Telegram stream
	fileURI, err := h.aiClient.UploadVideo(ctx, videoStream, videoSize)
	if err != nil {
		h.logger.Error("failed to upload video to gemini", "error", err)
		h.tgClient.SendMessage(ctx, chatID, "Failed to process video with AI.")
		return
	}

	// Analyze Form
	feedback, err := h.aiClient.AnalyzeForm(ctx, fileURI)
	if err != nil {
		h.logger.Error("failed to analyze form", "error", err)
		h.tgClient.SendMessage(ctx, chatID, "Failed to generate form feedback.")
		return
	}

	h.tgClient.SendMessage(ctx, chatID, "*Form Check Complete:*\n\n"+feedback)
}
