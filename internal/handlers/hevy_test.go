package handlers

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/AdiBishara/hevybot/internal/queue"
)

func TestHevyHandler_SignatureValidation(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	secret := "my-super-secret"
	pub := &fakePublisher{}

	// Create handler with secret
	h := NewHevyHandler(logger, secret, pub)

	payload := []byte(`{"workoutId":"123"}`)

	// 1. Test missing signature
	req := httptest.NewRequest("POST", "/webhooks/hevy", bytes.NewReader(payload))
	rr := httptest.NewRecorder()
	h.HandleWorkoutEvent(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Errorf("Expected 401 for missing signature, got %d", rr.Code)
	}

	// 2. Test invalid signature
	req = httptest.NewRequest("POST", "/webhooks/hevy", bytes.NewReader(payload))
	req.Header.Set("X-Hevy-Signature", "bad-signature")
	rr = httptest.NewRecorder()
	h.HandleWorkoutEvent(rr, req)

	if rr.Code != http.StatusUnauthorized {
		t.Errorf("Expected 401 for invalid signature, got %d", rr.Code)
	}

	// 3. Test valid signature — should publish a job
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	validSig := hex.EncodeToString(mac.Sum(nil))

	req = httptest.NewRequest("POST", "/webhooks/hevy", bytes.NewReader(payload))
	req.Header.Set("X-Hevy-Signature", validSig)
	rr = httptest.NewRecorder()

	h.HandleWorkoutEvent(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Expected 200, got %d", rr.Code)
	}

	if len(pub.jobs) != 1 {
		t.Fatalf("Expected 1 published job, got %d", len(pub.jobs))
	}
	if pub.jobs[0].Type != queue.JobWorkoutFeedback || pub.jobs[0].WorkoutID != "123" {
		t.Errorf("Unexpected job: %+v", pub.jobs[0])
	}
}

func TestHevyHandler_NoSecretConfigured(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	pub := &fakePublisher{}

	// Create handler with EMPTY secret
	h := NewHevyHandler(logger, "", pub)

	payload := []byte(`{"workoutId":"123"}`)

	req := httptest.NewRequest("POST", "/webhooks/hevy", bytes.NewReader(payload))
	// No signature header set
	rr := httptest.NewRecorder()

	h.HandleWorkoutEvent(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Expected 200 when secret is empty, got %d", rr.Code)
	}

	if len(pub.jobs) != 1 {
		t.Fatalf("Expected 1 published job, got %d", len(pub.jobs))
	}
}

func TestHevyHandler_PublishesWorkoutID(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	pub := &fakePublisher{}

	h := NewHevyHandler(logger, "", pub)

	payload, _ := json.Marshal(map[string]string{"workoutId": "abc-789"})
	req := httptest.NewRequest("POST", "/webhooks/hevy", bytes.NewReader(payload))
	rr := httptest.NewRecorder()

	h.HandleWorkoutEvent(rr, req)

	if rr.Code != http.StatusOK {
		t.Errorf("Expected 200, got %d", rr.Code)
	}

	if len(pub.jobs) != 1 || pub.jobs[0].WorkoutID != "abc-789" {
		t.Errorf("Expected workout ID abc-789 in published job, got: %+v", pub.jobs)
	}
}
