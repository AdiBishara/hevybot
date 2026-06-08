package models

// HevyEventsResponse represents the top-level paginated payload from GET /v1/workouts/events.
type HevyEventsResponse struct {
	Page      int            `json:"page"`
	PageCount int            `json:"page_count"`
	Events    []WorkoutEvent `json:"events"`
}

// WorkoutEvent represents the wrapper around a single workout action.
type WorkoutEvent struct {
	Type    string       `json:"type"`    // e.g., "updated", "created"
	Workout *HevyWorkout `json:"workout"` // Pointer handles potential nulls if an event lacks full data
}

// HevyWorkout represents the core workout payload.
type HevyWorkout struct {
	ID        string     `json:"id"`
	Title     string     `json:"title"`
	RoutineID *string    `json:"routine_id"` // Pointer: can be null for ad-hoc workouts
	StartTime string     `json:"start_time"`
	EndTime   string     `json:"end_time"`
	UpdatedAt string     `json:"updated_at"`
	CreatedAt string     `json:"created_at"`
	Exercises []Exercise `json:"exercises"`
}

// UnifiedWorkout represents the app-agnostic schema for all workouts stored in the database.
type UnifiedWorkout struct {
	ID          string
	SourceApp   string // e.g. "hevy", "strava", "strong"
	WorkoutType string // e.g. "lifting", "cardio", "mobility"
	Title       string
	RoutineID   *string
	StartTime   string
	EndTime     string
	UpdatedAt   string
	CreatedAt   string
	Exercises   []Exercise
}

// ToUnified translates a raw Hevy payload into our app-agnostic UnifiedWorkout schema.
func (h *HevyWorkout) ToUnified() *UnifiedWorkout {
	return &UnifiedWorkout{
		ID:          h.ID,
		SourceApp:   "hevy",
		WorkoutType: "lifting", // Hevy is primarily lifting
		Title:       h.Title,
		RoutineID:   h.RoutineID,
		StartTime:   h.StartTime,
		EndTime:     h.EndTime,
		UpdatedAt:   h.UpdatedAt,
		CreatedAt:   h.CreatedAt,
		Exercises:   h.Exercises,
	}
}

// Exercise represents an individual movement within a workout.
type Exercise struct {
	Index              int    `json:"index"`
	Title              string `json:"title"`
	Notes              string `json:"notes"`
	ExerciseTemplateID string `json:"exercise_template_id"`
	SupersetID         *int   `json:"superset_id"` // Pointer: null when not part of a superset
	Sets               []Set  `json:"sets"`
}

// Set represents the specific metrics captured for a single set.
type Set struct {
	Index           int      `json:"index"`
	Type            string   `json:"type"` // e.g., "normal", "warmup", "failure", "drop"
	WeightKG        *float64 `json:"weight_kg"`
	Reps            *int     `json:"reps"`
	DistanceMeters  *float64 `json:"distance_meters"`
	DurationSeconds *int     `json:"duration_seconds"`
	RPE             *float64 `json:"rpe"`
}

// Exercise1RM represents a calculated 1-rep max for a specific exercise.
type Exercise1RM struct {
	Title     string
	OneRM     float64
	MaxWeight float64
}

// LastWorkoutStats holds summary info and a list of exercises for the last workout.
type LastWorkoutStats struct {
	Title     string
	StartTime string
	Volume    float64
	Sets      int
	Exercises []string
}

// LifetimeStats holds global stats and a breakdown per muscle group.
type LifetimeStats struct {
	TotalWorkouts int
	TotalVolume   float64
	MuscleCounts  map[string]int
}

// TelegramUpdate represents the minimal structure of an inbound Telegram webhook payload.
// Extended in Phase 4 when command parsing is added.
type TelegramUpdate struct {
	UpdateID      int                   `json:"update_id"`
	Message       *TelegramMessage      `json:"message,omitempty"`
	CallbackQuery *TelegramCallbackQuery `json:"callback_query,omitempty"`
}

// TelegramCallbackQuery represents an incoming callback query from an inline keyboard.
type TelegramCallbackQuery struct {
	ID      string           `json:"id"`
	From    *TelegramUser    `json:"from"`
	Message *TelegramMessage `json:"message"`
	Data    string           `json:"data"`
}

// TelegramMessage holds the message body from a Telegram user.
type TelegramMessage struct {
	MessageID int                 `json:"message_id"`
	From      *TelegramUser       `json:"from,omitempty"`
	Chat      TelegramChat        `json:"chat"`
	Text      string              `json:"text,omitempty"`
	Video     *TelegramVideo      `json:"video,omitempty"`
	Document  *TelegramDocument   `json:"document,omitempty"`
	Photo     []TelegramPhotoSize `json:"photo,omitempty"`
}

// TelegramPhotoSize represents one size of an incoming photo. Telegram sends a
// photo as an array of sizes (thumbnail → full); the largest is the last element.
type TelegramPhotoSize struct {
	FileID       string `json:"file_id"`
	FileUniqueID string `json:"file_unique_id,omitempty"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	FileSize     int    `json:"file_size,omitempty"`
}

// LargestPhoto returns the highest-resolution photo size for OCR, or nil if none.
func (m *TelegramMessage) LargestPhoto() *TelegramPhotoSize {
	if len(m.Photo) == 0 {
		return nil
	}
	best := &m.Photo[0]
	for i := 1; i < len(m.Photo); i++ {
		if m.Photo[i].Width*m.Photo[i].Height > best.Width*best.Height {
			best = &m.Photo[i]
		}
	}
	return best
}

// TelegramVideo represents an incoming video file.
type TelegramVideo struct {
	FileID   string `json:"file_id"`
	FileSize int    `json:"file_size"`
	MimeType string `json:"mime_type,omitempty"`
}

// TelegramDocument represents an incoming document (sometimes videos are sent as documents).
type TelegramDocument struct {
	FileID   string `json:"file_id"`
	FileSize int    `json:"file_size"`
	MimeType string `json:"mime_type,omitempty"`
}

// TelegramUser holds the sender identity.
type TelegramUser struct {
	ID        int64  `json:"id"`
	FirstName string `json:"first_name"`
	Username  string `json:"username,omitempty"`
}

// TelegramChat identifies the chat context.
type TelegramChat struct {
	ID int64 `json:"id"`
}

// BotCommand represents a Telegram bot command for the menu.
type BotCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

// ParsedWorkout is the structured result of OCR-parsing a workout photo with Gemini.
// It holds exercise *names* (not Hevy template IDs); name→ID resolution happens later
// against the Hevy exercise-template catalog.
type ParsedWorkout struct {
	Title     string           `json:"title"`
	Exercises []ParsedExercise `json:"exercises"`
}

// ParsedExercise is one movement read off the board, with its sets.
type ParsedExercise struct {
	Name string      `json:"name"`
	Sets []ParsedSet `json:"sets"`
}

// ParsedSet is one set read off the board. WeightKG is a pointer because boards
// often omit the weight (e.g. kettlebell swings) — nil means "not written / unknown".
type ParsedSet struct {
	Type     string   `json:"type"`
	WeightKG *float64 `json:"weight_kg"`
	Reps     *int     `json:"reps"`
}
