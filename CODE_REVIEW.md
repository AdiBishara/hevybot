# hevybot — Code Review

Reviewed: cmd/, internal/ (ai, config, db, handlers, models, sync, telegram), tests, docker, config files.
Overall this is a clean, well-structured Go service: good interface-based DI, transactions, HMAC webhook verification, retries, graceful shutdown, and real test coverage. The issues below are ranked by severity.

---

## 1. Security

### CRITICAL — Live secrets committed to the working tree
`.env` contains real, valid-looking credentials in plaintext:

- `HEVY_API_KEY`
- `TELEGRAM_BOT_TOKEN`
- `TURSO_AUTH_TOKEN` (a read-write JWT — full DB access)
- `GEMINI_API_KEY`

`.gitignore` does list `.env` (good — likely never pushed), but the file still sits on disk and these values are now exposed. **Treat all four as compromised and rotate them now:**

- Telegram: `/revoke` then `/token` via @BotFather.
- Turso: `turso db tokens revoke` / mint a fresh token.
- Hevy: regenerate the API key in Hevy settings.
- Gemini: rotate the key in Google AI Studio.

Then run `git log --all -S '77e7fb32'` to confirm the value never entered git history. Never ship a populated `.env`; keep only `.env.example`.

### HIGH — Webhook secret leaked into logs
`internal/handlers/telegram.go` (HandleUpdate) logs the **expected** secret on a failed match:

```go
h.logger.Warn("telegram: invalid webhook secret token",
    "received", received,
    "expected", h.webhookSecret)   // <-- leaks the real secret to logs
```

Drop the `expected` field (and ideally `received` too). Anyone with log access gets the secret.

### HIGH — Telegram secret compared non-constant-time
Same handler: `received != h.webhookSecret` is a vanilla string compare → timing side-channel. The Hevy handler does this correctly with `hmac.Equal`; the Telegram path should use `crypto/subtle.ConstantTimeCompare`.

### HIGH — Bot has no authorization; serves one person's data to anyone
There is a single global dataset (no `user_id` scoping). `/stats`, `/lastworkout`, `/musclegroup`, free-text — all reply to **any** chat that messages the bot, returning the owner's private workout data. Add an allowlist (reject `chatID` not in an authorized set) or scope all queries by user.

### MEDIUM — API keys passed as URL query params
- `internal/ai/gemini.go`: `...:generateContent?key=%s` and the upload/poll URLs.
- `internal/db/store.go` & `migrations.go`: `?authToken=%s`.

Keys in URLs leak through access logs, proxies, and wrapped error strings (your code does `fmt.Errorf("...status %d: %s", ...)` on the request URL in places). Prefer headers: Gemini accepts `x-goog-api-key`. For Turso keep the token out of any logged URL.

### MEDIUM — Unbounded request body / video buffering
- Webhook handlers `io.ReadAll(r.Body)` with no cap → memory DoS. Wrap with `http.MaxBytesReader`.
- `DownloadFile` reads the whole video into memory (`io.ReadAll`) on a 512 MB container; nothing enforces Telegram's 20 MB limit in code. Add an explicit size guard.

### LOW — `http.DefaultClient` with no timeout
`internal/handlers/hevy.go` fetches the workout via `http.DefaultClient.Do(req)` — no timeout, can hang a goroutine. Every other client in the codebase sets one; use a client with a timeout here too.

### LOW — Keep-alive pings leak connections
The self-ping loops (`http.Get("http://localhost.../health")` in hevy.go and telegram.go) never close the response body → fd/connection leak over time. At minimum `resp.Body.Close()`; better, drop the self-ping hack (see Features).

---

## 2. Internal conflicts / bugs

- **Double unmarshal of the Hevy payload.** `hevy.go` decodes the body into `models.WorkoutEvent` (`event`) and then immediately re-decodes the same bytes into an anonymous `{ WorkoutID }`. `event` is never used. The whole `HevyEventsResponse`/`WorkoutEvent` model describes an events-API shape the handler doesn't use ("ping and pull"). Remove the dead decode and unused models.

