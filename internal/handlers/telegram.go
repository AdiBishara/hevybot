package handlers

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"

	"github.com/AdiBishara/hevybot/internal/ai"
	"github.com/AdiBishara/hevybot/internal/db"
	"github.com/AdiBishara/hevybot/internal/models"
	"github.com/AdiBishara/hevybot/internal/queue"
	"github.com/AdiBishara/hevybot/internal/telegram"
)

// TelegramHandler validates inbound Telegram updates and either publishes a
// job (for text commands) or handles lightweight work directly (callbacks, video).
type TelegramHandler struct {
	logger        *slog.Logger
	webhookSecret string
	tgClient      telegram.Client
	dbStore       db.Store
	aiClient      ai.Client
	authorized    map[int64]bool
	publisher     queue.Publisher
}

// NewTelegramHandler constructs a TelegramHandler with its dependencies.
// authorizedChatIDs restricts who can use the bot; an empty/nil slice leaves it open to all.
func NewTelegramHandler(logger *slog.Logger, webhookSecret string, tgClient telegram.Client, dbStore db.Store, aiClient ai.Client, publisher queue.Publisher, authorizedChatIDs []int64) *TelegramHandler {
	authorized := make(map[int64]bool, len(authorizedChatIDs))
	for _, id := range authorizedChatIDs {
		authorized[id] = true
	}
	if len(authorized) == 0 {
		logger.Warn("telegram: no AUTHORIZED_CHAT_IDS configured — bot is open to ALL users (set AUTHORIZED_CHAT_IDS to restrict access)")
	}

	return &TelegramHandler{
		logger:        logger,
		webhookSecret: webhookSecret,
		tgClient:      tgClient,
		dbStore:       dbStore,
		aiClient:      aiClient,
		authorized:    authorized,
		publisher:     publisher,
	}
}

// isAuthorized reports whether the given chat may use the bot.
// When no allowlist is configured the bot is open to everyone.
func (h *TelegramHandler) isAuthorized(chatID int64) bool {
	if len(h.authorized) == 0 {
		return true
	}
	return h.authorized[chatID]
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

	// Cap the request body to guard against memory-exhaustion DoS (updates are a few KB).
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	var update models.TelegramUpdate
	if err := json.NewDecoder(r.Body).Decode(&update); err != nil {
		h.logger.Error("telegram: failed to decode update", "error", err)
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	// Callback queries are lightweight DB lookups — handle directly in a goroutine.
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
		"text_len", len(update.Message.Text), // length only: message content stays out of logs
		"has_video", update.Message.Video != nil,
	)

	chatID := update.Message.Chat.ID

	// Telegram bots can only download files up to 20 MB via getFile.
	const maxVideoBytes = 20 * 1024 * 1024

	// Video form checks involve streaming and can't be serialized into a Redis job.
	// Handle directly in a goroutine.
	if update.Message.Video != nil {
		if update.Message.Video.FileSize > maxVideoBytes {
			go h.tgClient.SendMessage(context.Background(), chatID, "That video is larger than 20MB, which is the limit I can download. Please send a shorter clip.")
		} else {
			v := update.Message.Video
			go h.handleVideoFormCheck(context.Background(), chatID, v.FileID, v.MimeType, int64(v.FileSize))
		}
		w.WriteHeader(http.StatusOK)
		return
	}

	if update.Message.Document != nil && strings.HasPrefix(update.Message.Document.MimeType, "video/") {
		if update.Message.Document.FileSize > maxVideoBytes {
			go h.tgClient.SendMessage(context.Background(), chatID, "That video is larger than 20MB, which is the limit I can download. Please send a shorter clip.")
		} else {
			d := update.Message.Document
			go h.handleVideoFormCheck(context.Background(), chatID, d.FileID, d.MimeType, int64(d.FileSize))
		}
		w.WriteHeader(http.StatusOK)
		return
	}

	text := strings.TrimSpace(update.Message.Text)

	if text == "" {
		w.WriteHeader(http.StatusOK)
		return
	}

	// Publish text commands to the Redis stream — the consumer/processor handles the rest.
	if err := h.publisher.Publish(r.Context(), queue.Job{
		Type:   queue.JobTelegramCommand,
		ChatID: chatID,
		Text:   text,
	}); err != nil {
		h.logger.Error("telegram: failed to publish job", "error", err)
		go h.tgClient.SendMessage(context.Background(), chatID, "I'm a bit busy right now — please try again in a moment.")
	}
	w.WriteHeader(http.StatusOK)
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

// handleVideoFormCheck streams a video from Telegram to Gemini for form feedback.
// mimeType and declaredSize come from the Telegram message; the size is a
// fallback for when the download response carries no Content-Length.
func (h *TelegramHandler) handleVideoFormCheck(ctx context.Context, chatID int64, fileID, mimeType string, declaredSize int64) {
	if mimeType == "" {
		mimeType = "video/mp4"
	}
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
	if videoSize <= 0 {
		videoSize = declaredSize
	}

	h.tgClient.SendMessage(ctx, chatID, "Streaming video to AI for analysis (this takes ~15 seconds)...")

	// Upload to Gemini — bytes flow straight from the Telegram stream
	fileURI, err := h.aiClient.UploadVideo(ctx, videoStream, videoSize, mimeType)
	if err != nil {
		h.logger.Error("failed to upload video to gemini", "error", err)
		h.tgClient.SendMessage(ctx, chatID, "Failed to process video with AI.")
		return
	}

	// Analyze Form
	feedback, err := h.aiClient.AnalyzeForm(ctx, fileURI, mimeType)
	if err != nil {
		h.logger.Error("failed to analyze form", "error", err)
		h.tgClient.SendMessage(ctx, chatID, "Failed to generate form feedback.")
		return
	}

	h.tgClient.SendMessage(ctx, chatID, "*Form Check Complete:*\n\n"+feedback)
}
