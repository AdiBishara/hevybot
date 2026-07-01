package hevy

import "context"

// FakeClient is an in-memory Client for tests in this and other packages
// (e.g. the Processor tests in S12). It records what it was asked to create
// and returns configurable canned results.
type FakeClient struct {
	Templates []ExerciseTemplate // returned by ListExerciseTemplates

	CreatedTemplates []CreateTemplateRequest // recorded
	NewTemplateID    string                  // returned by CreateExerciseTemplate (default "new-template-id")

	CreatedWorkouts []WorkoutInput // recorded
	NewWorkoutID    string         // returned by CreateWorkout (default "new-workout-id")

	ListErr           error
	CreateTemplateErr error
	CreateWorkoutErr  error
}

func (f *FakeClient) ListExerciseTemplates(ctx context.Context) ([]ExerciseTemplate, error) {
	return f.Templates, f.ListErr
}

func (f *FakeClient) CreateExerciseTemplate(ctx context.Context, req CreateTemplateRequest) (string, error) {
	if f.CreateTemplateErr != nil {
		return "", f.CreateTemplateErr
	}
	f.CreatedTemplates = append(f.CreatedTemplates, req)
	id := f.NewTemplateID
	if id == "" {
		id = "new-template-id"
	}
	return id, nil
}

func (f *FakeClient) CreateWorkout(ctx context.Context, in WorkoutInput) (string, error) {
	if f.CreateWorkoutErr != nil {
		return "", f.CreateWorkoutErr
	}
	f.CreatedWorkouts = append(f.CreatedWorkouts, in)
	id := f.NewWorkoutID
	if id == "" {
		id = "new-workout-id"
	}
	return id, nil
}