- **Dead, tested-but-unused function.** `config.requireEnvInt64` is covered by `config_test.go` but never called. `Load()` parses `TELEGRAM_CHAT_ID` with a separate inline parser that **silently swallows** parse errors (a typo'd chat ID becomes 0 → feedback silently never sends). Either use `requireEnvInt64` or surface the error.

- **Redundant / non-clean migrations.** `migrations.go` creates `workouts` already containing `source_app`/`workout_type`, then also runs `ALTER TABLE ADD COLUMN source_app/workout_type`, which always errors "duplicate column" on a fresh DB and is only saved by the string-match suppression. The ALTERs are leftover and can be removed.

- **Global throttle serializes all users.** The worker sleeps 12 s between *every* job across *all* chats, and free-text jobs additionally call Gemini (up to 60 s) inside that same loop. One user's request blocks everyone. Make rate limiting per-chat (e.g. `golang.org/x/time/rate`) and run AI calls off the throttle path.

- **Overlapping muscle keywords double-count.** In `muscleKeywords`, `%deadlift%` (Back) also matches "Romanian Deadlift", which `%romanian%`/`%rdl%` also map to Legs — so RDLs count toward both Back and Legs in `/stats`. Consider a canonical exercise→muscle mapping instead of overlapping `LIKE` lists.

- **1RM ordering with NULLs.** `GetMuscleGroup1RM` does `ORDER BY one_rm DESC`, but `one_rm` is NULL when every set is >15 reps; those rows still return with `OneRM = 0.0` and render as "0.0 kg (1RM)". Filter or label them.

- **Doc drift.** `.env.example` is missing `HEVY_API_KEY`, `TELEGRAM_CHAT_ID`, `GEMINI_MODEL`, `PORT`, `LOG_FORMAT`. README says "Go 1.20+" but `go.mod` pins `go 1.25.0`. `/backfill` is a live command but isn't in the README list or the Telegram menu.

- **Blocking queue send.** `h.jobQueue <- tgJob{...}` in the HTTP handler blocks if the buffer (100) fills, holding the request until the 10 s middleware timeout. Consider a non-blocking send with a "busy, try later" reply.

---

## 3. Suggested improvements / features

- **Multi-tenancy:** add a `user_id`/`chat_id` column and scope every query so multiple people can use one deployment safely. This also fixes the authorization gap above.
- **Per-chat rate limiting** with `x/time/rate` instead of a global `time.Sleep`.
- **Replace the localhost keep-alive hack** with an external uptime pinger or Koyeb min-instances config; it's fragile and leaks connections.
- **Graceful worker drain on shutdown:** close `jobQueue` and finish in-flight jobs on SIGTERM (currently in-flight Telegram jobs are dropped).
- **Retry with jitter/backoff** in `doGenerate` (currently fixed 2 s ×3); add exponential backoff to avoid thundering-herd on Gemini 429s.
- **CI pipeline:** GitHub Actions running `go vet`, `go test ./...`, `golangci-lint`, and `gosec`. `gosec` would have flagged the secret-in-URL and missing body limits.
- **Add `.dockerignore`** (exclude `.env`, `.git`, `GO_files/`, docs) so secrets can't leak into image layers.
- **DB indexes** on `workouts(start_time)` for the `ORDER BY start_time DESC LIMIT` queries, and `exercises(title)` for the `LIKE` scans as data grows.
- **`/help` command** and document `/backfill`.
- **More test coverage:** intent-routing in `handleFreeText`, the Hevy 404/delete path, and `sanitizeMarkdownV2` (the markdown escaping is the most fragile bit of user-facing logic).
- **Config validation:** warn at startup if `HEVY_API_KEY` is empty but Hevy webhooks are expected, and if `TELEGRAM_CHAT_ID` is 0 (autonomous feedback silently disabled).

---

## Quick-win checklist
1. Rotate all four secrets; confirm none are in git history.
2. Remove `expected` (secret) from the Telegram warn log.
3. Switch Telegram secret check to `subtle.ConstantTimeCompare`.
4. Add an authorized-chat allowlist.
5. Move API keys from URLs to headers.
6. Add `http.MaxBytesReader` + a video size cap.
7. Delete the dead `WorkoutEvent` decode and redundant `ALTER TABLE` migrations.
