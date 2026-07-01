# Photo → Hevy feature — micro-step plan & progress tracker

Snap a photo of a CrossFit whiteboard → parse with Gemini → review/edit in Telegram →
create the workout in Hevy (Option A) → existing webhook pipeline persists it + coaches.

## ▶ RESUME AT: S6

> ✅ **Verified & committed 2026-07-01** (go 1.26.3, Windows): `go build ./...` clean, `go test ./...` all green.
> S2's `queue_test.go`, S3 (`internal/hevy/`), S4, and S5 were reconciled into real commits at this point —
> earlier commits were mislabeled (e.g. `ac7093b "photo: S3"` actually contained S1 models code, not the hevy client;
> `queue_test.go` had been omitted entirely). Git history now matches the checked boxes below.

### Verification log
- **S1** — ✅ PASS. `models.go` + `models_test.go`. Verified via `go test ./...`.
- **S2** — ✅ PASS. `queue.go` + `queue_test.go`. Verified via `go test ./...`.
- **S3** — ✅ PASS (`go test ./internal/hevy/...` ok 1.837s).
  `internal/hevy/{client.go, fake.go, client_test.go}`.
- **S4** — ✅ PASS (`go test ./...` green). `internal/ai/gemini.go` (added `ExtractWorkoutFromImage`
  + `baseURL` field), `internal/ai/extract_test.go`, `fakeAi` updated in handlers tests.

> **How to use this file.** Do steps in order. After finishing a step:
> 1. run `go build ./... && go test ./...` locally (the dev sandbox has no Go toolchain),
> 2. commit with message `photo: S<NN> <short desc>`,
> 3. tick its box below and move the **RESUME AT** pointer to the next step,
> 4. add a note under the step if anything deviated.
>
> **Invariants (so resuming needs no sanity check):**
> - Every committed step compiles and passes tests.
> - Any step that changes an interface updates ALL its implementers/fakes in the SAME step.
> - The unit of durability is the git commit. Interrupted mid-step (uncommitted) ⇒ git is at the
>   last green state ⇒ just redo the current step.

---

## Phase 1 — Leaf additions (new code, not wired in; build stays green)

- [x] **S1 — Models.** Added `TelegramPhotoSize` + `Photo []TelegramPhotoSize` on `TelegramMessage`
  (plus `LargestPhoto()` helper); added `ParsedWorkout` / `ParsedExercise` / `ParsedSet` (names, not Hevy IDs).
  Files: `internal/models/models.go`, `internal/models/models_test.go`. ⚠ run `go test ./internal/models/...` locally.

- [x] **S2 — Queue job types.** Added `JobPhotoWorkout` and `JobCommitWorkout` constants;
  added `FileID` and `DraftID` to `queue.Job`.
  Files: `internal/queue/queue.go`, `internal/queue/queue_test.go`. ⚠ run `go test ./internal/queue/...` locally.

- [x] **S3 — Hevy write client (new package).** `internal/hevy`: `Client` interface +
  real impl with `ListExerciseTemplates` (paginated + cached), `CreateExerciseTemplate`,
  `CreateWorkout`; plus `FakeClient` for downstream tests. ⚠ run `go test ./internal/hevy/...` locally.
  Files: `internal/hevy/client.go`, `internal/hevy/fake.go`, `internal/hevy/client_test.go`.
  Note: existing GET-workout/backfill calls left as-is (optional later refactor).

- [x] **S4 — AI image extraction.** Added `ExtractWorkoutFromImage` to `ai.Client`; implemented on
  `geminiClient` (inline base64 image + `responseSchema` JSON, CrossFit-primed prompt, low temp);
  added `baseURL` field for test injection; updated `fakeAi`. ⚠ run `go test ./internal/ai/... ./internal/handlers/...` locally.
  Files: `internal/ai/gemini.go`, `internal/ai/extract_test.go`, `internal/handlers/telegram_test.go` (fakeAi).

- [x] **S5 — Telegram edit/send methods.** Added `SendMessageReturningID`, `EditMessageText`,
  `EditMessageReplyMarkup` (+ `postForMessageID` helper, `baseURL` field for tests); updated `fakeTg`.
  ⚠ run `go test ./internal/telegram/... ./internal/handlers/...` locally.
  Files: `internal/telegram/client.go`, `internal/telegram/client_test.go`, `internal/handlers/telegram_test.go` (fakeTg).

- [ ] **S6 — DB usual-weight lookup.** Add `GetUsualWeight(ctx, exerciseTitle) (float64, bool, error)`
  (most-common recent non-null weight) to `db.Store`; implement on `tursoStore`; stub on `CustomDBAdapter`;
  update `fakeStore`; add a `store_test.go` case.
  Files: `internal/db/store.go`, `internal/db/custom_adapter.go`, `internal/db/store_test.go`,
  `internal/handlers/telegram_test.go` (fakeStore). Verify: `go test ./...`.

