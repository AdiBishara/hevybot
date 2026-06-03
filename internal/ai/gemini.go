package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/AdiBishara/hevybot/internal/models"
)

// Client defines the interface for our AI operations.
type Client interface {
	GenerateCoachingFeedback(ctx context.Context, w *models.HevyWorkout) (string, error)
	Chat(ctx context.Context, text string) (string, error)
	ClassifyIntent(ctx context.Context, text string) (string, error)
	UploadVideo(ctx context.Context, video io.Reader, size int64) (string, error)
	AnalyzeForm(ctx context.Context, fileURI string) (string, error)
}

type geminiClient struct {
	apiKey string
	model  string
	client *http.Client
}

// NewGeminiClient returns a new AI client using the provided Google AI Studio key and model name.
func NewGeminiClient(apiKey, model string) Client {
	return &geminiClient{
		apiKey: apiKey,
		model:  model,
		client: &http.Client{Timeout: 60 * time.Second}, // Increased to 60s for massive routine generation
	}
}

func (c *geminiClient) doGenerate(ctx context.Context, reqBody map[string]interface{}) (string, error) {
	url := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/models/%s:generateContent", c.model)
	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return "", err
	}

	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(bodyBytes))
		if err != nil {
			return "", err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("x-goog-api-key", c.apiKey)

		resp, err := c.client.Do(req)
		if err != nil {
			lastErr = err
			time.Sleep(2 * time.Second)
			continue
		}

		if resp.StatusCode != http.StatusOK {
			errBody, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			lastErr = fmt.Errorf("gemini API returned status %d: %s", resp.StatusCode, string(errBody))
			
			if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= http.StatusInternalServerError {
				time.Sleep(2 * time.Second)
				continue
			}
			return "", lastErr
		}

		var res struct {
			Candidates []struct {
				Content struct {
					Parts []struct {
						Text string `json:"text"`
					} `json:"parts"`
				} `json:"content"`
			} `json:"candidates"`
		}

		if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
			resp.Body.Close()
			return "", err
		}
		resp.Body.Close()

		if len(res.Candidates) > 0 && len(res.Candidates[0].Content.Parts) > 0 {
			return res.Candidates[0].Content.Parts[0].Text, nil
		}
		return "", nil
	}
	return "", fmt.Errorf("generation failed after 3 attempts: %v", lastErr)
}

// GenerateCoachingFeedback formats the workout and sends it to Gemini for analysis.
func (c *geminiClient) GenerateCoachingFeedback(ctx context.Context, w *models.HevyWorkout) (string, error) {
	prompt := buildPrompt(w)

	reqBody := map[string]interface{}{
		"contents": []map[string]interface{}{
			{
				"parts": []map[string]interface{}{
					{"text": prompt},
				},
			},
		},
		"systemInstruction": map[string]interface{}{
			"parts": []map[string]interface{}{
				{"text": "You are an elite, no-nonsense strength and conditioning coach. You review the user's workout and provide exactly 2-3 short, punchy bullet points of feedback. Focus on volume, intensity, exercise selection, or congratulations on PRs. Do not use hashtags or overly enthusiastic emojis. Keep it concise, brutal, and motivating."},
			},
		},
		"generationConfig": map[string]interface{}{
			"temperature": 0.7,
		},
	}

	res, err := c.doGenerate(ctx, reqBody)
	if err != nil {
		return "", err
	}
	if res == "" {
		return "No feedback generated.", nil
	}
	return res, nil
}

// Chat sends a raw text prompt to Gemini.
func (c *geminiClient) Chat(ctx context.Context, text string) (string, error) {
	reqBody := map[string]interface{}{
		"contents": []map[string]interface{}{
			{
				"parts": []map[string]string{
					{"text": text},
				},
			},
		},
	}

	res, err := c.doGenerate(ctx, reqBody)
	if err != nil {
		return "", err
	}
	if res == "" {
		return "No response from AI.", nil
	}
	return res, nil
}

