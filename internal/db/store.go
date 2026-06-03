package db

import (
	"context"
	"database/sql"
	"fmt"

	_ "github.com/tursodatabase/libsql-client-go/libsql"
	"github.com/AdiBishara/hevybot/internal/models"
)

// Store defines the interface for database operations.
type Store interface {
	SaveWorkout(ctx context.Context, w *models.UnifiedWorkout) error
	DeleteWorkout(ctx context.Context, workoutID string) error
	GetLastWorkoutDetailed(ctx context.Context) (*models.LastWorkoutStats, error)
	GetRecentWorkoutsDetailed(ctx context.Context, limit int) ([]models.LastWorkoutStats, error)
	GetStats(ctx context.Context) (*models.LifetimeStats, error)
	GetMuscleGroup1RM(ctx context.Context, muscle string) ([]models.Exercise1RM, error)
}

type tursoStore struct {
	db *sql.DB
}

// NewTursoStore connects to the Turso database and returns a Store implementation.
func NewTursoStore(dbURL, authToken string) (Store, error) {
	url := fmt.Sprintf("%s?authToken=%s", dbURL, authToken)
	db, err := sql.Open("libsql", url)
	if err != nil {
		return nil, err
	}
	
	// Ping ensures the connection parameters are correct right away.
	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("ping failed: %w", err)
	}
	
	return &tursoStore{db: db}, nil
}

// SaveWorkout persists a unified workout payload.
func (s *tursoStore) SaveWorkout(ctx context.Context, w *models.UnifiedWorkout) error {
	// Use a transaction to ensure all or nothing is saved
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// 1. Upsert the Workout (ON CONFLICT REPLACE in case it was edited)
	workoutQuery := `
		INSERT INTO workouts (id, source_app, workout_type, title, routine_id, start_time, end_time, updated_at, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			source_app=excluded.source_app,
			workout_type=excluded.workout_type,
			title=excluded.title,
			routine_id=excluded.routine_id,
			start_time=excluded.start_time,
			end_time=excluded.end_time,
			updated_at=excluded.updated_at
	`
	_, err = tx.ExecContext(ctx, workoutQuery,
		w.ID, w.SourceApp, w.WorkoutType, w.Title, w.RoutineID, w.StartTime, w.EndTime, w.UpdatedAt, w.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert workout: %w", err)
	}

	// 2. Upsert Exercises & Sets
	for _, ex := range w.Exercises {
		// Use UPSERT to preserve local fields (like notes) if Hevy stops sending them.
		var exID int64
		err := tx.QueryRowContext(ctx, `
			INSERT INTO exercises (workout_id, idx, title, notes, exercise_template_id, superset_id)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(workout_id, idx) DO UPDATE SET
				title=excluded.title,
				exercise_template_id=excluded.exercise_template_id,
				superset_id=excluded.superset_id
			RETURNING id
		`, w.ID, ex.Index, ex.Title, ex.Notes, ex.ExerciseTemplateID, ex.SupersetID).Scan(&exID)
		if err != nil {
			return fmt.Errorf("upsert exercise: %w", err)
		}

		for _, set := range ex.Sets {
			_, err = tx.ExecContext(ctx, `
				INSERT INTO sets (exercise_id, idx, set_type, weight_kg, reps, distance_meters, duration_seconds, rpe)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?)
				ON CONFLICT(exercise_id, idx) DO UPDATE SET
					set_type=excluded.set_type,
					weight_kg=excluded.weight_kg,
					reps=excluded.reps,
					distance_meters=excluded.distance_meters,
					duration_seconds=excluded.duration_seconds,
					rpe=excluded.rpe
			`, exID, set.Index, set.Type, set.WeightKG, set.Reps, set.DistanceMeters, set.DurationSeconds, set.RPE)
			if err != nil {
				return fmt.Errorf("upsert set: %w", err)
			}
		}
		
		// Clean up any trailing sets that might have been deleted
		if _, err := tx.ExecContext(ctx, "DELETE FROM sets WHERE exercise_id = ? AND idx >= ?", exID, len(ex.Sets)); err != nil {
			return fmt.Errorf("cleanup sets: %w", err)
		}
	}

	// Clean up any trailing exercises that might have been deleted
	if _, err := tx.ExecContext(ctx, "DELETE FROM exercises WHERE workout_id = ? AND idx >= ?", w.ID, len(w.Exercises)); err != nil {
		return fmt.Errorf("cleanup exercises: %w", err)
	}

	return tx.Commit()
}

