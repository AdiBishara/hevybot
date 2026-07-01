package ai

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newTestGemini points a real geminiClient at a mock generativelanguage server.
func newTestGemini(base string) *geminiClient {
	return &geminiClient{
		apiKey:  "test-key",
		model:   "test-model",
		baseURL: base,
		client:  &http.Client{Timeout: 5 * time.Second},
	}
}

// geminiReply wraps text as a Gemini generateContent response.
func geminiReply(text string) string {
	b, _ := json.Marshal(map[string]interface{}{
		"candidates": []map[string]interface{}{
			{"content": map[string]interface{}{"parts": []map[string]interface{}{{"text": text}}}},
		},
	})
	return string(b)
}

func TestExtractWorkoutFromImage_SendsImageAndParses(t *testing.T) {
	const imgBytes = "FAKE-JPEG-BYTES"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, ":generateContent") {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if r.Header.Get("x-goog-api-key") != "test-key" {
			t.Errorf("missing api key header")
		}

		var rb struct {
			Contents []struct {
				Parts []map[string]interface{} `json:"parts"`
			} `json:"contents"`
			GenerationConfig map[string]interface{} `json:"generationConfig"`
		}
		body, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(body, &rb); err != nil {
			t.Fatalf("bad request body: %v", err)
		}

		// Structured-output config must be present.
		if rb.GenerationConfig["responseMimeType"] != "application/json" {
			t.Errorf("expected responseMimeType application/json, got %v", rb.GenerationConfig["responseMimeType"])
		}
		if rb.GenerationConfig["responseSchema"] == nil {
			t.Errorf("expected responseSchema to be set")
		}

		// The image must be sent inline as base64 of the original bytes.
		if len(rb.Contents) == 0 || len(rb.Contents[0].Parts) < 2 {
			t.Fatalf("expected image + text parts, got %+v", rb.Contents)
		}
		var foundImage bool
		for _, p := range rb.Contents[0].Parts {
			if inline, ok := p["inline_data"].(map[string]interface{}); ok {
				dec, err := base64.StdEncoding.DecodeString(inline["data"].(string))
				if err != nil || string(dec) != imgBytes {
					t.Errorf("inline image data mismatch: %v / %q", err, string(dec))
				}
				foundImage = true
			}
		}
		if !foundImage {
			t.Errorf("no inline_data image part found")
		}

		// Respond with the structured workout as candidate text.
		io.WriteString(w, geminiReply(`{"title":"Saturday WOD","exercises":[
			{"name":"Kettlebell Swing","sets":[{"type":"normal","weight_kg":null,"reps":21}]},
			{"name":"Thruster","sets":[{"type":"normal","weight_kg":42.5,"reps":5}]}
		]}`))
	}))
	defer srv.Close()

	c := newTestGemini(srv.URL)
	pw, err := c.ExtractWorkoutFromImage(context.Background(), strings.NewReader(imgBytes), int64(len(imgBytes)))
	if err != nil {
		t.Fatalf("ExtractWorkoutFromImage: %v", err)
	}

	if pw.Title != "Saturday WOD" {
		t.Errorf("title: got %q", pw.Title)
	}
	if len(pw.Exercises) != 2 {
		t.Fatalf("expected 2 exercises, got %d", len(pw.Exercises))
	}
	// Missing weight must be nil (the Layer-2 inference signal); present weight round-trips.
	if pw.Exercises[0].Sets[0].WeightKG != nil {
		t.Errorf("expected nil weight for kettlebell swing")
	}
	if pw.Exercises[0].Sets[0].Reps == nil || *pw.Exercises[0].Sets[0].Reps != 21 {
		t.Errorf("expected 21 reps, got %v", pw.Exercises[0].Sets[0].Reps)
	}
	if pw.Exercises[1].Sets[0].WeightKG == nil || *pw.Exercises[1].Sets[0].WeightKG != 42.5 {
		t.Errorf("expected thruster 42.5kg, got %v", pw.Exercises[1].Sets[0].WeightKG)
	}
}

func TestExtractWorkoutFromImage_StripsCodeFences(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Model wraps JSON in a markdown fence — the method must strip it.
		io.WriteString(w, geminiReply("```json\n{\"title\":\"X\",\"exercises\":[]}\n```"))
	}))
	defer srv.Close()

	c := newTestGemini(srv.URL)
	pw, err := c.ExtractWorkoutFromImage(context.Background(), strings.NewReader("img"), 3)
	if err != nil {
		t.Fatalf("ExtractWorkoutFromImage: %v", err)
	}
	if pw.Title != "X" {
		t.Errorf("expected fenced JSON to parse, got title %q", pw.Title)
	}
}

func TestExtractWorkoutFromImage_EmptyImage(t *testing.T) {
	c := newTestGemini("http://unused")
	_, err := c.ExtractWorkoutFromImage(context.Background(), strings.NewReader(""), 0)
	if err == nil {
		t.Fatal("expected error on empty image")
	}
}
