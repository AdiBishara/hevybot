package ai

import (
	"strings"
	"testing"

	"github.com/AdiBishara/hevybot/internal/models"
)

func TestBuildPrompt(t *testing.T) {
	// Setup mock workout
	weight := 100.5
	reps := 5
	rpe := 8.5
	dist := 1000.0
	dur := 300

	w := &models.HevyWorkout{
		Title:     "Test Workout",
		StartTime: "2026-06-01T10:00:00Z",
		EndTime:   "2026-06-01T11:00:00Z",
		Exercises: []models.Exercise{
			{
				Title: "Squat",
				Sets: []models.Set{
					{Index: 0, Type: "normal", WeightKG: &weight, Reps: &reps, RPE: &rpe},
					{Index: 1, Type: "normal", WeightKG: &weight, Reps: &reps}, // No RPE
				},
			},
			{
				Title: "Treadmill",
				Sets: []models.Set{
					{Index: 0, Type: "normal", DistanceMeters: &dist, DurationSeconds: &dur},
				},
			},
		},
	}

	prompt := buildPrompt(w)

	// Verify essential components are present
	if !strings.Contains(prompt, "Workout Title: Test Workout") {
		t.Errorf("Missing workout title")
	}
	if !strings.Contains(prompt, "Duration: 2026-06-01T10:00:00Z to 2026-06-01T11:00:00Z") {
		t.Errorf("Missing or incorrect duration")
	}

	// Verify Exercise 1 (Squat)
	if !strings.Contains(prompt, "- Squat") {
		t.Errorf("Missing Squat title")
	}
	if !strings.Contains(prompt, "Set 1: 100.5 kg x 5 reps (RPE: 8.5)") {
		t.Errorf("Missing or incorrect Set 1 format for Squat")
	}
	if !strings.Contains(prompt, "Set 2: 100.5 kg x 5 reps\n") {
		t.Errorf("Missing or incorrect Set 2 format for Squat")
	}

	// Verify Exercise 2 (Treadmill Cardio)
	if !strings.Contains(prompt, "- Treadmill") {
		t.Errorf("Missing Treadmill title")
	}
	if !strings.Contains(prompt, "Set 1: 1000.0 meters, 300 seconds") {
		t.Errorf("Missing or incorrect Cardio set format")
	}
}