// ClassifyIntent sends a strict prompt to Gemini to classify the user's intent.
func (c *geminiClient) ClassifyIntent(ctx context.Context, text string) (string, error) {
	prompt := `You are an intent classification engine. Classify the user's message into EXACTLY ONE of the following buckets. Return ONLY the bucket name, nothing else. No markdown, no quotes.

Buckets:
ROUTINE_GEN: Asking for a new workout plan or split.
AUDIBLE: Asking to swap an exercise or tweak an active workout.
ANALYTICS: Asking about their progress, strength, stats, or weakest muscles.
FORM_CHECK: Asking how to perform an exercise.
NUTRITION: Asking about diet, macros, or supplements.
MOTIVATION: Asking to be hyped up or motivated.
GENERAL: General fitness Q&A or anything else.

User Message: ` + text

	reqBody := map[string]interface{}{
		"contents": []map[string]interface{}{
			{
				"parts": []map[string]string{
					{"text": prompt},
				},
			},
		},
		"generationConfig": map[string]interface{}{
			"temperature": 0.0, // strict deterministic output
		},
	}

	res, err := c.doGenerate(ctx, reqBody)
	if err != nil || res == "" {
		return "GENERAL", err
	}
	return strings.TrimSpace(res), nil
}

// buildPrompt converts the structured workout into a readable text format for the LLM.
func buildPrompt(w *models.HevyWorkout) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Workout Title: %s\n", w.Title))
	sb.WriteString(fmt.Sprintf("Duration: %s to %s\n", w.StartTime, w.EndTime))
	sb.WriteString("Exercises:\n")

	for _, ex := range w.Exercises {
		sb.WriteString(fmt.Sprintf("- %s\n", ex.Title))
		for _, set := range ex.Sets {
			weight := 0.0
			if set.WeightKG != nil {
				weight = *set.WeightKG
			}
			reps := 0
			if set.Reps != nil {
				reps = *set.Reps
			}
			
			rpeStr := ""
			if set.RPE != nil {
				rpeStr = fmt.Sprintf(" (RPE: %.1f)", *set.RPE)
			}
			
			// Handle Cardio / Duration-based sets
			if weight == 0 && reps == 0 && (set.DistanceMeters != nil || set.DurationSeconds != nil) {
				dist := 0.0
				if set.DistanceMeters != nil {
					dist = *set.DistanceMeters
				}
				dur := 0
				if set.DurationSeconds != nil {
					dur = *set.DurationSeconds
				}
				sb.WriteString(fmt.Sprintf("  Set %d: %.1f meters, %d seconds%s\n", set.Index+1, dist, dur, rpeStr))
			} else {
				sb.WriteString(fmt.Sprintf("  Set %d: %.1f kg x %d reps%s\n", set.Index+1, weight, reps, rpeStr))
			}
		}
	}
	return sb.String()
}

