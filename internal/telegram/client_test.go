package telegram

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func newTestClient(base string) *tgClient {
	return &tgClient{
		botToken: "T",
		baseURL:  base,
		client:   &http.Client{Timeout: 5 * time.Second},
	}
}

func TestSendMessageReturningID(t *testing.T) {
	var gotBody map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/botT/sendMessage" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		io.WriteString(w, `{"ok":true,"result":{"message_id":555}}`)
	}))
	defer srv.Close()

	c := newTestClient(srv.URL)
	id, err := c.SendMessageReturningID(context.Background(), 99, "Review this", map[string]interface{}{"inline_keyboard": [][]string{}})
	if err != nil {
		t.Fatalf("SendMessageReturningID: %v", err)
	}
	if id != 555 {
		t.Errorf("expected message_id 555, got %d", id)
	}
	if gotBody["chat_id"].(float64) != 99 {
		t.Errorf("expected chat_id 99, got %v", gotBody["chat_id"])
	}
	if _, ok := gotBody["reply_markup"]; !ok {
		t.Errorf("expected reply_markup in body")
	}
	if _, ok := gotBody["text"]; !ok {
		t.Errorf("expected text in body")
	}
}

func TestEditMessageText(t *testing.T) {
	var gotBody map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/botT/editMessageText" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		io.WriteString(w, `{"ok":true,"result":{"message_id":555}}`)
	}))
	defer srv.Close()

	c := newTestClient(srv.URL)
	err := c.EditMessageText(context.Background(), 99, 555, "updated text", map[string]interface{}{"inline_keyboard": [][]string{}})
	if err != nil {
		t.Fatalf("EditMessageText: %v", err)
	}
	if gotBody["message_id"].(float64) != 555 {
		t.Errorf("expected message_id 555, got %v", gotBody["message_id"])
	}
	if _, ok := gotBody["text"]; !ok {
		t.Errorf("expected text in body")
	}
	if _, ok := gotBody["reply_markup"]; !ok {
		t.Errorf("expected reply_markup in body")
	}
}

func TestEditMessageText_PlainFallback(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 1 {
			// Simulate MarkdownV2 parse failure on first attempt.
			w.WriteHeader(http.StatusBadRequest)
			io.WriteString(w, `{"ok":false,"description":"can't parse entities"}`)
			return
		}
		io.WriteString(w, `{"ok":true,"result":{"message_id":7}}`)
	}))
	defer srv.Close()

	c := newTestClient(srv.URL)
	if err := c.EditMessageText(context.Background(), 1, 7, "weird _text_", nil); err != nil {
		t.Fatalf("expected plain-text fallback to succeed, got %v", err)
	}
	if calls != 2 {
		t.Errorf("expected 2 attempts (MarkdownV2 then plain), got %d", calls)
	}
}

func TestEditMessageReplyMarkup(t *testing.T) {
	var gotBody map[string]interface{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/botT/editMessageReplyMarkup" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		io.WriteString(w, `{"ok":true,"result":{"message_id":555}}`)
	}))
	defer srv.Close()

	c := newTestClient(srv.URL)
	if err := c.EditMessageReplyMarkup(context.Background(), 99, 555, map[string]interface{}{"inline_keyboard": [][]string{}}); err != nil {
		t.Fatalf("EditMessageReplyMarkup: %v", err)
	}
	if _, ok := gotBody["reply_markup"]; !ok {
		t.Errorf("expected reply_markup in body")
	}
	if gotBody["chat_id"].(float64) != 99 {
		t.Errorf("expected chat_id 99, got %v", gotBody["chat_id"])
	}
}
