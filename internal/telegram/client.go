package telegram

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

// Client defines the interface for our Telegram operations.
type Client interface {
	SendMessage(ctx context.Context, chatID int64, text string) error
	SendKeyboard(ctx context.Context, chatID int64, text string, keyboard interface{}) error
	AnswerCallbackQuery(ctx context.Context, callbackQueryID string) error
	SetMyCommands(ctx context.Context, commands []models.BotCommand) error
	GetFileURL(ctx context.Context, fileID string) (string, error)
	DownloadFile(ctx context.Context, filePath string) (io.ReadCloser, int64, error)
	// SendMessageReturningID sends a message (optionally with an inline keyboard)
	// and returns its message_id, so the message can be edited later.
	SendMessageReturningID(ctx context.Context, chatID int64, text string, keyboard interface{}) (int, error)
	// EditMessageText rewrites an existing message's text (and keyboard, if given).
	EditMessageText(ctx context.Context, chatID int64, messageID int, text string, keyboard interface{}) error
	// EditMessageReplyMarkup swaps an existing message's inline keyboard only.
	EditMessageReplyMarkup(ctx context.Context, chatID int64, messageID int, keyboard interface{}) error
}

const telegramBaseURL = "https://api.telegram.org"

type tgClient struct {
	botToken string
	baseURL  string
	client   *http.Client
}

// NewTelegramClient returns a new Telegram client.
func NewTelegramClient(botToken string) Client {
	return &tgClient{
		botToken: botToken,
		baseURL:  telegramBaseURL,
		client:   &http.Client{Timeout: 10 * time.Second},
	}
}

// sanitizeMarkdownV2 converts standard Gemini Markdown to Telegram MarkdownV2
// and escapes all required Telegram formatting characters.
func sanitizeMarkdownV2(text string) string {
	// Convert markdown bullet points to unicode bullets so Telegram doesn't think they are bold tags
	text = strings.ReplaceAll(text, "* ", "• ")
	
	// Convert Gemini's **bold** to Telegram's *bold*
	text = strings.ReplaceAll(text, "**", "*")
	
	// Telegram MarkdownV2 requires escaping all of these characters
	escapeChars := []string{"_", "~", ">", "#", "+", "-", "=", "|", "{", "}", ".", "!", "(", ")", "[", "]"}
	for _, char := range escapeChars {
		text = strings.ReplaceAll(text, char, "\\"+char)
	}
	return text
}

// SendMessage sends a text message to a specific Telegram chat, automatically chunking long messages.
// It implements a strict MarkdownV2 parser and a plain-text fallback mechanism.
func (c *tgClient) SendMessage(ctx context.Context, chatID int64, text string) error {
	// Telegram limit is 4096. We use 4000 to be safe.
	const maxLen = 4000
	
	sanitizedText := sanitizeMarkdownV2(text)
	
	runes := []rune(sanitizedText)
	for i := 0; i < len(runes); i += maxLen {
		end := i + maxLen
		if end > len(runes) {
			end = len(runes)
		}
		chunk := string(runes[i:end])
		
		err := c.sendChunk(ctx, chatID, chunk, "MarkdownV2")
		if err != nil {
			// Strict error logging and plain-text fallback
			fmt.Printf("[ERROR] MarkdownV2 formatting broke Telegram: %v\n", err)
			
			// Extract the raw original chunk (unsanitized) for the fallback
			rawRunes := []rune(text)
			rawEnd := i + maxLen
			if rawEnd > len(rawRunes) {
				rawEnd = len(rawRunes)
			}
			rawChunk := string(rawRunes[i:rawEnd])
			fallbackText := "I generated it, but the formatting broke, here is the raw text:\n\n" + rawChunk
			
			// Retry with plain text (parse_mode = "")
			fallbackErr := c.sendChunk(ctx, chatID, fallbackText, "")
			if fallbackErr != nil {
				return fmt.Errorf("fallback also failed: %w", fallbackErr)
			}
		}
	}
	return nil
}

func (c *tgClient) sendChunk(ctx context.Context, chatID int64, text string, parseMode string) error {
	url := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", c.botToken)

	reqBody := map[string]interface{}{
		"chat_id": chatID,
		"text":    text,
	}
	if parseMode != "" {
		reqBody["parse_mode"] = parseMode
	}

	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("telegram API returned status %d: %s", resp.StatusCode, string(errBody))
	}

	return nil
}

// SendKeyboard sends a text message with an inline keyboard to a specific Telegram chat.
func (c *tgClient) SendKeyboard(ctx context.Context, chatID int64, text string, keyboard interface{}) error {
	url := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", c.botToken)

	reqBody := map[string]interface{}{
		"chat_id":      chatID,
		"text":         text,
		"parse_mode":   "HTML",
		"reply_markup": keyboard,
	}

	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("telegram API returned status %d: %s", resp.StatusCode, string(errBody))
	}

	return nil
}

// AnswerCallbackQuery sends a request to Telegram to stop the loading spinner on an inline button.
func (c *tgClient) AnswerCallbackQuery(ctx context.Context, callbackQueryID string) error {
	url := fmt.Sprintf("https://api.telegram.org/bot%s/answerCallbackQuery", c.botToken)

	reqBody := map[string]interface{}{
		"callback_query_id": callbackQueryID,
	}

	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("telegram answer callback returned status %d: %s", resp.StatusCode, string(errBody))
	}

	return nil
}