// UploadVideo implements the Google resumable upload protocol to send large files.
func (c *geminiClient) UploadVideo(ctx context.Context, video io.Reader, size int64) (string, error) {
	// Step 1: Start Resumable Upload
	startURL := "https://generativelanguage.googleapis.com/upload/v1beta/files"

	metaReqBody := []byte(`{"file": {"display_name": "form_check_video.mp4"}}`)
	req1, err := http.NewRequestWithContext(ctx, "POST", startURL, bytes.NewReader(metaReqBody))
	if err != nil {
		return "", err
	}

	req1.Header.Set("x-goog-api-key", c.apiKey)
	req1.Header.Set("X-Goog-Upload-Protocol", "resumable")
	req1.Header.Set("X-Goog-Upload-Command", "start")
	req1.Header.Set("X-Goog-Upload-Header-Content-Length", fmt.Sprintf("%d", size))
	req1.Header.Set("X-Goog-Upload-Header-Content-Type", "video/mp4")
	req1.Header.Set("Content-Type", "application/json")

	resp1, err := c.client.Do(req1)
	if err != nil {
		return "", err
	}
	defer resp1.Body.Close()

	if resp1.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(resp1.Body)
		return "", fmt.Errorf("failed to start upload: status %d, body: %s", resp1.StatusCode, string(errBody))
	}

	uploadURL := resp1.Header.Get("X-Goog-Upload-Url")
	if uploadURL == "" {
		return "", fmt.Errorf("no upload URL provided in response headers")
	}

	// Step 2: Upload Bytes
	req2, err := http.NewRequestWithContext(ctx, "POST", uploadURL, video)
	if err != nil {
		return "", err
	}
	req2.Header.Set("Content-Length", fmt.Sprintf("%d", size))
	req2.Header.Set("X-Goog-Upload-Offset", "0")
	req2.Header.Set("X-Goog-Upload-Command", "upload, finalize")

	// Create a new client with a longer timeout for uploading large videos
	uploadClient := &http.Client{Timeout: 120 * time.Second}
	resp2, err := uploadClient.Do(req2)
	if err != nil {
		return "", err
	}
	defer resp2.Body.Close()

	if resp2.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(resp2.Body)
		return "", fmt.Errorf("failed to upload video bytes: status %d, body: %s", resp2.StatusCode, string(errBody))
	}

	var res2 struct {
		File struct {
			Name string `json:"name"`
			URI  string `json:"uri"`
		} `json:"file"`
	}
	if err := json.NewDecoder(resp2.Body).Decode(&res2); err != nil {
		return "", err
	}

	fileName := res2.File.Name
	fileURI := res2.File.URI

	// Step 3: Poll for ACTIVE state
	for i := 0; i < 20; i++ { // Poll up to 20 times (approx 1 minute)
		pollURL := fmt.Sprintf("https://generativelanguage.googleapis.com/v1beta/%s", fileName)
		pReq, err := http.NewRequestWithContext(ctx, "GET", pollURL, nil)
		if err != nil {
			return "", err
		}
		pReq.Header.Set("x-goog-api-key", c.apiKey)

		pResp, err := c.client.Do(pReq)
		if err != nil {
			return "", err
		}
		
		var pRes struct {
			State string `json:"state"`
		}
		if err := json.NewDecoder(pResp.Body).Decode(&pRes); err != nil {
			pResp.Body.Close()
			return "", err
		}
		pResp.Body.Close()

		if pRes.State == "ACTIVE" {
			return fileURI, nil
		}
		if pRes.State == "FAILED" {
			return "", fmt.Errorf("gemini video processing failed")
		}

		time.Sleep(3 * time.Second)
	}

	return "", fmt.Errorf("timeout waiting for video to process")
}

// AnalyzeForm sends the processed video URI to Gemini to review form.
func (c *geminiClient) AnalyzeForm(ctx context.Context, fileURI string) (string, error) {
	reqBody := map[string]interface{}{
		"contents": []map[string]interface{}{
			{
				"parts": []interface{}{
					map[string]interface{}{
						"fileData": map[string]interface{}{
							"mimeType": "video/mp4",
							"fileUri":  fileURI,
						},
					},
					map[string]string{
						"text": "Analyze the user's form in this video. Give 2-3 bullet points of strict, technical feedback on their biomechanics. Be brutal but helpful. If you can't see the lift clearly, just say so.",
					},
				},
			},
		},
		"systemInstruction": map[string]interface{}{
			"parts": []map[string]interface{}{
				{"text": "You are an elite, no-nonsense strength and conditioning coach with an eagle eye for biomechanics."},
			},
		},
		"generationConfig": map[string]interface{}{
			"temperature": 0.4,
		},
	}

	res, err := c.doGenerate(ctx, reqBody)
	if err != nil {
		return "", err
	}
	if res == "" {
		return "No response from AI.", nil
	}
	return res, nil
}
