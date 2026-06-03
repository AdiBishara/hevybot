package handlers

import (
	"context"
	"testing"
	"strings"
	"log/slog"
	"os"
	"time"
	
	"github.com/AdiBishara/hevybot/internal/models"
)

// Fake store for testing
type fakeStore struct {
	stats *models.LifetimeStats
}
func (f *fakeStore) SaveWorkout(ctx context.Context, w *models.UnifiedWorkout) error { return nil }
func (f *fakeStore) DeleteWorkout(ctx context.Context, workoutID string) error { return nil }
func (f *fakeStore) GetLastWorkoutDetailed(ctx context.Context) (*models.LastWorkoutStats, error) { return nil, nil }
func (f *fakeStore) GetRecentWorkoutsDetailed(ctx context.Context, limit int) ([]models.LastWorkoutStats, error) { return nil, nil }
func (f *fakeStore) GetStats(ctx context.Context) (*models.LifetimeStats, error) { return f.stats, nil }
func (f *fakeStore) GetMuscleGroup1RM(ctx context.Context, muscle string) ([]models.Exercise1RM, error) { return nil, nil }

// Fake telegram client
type fakeTg struct {
	lastMessage string
}
func (f *fakeTg) SendMessage(ctx context.Context, chatID int64, text string) error {
	f.lastMessage = text
	return nil
}
func (f *fakeTg) SendKeyboard(ctx context.Context, chatID int64, text string, keyboard interface{}) error {
	f.lastMessage = text
	return nil
}

func (f *fakeTg) SetMyCommands(ctx context.Context, commands []models.BotCommand) error {
	return nil
}
func (f *fakeTg) AnswerCallbackQuery(ctx context.Context, callbackID string) error { return nil }
func (f *fakeTg) GetFileURL(ctx context.Context, fileID string) (string, error) { 
	return "test/path.mp4", nil 
}
func (f *fakeTg) DownloadFile(ctx context.Context, filePath string) ([]byte, error) { 
	return []byte("fake_video_bytes"), nil 
}

// Fake AI client
type fakeAi struct {
	lastUpload []byte
	lastAnalyze string
}
func (f *fakeAi) GenerateCoachingFeedback(ctx context.Context, w *models.HevyWorkout) (string, error) { return "", nil }
func (f *fakeAi) Chat(ctx context.Context, text string) (string, error) { return "", nil }
func (f *fakeAi) ClassifyIntent(ctx context.Context, text string) (string, error) { return "", nil }
func (f *fakeAi) UploadVideo(ctx context.Context, videoBytes []byte) (string, error) {
	f.lastUpload = videoBytes
	return "uri://fake_video", nil
}
func (f *fakeAi) AnalyzeForm(ctx context.Context, fileURI string) (string, error) {
	f.lastAnalyze = fileURI
	return "Stop rounding your back!", nil
}

func TestHandleStats(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	store := &fakeStore{
		stats: &models.LifetimeStats{
			TotalWorkouts: 42,
			TotalVolume:   15000.5,
			MuscleCounts: map[string]int{"Chest": 10},
		},
	}
	tg := &fakeTg{}
	
	h := NewTelegramHandler(logger, "", tg, store, nil, "", nil)
	
	h.handleStats(context.Background(), 123)
	
	if !strings.Contains(tg.lastMessage, "42") || !strings.Contains(tg.lastMessage, "15000.5") {
		t.Errorf("Stats formatting incorrect, got: %s", tg.lastMessage)
	}
}

func TestRouteCommand(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	store := &fakeStore{}
	tg := &fakeTg{}
	
	// Create a dummy AI client that just echoes the prompt (not strictly necessary but prevents panics if FreeText is called)
	// We'll leave it nil and avoid sending free text for this test, or we can just test the hardcoded commands.
	
	h := NewTelegramHandler(logger, "", tg, store, nil, "", nil)
	ctx := context.Background()
	var chatID int64 = 123

	// Test /start
	h.routeCommand(ctx, chatID, "/start")
	if !strings.Contains(tg.lastMessage, "Welcome to HevyBot") {
		t.Errorf("Expected start message, got: %s", tg.lastMessage)
	}

	// Test /musclegroup
	h.routeCommand(ctx, chatID, "/musclegroup")
	// tg.lastMessage won't be updated by SendKeyboard in our fake, but we can verify it didn't panic
}

func TestHandleVideoFormCheck(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	store := &fakeStore{}
	tg := &fakeTg{}
	ai := &fakeAi{}
	
	h := NewTelegramHandler(logger, "", tg, store, ai, "", nil)
	ctx := context.Background()
	var chatID int64 = 123

	h.handleVideoFormCheck(ctx, chatID, "file_123")

	if string(ai.lastUpload) != "fake_video_bytes" {
		t.Errorf("Expected AI to receive fake_video_bytes, got: %s", string(ai.lastUpload))
	}
	
	if ai.lastAnalyze != "uri://fake_video" {
		t.Errorf("Expected AI to analyze uri://fake_video, got: %s", ai.lastAnalyze)
	}

	if !strings.Contains(tg.lastMessage, "Stop rounding your back!") {
		t.Errorf("Expected feedback in last message, got: %s", tg.lastMessage)
	}
}

func TestThrottlingQueue(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	store := &fakeStore{}
	tg := &fakeTg{}
	ai := &fakeAi{}
	
	h := NewTelegramHandler(logger, "", tg, store, ai, "", nil)
	ctx := context.Background()

	// Push the first job
	h.jobQueue <- tgJob{ctx: ctx, chatID: 1, cmd: "/start"}
	
	// Wait a tiny bit for the worker to pick it up
	time.Sleep(100 * time.Millisecond)

	if !strings.Contains(tg.lastMessage, "Welcome to HevyBot") {
		t.Errorf("Worker did not process first job immediately")
	}

	// Reset last message
	tg.lastMessage = ""

	// Push the second job
	h.jobQueue <- tgJob{ctx: ctx, chatID: 1, cmd: "/start"}

	// Wait 1 second (which is less than the 12 second throttle)
	time.Sleep(1 * time.Second)

	// Verify that the second job HAS NOT been processed yet because of the throttle
	if tg.lastMessage != "" {
		t.Errorf("Worker processed second job too fast! Throttling failed.")
	}
}
