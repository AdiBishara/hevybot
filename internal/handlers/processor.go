package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/AdiBishara/hevybot/internal/ai"
	"github.com/AdiBishara/hevybot/internal/ai/prompts"
	"github.com/AdiBishara/hevybot/internal/db"
	"github.com/AdiBishara/hevybot/internal/models"
	"github.com/AdiBishara/hevybot/internal/queue"
	"github.com/AdiBishara/hevybot/internal/sync"
	"github.com/AdiBishara/hevybot/internal/telegram"
)

// hevyAPIClient is used to pull full workout details from the Hevy REST API.
// A timeout is set so a slow upstream cannot hang the worker indefinitely.
var hevyAPIClient = &http.Client{Timeout: 15 * time.Second}

// Processor executes queued jobs. It holds the same dependencies the inline
// handlers used to, but is driven by the worker consuming the Redis stream
// rather than by HTTP requests.
type Processor struct {
	logger     *slog.Logger
	store      db.Store
	aiClient   ai.Client
	tgClient   telegram.Client
	hevyAPIKey string
	chatID     int64
}

// NewProcessor constructs a Processor for the worker.
func NewProcessor(logger *slog.Logger, store db.Store, aiClient ai.Client, tgClient telegram.Client, hevyAPIKey string, chatID int64) *Processor {
	return &Processor{
		logger:     logger,
		store:      store,
		aiClient:   aiClient,
		tgClient:   tgClient,
		hevyAPIKey: hevyAPIKey,
		chatID:     chatID,
	}
}

// Handle is the queue.Handler entry point. Returning an error tells the broker
// to retry (and eventually dead-letter) the job.
func (p *Processor) Handle(ctx context.Context, job queue.Job) error {
	switch job.Type {
	case queue.JobWorkoutFeedback:
		return p.processWorkout(ctx, job.WorkoutID)
	case queue.JobTelegramCommand:
		// Commands handle their own errors by messaging the user, so they are
		// best-effort: we return nil to avoid re-sending duplicate replies.
		p.routeCommand(ctx, job.ChatID, job.Text)
		return nil
	default:
		// Unknown type: returning nil acks it (it would never succeed on retry).
		p.logger.Warn("processor: unknown job type", "type", job.Type)
		return nil
	}
}

// processWorkout implements the "pull" half of the ping-and-pull pattern:
// fetch the full workout from Hevy, persist it, and send AI coaching feedback.
// Transient failures (fetch/save) return an error so the job is retried; a
// persistent failure ends up in the DLQ. AI feedback failure is non-fatal —
// we keep the saved data rather than dead-lettering a successfully stored workout.
func (p *Processor) processWorkout(ctx context.Context, workoutID string) error {
	if workoutID == "" {
		return nil
	}

	req, err := http.NewRequestWithContext(ctx, "GET", "https://api.hevyapp.com/v1/workouts/"+workoutID, nil)
	if err != nil {
		return fmt.Errorf("create hevy request: %w", err)
	}
	req.Header.Set("api-key", p.hevyAPIKey)

	resp, err := hevyAPIClient.Do(req)
	if err != nil {
		return fmt.Errorf("fetch workout: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		p.logger.Info("processor: workout 404, deleting", "workout_id", workoutID)
		if err := p.store.DeleteWorkout(ctx, workoutID); err != nil {
			return fmt.Errorf("delete workout: %w", err)
		}
		return nil
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("hevy api returned status %d", resp.StatusCode)
	}

	fetchedBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read hevy response: %w", err)
	}

	var workout models.HevyWorkout
	if err := json.Unmarshal(fetchedBytes, &workout); err != nil {
		// Malformed payload won't parse on retry either — dead-letter it.
		return fmt.Errorf("decode workout: %w", err)
	}

	p.logger.Info("processor: fetched workout", "title", workout.Title, "exercises", len(workout.Exercises))

	// Filter out test workouts so they don't pollute the database.
	lowerTitle := strings.ToLower(workout.Title)
	if strings.Contains(lowerTitle, "testworkout") || strings.Contains(lowerTitle, "test workout") {
		p.logger.Info("processor: skipping test workout", "title", workout.Title)
		return nil
	}

	if err := p.store.SaveWorkout(ctx, workout.ToUnified()); err != nil {
		return fmt.Errorf("save workout: %w", err)
	}
	p.logger.Info("processor: workout saved", "workout_id", workout.ID)

	// AI coaching feedback (best-effort).
	feedback, err := p.aiClient.GenerateCoachingFeedback(ctx, &workout)
	if err != nil {
		p.logger.Error("processor: AI feedback failed (workout still saved)", "error", err)
		return nil
	}

	var b strings.Builder
	b.WriteString(feedback)
	b.WriteString("\n\n*Exercises Performed:*\n")
	for _, ex := range workout.Exercises {
		b.WriteString(fmt.Sprintf("- %s\n", ex.Title))
	}

	if p.chatID != 0 {
		if err := p.tgClient.SendMessage(ctx, p.chatID, b.String()); err != nil {
			p.logger.Error("processor: failed to send telegram feedback", "error", err)
		}
	} else {
		p.logger.Warn("processor: TELEGRAM_CHAT_ID is 0, skipping feedback message")
	}
	return nil
}

