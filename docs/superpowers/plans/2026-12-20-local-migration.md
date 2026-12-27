# Local Migration Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Run hevyAppBot on the user's Windows PC, with a Cloudflare Worker holding webhooks while the PC is off.

**Architecture:** Telegram and Hevy post to a Worker that stores each request in D1. One local Go program pulls rows one at a time, feeds them through the existing HTTP handlers in-process, and reports each done or failed. Data lives in a local SQLite file.

**Tech Stack:** Go 1.25, `modernc.org/sqlite` (already in `go.mod`), Cloudflare Workers + D1, Node 24 (relay tests only), Windows Task Scheduler.

Spec: `docs/superpowers/specs/2026-12-20-local-migration-design.md`

## Global Constraints

- No new Go dependencies. Redis, libSQL and chi are removed.
- Do not use Cloudflare Queues (24-hour retention on the free plan).
- A relay row is removed only after it has been processed.
- The database is never inside OneDrive; only finished backups are.
- The project folder lives outside OneDrive (`C:\dev\hevyAppBot`), so `.env` and `.git` never sync.
- Never print or commit secrets. The user runs every command that needs a token, and creates the Cloudflare account.
- `go build ./...` is expected to fail between Task 2 and Task 5. Each of those tasks tests its own package.

---

### Task 0: Start from a clean tree

At planning time there were uncommitted changes in many of the files below (and `internal/db/custom_adapter.go` was staged for deletion), on a detached `HEAD`.

- [ ] Run `git status`. Ask the user whether that work is finished.
- [ ] Run `go test ./...`, commit that work on its own, and branch: `git switch -c local-migration`.
- [ ] **Move the project out of OneDrive.** Close every editor and Claude session that has the folder open, then:

```powershell
New-Item -ItemType Directory -Force C:\dev
```

```powershell
Move-Item "$env:USERPROFILE\OneDrive\Desktop\hevyAppBot" C:\dev\hevyAppBot
```

Reopen the project from `C:\dev\hevyAppBot` and run `git status` to confirm the history moved with it. OneDrive may keep an old copy of `.env` in its online recycle bin. If you want it gone, delete only this project's files there (select them individually; never use "Empty recycle bin", which would remove other files too). Rotating the Telegram, Hevy and Gemini keys is the thorough alternative, and optional. All paths in this plan assume the new location.

---

### Task 1: The relay

**Files:** Create `relay/worker.mjs`, `relay/schema.sql`, `relay/wrangler.toml`, `relay/worker.test.mjs`

