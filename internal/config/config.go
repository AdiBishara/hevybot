package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Config holds all runtime secrets and settings loaded from environment variables.
// Never hardcode values here — always inject via Koyeb's env var UI or a local .env loader.
type Config struct {
	Port              string // HTTP port the server listens on (default: 8080)
	HevyWebhookSecret string // Shared secret used to validate inbound Hevy webhook signatures
	HevyAPIKey        string // Used to fetch the full workout after receiving a ping
	TelegramBotToken      string // Token issued by @BotFather
	TelegramWebhookSecret string // Optional secret header Telegram sends with each update
	TelegramChatID        int64  // The specific chat ID to send autonomous AI feedback to
	AuthorizedChatIDs     []int64 // Chats allowed to interact with the bot (empty = open to all)
	TursoDBURL        string // wss://your-db.turso.io
	TursoAuthToken    string // JWT issued by Turso
	GeminiAPIKey      string // Key from Google AI Studio
	GeminiModel       string // e.g., gemini-1.5-pro
}

// Load reads required environment variables and returns a validated Config.
func Load() (*Config, error) {
	tgBotToken, err := requireEnv("TELEGRAM_BOT_TOKEN")
	if err != nil { return nil, err }

	// Optional fields (gracefully handle missing values for local dev)
	hevySecret := getEnv("HEVY_WEBHOOK_SECRET", "")
	hevyAPIKey := getEnv("HEVY_API_KEY", "")
	
	var tgChatID int64 = 0
	if chatIDStr := getEnv("TELEGRAM_CHAT_ID", ""); chatIDStr != "" {
		id, err := strconv.ParseInt(chatIDStr, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("config: TELEGRAM_CHAT_ID must be a valid integer: %w", err)
		}
		tgChatID = id
	}

	// AUTHORIZED_CHAT_IDS is a comma-separated allowlist of chat IDs permitted to use the bot.
	// If empty, the bot is open to everyone (a startup warning is logged by the caller).
	authorizedChatIDs := parseInt64List(getEnv("AUTHORIZED_CHAT_IDS", ""))
	// The autonomous-feedback chat is always implicitly authorized.
	if tgChatID != 0 {
		authorizedChatIDs = appendUnique(authorizedChatIDs, tgChatID)
	}

	tursoDBURL, err := requireEnv("TURSO_DB_URL")
	if err != nil { return nil, err }

	tursoAuthToken, err := requireEnv("TURSO_AUTH_TOKEN")
	if err != nil { return nil, err }

	geminiAPIKey, err := requireEnv("GEMINI_API_KEY")
	if err != nil { return nil, err }

	cfg := &Config{
		Port:                  getEnv("PORT", "8080"),
		HevyWebhookSecret:     hevySecret,
		HevyAPIKey:            hevyAPIKey,
		TelegramBotToken:      tgBotToken,
		TelegramWebhookSecret: getEnv("TELEGRAM_WEBHOOK_SECRET", ""),
		TelegramChatID:        tgChatID,
		AuthorizedChatIDs:     authorizedChatIDs,
		TursoDBURL:            tursoDBURL,
		TursoAuthToken:        tursoAuthToken,
		GeminiAPIKey:          geminiAPIKey,
		GeminiModel:           getEnv("GEMINI_MODEL", "gemini-2.5-flash"),
	}

	if cfg.Port == "" {
		return nil, fmt.Errorf("config: PORT must not be empty")
	}

	return cfg, nil
}

// requireEnv fetches an env var and returns an error if it is not set.
func requireEnv(key string) (string, error) {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return "", fmt.Errorf("config: required environment variable %q is not set", key)
	}
	return v, nil
}

// getEnv fetches an env var with a fallback default value.
func getEnv(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// parseInt64List parses a comma-separated string of integers, skipping blanks and invalid entries.
func parseInt64List(raw string) []int64 {
	var out []int64
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if id, err := strconv.ParseInt(part, 10, 64); err == nil {
			out = appendUnique(out, id)
		}
	}
	return out
}

// appendUnique appends id only if it is not already present.
func appendUnique(list []int64, id int64) []int64 {
	for _, v := range list {
		if v == id {
			return list
		}
	}
	return append(list, id)
}

// requireEnvInt64 fetches an env var and parses it as int64, returning an error if missing or invalid.
func requireEnvInt64(key string) (int64, error) {
	v, err := requireEnv(key)
	if err != nil {
		return 0, err
	}
	i, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("config: environment variable %q must be a valid integer", key)
	}
	return i, nil
}