func (p *Processor) routeCommand(ctx context.Context, chatID int64, cmd string) {
	switch {
	case strings.HasPrefix(cmd, "/start"):
		p.handleStart(ctx, chatID)
	case strings.HasPrefix(cmd, "/stats"):
		p.handleStats(ctx, chatID)
	case strings.HasPrefix(cmd, "/backfill"):
		p.handleBackfill(ctx, chatID)
	case strings.HasPrefix(cmd, "/lastworkout"):
		p.handleLastWorkout(ctx, chatID)
	case strings.HasPrefix(cmd, "/musclegroup"):
		p.handleMuscleGroup(ctx, chatID)
	default:
		p.handleFreeText(ctx, chatID, cmd)
	}
}

func (p *Processor) handleStart(ctx context.Context, chatID int64) {
	p.tgClient.SendMessage(ctx, chatID, "Welcome to HevyBot! Your workout data is actively syncing.\n\nTry /stats or /lastworkout, or ask me a fitness question!")
}

func (p *Processor) handleStats(ctx context.Context, chatID int64) {
	stats, err := p.store.GetStats(ctx)
	if err != nil {
		p.logger.Error("failed to get stats", "error", err)
		p.tgClient.SendMessage(ctx, chatID, "Sorry, I couldn't fetch your stats right now.")
		return
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("*Lifetime Stats*\n\nTotal Workouts: *%d*\nTotal Volume: *%.1f kg*\n\n", stats.TotalWorkouts, stats.TotalVolume))
	b.WriteString("*Muscle Group Training Frequency:*\n")
	for _, muscle := range slices.Sorted(maps.Keys(stats.MuscleCounts)) { // sorted: map order is random
		if count := stats.MuscleCounts[muscle]; count > 0 {
			b.WriteString(fmt.Sprintf("- %s: %d exercises logged\n", muscle, count))
		}
	}
	p.tgClient.SendMessage(ctx, chatID, b.String())
}

func (p *Processor) handleBackfill(ctx context.Context, chatID int64) {
	p.tgClient.SendMessage(ctx, chatID, "Starting historical backfill... this might take a minute.")
	totalSynced, err := sync.HevyBackfill(ctx, p.logger, p.hevyAPIKey, p.store)
	if err != nil {
		p.logger.Error("backfill failed", "error", err)
		p.tgClient.SendMessage(ctx, chatID, "Backfill encountered an error. Check logs for details.")
	} else {
		p.tgClient.SendMessage(ctx, chatID, fmt.Sprintf("Backfill complete! Synced %d historical workouts.", totalSynced))
	}
}

func (p *Processor) handleLastWorkout(ctx context.Context, chatID int64) {
	stats, err := p.store.GetLastWorkoutDetailed(ctx)
	if err != nil {
		p.logger.Error("failed to get last workout", "error", err)
		p.tgClient.SendMessage(ctx, chatID, "Sorry, I couldn't fetch your last workout.")
		return
	}
	if stats == nil {
		p.tgClient.SendMessage(ctx, chatID, "You haven't logged any workouts yet!")
		return
	}

	var b strings.Builder
	b.WriteString(fmt.Sprintf("*Last Workout: %s*\n", stats.Title))
	b.WriteString(fmt.Sprintf("Date: %s\n", stats.StartTime))
	b.WriteString(fmt.Sprintf("Volume: *%.1f kg*\n", stats.Volume))
	b.WriteString(fmt.Sprintf("Sets: %d\n\n", stats.Sets))
	b.WriteString("*Exercises Performed:*\n")
	for _, ex := range stats.Exercises {
		b.WriteString(fmt.Sprintf("- %s\n", ex))
	}

	aiPrompt := fmt.Sprintf(prompts.NextWorkoutSuggestion, stats.Volume, stats.Sets, strings.Join(stats.Exercises, ", "))
	suggestion, aiErr := p.aiClient.Chat(ctx, aiPrompt)
	if aiErr == nil && suggestion != "" {
		b.WriteString("\n*Coach's Suggestion for Next Time:*\n")
		b.WriteString(suggestion)
	}

	p.tgClient.SendMessage(ctx, chatID, b.String())
}

