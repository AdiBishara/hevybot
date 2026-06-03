package sync

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/AdiBishara/hevybot/internal/db"
	"github.com/AdiBishara/hevybot/internal/models"
)

// HevyBackfill fetches all historical workouts from the Hevy API and saves them to the DB.
func HevyBackfill(ctx context.Context, logger *slog.Logger, apiKey string, dbStore db.Store) (int, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	page := 1
	totalSynced := 0

	type paginatedResponse struct {
		Workouts []models.HevyWorkout `json:"workouts"`
	}

	for {
		url := fmt.Sprintf("https://api.hevyapp.com/v1/workouts?page=%d&pageSize=10", page)
		req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
		if err != nil {
			return totalSynced, fmt.Errorf("failed to create request: %w", err)
		}
		
		req.Header.Set("api-key", apiKey)
		req.Header.Set("accept", "application/json")

		resp, err := client.Do(req)
		if err != nil {
			return totalSynced, fmt.Errorf("api request failed: %w", err)
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return totalSynced, fmt.Errorf("api returned status %d", resp.StatusCode)
		}

		var payload paginatedResponse
		if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
			resp.Body.Close()
			return totalSynced, fmt.Errorf("failed to decode response: %w", err)
		}
		resp.Body.Close()

		if len(payload.Workouts) == 0 {
			break
		}

		for _, w := range payload.Workouts {
			if err := dbStore.SaveWorkout(ctx, w.ToUnified()); err == nil {
				totalSynced++
			} else {
				logger.Warn("failed to save synced workout", "workout_id", w.ID, "error", err)
			}
		}

		page++
		time.Sleep(1 * time.Second) // rate limit
	}
	
	return totalSynced, nil
}