**Produces (HTTP):** `GET /next` returns `200 {"id","source","body"}` or `204`, and leases the row for 10 minutes so a second copy of the bot cannot collect it (a crashed bot's row reappears after the lease); `POST /done?id=N` and `POST /fail?id=N` return `200`. All three need `Authorization: Bearer <RELAY_TOKEN>`. `source` is `telegram` or `hevy`.

- [ ] **Step 1: `relay/schema.sql`**

```sql
CREATE TABLE IF NOT EXISTS inbox (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  source TEXT NOT NULL,
  body TEXT NOT NULL,
  dedup TEXT UNIQUE,
  attempts INTEGER NOT NULL DEFAULT 0,
  failed INTEGER NOT NULL DEFAULT 0,
  next_at INTEGER NOT NULL DEFAULT 0
);
```

- [ ] **Step 2: Failing test, `relay/worker.test.mjs`**

```js
import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { DatabaseSync } from "node:sqlite";
import worker from "./worker.mjs";

function env() {
  const db = new DatabaseSync(":memory:");
  db.exec(readFileSync(new URL("./schema.sql", import.meta.url), "utf8"));
  const stmt = (sql, args = []) => ({
    bind: (...a) => stmt(sql, a),
    run: async () => db.prepare(sql).run(...args),
    first: async () => db.prepare(sql).get(...args) ?? null,
  });
  return { DB: { prepare: (sql) => stmt(sql) }, RELAY_TOKEN: "t", TELEGRAM_WEBHOOK_SECRET: "s", HEVY_TOKEN: "h" };
}

const call = (e, method, path, headers = {}, body) =>
  worker.fetch(new Request("https://relay.test" + path, { method, headers, body }), e);
const tg = (e, id, secret = "s") =>
  call(e, "POST", "/webhooks/telegram", { "x-telegram-bot-api-secret-token": secret }, JSON.stringify({ update_id: id }));
const bot = (e, method, path) => call(e, method, path, { authorization: "Bearer t" });

test("rejects bad secrets", async () => {
  const e = env();
  assert.equal((await tg(e, 1, "wrong")).status, 401);
  assert.equal((await call(e, "GET", "/next")).status, 401);
});

test("stores once, serves oldest, deletes on done", async () => {
  const e = env();
  await tg(e, 1);
  await tg(e, 1);
  const first = await (await bot(e, "GET", "/next")).json();
  assert.equal(first.source, "telegram");
  await bot(e, "POST", "/done?id=" + first.id);
  assert.equal((await bot(e, "GET", "/next")).status, 204);
});

test("a row being worked on is not handed out twice", async () => {
  const e = env();
  await tg(e, 1);
  assert.equal((await bot(e, "GET", "/next")).status, 200);
  assert.equal((await bot(e, "GET", "/next")).status, 204);
});

test("a failed row does not block the next", async () => {
  const e = env();
  await tg(e, 1);
  assert.equal((await call(e, "POST", "/webhooks/hevy", { authorization: "wrong" }, "{}")).status, 401);
  assert.equal((await call(e, "POST", "/webhooks/hevy", {}, "{}")).status, 401);
  await call(e, "POST", "/webhooks/hevy", { authorization: "Bearer h" }, '{"workoutId":"w"}');
  const first = await (await bot(e, "GET", "/next")).json();
  await bot(e, "POST", "/fail?id=" + first.id);
  const second = await (await bot(e, "GET", "/next")).json();
  assert.equal(second.source, "hevy");
});
```

- [ ] **Step 3:** Run `node --test relay/worker.test.mjs`. Expected: FAIL, `worker.mjs` not found.
- [ ] **Step 4: `relay/worker.mjs`**

```js
const MAX_ATTEMPTS = 5;
const reply = (status) => new Response(null, { status });

// An exception here becomes a 500, so the sender retries instead of losing the message.
const save = (env, source, body, dedup) =>
  env.DB.prepare("INSERT OR IGNORE INTO inbox (source, body, dedup) VALUES (?, ?, ?)")
    .bind(source, body, dedup)
    .run();

export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    const route = request.method + " " + url.pathname;

    if (route === "POST /webhooks/telegram") {
      const secret = env.TELEGRAM_WEBHOOK_SECRET;
      if (!secret || request.headers.get("x-telegram-bot-api-secret-token") !== secret) return reply(401);
      const body = await request.text();
      let update;
      try {
        update = JSON.parse(body);
      } catch {
        return reply(400);
      }
      await save(env, "telegram", body, "tg:" + update.update_id);
      return reply(200);
    }

    // Hevy's webhook has a URL and a token field; the token is expected in the
    // Authorization header, either as is or with a "Bearer " prefix (unverified which).
    if (route === "POST /webhooks/hevy") {
      const token = env.HEVY_TOKEN;
      const auth = request.headers.get("authorization");
      if (!token || (auth !== token && auth !== "Bearer " + token)) return reply(401);
      const body = await request.text();
      if (body.length > 65536) return reply(413);
      await save(env, "hevy", body, null);
      return reply(200);
    }

    if (!env.RELAY_TOKEN || request.headers.get("authorization") !== "Bearer " + env.RELAY_TOKEN) return reply(401);
    const id = Number(url.searchParams.get("id"));

    if (route === "GET /next") {
      // Handing a row out also leases it for 10 minutes.
      const row = await env.DB.prepare(
        "UPDATE inbox SET next_at = unixepoch() + 600 WHERE id = (SELECT id FROM inbox WHERE failed = 0 AND next_at <= unixepoch() ORDER BY id LIMIT 1) RETURNING id, source, body",
      ).first();
      return row ? Response.json(row) : reply(204);
    }
    if (route === "POST /done") {
      await env.DB.prepare("DELETE FROM inbox WHERE id = ?").bind(id).run();
      return reply(200);
    }
    if (route === "POST /fail") {
      await env.DB.prepare(
        "UPDATE inbox SET attempts = attempts + 1, failed = (attempts + 1 >= ?), next_at = unixepoch() + 60 * (attempts + 1) WHERE id = ?",
      ).bind(MAX_ATTEMPTS, id).run();
      return reply(200);
    }
    return reply(404);
  },
};
```

- [ ] **Step 5: `relay/wrangler.toml`** (`database_id` is filled in during Task 6 from the output of `d1 create`)

```toml
name = "hevybot-relay"
main = "worker.mjs"
compatibility_date = "2026-12-01"

[[d1_databases]]
binding = "DB"
database_name = "hevybot-inbox"
database_id = "00000000-0000-0000-0000-000000000000"
```

- [ ] **Step 6:** Run `node --test relay/worker.test.mjs`. Expected: 4 pass.
- [ ] **Step 7:** `git add relay; git commit -m "relay: store webhooks in D1 until the bot collects them"`

---

### Task 2: Local SQLite store and backup

**Files:** Modify `internal/db/store.go`, `internal/db/migrations.go`, `internal/db/store_test.go`; Create `internal/db/backup.go`, `internal/db/backup_test.go`

**Produces:** `NewStore(path string) (Store, error)`, `RunMigrations(ctx, path string) error`, `Backup(ctx, dbPath, dir string, keep int) error`, `Store.HasWorkout(ctx, id string) (bool, error)`.

- [ ] **Step 1: Failing test, `internal/db/backup_test.go`**

```go
package db

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/AdiBishara/hevybot/internal/models"
)

func TestLocalStoreAndBackup(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "sub", "bot.db")
	backups := t.TempDir()

	if err := RunMigrations(ctx, path); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.(*sqliteStore).db.Close()

	if ok, err := store.HasWorkout(ctx, "w1"); err != nil || ok {
		t.Fatalf("before save: %v %v", ok, err)
	}
	w := &models.UnifiedWorkout{ID: "w1", SourceApp: "hevy", WorkoutType: "lifting", Title: "Push",
		StartTime: "2026-01-01T10:00:00Z", EndTime: "2026-01-01T11:00:00Z",
		UpdatedAt: "2026-01-01T11:00:00Z", CreatedAt: "2026-01-01T11:00:00Z"}
	if err := store.SaveWorkout(ctx, w); err != nil {
		t.Fatal(err)
	}
	if ok, _ := store.HasWorkout(ctx, "w1"); !ok {
		t.Fatal("expected workout to exist")
	}
	last, err := store.GetLastWorkoutDetailed(ctx)
	if err != nil || last == nil || last.StartTime != w.StartTime {
		t.Fatalf("last workout: %+v %v", last, err)
	}

	for range 2 { // the second run on the same day is a no-op
		if err := Backup(ctx, path, backups, 7); err != nil {
			t.Fatal(err)
		}
	}
	files, _ := filepath.Glob(filepath.Join(backups, "hevybot-*.db"))
	if len(files) != 1 {
		t.Fatalf("backups: %v", files)
	}
}
```

- [ ] **Step 2:** `go test ./internal/db/`. Expected: build errors (`NewStore`, `Backup` undefined).
- [ ] **Step 3: `store.go`.** Rename `tursoStore` to `sqliteStore` everywhere in `store.go` and `store_test.go`. Replace `open` and `NewTursoStore` with the code below, add `"os"` and `"path/filepath"` to the imports, and swap the libsql import for `_ "modernc.org/sqlite"`. Remove that blank import from `store_test.go`.

```go
// open opens the local SQLite file, creating its folder if needed.
func open(path string) (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	return sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
}

// NewStore opens the database at path.
func NewStore(path string) (Store, error) {
	db, err := open(path)
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("ping failed: %w", err)
	}
	return &sqliteStore{db: db}, nil
}

// HasWorkout reports whether a workout is already stored.
func (s *sqliteStore) HasWorkout(ctx context.Context, id string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM workouts WHERE id = ?", id).Scan(&n)
	return n > 0, err
}
```

Add to the `Store` interface:

```go
	HasWorkout(ctx context.Context, workoutID string) (bool, error)
```

- [ ] **Step 4: `migrations.go`.** Change the signature and the first lines to:

```go
// RunMigrations creates the tables in the database at path if they don't exist.
func RunMigrations(ctx context.Context, path string) error {
	db, err := open(path)
```

- [ ] **Step 5: `internal/db/backup.go`**

```go
package db

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Backup writes today's copy of the database into dir, if not already there,
// and keeps only the newest keep copies.
func Backup(ctx context.Context, dbPath, dir string, keep int) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	dest := filepath.Join(dir, "hevybot-"+time.Now().Format("2006-01-02")+".db")
	if _, err := os.Stat(dest); !errors.Is(err, fs.ErrNotExist) {
		return err // nil when today's copy exists
	}
	db, err := open(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	tmp := dest + ".tmp"
	_ = os.Remove(tmp) // left over from an interrupted run
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	files, err := filepath.Glob(filepath.Join(dir, "hevybot-*.db")) // sorted, oldest first
	if err != nil {
		return err
	}
	for i := 0; i < len(files)-keep; i++ {
		if err := os.Remove(files[i]); err != nil {
			return err
		}
	}
	return nil
}
```

- [ ] **Step 6:** `go test ./internal/db/`. Expected: PASS.
- [ ] **Step 7:** `git add internal/db; git commit -m "db: local SQLite file with daily backup"`

---

### Task 3: Handlers run synchronously, without Redis

**Files:** Create `internal/handlers/job.go`, `internal/handlers/edit_test.go`; Modify `processor.go`, `telegram.go`, `hevy.go`, `telegram_test.go`, `hevy_test.go`; Delete `internal/queue/`

**Produces:** `handlers.Job`, `handlers.JobType`, `handlers.Publisher`; `*Processor` satisfies `Publisher`.

- [ ] **Step 1: `internal/handlers/job.go`**

```go
package handlers

import "context"

// JobType is the kind of work a webhook produces.
type JobType string

const (
	JobWorkoutFeedback JobType = "workout_feedback"
	JobTelegramCommand JobType = "telegram_command"
)

// Job is one unit of work.
type Job struct {
	Type      JobType
	WorkoutID string
	ChatID    int64
	Text      string
}

// Publisher takes a job from a webhook handler.
type Publisher interface {
	Publish(ctx context.Context, job Job) error
}

// Publish runs the job right away; the relay row is the durable copy.
func (p *Processor) Publish(ctx context.Context, job Job) error {
	return p.Handle(ctx, job)
}
```

- [ ] **Step 2: Update references.** In `processor.go`, `telegram.go`, `hevy.go` and both test files: `queue.Job` → `Job`, `queue.Publisher` → `Publisher`, `queue.JobWorkoutFeedback` → `JobWorkoutFeedback`, `queue.JobTelegramCommand` → `JobTelegramCommand`, and drop the `internal/queue` import. In `telegram_test.go` delete `fakePublisher.Close`, and add to the fakes:

```go
// field on fakeStore
	known bool

func (f *fakeStore) HasWorkout(ctx context.Context, id string) (bool, error) { return f.known, nil }
```

- [ ] **Step 3: Failing test, `internal/handlers/edit_test.go`**

```go
package handlers

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestEditedWorkoutIsSilent(t *testing.T) {
	old := hevyAPIClient.Transport
	defer func() { hevyAPIClient.Transport = old }()
	hevyAPIClient.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"id":"w1","title":"Push"}`))}, nil
	})

	for _, known := range []bool{false, true} {
		tg := &fakeTg{}
		p := NewProcessor(slog.New(slog.DiscardHandler), &fakeStore{known: known}, &fakeAi{}, tg, "k", 1)
		if err := p.Publish(context.Background(), Job{Type: JobWorkoutFeedback, WorkoutID: "w1"}); err != nil {
			t.Fatal(err)
		}
		if sent := tg.lastMessage != ""; sent == known {
			t.Errorf("known=%v: message sent=%v", known, sent)
		}
	}
}
```

- [ ] **Step 4:** `go test ./internal/handlers/`. Expected: FAIL on `known=true: message sent=true`.
- [ ] **Step 5: Silent edits.** In `processWorkout`, replace the `SaveWorkout` block and the log line after it with:

```go
	known, err := p.store.HasWorkout(ctx, workout.ID)
	if err != nil {
		return fmt.Errorf("check workout: %w", err)
	}
	if err := p.store.SaveWorkout(ctx, workout.ToUnified()); err != nil {
		return fmt.Errorf("save workout: %w", err)
	}
	p.logger.Info("processor: workout saved", "workout_id", workout.ID, "edit", known)
	if known {
		return nil // edits update the data without new feedback
	}
