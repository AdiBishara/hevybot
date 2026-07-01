# hevyAppBot — Project Summary

> Context-carryover doc for a fresh session. Paste/inject this to bring a new session up to speed on what the project is, how it's wired, and what's in flight.

## What it is

A **Telegram bot for fitness**, written in **Go**, that integrates with the **Hevy** workout-tracking app. Users log workouts in Hevy; the bot receives them via webhook, persists them, and replies with AI coaching feedback. Users can also chat with it (intent-routed fitness Q&A), send a **video** for form analysis, and send a **photo of a gym whiteboard** for OCR extraction into a structured workout.

## Stack

- **Language:** Go
- **Messaging:** Telegram Bot API (inbound via webhook)
- **Workout data:** Hevy REST API (`api.hevyapp.com`)
- **Database:** Turso / libSQL (`internal/db`, `NewTursoStore`)
- **Queue:** Redis Streams (`internal/queue`) — consumer group + DLQ semantics
- **AI:** Google Gemini via Google AI Studio (`internal/ai`, `gemini-2.5-flash` default)
- **Deploy:** Koyeb (env-var driven config)

## Architecture — three binaries

| Binary | Role |
|--------|------|
| `cmd/bot` | **HTTP webhook server.** Receives Telegram + Hevy webhooks. Builds `TelegramHandler`. Thin publisher: validates, then pushes jobs to Redis. **Handles video form-check directly** (can't be serialized into a queue job). |
| `cmd/worker` | **Queue consumer.** Reads the Redis stream, runs `Processor` — the heavy AI/DB work (coaching feedback, chat, intent classification). Scales independently. |
| `cmd/sync` | Standalone Hevy historical-backfill utility (`internal/sync`). |

**Core pattern — "ping and pull":** Hevy webhook delivers only a workout ID → job queued → worker pulls the full workout from the Hevy API, saves it, generates AI feedback, sends it to Telegram.

## Flow

```
Telegram update → cmd/bot (TelegramHandler.HandleUpdate)
  ├── callback query (inline button) → handled directly (muscle-group 1RM lookup)
  ├── video ≤20MB → handled directly → Gemini video form analysis
  └── text → published to Redis stream
                   ↓
            cmd/worker (Processor.Handle)
                   ├── JobWorkoutFeedback → pull from Hevy → save → AI coaching feedback
                   └── JobTelegramCommand → routeCommand:
                         /start /stats /backfill /lastworkout /musclegroup
                         else → ClassifyIntent → intent-specific prompt → Chat
```

## Key packages

- `internal/ai` — `Client` interface + `geminiClient` impl. **This interface is the seam for the hybrid plan below.**
- `internal/ai/prompts` — system prompts per intent (ROUTINE_GEN, AUDIBLE, ANALYTICS, FORM_CHECK, NUTRITION, MOTIVATION, GENERAL).
- `internal/handlers` — `telegram.go` (webhook intake, auth, routing), `processor.go` (queue job execution), `hevy.go` (Hevy webhook).
- `internal/queue` — Redis Streams broker (`Publish`, `Consume`, `EnsureGroup`).
- `internal/db` — Turso store (workouts, stats, 1RM, muscle-group volume).
- `internal/models` — `HevyWorkout`, `ParsedWorkout`, Telegram types, unified schema (`ToUnified()`).
- `internal/telegram` — Telegram API client (`SendMessage`, `SendKeyboard`, `AnswerCallbackQuery`, file download).
- `internal/hevy` — Hevy API client (+ fake for tests).
- `internal/config` — env-driven config loader.

## The AI interface (`internal/ai/gemini.go`)

```go
type Client interface {
    GenerateCoachingFeedback(ctx, *models.HevyWorkout) (string, error)  // workout → feedback
    Chat(ctx, text) (string, error)                                     // general chat
    ClassifyIntent(ctx, text) (string, error)                           // → intent bucket
    UploadVideo(ctx, io.Reader, size) (string, error)                   // Gemini resumable upload
    AnalyzeForm(ctx, fileURI) (string, error)                           // video form analysis
    ExtractWorkoutFromImage(ctx, io.Reader, size) (ParsedWorkout, error)// whiteboard OCR
}
```

Single implementation today: `geminiClient`. Wired in **both** `cmd/bot/main.go` (handler) and `cmd/worker/main.go` (processor) via `ai.NewGeminiClient`.

## ACTIVE WORKSTREAM: hybrid Gemini + Claude

**Goal:** use Claude (Anthropic API) for text reasoning where it's stronger, keep Gemini for what Claude can't do.

**Hard constraint:** the Claude API has **no video input**. The video form-check (`UploadVideo`/`AnalyzeForm`) **must stay on Gemini**.

**Design (agreed):** add a **router client that implements `ai.Client`** and dispatches per-method — so `processor.go` and `telegram.go` don't change at all (they depend only on the interface).

| Method | Route to |
|--------|----------|
| `Chat`, `GenerateCoachingFeedback` | Claude (Opus/Sonnet) |
| `ClassifyIntent` | Claude **Haiku** (cheap deterministic classification) |
| `ExtractWorkoutFromImage` | Claude (vision) *— optional; needs schema port, see below* |
| `UploadVideo`, `AnalyzeForm` | **Gemini** (Claude can't do video) |

**To build:** (1) `internal/ai/claude.go` (Anthropic Go SDK, text+vision methods), (2) `internal/ai/router.go` (composite implementing `ai.Client`), (3) config fields `AnthropicAPIKey`/`AnthropicModel` (keep `GEMINI_API_KEY` required — video), (4) wire router in **both** `cmd/bot` and `cmd/worker`, (5) `go get github.com/anthropics/anthropic-sdk-go`.

**Gotcha:** `ExtractWorkoutFromImage` uses Gemini's `responseSchema`/`responseMimeType` (uppercase types). Moving it to Claude requires porting to Claude **structured outputs** (`output_config.format` JSON schema) or tool use — real work, not a config flip. Easiest first ship: move only the 3 text methods, leave extraction + video on Gemini.

**SDK note:** latest Claude models — Opus 4.8 (`claude-opus-4-8`), Sonnet 4.6 (`claude-sonnet-4-6`), Haiku 4.5 (`claude-haiku-4-5`). Use the Go SDK (`anthropic-sdk-go`), adaptive thinking, no `temperature`/`budget_tokens` on 4.7+.

## Meta: this session runs an Opus "hypervisor" routing setup

`CLAUDE.md` + `.claude/settings.json` configure a model-routing hypervisor:
- **Opus 4.8** is the default model and acts as a router.
- A `UserPromptSubmit` hook (`.claude/router.py`, invoked via `py`) classifies each prompt with regex and injects a `ROUTING` hint.
- Opus then **handles complex codebase work directly**, or **delegates** simple Q&A → Haiku, moderate tasks → Sonnet (via the `Agent` tool), relaying the result.
- **Override:** questions about the current session/history are always handled directly (delegated agents start cold).
- Known weakness: the regex classifies on surface form (e.g. "What…" → Haiku), so it can misroute heavy questions phrased as simple ones. The hypervisor's own judgment overrides bad hints.

## Uncommitted state (as of this summary)

Modified: `internal/ai/gemini.go`, `internal/handlers/telegram_test.go`, `internal/telegram/client.go`.
Untracked: `.claude/`, `CLAUDE.md`, `PHOTO_FEATURE_PLAN.md`, `internal/hevy/`, several `_test.go` files, this summary.
Recent commits: S3 photo write client, Redis Streams queue, video streaming/intent router/auth/backfill.

**Suggested:** commit the routing setup (`.claude/`, `CLAUDE.md`) separately from the photo/hybrid feature work.
