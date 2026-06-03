package models

import (
	"encoding/json"
	"testing"
)

func TestHevyWorkoutToUnified(t *testing.T) {
	// Create pointers for test data
	routineID := "routine-123"
	weight := 100.5
	reps := 5
	rpe := 8.5

	hw := &HevyWorkout{
		ID:        "workout-123",
		Title:     "Leg Day",
		RoutineID: &routineID,
		StartTime: "2026-06-01T10:00:00Z",
		EndTime:   "2026-06-01T11:00:00Z",
		UpdatedAt: "2026-06-01T11:05:00Z",
		CreatedAt: "2026-06-01T11:05:00Z",
		Exercises: []Exercise{
			{
				Index:              0,
				Title:              "Squat",
				Notes:              "Felt good",
				ExerciseTemplateID: "squat-template",
				Sets: []Set{
					{
						Index:    0,
						Type:     "normal",
						WeightKG: &weight,
						Reps:     &reps,
						RPE:      &rpe,
					},
				},
			},
		},
	}

	uw := hw.ToUnified()

	if uw.ID != hw.ID {
		t.Errorf("Expected ID %s, got %s", hw.ID, uw.ID)
	}
	if uw.SourceApp != "hevy" {
		t.Errorf("Expected SourceApp hevy, got %s", uw.SourceApp)
	}
	if uw.WorkoutType != "lifting" {
		t.Errorf("Expected WorkoutType lifting, got %s", uw.WorkoutType)
	}
	if uw.Title != hw.Title {
		t.Errorf("Expected Title %s, got %s", hw.Title, uw.Title)
	}
	if uw.RoutineID == nil || *uw.RoutineID != routineID {
		t.Errorf("Expected RoutineID %s, got %v", routineID, uw.RoutineID)
	}
	if len(uw.Exercises) != 1 {
		t.Errorf("Expected 1 exercise, got %d", len(uw.Exercises))
	}
}

func TestHevyWorkoutToUnified_NullPointers(t *testing.T) {
	hw := &HevyWorkout{
		ID:    "workout-456",
		Title: "Quick Cardio",
		// RoutineID is nil
		Exercises: []Exercise{
			{
				Title: "Treadmill",
				Sets: []Set{
					{
						Index: 0,
						Type:  "normal",
						// WeightKG, Reps, RPE are nil
					},
				},
			},
		},
	}

	uw := hw.ToUnified()

	if uw.RoutineID != nil {
		t.Errorf("Expected nil RoutineID, got %v", uw.RoutineID)
	}
	if len(uw.Exercises) != 1 {
		t.Errorf("Expected 1 exercise, got %d", len(uw.Exercises))
	}
	if uw.Exercises[0].Sets[0].WeightKG != nil {
		t.Errorf("Expected nil WeightKG, got %v", uw.Exercises[0].Sets[0].WeightKG)
	}
}

func TestJSONUnmarshal_HevyWorkout(t *testing.T) {
	rawJSON := []byte(`{
		"id": "123",
		"title": "Push",
		"start_time": "2026-06-01T10:00:00Z",
		"exercises": [
			{
				"title": "Bench Press",
				"sets": [
					{
						"type": "normal",
						"weight_kg": 100,
						"reps": 10
					}
				]
			}
		]
	}`)

	var hw HevyWorkout
	err := json.Unmarshal(rawJSON, &hw)
	if err != nil {
		t.Fatalf("Failed to unmarshal JSON: %v", err)
	}

	if hw.ID != "123" {
		t.Errorf("Expected ID 123, got %s", hw.ID)
	}
	if hw.RoutineID != nil {
		t.Errorf("Expected RoutineID to be nil when missing from JSON, got %v", hw.RoutineID)
	}
	if len(hw.Exercises) != 1 {
		t.Fatalf("Expected 1 exercise, got %d", len(hw.Exercises))
	}
	if *hw.Exercises[0].Sets[0].WeightKG != 100 {
		t.Errorf("Expected weight 100, got %v", *hw.Exercises[0].Sets[0].WeightKG)
	}
}