```

- [ ] **Step 6: Make `telegram.go` synchronous,** so a row is not reported done while work is still running:
  - `ctx := context.Background()` + `go h.handleCallbackQuery(ctx, update.CallbackQuery)` → `h.handleCallbackQuery(r.Context(), update.CallbackQuery)`
  - both `go h.tgClient.SendMessage(context.Background(), ...)` size warnings, and the "busy" one → the same call without `go`, with `r.Context()`
  - both `go h.handleVideoFormCheck(context.Background(), ...)` → `h.handleVideoFormCheck(r.Context(), ...)`
- [ ] **Step 7:** Delete `internal/queue/`. Run `go test ./internal/handlers/`. Expected: PASS.
- [ ] **Step 8:** `git add -A internal/handlers internal/queue; git commit -m "handlers: run jobs synchronously, drop Redis"`

---

### Task 4: Pull from the relay

**Files:** Create `internal/relay/relay.go`, `internal/relay/relay_test.go`, `internal/handlers/dispatch.go`, `internal/handlers/dispatch_test.go`

**Produces:** `relay.Item{ID int64; Source, Body string}`, `relay.Client{URL, Token string}`, `(*Client).Run(ctx, logger, idle, handle func(context.Context, Item) error)`, `handlers.Dispatch(ctx, tg *TelegramHandler, hv *HevyHandler, source, body string) error`.

- [ ] **Step 1: Failing test, `internal/relay/relay_test.go`**

```go
package relay

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"
)

