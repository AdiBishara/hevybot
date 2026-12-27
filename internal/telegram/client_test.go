package telegram

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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

// Regression: the plain-text fallback used to slice the raw text with offsets
// from the escaped text and panicked once escaping made it longer.
func TestSendMessage_LongFallbackNoPanic(t *testing.T) {
	var plain []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]interface{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if _, md := body["parse_mode"]; md {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		plain = append(plain, body["text"].(string))
	}))
	defer srv.Close()

	text := strings.Repeat("a.", 3000) // 6000 runes raw, 9000 escaped
	if err := newTestClient(srv.URL).SendMessage(context.Background(), 1, text); err != nil {
		t.Fatalf("SendMessage: %v", err)
	}
	var got strings.Builder
	for _, p := range plain {
		got.WriteString(strings.TrimPrefix(p, "I generated it, but the formatting broke, here is the raw text:\n\n"))
	}
	if got.String() != text {
		t.Errorf("fallback pieces don't reassemble the original text")
	}
}

func TestSplitMessage(t *testing.T) {
	text := strings.Repeat("line with dots... (and parens)\n", 400)
	chunks := splitMessage(text, 1000)
	if strings.Join(chunks, "") != text {
		t.Fatal("chunks don't reassemble the original")
	}
	for i, c := range chunks {
		if n := len([]rune(sanitizeMarkdownV2(c))); n > 1000 {
			t.Errorf("chunk %d escapes to %d runes, over the limit", i, n)
		}
		if i < len(chunks)-1 && !strings.HasSuffix(c, "\n") {
			t.Errorf("chunk %d not cut at a line break", i)
		}
	}
}

func TestTransportErrorRedactsToken(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	base := srv.URL
	srv.Close() // connection refused from here on

	c := &tgClient{botToken: "SECRET-TOKEN-123", baseURL: base, client: &http.Client{Timeout: time.Second}}
	err := c.SendMessage(context.Background(), 1, "hi")
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "SECRET-TOKEN-123") {
		t.Errorf("token leaked in error: %v", err)
	}
}
