package handlers

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"

	"github.com/AdiBishara/hevybot/internal/queue"
)

// HevyHandler validates inbound Hevy webhooks and publishes a job to the
// Redis stream. All heavy lifting (API fetch, DB persist, AI coaching)
// happens in the consumer/processor.
type HevyHandler struct {
	logger        *slog.Logger
	webhookSecret string
	publisher     queue.Publisher
}

// NewHevyHandler constructs a HevyHandler with its dependencies.
func NewHevyHandler(logger *slog.Logger, webhookSecret string, publisher queue.Publisher) *HevyHandler {
	return &HevyHandler{
		logger:        logger,
		webhookSecret: webhookSecret,
		publisher:     publisher,
	}
}

// HandleWorkoutEvent handles POST /webhooks/hevy.
// It validates the webhook signature, extracts the workoutId, publishes a job
// to the Redis stream, and returns 200 immediately.
func (h *HevyHandler) HandleWorkoutEvent(w http.ResponseWriter, r *http.Request) {
	// Cap the request body to guard against memory-exhaustion DoS.
	const maxBodyBytes = 1 << 20 // 1 MiB
	r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)

	bodyBytes, err := io.ReadAll(r.Body)
	if err != nil {
		h.logger.Error("hevy: failed to read body", "error", err)
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	// 1. Signature Verification
	if h.webhookSecret != "" {
		received := r.Header.Get("X-Hevy-Signature")
		if received == "" {
			h.logger.Warn("hevy: missing X-Hevy-Signature header")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}

		mac := hmac.New(sha256.New, []byte(h.webhookSecret))
		mac.Write(bodyBytes)
		expectedMAC := hex.EncodeToString(mac.Sum(nil))

		// Use constant-time comparison to prevent timing attacks
		if !hmac.Equal([]byte(received), []byte(expectedMAC)) {
			h.logger.Warn("hevy: invalid webhook signature")
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
	}

	h.logger.Debug("RAW HEVY WEBHOOK PAYLOAD", "payload", string(bodyBytes))

	// The webhook only sends the ID. It's a "ping and pull" pattern.
	var payload struct {
		WorkoutID string `json:"workoutId"`
	}
	if err := json.Unmarshal(bodyBytes, &payload); err != nil {
		h.logger.Error("hevy: failed to decode webhook payload", "error", err)
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	if payload.WorkoutID == "" {
		h.logger.Warn("hevy: received webhook with no workoutId (likely a verification ping)")
		w.WriteHeader(http.StatusOK)
		return
	}

	// Publish to Redis stream — the consumer/processor handles the rest.
	h.logger.Info("hevy: publishing workout job", "workout_id", payload.WorkoutID)
	if err := h.publisher.Publish(r.Context(), queue.Job{
		Type:      queue.JobWorkoutFeedback,
		WorkoutID: payload.WorkoutID,
	}); err != nil {
		h.logger.Error("hevy: failed to publish job", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusOK)
}
