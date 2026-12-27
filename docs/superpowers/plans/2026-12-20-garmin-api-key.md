# Garmin API Key Setup Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Put a Garmin Personal API key in `.env` and load it into the bot's config as `GarminAPIKey`.

**Architecture:** One optional environment variable read by `internal/config`, following the pattern of `HEVY_API_KEY`. No Garmin calls in this plan.

**Tech Stack:** Go, environment variables.

## Context (from the planning chat, 2026-12-20)

- Product goal: a weekly well-being grid joining Hevy workouts (already in Turso: `workouts`, `exercises`, `sets`) with daily stats from a Garmin Cirqa tracker (sleep, HRV, Body Battery, stress, resting heart rate).
- Rejected: unofficial `python-garminconnect` login (risk of being logged out or banned), and Health Connect.
- Chosen: Garmin's official **Personal** API tier (https://developer.garmin.com/gc-developer-program/overview/). Pull only, no webhooks, so the bot will fetch on a schedule.
- Fallback for metrics the API does not return: Garmin Connect screenshots read by the existing Gemini image extraction.
- **Unverified:** which metrics "Health Data" includes, the history depth, the request format, and whether the Cirqa syncs to Garmin Connect like other Garmin devices.
- Third-party claims, not on Garmin's page (https://sahha.ai/blog/garmin-connect-api-reopened-fees/): the tier is free, the key is shown once and lasts 30 to 365 days, and access tokens last 24 hours.

## Global Constraints

- Never print, log, commit, or paste the key into a chat.
- `GARMIN_API_KEY` is optional: the bot must start without it.
- The working tree already has unrelated uncommitted changes. Stage only the files named here.
- The repo was on a detached `HEAD` at planning time. Check `git status` before committing; the main branch is `master`.

---

### Task 1: Create the key (the user does this by hand)

**Files:**
- Modify: `.env` (git-ignored, never committed)

**Produces:** environment variable `GARMIN_API_KEY`.

- [ ] **Step 1:** Sign in at https://connect.garmin.com/app/settings/personalApiToken and create a key with the longest lifetime offered.
- [ ] **Step 2:** Open `.env` in an editor and add this line, with the real key after `=`:

```
GARMIN_API_KEY=
```

- [ ] **Step 3:** Note the expiry date somewhere you will see it.
- [ ] **Step 4:** Verify without showing the value:

```powershell
Select-String -Path .env -Pattern '^GARMIN_API_KEY=.+' -Quiet
```

Expected: `True`

- [ ] **Step 5:** Nothing to add in Koyeb: it is being dropped in favour of running locally. `docker-compose.yml` already passes `.env` through, so it needs no change.

### Task 2: Load the key into config

**Files:**
- Modify: `internal/config/config.go`
- Modify: `.env.example`
- Test: `internal/config/config_test.go`

**Produces:** `Config.GarminAPIKey string`, empty when unset.

- [ ] **Step 1: Write the failing test.** Append to `internal/config/config_test.go`:

```go
func TestLoadGarminAPIKey(t *testing.T) {
	for _, k := range []string{"TELEGRAM_BOT_TOKEN", "TURSO_DB_URL", "TURSO_AUTH_TOKEN", "GEMINI_API_KEY"} {
		t.Setenv(k, "x")
	}
	t.Setenv("TELEGRAM_CHAT_ID", "")

	for _, want := range []string{"", "test-key"} {
		t.Setenv("GARMIN_API_KEY", want)
		cfg, err := Load()
		if err != nil {
			t.Fatalf("Load() with GARMIN_API_KEY=%q: %v", want, err)
		}
		if cfg.GarminAPIKey != want {
			t.Errorf("GarminAPIKey = %q, want %q", cfg.GarminAPIKey, want)
		}
	}
}
```

- [ ] **Step 2: Run it and see it fail.** `go test ./internal/config/`. Expected: build error, `cfg.GarminAPIKey undefined`.
- [ ] **Step 3: Implement.** In `internal/config/config.go`, add to the `Config` struct below `HevyAPIKey`:

```go
	GarminAPIKey      string // Garmin Personal API key (optional; expires, renew in Garmin Connect)
```

and to the `cfg := &Config{...}` literal in `Load()`:

```go
		GarminAPIKey:          getEnv("GARMIN_API_KEY", ""),
```

- [ ] **Step 4:** Add to `.env.example` below the Hevy block:

```
# Garmin Personal API key (optional) — https://connect.garmin.com/app/settings/personalApiToken
GARMIN_API_KEY=
```

- [ ] **Step 5: Run the tests.** `go test ./...`. Expected: all packages pass.
- [ ] **Step 6: Commit** only these files:

```powershell
git add internal/config/config.go internal/config/config_test.go .env.example docs/superpowers/plans/2026-12-20-garmin-api-key.md
```

```powershell
git commit -m "config: add optional GARMIN_API_KEY"
```

## Next (needs its own plan)

Read Garmin's official documentation for the Personal key's request format, make one test request, and record which of sleep, HRV, Body Battery, stress and resting heart rate come back and how far back. Design the storage table and weekly report only after that.
