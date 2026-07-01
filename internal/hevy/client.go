// Package hevy is a typed client for Hevy's public REST API (https://api.hevyapp.com).
// It is the only place in the codebase that issues *write* calls to Hevy
// (create exercise template, create workout) plus the template-catalog read used
// to resolve exercise names to template IDs.
//
// Like the telegram and ai clients, it's a passive library: it's constructed once
// at startup, injected into the Processor, and called during the commit phase.
package hevy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"
)

const defaultBaseURL = "https://api.hevyapp.com"

// ExerciseTemplate is one entry in Hevy's exercise catalog.
type ExerciseTemplate struct {
	ID                    string   `json:"id"`
	Title                 string   `json:"title"`
	Type                  string   `json:"type"` // e.g. "weight_reps", "reps_only", "duration"
	PrimaryMuscleGroup    string   `json:"primary_muscle_group"`
	SecondaryMuscleGroups []string `json:"secondary_muscle_groups"`
	IsCustom              bool     `json:"is_custom"`
}

// CreateTemplateRequest is the input for creating a custom exercise.
// It is serialized wrapped under an "exercise" key, as Hevy expects.
type CreateTemplateRequest struct {
	Title             string   `json:"title"`
	ExerciseType      string   `json:"exercise_type"`               // "weight_reps", "reps_only", ...
	EquipmentCategory string   `json:"equipment_category"`          // "barbell", "kettlebell", "none", ...
	MuscleGroup       string   `json:"muscle_group"`                // primary muscle group
	OtherMuscles      []string `json:"other_muscles,omitempty"`
}

// WorkoutInput is the input for creating a workout. These structs double as the
// wire format (their json tags match Hevy's POST /v1/workouts body), wrapped
// under a "workout" key.
type WorkoutInput struct {
	Title     string          `json:"title"`
	StartTime string          `json:"start_time"`
	EndTime   string          `json:"end_time"`
	IsPrivate bool            `json:"is_private"`
	Exercises []ExerciseInput `json:"exercises"`
}

// ExerciseInput is one exercise within a created workout.
type ExerciseInput struct {
	ExerciseTemplateID string     `json:"exercise_template_id"`
	SupersetID         *int       `json:"superset_id"`
	Notes              string     `json:"notes,omitempty"`
	Sets               []SetInput `json:"sets"`
}

// SetInput is one set. Pointer fields are nullable: a nil WeightKG means the set
// has no weight (e.g. a bodyweight movement or an unfilled board entry).
type SetInput struct {
	Type            string   `json:"type"` // "warmup", "normal", "failure", "dropset"
	WeightKG        *float64 `json:"weight_kg"`
	Reps            *int     `json:"reps"`
	DistanceMeters  *float64 `json:"distance_meters,omitempty"`
	DurationSeconds *int     `json:"duration_seconds,omitempty"`
	RPE             *float64 `json:"rpe,omitempty"`
}

// Client is the Hevy API surface the rest of the app depends on.
// Three methods: read the catalog, create a custom exercise, create a workout.
type Client interface {
	// ListExerciseTemplates returns the full exercise catalog (built-ins + customs),
	// paginating as needed. Results are cached in memory with a TTL.
	ListExerciseTemplates(ctx context.Context) ([]ExerciseTemplate, error)
	// CreateExerciseTemplate creates a custom exercise and returns its new template ID.
	CreateExerciseTemplate(ctx context.Context, req CreateTemplateRequest) (string, error)
	// CreateWorkout creates a workout in Hevy and returns its new workout ID.
	CreateWorkout(ctx context.Context, in WorkoutInput) (string, error)
}

type client struct {
	apiKey string
	base   string
	http   *http.Client

	mu       sync.Mutex
	cache    []ExerciseTemplate
	cachedAt time.Time
	cacheTTL time.Duration
}

// New returns a Hevy client authenticated with the given API key.
func New(apiKey string) Client {
	return &client{
		apiKey:   apiKey,
		base:     defaultBaseURL,
		http:     &http.Client{Timeout: 15 * time.Second},
		cacheTTL: 30 * time.Minute,
	}
}

func (c *client) ListExerciseTemplates(ctx context.Context) ([]ExerciseTemplate, error) {
	c.mu.Lock()
	if c.cache != nil && time.Since(c.cachedAt) < c.cacheTTL {
		cached := c.cache
		c.mu.Unlock()
		return cached, nil
	}
	c.mu.Unlock()

	var all []ExerciseTemplate
	page := 1
	for {
		var body struct {
			Page      int                `json:"page"`
			PageCount int                `json:"page_count"`
			Templates []ExerciseTemplate `json:"exercise_templates"`
		}
		path := fmt.Sprintf("/v1/exercise_templates?page=%d", page)
		if err := c.do(ctx, http.MethodGet, path, nil, &body); err != nil {
			return nil, err
		}
		all = append(all, body.Templates...)
		if page >= body.PageCount || body.PageCount == 0 || len(body.Templates) == 0 {
			break
		}
		page++
	}

	c.mu.Lock()
	c.cache = all
	c.cachedAt = time.Now()
	c.mu.Unlock()
	return all, nil
}

func (c *client) CreateExerciseTemplate(ctx context.Context, req CreateTemplateRequest) (string, error) {
	wire := struct {
		Exercise CreateTemplateRequest `json:"exercise"`
	}{Exercise: req}

	// Hevy's create response types the id as a number even though catalog ids are
	// normally strings, so decode it loosely and stringify.
	var resp struct {
		ID    interface{} `json:"id"`
		Error string      `json:"error"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/exercise_templates", wire, &resp); err != nil {
		return "", err
	}
	if resp.ID == nil {
		return "", fmt.Errorf("hevy: create template returned no id (error: %q)", resp.Error)
	}

	// Invalidate cache so the new exercise is visible on the next lookup.
	c.mu.Lock()
	c.cache = nil
	c.mu.Unlock()

	return stringifyID(resp.ID), nil
}

func (c *client) CreateWorkout(ctx context.Context, in WorkoutInput) (string, error) {
	wire := struct {
		Workout WorkoutInput `json:"workout"`
	}{Workout: in}

	var resp struct {
		ID    string `json:"id"`
		Error string `json:"error"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/workouts", wire, &resp); err != nil {
		return "", err
	}
	if resp.ID == "" {
		return "", fmt.Errorf("hevy: create workout returned no id (error: %q)", resp.Error)
	}
	return resp.ID, nil
}

// do performs an authenticated request and decodes a 2xx JSON body into out.
func (c *client) do(ctx context.Context, method, path string, reqBody, out interface{}) error {
	var bodyReader io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return fmt.Errorf("hevy: marshal request: %w", err)
		}
		bodyReader = bytes.NewReader(b)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.base+path, bodyReader)
	if err != nil {
		return fmt.Errorf("hevy: build request: %w", err)
	}
	req.Header.Set("api-key", c.apiKey)
	req.Header.Set("accept", "application/json")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("hevy: %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	respBytes, _ := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("hevy: %s %s returned %d: %s", method, path, resp.StatusCode, string(respBytes))
	}
	if out != nil && len(respBytes) > 0 {
		if err := json.Unmarshal(respBytes, out); err != nil {
			return fmt.Errorf("hevy: decode response: %w", err)
		}
	}
	return nil
}

func stringifyID(v interface{}) string {
	switch t := v.(type) {
	case string:
		return t
	case float64: // JSON numbers decode to float64
		return fmt.Sprintf("%.0f", t)
	default:
		return fmt.Sprintf("%v", t)
	}
}
