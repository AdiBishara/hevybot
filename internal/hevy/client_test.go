package hevy

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// newTestClient points a real client at a mock server.
func newTestClient(base string) *client {
	return &client{
		apiKey:   "test-key",
		base:     base,
		http:     &http.Client{Timeout: 5 * time.Second},
		cacheTTL: 30 * time.Minute,
	}
}

func TestListExerciseTemplates_PaginatesAndAuthenticates(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)

		if r.Header.Get("api-key") != "test-key" {
			t.Errorf("missing/wrong api-key header: %q", r.Header.Get("api-key"))
		}
		if r.URL.Path != "/v1/exercise_templates" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}

		page := r.URL.Query().Get("page")
		w.Header().Set("Content-Type", "application/json")
		switch page {
		case "1":
			io.WriteString(w, `{"page":1,"page_count":2,"exercise_templates":[
				{"id":"A1","title":"Thruster","type":"weight_reps","primary_muscle_group":"legs"},
				{"id":"A2","title":"Pull Up","type":"reps_only","primary_muscle_group":"back"}]}`)
		case "2":
			io.WriteString(w, `{"page":2,"page_count":2,"exercise_templates":[
				{"id":"A3","title":"Wall Ball","type":"weight_reps","primary_muscle_group":"legs"}]}`)
		default:
			t.Errorf("unexpected page: %q", page)
		}
	}))
	defer srv.Close()

	c := newTestClient(srv.URL)
	got, err := c.ListExerciseTemplates(context.Background())
	if err != nil {
		t.Fatalf("ListExerciseTemplates: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("expected 3 templates across 2 pages, got %d", len(got))
	}
	if got[0].Title != "Thruster" || got[2].Title != "Wall Ball" {
		t.Errorf("unexpected templates: %+v", got)
	}
	if atomic.LoadInt32(&calls) != 2 {
		t.Errorf("expected 2 page requests, got %d", calls)
	}
}

func TestListExerciseTemplates_Caches(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		io.WriteString(w, `{"page":1,"page_count":1,"exercise_templates":[{"id":"A1","title":"Thruster"}]}`)
	}))
	defer srv.Close()

	c := newTestClient(srv.URL)
	if _, err := c.ListExerciseTemplates(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListExerciseTemplates(context.Background()); err != nil { // should hit cache
		t.Fatal(err)
	}
	if atomic.LoadInt32(&calls) != 1 {
		t.Errorf("expected 1 server call (second served from cache), got %d", calls)
	}
}

func TestCreateExerciseTemplate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/exercise_templates" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		b, _ := io.ReadAll(r.Body)
		// Body must be wrapped under "exercise" with the title.
		var got struct {
			Exercise CreateTemplateRequest `json:"exercise"`
		}
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatalf("bad request body: %v (%s)", err, string(b))
		}
		if got.Exercise.Title != "Devil Press" {
			t.Errorf("expected title 'Devil Press', got %q", got.Exercise.Title)
		}
		// Hevy returns the new id as a NUMBER here (spec quirk).
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"id":123}`)
	}))
	defer srv.Close()

	c := newTestClient(srv.URL)
	id, err := c.CreateExerciseTemplate(context.Background(), CreateTemplateRequest{
		Title: "Devil Press", ExerciseType: "weight_reps", EquipmentCategory: "dumbbell", MuscleGroup: "full_body",
	})
	if err != nil {
		t.Fatalf("CreateExerciseTemplate: %v", err)
	}
	if id != "123" {
		t.Errorf("expected stringified id '123', got %q", id)
	}
}

func TestCreateWorkout_SendsNestedBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/workouts" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		if r.Header.Get("api-key") != "test-key" {
			t.Errorf("missing api-key header")
		}
		b, _ := io.ReadAll(r.Body)
		var got struct {
			Workout WorkoutInput `json:"workout"`
		}
		if err := json.Unmarshal(b, &got); err != nil {
			t.Fatalf("bad body: %v (%s)", err, string(b))
		}
		if got.Workout.Title != "Saturday WOD" {
			t.Errorf("expected title, got %q", got.Workout.Title)
		}
		if len(got.Workout.Exercises) != 1 || got.Workout.Exercises[0].ExerciseTemplateID != "A1" {
			t.Errorf("expected one exercise with template id A1, got %+v", got.Workout.Exercises)
		}
		if w0 := got.Workout.Exercises[0].Sets[0].WeightKG; w0 == nil || *w0 != 42.5 {
			t.Errorf("expected weight 42.5, got %v", got.Workout.Exercises[0].Sets[0].WeightKG)
		}
		w.WriteHeader(http.StatusCreated)
		io.WriteString(w, `{"id":"w-789","title":"Saturday WOD"}`)
	}))
	defer srv.Close()

	c := newTestClient(srv.URL)
	weight := 42.5
	reps := 5
	id, err := c.CreateWorkout(context.Background(), WorkoutInput{
		Title:     "Saturday WOD",
		StartTime: "2026-06-08T10:00:00Z",
		EndTime:   "2026-06-08T10:30:00Z",
		Exercises: []ExerciseInput{{
			ExerciseTemplateID: "A1",
			Sets:               []SetInput{{Type: "normal", WeightKG: &weight, Reps: &reps}},
		}},
	})
	if err != nil {
		t.Fatalf("CreateWorkout: %v", err)
	}
	if id != "w-789" {
		t.Errorf("expected workout id 'w-789', got %q", id)
	}
}

func TestNon2xxReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `{"error":"exceeds-custom-exercise-limit"}`)
	}))
	defer srv.Close()

	c := newTestClient(srv.URL)
	_, err := c.CreateExerciseTemplate(context.Background(), CreateTemplateRequest{Title: "X"})
	if err == nil {
		t.Fatal("expected an error on 403, got nil")
	}
	if !strings.Contains(err.Error(), "exceeds-custom-exercise-limit") {
		t.Errorf("expected error to surface server message, got: %v", err)
	}
}