func TestRunReportsDoneAndFail(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	next := 0
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/next" {
			calls = append(calls, r.URL.Path+"?"+r.URL.RawQuery)
			return
		}
		next++
		if next > 2 {
			cancel()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		fmt.Fprintf(w, `{"id":%d,"source":"telegram","body":"{}"}`, next)
	}))
	defer srv.Close()

	c := &Client{URL: srv.URL, Token: "t"}
	c.Run(ctx, slog.New(slog.DiscardHandler), time.Millisecond, func(_ context.Context, it Item) error {
		if it.ID == 2 {
			return errors.New("boom")
		}
		return nil
	})

	if want := []string{"/done?id=1", "/fail?id=2"}; !slices.Equal(calls, want) {
		t.Errorf("calls = %v, want %v", calls, want)
	}
}
```

- [ ] **Step 2:** `go test ./internal/relay/`. Expected: build error.
- [ ] **Step 3: `internal/relay/relay.go`**

```go
// Package relay pulls stored webhooks from the Cloudflare Worker.
package relay

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"
)

// Item is one stored webhook request.
type Item struct {
	ID        int64  `json:"id"`
	Source    string `json:"source"`
	Body   string `json:"body"`
}

// Client talks to the relay.
type Client struct {
	URL   string
	Token string
}

