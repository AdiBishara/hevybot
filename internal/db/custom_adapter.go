package db

import (
	"context"

	"github.com/AdiBishara/hevybot/internal/models"
)

// CustomDBAdapter is a blank slate for open-source users.
// If another developer wants to use PostgreSQL, MySQL, or MongoDB instead of Turso,
// they can inject their connection here and fulfill the Store interface.
type CustomDBAdapter struct {
	// A user could put their *sql.DB or *mongo.Client here
}

// NewCustomDBAdapter initializes the open-source custom adapter.
func NewCustomDBAdapter(connectionString string) (Store, error) {
	// TODO: Initialize your custom database connection
	return &CustomDBAdapter{}, nil
}

// SaveWorkout satisfies the Store interface.
func (c *CustomDBAdapter) SaveWorkout(ctx context.Context, w *models.UnifiedWorkout) error {
	// TODO: Open-source developer writes their custom SQL here to persist a UnifiedWorkout
	return nil
}

// DeleteWorkout satisfies the Store interface.
func (c *CustomDBAdapter) DeleteWorkout(ctx context.Context, workoutID string) error {
	// TODO: Open-source developer writes their custom SQL here
	return nil
}

// GetLastWorkoutDetailed satisfies the Store interface.
func (c *CustomDBAdapter) GetLastWorkoutDetailed(ctx context.Context) (*models.LastWorkoutStats, error) {
	// TODO: Open-source developer writes their custom SQL here
	return nil, nil
}

// GetRecentWorkoutsDetailed satisfies the Store interface.
func (c *CustomDBAdapter) GetRecentWorkoutsDetailed(ctx context.Context, limit int) ([]models.LastWorkoutStats, error) {
	// TODO: Open-source developer writes their custom SQL here
	return nil, nil
}

// GetStats satisfies the Store interface.
func (c *CustomDBAdapter) GetStats(ctx context.Context) (*models.LifetimeStats, error) {
	// TODO: Open-source developer writes their custom SQL here
	return &models.LifetimeStats{}, nil
}

// GetMuscleGroup1RM satisfies the Store interface.
func (c *CustomDBAdapter) GetMuscleGroup1RM(ctx context.Context, muscle string) ([]models.Exercise1RM, error) {
	// TODO: Open-source developer writes their custom SQL here
	return nil, nil
}