// DeleteWorkout removes a workout and its associated exercises and sets.
// We manually cascade the deletes to ensure no orphan records remain, as SQLite
// foreign key pragmas might not be globally enabled.
func (s *tursoStore) DeleteWorkout(ctx context.Context, workoutID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	// 1. Delete sets belonging to the exercises of this workout
	if _, err := tx.ExecContext(ctx, "DELETE FROM sets WHERE exercise_id IN (SELECT id FROM exercises WHERE workout_id = ?)", workoutID); err != nil {
		return fmt.Errorf("delete sets: %w", err)
	}

	// 2. Delete exercises
	if _, err := tx.ExecContext(ctx, "DELETE FROM exercises WHERE workout_id = ?", workoutID); err != nil {
		return fmt.Errorf("delete exercises: %w", err)
	}

	// 3. Delete the workout itself
	if _, err := tx.ExecContext(ctx, "DELETE FROM workouts WHERE id = ?", workoutID); err != nil {
		return fmt.Errorf("delete workout: %w", err)
	}

	return tx.Commit()
}

// GetLastWorkoutDetailed fetches the most recent workout title, time, total volume, total sets, and exercise list.
func (s *tursoStore) GetLastWorkoutDetailed(ctx context.Context) (*models.LastWorkoutStats, error) {
	var id, title, startTime string
	err := s.db.QueryRowContext(ctx, "SELECT id, title, start_time FROM workouts ORDER BY start_time DESC LIMIT 1").Scan(&id, &title, &startTime)
	if err == sql.ErrNoRows {
		return nil, nil // No workouts yet
	}
	if err != nil {
		return nil, err
	}

	stats := &models.LastWorkoutStats{
		Title:     title,
		StartTime: startTime,
	}

	// Get Volume and Sets
	var vol sql.NullFloat64
	var sets sql.NullInt64
	err = s.db.QueryRowContext(ctx, "SELECT SUM(s.weight_kg * s.reps), COUNT(s.id) FROM sets s JOIN exercises e ON s.exercise_id = e.id WHERE e.workout_id = ?", id).Scan(&vol, &sets)
	if err == nil {
		stats.Volume = vol.Float64
		stats.Sets = int(sets.Int64)
	}

	// Get Exercise List with Max Weight and Reps
	rows, err := s.db.QueryContext(ctx, "SELECT e.title, MAX(s.weight_kg), MAX(s.reps) FROM exercises e LEFT JOIN sets s ON e.id = s.exercise_id WHERE e.workout_id = ? GROUP BY e.id ORDER BY e.idx ASC", id)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var exTitle string
			var maxWeight sql.NullFloat64
			var maxReps sql.NullInt64
			if err := rows.Scan(&exTitle, &maxWeight, &maxReps); err == nil {
				if maxWeight.Valid && maxWeight.Float64 > 0 && maxReps.Valid {
					stats.Exercises = append(stats.Exercises, fmt.Sprintf("%s (Max: %.1f kg x %d reps)", exTitle, maxWeight.Float64, maxReps.Int64))
				} else {
					stats.Exercises = append(stats.Exercises, exTitle)
				}
			}
		}
	}

	return stats, nil
}

// GetRecentWorkoutsDetailed fetches a list of the most recent workouts with their exercises.
func (s *tursoStore) GetRecentWorkoutsDetailed(ctx context.Context, limit int) ([]models.LastWorkoutStats, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT id, title, start_time FROM workouts ORDER BY start_time DESC LIMIT ?", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var workouts []models.LastWorkoutStats
	type wRow struct {
		id, title, startTime string
	}
	var rs []wRow
	for rows.Next() {
		var r wRow
		if err := rows.Scan(&r.id, &r.title, &r.startTime); err == nil {
			rs = append(rs, r)
		}
	}
	rows.Close() // explicitly close to free connection before running inner queries

	for _, r := range rs {
		stats := models.LastWorkoutStats{
			Title:     r.title,
			StartTime: r.startTime,
		}

		exRows, err := s.db.QueryContext(ctx, "SELECT e.title, MAX(s.weight_kg) FROM exercises e LEFT JOIN sets s ON e.id = s.exercise_id WHERE e.workout_id = ? GROUP BY e.id ORDER BY e.idx ASC", r.id)
		if err == nil {
			for exRows.Next() {
				var exTitle string
				var maxWeight sql.NullFloat64
				if err := exRows.Scan(&exTitle, &maxWeight); err == nil {
					if maxWeight.Valid && maxWeight.Float64 > 0 {
						stats.Exercises = append(stats.Exercises, fmt.Sprintf("%s (Max: %.1f kg)", exTitle, maxWeight.Float64))
					} else {
						stats.Exercises = append(stats.Exercises, exTitle)
					}
				}
			}
			exRows.Close()
		}
		workouts = append(workouts, stats)
	}

	return workouts, nil
}