var httpClient = &http.Client{Timeout: 30 * time.Second}

func (c *Client) do(ctx context.Context, method, path string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.URL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	req.Header.Set("User-Agent", "hevybot") // Cloudflare may block default library agents
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		resp.Body.Close()
		return nil, fmt.Errorf("relay %s: status %d", path, resp.StatusCode)
	}
	return resp, nil
}

// next returns the oldest pending item, or nil when there is none.
func (c *Client) next(ctx context.Context) (*Item, error) {
	resp, err := c.do(ctx, http.MethodGet, "/next")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNoContent {
		return nil, nil
	}
	var it Item
	if err := json.NewDecoder(resp.Body).Decode(&it); err != nil {
		return nil, err
	}
	return &it, nil
}

// Run handles items one at a time until ctx is cancelled. An item in progress
// is finished and reported even if ctx is cancelled meanwhile.
func (c *Client) Run(ctx context.Context, logger *slog.Logger, idle time.Duration, handle func(context.Context, Item) error) {
	for ctx.Err() == nil {
		it, err := c.next(ctx)
		if err != nil && ctx.Err() == nil {
			logger.Warn("relay: fetch failed", "error", err)
		}
		if it == nil {
			select {
			case <-ctx.Done():
			case <-time.After(idle):
			}
			continue
		}

		work := context.WithoutCancel(ctx)
		path := "/done"
		if err := handle(work, *it); err != nil {
			logger.Error("relay: item failed", "id", it.ID, "source", it.Source, "error", err)
			path = "/fail"
		}
		// Keep trying: moving on unreported would process the item twice.
		for {
			resp, err := c.do(work, http.MethodPost, fmt.Sprintf("%s?id=%d", path, it.ID))
			if err == nil {
				resp.Body.Close()
				break
			}
			logger.Warn("relay: report failed", "id", it.ID, "error", err)
			if ctx.Err() != nil {
				return
			}
			time.Sleep(idle)
		}
	}
}
```

- [ ] **Step 4:** `go test ./internal/relay/`. Expected: PASS.
- [ ] **Step 5: Failing test, `internal/handlers/dispatch_test.go`**

```go
package handlers

import (
	"context"
	"errors"
	"log/slog"
	"testing"
)

type failingPublisher struct{}

func (failingPublisher) Publish(context.Context, Job) error { return errors.New("boom") }

