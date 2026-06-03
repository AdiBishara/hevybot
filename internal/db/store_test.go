package db

import (
	"context"
	"database/sql"
	"testing"

	"github.com/AdiBishara/hevybot/internal/models"
	_ "modernc.org/sqlite"
)

func setupTestDB(t *testing.T) Store {
	// Connect to in-memory pure-go sqlite db
	db, err := sql.Open("sqlite", "file::memory:?cache=shared")
	if err != nil {
		t.Fatalf("failed to open test db: %v", err)
	}

	// Create tables
	schema := `
	CREATE TABLE IF NOT EXISTS workouts (
		id TEXT PRIMARY KEY,
		source_app TEXT NOT NULL,
		workout_type TEXT,
		title TEXT,
		routine_id TEXT,
		start_time TEXT,
		end_time TEXT,
		updated_at TEXT,
		created_at TEXT
	);

	CREATE TABLE IF NOT EXISTS exercises (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		workout_id TEXT NOT NULL,
		idx INTEGER NOT NULL,
		title TEXT NOT NULL,
		notes TEXT,
		exercise_template_id TEXT,
		superset_id INTEGER,
		UNIQUE(workout_id, idx)
	);

	CREATE TABLE IF NOT EXISTS sets (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		exercise_id INTEGER NOT NULL,
		idx INTEGER NOT NULL,
		set_type TEXT,
		weight_kg REAL,
		reps INTEGER,
		distance_meters REAL,
		duration_seconds INTEGER,
		rpe REAL,
		UNIQUE(exercise_id, idx)
	);
	`

	_, err = db.Exec(schema)
	if err != nil {
		t.Fatalf("failed to create schema: %v", err)
	}

	return &tursoStore{db: db}
}

func TestSaveWorkout_Upsert(t *testing.T) {
	store := setupTestDB(t)
	ctx := context.Background()

	w := &models.UnifiedWorkout{
		ID:        "w1",
		SourceApp: "hevy",
		Title:     "Legs",
		Exercises: []models.Exercise{
			{
				Index: 0,
				Title: "Squat",
				Notes: "Original Note",
				Sets: []models.Set{
					{Index: 0, Type: "normal", WeightKG: floatPtr(100), Reps: intPtr(5)},
				},
			},
		},
	}

	// Insert
	if err := store.SaveWorkout(ctx, w); err != nil {
		t.Fatalf("SaveWorkout failed: %v", err)
	}

	// Upsert with new notes and new set
	w.Exercises[0].Notes = "Updated Note"
	w.Exercises[0].Sets = append(w.Exercises[0].Sets, models.Set{
		Index: 1, Type: "normal", WeightKG: floatPtr(105), Reps: intPtr(3),
	})

	if err := store.SaveWorkout(ctx, w); err != nil {
		t.Fatalf("SaveWorkout upsert failed: %v", err)
	}

	stats, err := store.GetStats(ctx)
	if err != nil {
		t.Fatalf("GetStats failed: %v", err)
	}

	if stats.TotalWorkouts != 1 {
		t.Errorf("Expected 1 workout after upsert, got %d", stats.TotalWorkouts)
	}

	// Volume = 100*5 + 105*3 = 500 + 315 = 815
	if stats.TotalVolume != 815 {
		t.Errorf("Expected volume 815, got %.1f", stats.TotalVolume)
	}
}

func TestGetMuscleGroup1RM_EpleyFilter(t *testing.T) {
	store := setupTestDB(t)
	ctx := context.Background()

	// Insert workout with two squats: one 5-rep (should calc 1RM), one 20-rep (should ignore 1RM but keep max_weight)
	w := &models.UnifiedWorkout{
		ID:        "w1",
		SourceApp: "hevy",
		Title:     "Legs",
		Exercises: []models.Exercise{
			{
				Index: 0,
				Title: "Barbell Squat",
				Sets: []models.Set{
					{Index: 0, Type: "normal", WeightKG: floatPtr(100), Reps: intPtr(5)},  // 1RM ~ 116.6
					{Index: 1, Type: "normal", WeightKG: floatPtr(60), Reps: intPtr(20)}, // >15 reps, ignore 1RM
				},
			},
		},
	}

	if err := store.SaveWorkout(ctx, w); err != nil {
		t.Fatalf("SaveWorkout failed: %v", err)
	}

	rms, err := store.GetMuscleGroup1RM(ctx, "Legs")
	if err != nil {
		t.Fatalf("GetMuscleGroup1RM failed: %v", err)
	}

	if len(rms) != 1 {
		t.Fatalf("Expected 1 exercise, got %d", len(rms))
	}

	// 100 * (1 + 5/30) = 116.666
	if rms[0].OneRM < 116 || rms[0].OneRM > 117 {
		t.Errorf("Expected 1RM around 116.6, got %.1f", rms[0].OneRM)
	}

	if rms[0].MaxWeight != 100 {
		t.Errorf("Expected max weight 100, got %.1f", rms[0].MaxWeight)
	}
}

// Helpers
func floatPtr(v float64) *float64 { return &v }
func intPtr(v int) *int { return &v }
