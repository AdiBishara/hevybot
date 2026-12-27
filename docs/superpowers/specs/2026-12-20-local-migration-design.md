# Design: run hevyAppBot locally with a Cloudflare relay

Date: 2026-12-20

## Goal

Stop paying for Koyeb (30 USD a month) and run the bot on the user's Windows PC, which is off every night. No Telegram message or Hevy workout may be lost while it is off, including for longer than 24 hours.

## Architecture

```
Telegram ─┐
          ├─> Cloudflare Worker ─> D1 (inbox) <── local bot (polls every 5 s) ──> SQLite file
Hevy ─────┘                                             └──> Hevy API, Gemini, Telegram API
```

The PC only makes outbound connections.

## Relay (Cloudflare Worker + D1, free plan)

- Accepts the Telegram and Hevy webhooks on a `workers.dev` address.
- Stores the raw body. No processing.
- Requires Hevy's token on `/webhooks/hevy` (unverified: sent as the `Authorization` header, with or without a `Bearer ` prefix; Task 6 tests this).
- Answers 200 only after the row is saved; otherwise returns an error so the sender can retry.
- Rejects Telegram calls with a wrong secret token.
- Hands each row out on a 10-minute lease, so two copies of the bot cannot collect the same message, and a crashed bot's row comes back after the lease.
- Ignores a repeated Telegram `update_id`.
- Gives the bot two authenticated operations: fetch the oldest pending rows, and report a row done or failed. Done rows are deleted.
- After a few failed attempts a row is marked failed, kept for inspection, and no longer blocks later rows.

Do not use Cloudflare Queues: the free plan deletes messages after 24 hours.

## Local bot (one Go program)

- Handles rows oldest first. A row is reported done only **after** processing succeeds.
- Videos take the same path as other messages.
- Trusts the relay for authentication: the relay checks Hevy's token (the `Authorization` header) and Telegram's secret token before storing anything.
- Keeps the 12-second spacing for the Gemini free tier.
- After time away, answers everything in order.
- A new workout gets feedback. An edit to a workout already stored updates it silently. A workout Hevy no longer returns (404) is deleted.
- Started at login by Windows Task Scheduler, and restarted on failure.
- Known cost: a shutdown just after a reply is sent can send that reply twice.

## Database

- The project folder moves out of OneDrive to `C:\dev\hevyAppBot`, so `.env` and `.git` are not synced.
- SQLite file at `%LOCALAPPDATA%\hevybot\hevybot.db`, using the `modernc.org/sqlite` driver already in `go.mod`.
- A daily backup, written as a finished copy (`VACUUM INTO`), goes to a OneDrive folder. The live file is never synced.
- History is refilled from Hevy with the existing backfill. Nothing is exported from Turso.

## Removed

Redis, `internal/queue`, `cmd/worker`, `Dockerfile`, `docker-compose.yml`, the Turso client, the HTTP server in `cmd/bot`, and the unused `CustomDBAdapter`.

Config drops `TURSO_DB_URL`, `TURSO_AUTH_TOKEN`, `REDIS_URL`, `PORT` and `RUN_WORKER_IN_PROCESS`, and gains the database path, backup folder, relay address and relay token.

## Cutover (direct switch)

1. Build and deploy the relay; build the local bot.
2. Copy the needed settings from Koyeb into `.env`.
3. Refill the database from Hevy.
4. Point the Telegram and Hevy webhooks at the relay.
5. Test: a message, a video, a new workout, and each of them sent while the PC is off.
6. Edit and delete a test workout to see whether Hevy calls the webhook. If not, plan a catch-up from Hevy's change feed.
7. After a few good days, cancel Koyeb and Turso.

**Rollback:** until step 7, pointing both webhooks back at Koyeb restores the old bot.

## Testing

- Unit tests for the inbox loop: success reports done, failure does not, a failed row does not block the next.
- Unit test that a stored workout received again sends no feedback.
- Existing database tests run against the new store.

## Out of scope

Garmin data (see `docs/superpowers/plans/2026-12-20-garmin-api-key.md`) and the Gemini + Claude hybrid.

## Unverified

- Whether Hevy calls the webhook for edits and deletions, and how often it retries a failed call.
- Whether the Worker stays within the 10 ms CPU limit.