func (p *Processor) handleMuscleGroup(ctx context.Context, chatID int64) {
	keyboard := map[string]interface{}{
		"inline_keyboard": [][]map[string]string{
			{
				{"text": "Chest", "callback_data": "muscle:Chest"},
				{"text": "Back", "callback_data": "muscle:Back"},
			},
			{
				{"text": "Legs", "callback_data": "muscle:Legs"},
				{"text": "Arms", "callback_data": "muscle:Arms"},
			},
			{
				{"text": "Shoulders", "callback_data": "muscle:Shoulders"},
				{"text": "Core", "callback_data": "muscle:Core"},
			},
		},
	}
	p.tgClient.SendKeyboard(ctx, chatID, "Select a muscle group to view your total lifetime volume:", keyboard)
}

func (p *Processor) handleFreeText(ctx context.Context, chatID int64, cmd string) {
	// Debug only: message content shows in local LOG_FORMAT=text runs, not production logs.
	p.logger.Debug("routing free text to intent classifier", "text", cmd)

	intent, err := p.aiClient.ClassifyIntent(ctx, cmd)
	if err != nil {
		p.logger.Error("failed to classify intent", "error", err)
		intent = "GENERAL"
	}
	p.logger.Info("intent classified", "intent", intent)

	var prompt string
	switch intent {
	case "ROUTINE_GEN":
		prompt = fmt.Sprintf(prompts.SystemRoutineGen, p.recentHistory(ctx))
	case "AUDIBLE":
		prompt = fmt.Sprintf(prompts.SystemAudible, p.recentHistory(ctx))
	case "ANALYTICS":
		var hist strings.Builder
		stats, _ := p.store.GetStats(ctx)
		if stats != nil {
			hist.WriteString(fmt.Sprintf("Total Workouts: %d\nTotal Volume: %.1f kg\n", stats.TotalWorkouts, stats.TotalVolume))
			for _, m := range slices.Sorted(maps.Keys(stats.MuscleCounts)) {
				if c := stats.MuscleCounts[m]; c > 0 {
					hist.WriteString(fmt.Sprintf("- %s exercises logged: %d\n", m, c))
				}
			}
		}
		prompt = fmt.Sprintf(prompts.SystemAnalytics, hist.String())
	case "FORM_CHECK":
		prompt = prompts.SystemFormCheck
	case "NUTRITION":
		prompt = prompts.SystemNutrition
	case "MOTIVATION":
		prompt = prompts.SystemMotivation
	default:
		prompt = prompts.SystemGeneral
	}

	prompt += "\n\nUser's Message: " + cmd

	p.logger.Info("sending generated prompt to gemini chat", "intent", intent, "prompt_length", len(prompt))

	response, err := p.aiClient.Chat(ctx, prompt)
	p.logger.Info("received response from gemini chat", "error_present", err != nil, "response_length", len(response))

	if err != nil {
		p.logger.Error("failed to generate answer from gemini", "error", err)
		p.tgClient.SendMessage(ctx, chatID, "I'm having trouble thinking right now. Try again later.")
		return
	}
	p.tgClient.SendMessage(ctx, chatID, response)
}

// recentHistory builds a textual summary of recent workouts for AI context injection.
func (p *Processor) recentHistory(ctx context.Context) string {
	recentWorkouts, _ := p.store.GetRecentWorkoutsDetailed(ctx, 10)
	var hist strings.Builder
	if len(recentWorkouts) > 0 {
		for _, w := range recentWorkouts {
			hist.WriteString(fmt.Sprintf("- %s (%s): %s\n", w.Title, w.StartTime, strings.Join(w.Exercises, ", ")))
		}
	} else {
		hist.WriteString("(No recent workouts found in database)\n")
	}
	return hist.String()
}
