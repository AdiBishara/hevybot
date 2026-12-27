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
	db, err := sql.Open("sqlite", "file:"+t.Name()+"?mode=memory&cache=shared")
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
					{Index: 0, Type: "normal", WeightKG: floatPtr(100), Reps: intPtr(5)}, // 1RM ~ 116.6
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
func intPtr(v int) *int           { return &v }

func TestMuscleGroupOf(t *testing.T) {
	cases := map[string]string{
		"Seated Cable Row":         "Back", // used to hit Core via "%ab%" in "Cable"
		"Lat Pulldown (Cable)":     "Back",
		"Lateral Raise (Dumbbell)": "Shoulders", // "lat" must not match "Lateral"
		"Romanian Deadlift":        "Legs",      // used to count as Back and Legs
		"Deadlift (Barbell)":       "Back",
		"Hanging Leg Raise":        "Core",
		"Ab Wheel":                 "Core",
		"Cable Crunch":             "Core",
		"Hip Abduction (Machine)":  "",
		"Rear Delt Reverse Fly":    "Shoulders",
		"Chest Fly (Cable)":        "Chest",
		"Triceps Pushdown":         "Arms",
		"Bench Press (Barbell)":    "Chest",
		"Squat (Barbell)":          "Legs",
	}
	for title, want := range cases {
		if got := muscleGroupOf(title); got != want {
			t.Errorf("muscleGroupOf(%q) = %q, want %q", title, got, want)
		}
	}
}

func TestSaveWorkout_RemovedExerciseDropsItsSets(t *testing.T) {
	store := setupTestDB(t)
	ctx := context.Background()

	w := &models.UnifiedWorkout{ID: "w1", SourceApp: "hevy", Title: "Day", Exercises: []models.Exercise{
		{Index: 0, Title: "Squat", Sets: []models.Set{{Index: 0, Type: "normal", WeightKG: floatPtr(100), Reps: intPtr(5)}}},
		{Index: 1, Title: "Leg Press", Sets: []models.Set{{Index: 0, Type: "normal", WeightKG: floatPtr(200), Reps: intPtr(10)}}},
	}}
	if err := store.SaveWorkout(ctx, w); err != nil {
		t.Fatal(err)
	}
	w.Exercises = w.Exercises[:1] // user deleted Leg Press in Hevy
	if err := store.SaveWorkout(ctx, w); err != nil {
		t.Fatal(err)
	}

	var n int
	if err := store.(*tursoStore).db.QueryRow("SELECT COUNT(*) FROM sets").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Errorf("expected 1 set left, got %d (orphans remain)", n)
	}
	stats, _ := store.GetStats(ctx)
	if stats.TotalVolume != 500 {
		t.Errorf("expected volume 500, got %.1f", stats.TotalVolume)
	}
}

func TestGetLastWorkoutDetailed_TopSet(t *testing.T) {
	store := setupTestDB(t)
	ctx := context.Background()

	w := &models.UnifiedWorkout{ID: "w1", SourceApp: "hevy", Title: "Push", StartTime: "2026-01-01T10:00:00Z", Exercises: []models.Exercise{
		{Index: 0, Title: "Bench Press", Sets: []models.Set{
			{Index: 0, Type: "warmup", WeightKG: floatPtr(40), Reps: intPtr(12)},
			{Index: 1, Type: "normal", WeightKG: floatPtr(100), Reps: intPtr(3)},
		}},
	}}
	if err := store.SaveWorkout(ctx, w); err != nil {
		t.Fatal(err)
	}
	stats, err := store.GetLastWorkoutDetailed(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := "Bench Press (Top set: 100.0 kg x 3 reps)"; len(stats.Exercises) != 1 || stats.Exercises[0] != want {
		t.Errorf("got %v, want [%s]", stats.Exercises, want)
	}
}