- [ ] **S7 — Draft store (new package).** `internal/draft`: `Draft` type (parsed workout + chatID +
  messageID + per-exercise status flags), Redis get/set/delete with TTL, and an edit-mode flag
  (get/set/clear "chat X awaiting <field> for draft Y exercise N").
  Files: `internal/draft/draft.go` (+ test). Verify: `go test ./internal/draft/...`.

## Phase 2 — Producer wiring (photos start getting queued)

- [ ] **S8 — Photo branch in HandleUpdate.** Detect `update.Message.Photo`, pick largest size,
  publish `Job{Type: JobPhotoWorkout, ChatID, FileID}`.
  Files: `internal/handlers/telegram.go`. Verify: `go test ./...`.
  Safe intermediate: worker's `Handle` default-case acks unknown types as no-ops, so queued photo
  jobs are harmlessly dropped until S10.

## Phase 3 — Consumer Phase-1 (parse → draft → review message)

- [ ] **S9 — Wire new deps into Processor.** Add `hevyClient hevy.Client` and `draftStore *draft.Store`
  to `Processor` + `NewProcessor`; update `cmd/bot/main.go`, `cmd/worker/main.go`, and tests.
  Fields unused this step ⇒ still green.
  Files: `internal/handlers/processor.go`, `cmd/bot/main.go`, `cmd/worker/main.go`, tests.
  Verify: `go build ./... && go test ./...`.

- [ ] **S10 — processPhotoWorkout (Phase 1 body).** Download image → `ExtractWorkoutFromImage` →
  resolve template `type` + Layer-1/2 weight fill (skip bodyweight; fill weighted from `GetUsualWeight`) →
  save `Draft` to Redis → send review message → store its `message_id` in the draft.
  Add `case JobPhotoWorkout` to `Handle`.
  Files: `internal/handlers/processor.go`. Verify: tests w/ fakes; manual: photo ⇒ review appears (buttons inert).

## Phase 4 — Edit loop (bot-side, against Redis; split into 3)

- [ ] **S11a — Confirm / Cancel.** Give `TelegramHandler` the draft store (constructor + cmd/bot + tests).
  Callback router handles `ok:<id>` (publish `JobCommitWorkout`) and `x:<id>` (delete draft + message).
  Files: `internal/handlers/telegram.go`, `cmd/bot/main.go`, tests. Verify: `go test ./...`.
  Safe intermediate: commit jobs no-op until S12.

- [ ] **S11b — Per-exercise edit + weight buttons.** Callback `ed:<id>:<ex>` opens the per-exercise
  submenu; `ew:<id>:<ex>` shows weight quick-buttons (16/20/24/32/other) and sets it; `rm:<id>:<ex>`
  removes; `bk:<id>` back. Redraw in place via `EditMessageText`.
  Files: `internal/handlers/telegram.go`. Verify: `go test ./...`.

- [ ] **S11c — Text-input edits (name / reps).** Tapping Name/Reps sets the edit-mode flag; `HandleUpdate`
  intercepts the NEXT text from that chat (before command routing), applies it to the draft, redraws, clears flag.
  Files: `internal/handlers/telegram.go`. Verify: `go test ./...`.

## Phase 5 — Consumer Phase-3 (commit to Hevy)

- [ ] **S12 — processCommitWorkout.** Read draft → resolve each name via template cache →
  `CreateExerciseTemplate` for new customs → `CreateWorkout` → reply summary → delete draft.
  Idempotency: delete/flag the draft on success so an at-least-once retry can't double-POST to Hevy.
  Add `case JobCommitWorkout` to `Handle`.
  Files: `internal/handlers/processor.go`. Verify: full flow; tests w/ FakeHevy.

## Phase 6 — Polish

- [ ] **S13 — Stats grouping.** Add CrossFit movements to `muscleKeywords`.
  Files: `internal/db/store.go`. Verify: `go test ./...`.

- [ ] **S14 — Docs.** Update README architecture/commands; note the photo flow + RUN_WORKER_IN_PROCESS.
  Files: `README.md`. Verify: n/a.

- [ ] **S15 — End-to-end tests.** parse→draft→edit→commit with fakes; idempotency (double-deliver
  commit ⇒ one Hevy POST). Files: `internal/handlers/*_test.go`. Verify: `go test ./...`.

---

## Dependency notes (why this order)
- S1–S7 are leaves: each compiles alone; interface changes (S4/S5/S6) bundle their fake updates.
- S8 can ship before the consumer exists because unknown job types are acked as no-ops.
- S9 separates "add deps" (green, unused) from S10 "use deps" to keep steps small.
- S11a ships Confirm/Cancel before the commit consumer (S12) exists — commit jobs no-op until then.
- Redis now stores three things: the job streams (existing), drafts, and per-chat edit-mode flags.
