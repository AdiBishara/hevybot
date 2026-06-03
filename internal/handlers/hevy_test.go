package handlers

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestHevyHandler_SignatureValidation(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	secret := "my-super-secret"
	
	// Create handler with secret
	h := NewHevyHandler(logger, secret, "", nil, nil, nil, 0)
	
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
	
	// 3. Test valid signature
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(payload)
	validSig := hex.EncodeToString(mac.Sum(nil))
	
	req = httptest.NewRequest("POST", "/webhooks/hevy", bytes.NewReader(payload))
	req.Header.Set("X-Hevy-Signature", validSig)
	rr = httptest.NewRecorder()
	
	// Note: It will fail later in the function because of nil DB/AI/HTTP, 
	// but we just want to ensure it passes the 401 auth check.
	h.HandleWorkoutEvent(rr, req)
	
	if rr.Code == http.StatusUnauthorized {
		t.Errorf("Expected signature to be accepted, but got 401")
	}
}

func TestHevyHandler_NoSecretConfigured(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	
	// Create handler with EMPTY secret
	h := NewHevyHandler(logger, "", "", nil, nil, nil, 0)
	
	payload := []byte(`{"workoutId":"123"}`)
	
	req := httptest.NewRequest("POST", "/webhooks/hevy", bytes.NewReader(payload))
	// No signature header set
	rr := httptest.NewRecorder()
	
	h.HandleWorkoutEvent(rr, req)
	
	if rr.Code == http.StatusUnauthorized {
		t.Errorf("Expected signature validation to be skipped, but got 401")
	}
}