var muscleKeywords = map[string][]string{
	"Chest":     {"%bench press%", "%fly%", "%push up%", "%push-up%", "%pec%", "%chest press%", "%pullover%"},
	"Back":      {"%pull up%", "%pull-up%", "%row%", "%lat %", "%pulldown%", "%deadlift%", "%shrug%", "%chin up%"},
	"Legs":      {"%squat%", "%leg press%", "%leg extension%", "%leg curl%", "%calf%", "%lunge%", "%rdl%", "%romanian%", "%hip thrust%"},
	"Arms":      {"%bicep curl%", "%hammer curl%", "%preacher curl%", "%tricep%", "%triceps%", "%pushdown%", "%skullcrusher%", "%french press%"},
	"Shoulders": {"%overhead press%", "%military press%", "%lateral raise%", "%front raise%", "%face pull%", "%delt%"},
	"Core":      {"%crunch%", "%plank%", "%sit up%", "%leg raise%", "%ab%", "%russian twist%"},
}

// GetStats returns the total number of workouts, volume, and a breakdown per muscle group.
func (s *tursoStore) GetStats(ctx context.Context) (*models.LifetimeStats, error) {
	var stats models.LifetimeStats
	stats.MuscleCounts = make(map[string]int)

	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM workouts").Scan(&stats.TotalWorkouts)
	if err != nil {
		return nil, err
	}

	var totalWeight sql.NullFloat64
	err = s.db.QueryRowContext(ctx, "SELECT SUM(weight_kg * reps) FROM sets WHERE weight_kg IS NOT NULL AND reps IS NOT NULL").Scan(&totalWeight)
	if err != nil {
		return nil, err
	}
	stats.TotalVolume = totalWeight.Float64

	for muscle, keywords := range muscleKeywords {
		query := "SELECT COUNT(e.id) FROM exercises e WHERE "
		args := []interface{}{}
		for i, kw := range keywords {
			if i > 0 {
				query += " OR "
			}
			query += "e.title LIKE ?"
			args = append(args, kw)
		}
		var count int
		if err := s.db.QueryRowContext(ctx, query, args...).Scan(&count); err == nil {
			stats.MuscleCounts[muscle] = count
		}
	}

	return &stats, nil
}

// GetMuscleGroup1RM calculates the max 1RM for each exercise in a muscle group using the Epley formula.
func (s *tursoStore) GetMuscleGroup1RM(ctx context.Context, muscle string) ([]models.Exercise1RM, error) {
	likeClauses, ok := muscleKeywords[muscle]
	if !ok {
		return nil, fmt.Errorf("unknown muscle group: %s", muscle)
	}

	// Filter reps <= 15 for 1RM calculation to prevent Epley formula from overstating strength on high-rep sets.
	// But still capture max_weight regardless of reps.
	query := `SELECT e.title, 
	          MAX(CASE WHEN s.reps <= 15 THEN s.weight_kg * (1.0 + (s.reps / 30.0)) ELSE NULL END) as one_rm,
	          MAX(s.weight_kg) as max_weight 
	          FROM sets s JOIN exercises e ON s.exercise_id = e.id 
	          WHERE s.weight_kg IS NOT NULL AND s.reps IS NOT NULL AND (`
	args := []interface{}{}
	for i, clause := range likeClauses {
		if i > 0 {
			query += " OR "
		}
		query += "e.title LIKE ?"
		args = append(args, clause)
	}
	query += ") GROUP BY e.title ORDER BY one_rm DESC"

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var results []models.Exercise1RM
	for rows.Next() {
		var rm models.Exercise1RM
		var valRM sql.NullFloat64
		var valMax sql.NullFloat64
		if err := rows.Scan(&rm.Title, &valRM, &valMax); err != nil {
			return nil, err
		}
		rm.OneRM = valRM.Float64
		rm.MaxWeight = valMax.Float64
		results = append(results, rm)
	}

	return results, nil
}