// SetMyCommands sets the list of the bot's commands for the Telegram menu.
func (c *tgClient) SetMyCommands(ctx context.Context, commands []models.BotCommand) error {
	url := fmt.Sprintf("https://api.telegram.org/bot%s/setMyCommands", c.botToken)

	reqBody := map[string]interface{}{
		"commands": commands,
	}

	bodyBytes, err := json.Marshal(reqBody)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(bodyBytes))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("telegram API returned status %d: %s", resp.StatusCode, string(errBody))
	}

	return nil
}

// GetFileURL queries Telegram for the temporary file path of an uploaded file.
func (c *tgClient) GetFileURL(ctx context.Context, fileID string) (string, error) {
	url := fmt.Sprintf("https://api.telegram.org/bot%s/getFile?file_id=%s", c.botToken, fileID)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return "", err
	}

	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(resp.Body)
		return "", fmt.Errorf("telegram getFile returned status %d: %s", resp.StatusCode, string(errBody))
	}

	var res struct {
		Result struct {
			FilePath string `json:"file_path"`
		} `json:"result"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&res); err != nil {
		return "", err
	}

	if res.Result.FilePath == "" {
		return "", fmt.Errorf("telegram getFile returned empty file_path")
	}

	return res.Result.FilePath, nil
}

// DownloadFile returns a stream to a file hosted on Telegram's servers.
// The caller MUST close the returned ReadCloser when done.
// Note: Telegram imposes a 20MB limit for bot downloads via this method.
func (c *tgClient) DownloadFile(ctx context.Context, filePath string) (io.ReadCloser, int64, error) {
	url := fmt.Sprintf("https://api.telegram.org/file/bot%s/%s", c.botToken, filePath)

	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return nil, 0, err
	}

	// No client-level timeout: the stream is consumed by the caller at its own
	// pace (e.g. piped into a Gemini upload). Cancellation is driven by ctx.
	dlClient := &http.Client{}
	resp, err := dlClient.Do(req)
	if err != nil {
		return nil, 0, err
	}

	if resp.StatusCode != http.StatusOK {
		errBody, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return nil, 0, fmt.Errorf("telegram download returned status %d: %s", resp.StatusCode, string(errBody))
	}

	return resp.Body, resp.ContentLength, nil
}

// postForMessageID calls a Telegram API method and returns the resulting message_id.
func (c *tgClient) postForMessageID(ctx context.Context, method string, body map[string]interface{}) (int, error) {
	url := fmt.Sprintf("%s/bot%s/%s", c.baseURL, c.botToken, method)

	b, err := json.Marshal(body)
	if err != nil {
		return 0, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(b))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("telegram %s returned status %d: %s", method, resp.StatusCode, string(respBytes))
	}

	var res struct {
		Result struct {
			MessageID int `json:"message_id"`
		} `json:"result"`
	}
	if err := json.Unmarshal(respBytes, &res); err != nil {
		return 0, err
	}
	return res.Result.MessageID, nil
}

// SendMessageReturningID sends a message (optionally with an inline keyboard) and
// returns its message_id. Falls back to plain text if MarkdownV2 is rejected.
func (c *tgClient) SendMessageReturningID(ctx context.Context, chatID int64, text string, keyboard interface{}) (int, error) {
	body := map[string]interface{}{
		"chat_id":    chatID,
		"text":       sanitizeMarkdownV2(text),
		"parse_mode": "MarkdownV2",
	}
	if keyboard != nil {
		body["reply_markup"] = keyboard
	}

	id, err := c.postForMessageID(ctx, "sendMessage", body)
	if err == nil {
		return id, nil
	}

	// Plain-text fallback (no parse_mode).
	fb := map[string]interface{}{"chat_id": chatID, "text": text}
	if keyboard != nil {
		fb["reply_markup"] = keyboard
	}
	return c.postForMessageID(ctx, "sendMessage", fb)
}

// EditMessageText rewrites an existing message's text and (optionally) its keyboard.
func (c *tgClient) EditMessageText(ctx context.Context, chatID int64, messageID int, text string, keyboard interface{}) error {
	body := map[string]interface{}{
		"chat_id":    chatID,
		"message_id": messageID,
		"text":       sanitizeMarkdownV2(text),
		"parse_mode": "MarkdownV2",
	}
	if keyboard != nil {
		body["reply_markup"] = keyboard
	}

	if _, err := c.postForMessageID(ctx, "editMessageText", body); err != nil {
		// Plain-text fallback.
		fb := map[string]interface{}{"chat_id": chatID, "message_id": messageID, "text": text}
		if keyboard != nil {
			fb["reply_markup"] = keyboard
		}
		_, err = c.postForMessageID(ctx, "editMessageText", fb)
		return err
	}
	return nil
}

// EditMessageReplyMarkup swaps only the inline keyboard on an existing message.
func (c *tgClient) EditMessageReplyMarkup(ctx context.Context, chatID int64, messageID int, keyboard interface{}) error {
	body := map[string]interface{}{
		"chat_id":      chatID,
		"message_id":   messageID,
		"reply_markup": keyboard,
	}
	_, err := c.postForMessageID(ctx, "editMessageReplyMarkup", body)
	return err
}