func TestDispatch(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	ctx := context.Background()
	body := `{"workoutId":"w1"}`

	ok := &fakePublisher{}
	if err := Dispatch(ctx, nil, NewHevyHandler(logger, "", ok), "hevy", body); err != nil || len(ok.jobs) != 1 {
		t.Fatalf("success: err=%v jobs=%d", err, len(ok.jobs))
	}
	if err := Dispatch(ctx, nil, NewHevyHandler(logger, "", failingPublisher{}), "hevy", body); err == nil {
		t.Error("expected an error when the job fails")
	}
	if err := Dispatch(ctx, nil, nil, "other", ""); err == nil {
		t.Error("expected an error for an unknown source")
	}
}
```

- [ ] **Step 6: `internal/handlers/dispatch.go`**

```go
package handlers

import (
	"context"
	"fmt"
	"net/http"
	"strings"
)

// status captures a handler's response code.
type status struct {
	code   int
	header http.Header
}

func (s *status) Header() http.Header         { return s.header }
func (s *status) WriteHeader(code int)        { s.code = code }
func (s *status) Write(b []byte) (int, error) { return len(b), nil }

// Dispatch feeds a relayed webhook through the matching handler.
func Dispatch(ctx context.Context, tg *TelegramHandler, hv *HevyHandler, source, body string) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("dispatch: panic: %v", v)
		}
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "/", strings.NewReader(body))
	if err != nil {
		return err
	}
	res := &status{code: http.StatusOK, header: http.Header{}}
	switch source {
	case "telegram":
		tg.HandleUpdate(res, req)
	case "hevy":
		hv.HandleWorkoutEvent(res, req)
	default:
		return fmt.Errorf("dispatch: unknown source %q", source)
	}
	if res.code >= 300 {
		return fmt.Errorf("dispatch: %s handler returned %d", source, res.code)
	}
	return nil
}
```

- [ ] **Step 7:** `go test ./internal/handlers/ ./internal/relay/`. Expected: PASS.
- [ ] **Step 8:** `git add internal/relay internal/handlers; git commit -m "relay: pull and dispatch stored webhooks"`

---

### Task 5: Config, entry points, cleanup

**Files:** Modify `internal/config/config.go`, `cmd/bot/main.go`, `cmd/sync/main.go`, `.env.example`, `Makefile`, `README.md`, `PROJECT_SUMMARY.md`; Delete `cmd/worker/`, `Dockerfile`, `docker-compose.yml`, `.dockerignore`

- [ ] **Step 1: `config.go`.** Remove the fields and loading code for `Port` (including its empty check), `TelegramWebhookSecret`, `HevyWebhookSecret` (the relay checks the Hevy token now), `TursoDBURL`, `TursoAuthToken` and `RedisURL`. Add the fields `DBPath`, `BackupDir`, `RelayURL`, `RelayToken` (all `string`), add `"path/filepath"` to the imports, and add before `cfg := &Config{`:

```go
	relayURL, err := requireEnv("RELAY_URL")
	if err != nil { return nil, err }
	relayToken, err := requireEnv("RELAY_TOKEN")
	if err != nil { return nil, err }

	dataDir, err := os.UserCacheDir() // %LOCALAPPDATA% on Windows: outside OneDrive
	if err != nil {
		return nil, fmt.Errorf("config: find data folder: %w", err)
	}
```

and in the literal:

```go
		DBPath:     getEnv("DB_PATH", filepath.Join(dataDir, "hevybot", "hevybot.db")),
		BackupDir:  getEnv("BACKUP_DIR", ""),
		RelayURL:   strings.TrimRight(relayURL, "/"),
		RelayToken: relayToken,
```

If `TestLoadGarminAPIKey` exists (from the Garmin key plan), add `"RELAY_URL"` and `"RELAY_TOKEN"` to its variable list.

- [ ] **Step 2: Replace `cmd/bot/main.go`**

```go
// The bot runs on the user's PC: it pulls webhooks from the relay and processes them.
package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/joho/godotenv"

	"github.com/AdiBishara/hevybot/internal/ai"
	"github.com/AdiBishara/hevybot/internal/config"
	"github.com/AdiBishara/hevybot/internal/db"
	"github.com/AdiBishara/hevybot/internal/handlers"
	"github.com/AdiBishara/hevybot/internal/models"
	"github.com/AdiBishara/hevybot/internal/relay"
	"github.com/AdiBishara/hevybot/internal/telegram"
)

// throttled spaces AI jobs to respect the Gemini free tier (5 requests a minute).
// Only the single relay loop calls it, so it needs no lock.
type throttled struct {
	next handlers.Publisher
	gap  time.Duration
	last time.Time
}

func (t *throttled) Publish(ctx context.Context, job handlers.Job) error {
	time.Sleep(time.Until(t.last.Add(t.gap)))
	defer func() { t.last = time.Now() }()
	return t.next.Publish(ctx, job)
}

func main() {
	_ = godotenv.Load()
	logger := newLogger()

	cfg, err := config.Load()
	if err != nil {
		logger.Error("failed to load config", "error", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := db.RunMigrations(ctx, cfg.DBPath); err != nil {
		logger.Error("failed to run database migrations", "error", err)
		os.Exit(1)
	}
	store, err := db.NewStore(cfg.DBPath)
	if err != nil {
		logger.Error("failed to open database", "error", err)
		os.Exit(1)
	}

	if cfg.BackupDir == "" {
		logger.Warn("BACKUP_DIR not set: no database backups")
	} else {
		go func() {
			for {
				if err := db.Backup(ctx, cfg.DBPath, cfg.BackupDir, 7); err != nil {
					logger.Error("backup failed", "error", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Hour):
				}
			}
		}()
	}

	aiClient := ai.NewGeminiClient(cfg.GeminiAPIKey, cfg.GeminiModel)
	tgClient := telegram.NewTelegramClient(cfg.TelegramBotToken)
	if err := tgClient.SetMyCommands(ctx, []models.BotCommand{
		{Command: "start", Description: "Start the bot and sync history"},
		{Command: "stats", Description: "View your lifetime workout stats"},
		{Command: "lastworkout", Description: "View detailed stats of your last workout"},
		{Command: "musclegroup", Description: "Select a muscle to view your 1RM records"},
	}); err != nil {
		logger.Warn("failed to set telegram menu commands", "error", err)
	}

	processor := handlers.NewProcessor(logger, store, aiClient, tgClient, cfg.HevyAPIKey, cfg.TelegramChatID)
	jobs := &throttled{next: processor, gap: 12 * time.Second}
	// The relay checks the Telegram secret and the Hevy token, so none is passed here.
	hevyH := handlers.NewHevyHandler(logger, "", jobs)
	telegramH := handlers.NewTelegramHandler(logger, "", tgClient, store, aiClient, jobs, cfg.AuthorizedChatIDs)

	logger.Info("bot started", "database", cfg.DBPath)
	client := &relay.Client{URL: cfg.RelayURL, Token: cfg.RelayToken}
	client.Run(ctx, logger, 5*time.Second, func(ctx context.Context, it relay.Item) error {
		return handlers.Dispatch(ctx, telegramH, hevyH, it.Source, it.Body)
	})
	logger.Info("bot stopped")
}

// newLogger writes to bot.log in the data folder, and to the console if there is one.
func newLogger() *slog.Logger {
	out := io.Writer(os.Stdout)
	if dir, err := os.UserCacheDir(); err == nil {
		dir = filepath.Join(dir, "hevybot")
		if os.MkdirAll(dir, 0o700) == nil {
			if f, err := os.OpenFile(filepath.Join(dir, "bot.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
				out = io.MultiWriter(f, os.Stdout) // file first: a windowless build has no stdout
			}
		}
	}
	return slog.New(slog.NewTextHandler(out, nil))
}
```

- [ ] **Step 3: `cmd/sync/main.go`.** Replace the database connection block (from `// 2. Connect to Database` to the `ctx := context.Background()` line) with the code below, change the "failed to connect to turso" wording with it, and delete the Koyeb comment above `config.Load`:

```go
	// 2. Open the database
	ctx := context.Background()
	if err := db.RunMigrations(ctx, cfg.DBPath); err != nil {
		logger.Error("failed to run database migrations", "error", err)
		os.Exit(1)
	}
	store, err := db.NewStore(cfg.DBPath)
	if err != nil {
		logger.Error("failed to open database", "error", err)
		os.Exit(1)
	}
```

- [ ] **Step 4: `.env.example`.** Remove `PORT`, `LOG_FORMAT`, `HEVY_WEBHOOK_SECRET`, `TELEGRAM_WEBHOOK_SECRET`, `TURSO_*`, `REDIS_URL` and `RUN_WORKER_IN_PROCESS` with their comments, and add:

```
# Cloudflare relay
RELAY_URL=https://hevybot-relay.your-subdomain.workers.dev
RELAY_TOKEN=a_long_random_string
# Folder for daily database backups, e.g. C:\Users\you\OneDrive\hevybot-backups
BACKUP_DIR=
# Optional; defaults to %LOCALAPPDATA%\hevybot\hevybot.db
DB_PATH=
```

- [ ] **Step 5: Replace `Makefile`** (recipe lines start with a tab)

```make
.PHONY: run build test

run:
	go run ./cmd/bot

build:
	go build -ldflags="-H windowsgui" -o bin/hevybot.exe ./cmd/bot

test:
	go test ./...
	node --test relay/worker.test.mjs
```

- [ ] **Step 6:** Delete `cmd/worker/`, `Dockerfile`, `docker-compose.yml`, `.dockerignore`. In `README.md` and `PROJECT_SUMMARY.md`, replace the descriptions of Turso, Redis, Docker, Koyeb and the worker with the architecture paragraph at the top of this plan.
- [ ] **Step 7:** Run `go mod tidy`, `go vet ./...`, `go test ./...`, `node --test relay/worker.test.mjs`. Expected: all pass, and `go.mod` no longer lists redis, libsql or chi.
- [ ] **Step 8:** `git add -A; git commit -m "run locally: single bot process, remove Koyeb-era pieces"` (check `git status` first).

---

### Task 6: Deploy and cut over (with the user)

- [ ] **Step 1:** The user creates a free Cloudflare account, then runs from `relay/`:

```powershell
npx wrangler login
```

```powershell
npx wrangler d1 create hevybot-inbox
```

Put the printed `database_id` into `relay/wrangler.toml`, then:

```powershell
npx wrangler d1 execute hevybot-inbox --remote --file=schema.sql
```

```powershell
npx wrangler deploy
```

```powershell
npx wrangler secret put RELAY_TOKEN
```

```powershell
npx wrangler secret put TELEGRAM_WEBHOOK_SECRET
```

```powershell
npx wrangler secret put HEVY_TOKEN
```

(`HEVY_TOKEN` is a long random string you invent. Enter the same string in the token field of Hevy's webhook settings in Step 5. It does not go into `.env`.)

- [ ] **Step 2:** The user fills `.env`: the values copied from Koyeb, plus `RELAY_URL`, `RELAY_TOKEN`, `BACKUP_DIR`.
- [ ] **Step 3:** Refill history, then build:

```powershell
go run ./cmd/sync
```

```powershell
go build -ldflags="-H windowsgui" -o bin/hevybot.exe ./cmd/bot
```

- [ ] **Step 4:** Register auto-start, from the project folder (the bot reads `.env` from its working folder):

```powershell
Register-ScheduledTask -TaskName hevybot -Trigger (New-ScheduledTaskTrigger -AtLogOn -User $env:USERNAME) -Action (New-ScheduledTaskAction -Execute "$PWD\bin\hevybot.exe" -WorkingDirectory "$PWD") -Settings (New-ScheduledTaskSettingsSet -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1) -ExecutionTimeLimit 0 -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries)
```

```powershell
Start-ScheduledTask hevybot
```

- [ ] **Step 5:** Note the current webhook addresses for rollback. Then the user points Telegram at the relay (replace the three placeholders), and changes the URL in Hevy's webhook settings to `<RELAY_URL>/webhooks/hevy` and the token field to `<HEVY_TOKEN>`. While testing, run `npx wrangler tail` in `relay/`: a 401 on `/webhooks/hevy` means Hevy sends the token differently from what the Worker expects, so stop and tell the planning chat:

```powershell
Invoke-RestMethod -Method Post -Uri "https://api.telegram.org/bot<BOT_TOKEN>/setWebhook" -Body @{ url = "<RELAY_URL>/webhooks/telegram"; secret_token = "<TELEGRAM_WEBHOOK_SECRET>" }
```

- [ ] **Step 6:** Test a message, a button press, a video and a new workout. Then run `Stop-ScheduledTask hevybot`, send a message and log a workout, start the task again, and confirm both are answered. Also run `bin\hevybot.exe` by hand while the task is running and confirm nothing is answered twice. (A bot killed mid-message gets that message back after 10 minutes, not at once.)
- [ ] **Step 7:** Edit and delete a test workout. If `%LOCALAPPDATA%\hevybot\bot.log` shows no Hevy job, plan a catch-up from Hevy's change feed.
- [ ] **Step 8:** Check the Worker's CPU time in the Cloudflare dashboard (limit 10 ms). After a few good days, the user cancels Koyeb and Turso.

**Rollback:** run Step 5's command with the old Koyeb address and secret, and restore the old address in Hevy.

Failed items stay in D1 and can be listed with:

```powershell
npx wrangler d1 execute hevybot-inbox --remote --command "SELECT id, source, attempts, body FROM inbox WHERE failed = 1"
```
