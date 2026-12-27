package handlers

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/AdiBishara/hevybot/internal/models"
	"github.com/AdiBishara/hevybot/internal/queue"
)

// ── Fakes ──────────────────────────────────────────────────────────────────

// fakePublisher records all published jobs for test assertions.
type fakePublisher struct {
	jobs []queue.Job
}

func (f *fakePublisher) Publish(ctx context.Context, job queue.Job) error {
	f.jobs = append(f.jobs, job)
	return nil
}
func (f *fakePublisher) Close() error { return nil }

// fakeStore satisfies db.Store.
type fakeStore struct {
	stats *models.LifetimeStats
}

func (f *fakeStore) SaveWorkout(ctx context.Context, w *models.UnifiedWorkout) error { return nil }
func (f *fakeStore) DeleteWorkout(ctx context.Context, workoutID string) error       { return nil }
func (f *fakeStore) GetLastWorkoutDetailed(ctx context.Context) (*models.LastWorkoutStats, error) {
	return nil, nil
}
func (f *fakeStore) GetRecentWorkoutsDetailed(ctx context.Context, limit int) ([]models.LastWorkoutStats, error) {
	return nil, nil
}
func (f *fakeStore) GetStats(ctx context.Context) (*models.LifetimeStats, error) { return f.stats, nil }
func (f *fakeStore) GetMuscleGroup1RM(ctx context.Context, muscle string) ([]models.Exercise1RM, error) {
	return nil, nil
}

// fakeTg satisfies telegram.Client.
type fakeTg struct {
	lastMessage  string
	lastEditedID int
}

func (f *fakeTg) SendMessage(ctx context.Context, chatID int64, text string) error {
	f.lastMessage = text
	return nil
}
func (f *fakeTg) SendKeyboard(ctx context.Context, chatID int64, text string, keyboard interface{}) error {
	f.lastMessage = text
	return nil
}
func (f *fakeTg) SetMyCommands(ctx context.Context, commands []models.BotCommand) error { return nil }
func (f *fakeTg) AnswerCallbackQuery(ctx context.Context, callbackID string) error      { return nil }
func (f *fakeTg) GetFileURL(ctx context.Context, fileID string) (string, error) {
	return "test/path.mp4", nil
}
func (f *fakeTg) DownloadFile(ctx context.Context, filePath string) (io.ReadCloser, int64, error) {
	return io.NopCloser(strings.NewReader("fake_video_bytes")), 16, nil
}
func (f *fakeTg) SendMessageReturningID(ctx context.Context, chatID int64, text string, keyboard interface{}) (int, error) {
	f.lastMessage = text
	return 4242, nil
}
func (f *fakeTg) EditMessageText(ctx context.Context, chatID int64, messageID int, text string, keyboard interface{}) error {
	f.lastMessage = text
	f.lastEditedID = messageID
	return nil
}
func (f *fakeTg) EditMessageReplyMarkup(ctx context.Context, chatID int64, messageID int, keyboard interface{}) error {
	f.lastEditedID = messageID
	return nil
}

// fakeAi satisfies ai.Client.
type fakeAi struct {
	lastAnalyze   string
	lastMime      string
	parsedWorkout models.ParsedWorkout
	extractErr    error
}

func (f *fakeAi) GenerateCoachingFeedback(ctx context.Context, w *models.HevyWorkout) (string, error) {
	return "", nil
}
func (f *fakeAi) Chat(ctx context.Context, text string) (string, error)           { return "", nil }
func (f *fakeAi) ClassifyIntent(ctx context.Context, text string) (string, error) { return "", nil }
func (f *fakeAi) UploadVideo(ctx context.Context, video io.Reader, size int64, mimeType string) (string, error) {
	return "uri://fake_video", nil
}
func (f *fakeAi) AnalyzeForm(ctx context.Context, fileURI, mimeType string) (string, error) {
	f.lastAnalyze = fileURI
	f.lastMime = mimeType
	return "Stop rounding your back!", nil
}
func (f *fakeAi) ExtractWorkoutFromImage(ctx context.Context, image io.Reader, size int64) (models.ParsedWorkout, error) {
	return f.parsedWorkout, f.extractErr
}

// ── Tests ──────────────────────────────────────────────────────────────────

func TestHandleStats_ViaProcessor(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	store := &fakeStore{
		stats: &models.LifetimeStats{
			TotalWorkouts: 42,
			TotalVolume:   15000.5,
			MuscleCounts:  map[string]int{"Chest": 10},
		},
	}
	tg := &fakeTg{}
	aiC := &fakeAi{}

	p := NewProcessor(logger, store, aiC, tg, "", 0)

	// Simulate a /stats job going through the processor
	err := p.Handle(context.Background(), queue.Job{
		Type:   queue.JobTelegramCommand,
		ChatID: 123,
		Text:   "/stats",
	})

	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !strings.Contains(tg.lastMessage, "42") || !strings.Contains(tg.lastMessage, "15000.5") {
		t.Errorf("Stats formatting incorrect, got: %s", tg.lastMessage)
	}
}

func TestRouteCommand_ViaProcessor(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	store := &fakeStore{}
	tg := &fakeTg{}
	aiC := &fakeAi{}

	p := NewProcessor(logger, store, aiC, tg, "", 0)

	// Test /start
	p.Handle(context.Background(), queue.Job{
		Type:   queue.JobTelegramCommand,
		ChatID: 123,
		Text:   "/start",
	})
	if !strings.Contains(tg.lastMessage, "Welcome to HevyBot") {
		t.Errorf("Expected start message, got: %s", tg.lastMessage)
	}

	// Test /musclegroup
	p.Handle(context.Background(), queue.Job{
		Type:   queue.JobTelegramCommand,
		ChatID: 123,
		Text:   "/musclegroup",
	})
	// tg.lastMessage should be the keyboard prompt
	if !strings.Contains(tg.lastMessage, "muscle group") {
		t.Errorf("Expected muscle group prompt, got: %s", tg.lastMessage)
	}
}

func TestPublishTelegramCommand(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	store := &fakeStore{}
	tg := &fakeTg{}
	pub := &fakePublisher{}

	h := NewTelegramHandler(logger, "", tg, store, nil, pub, nil)

	// Verify the handler constructor doesn't panic
	if h == nil {
		t.Fatal("expected handler, got nil")
	}

	// Directly test that publishing works through the publisher
	err := pub.Publish(context.Background(), queue.Job{
		Type:   queue.JobTelegramCommand,
		ChatID: 123,
		Text:   "give me a 15 minute mobility warmup",
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if len(pub.jobs) != 1 {
		t.Fatalf("expected 1 job, got %d", len(pub.jobs))
	}
	if pub.jobs[0].Type != queue.JobTelegramCommand {
		t.Errorf("expected job type telegram_command, got %s", pub.jobs[0].Type)
	}
}

func TestHandleVideoFormCheck(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))
	store := &fakeStore{}
	tg := &fakeTg{}
	aiC := &fakeAi{}
	pub := &fakePublisher{}

	h := NewTelegramHandler(logger, "", tg, store, aiC, pub, nil)
	ctx := context.Background()
	var chatID int64 = 123

	h.handleVideoFormCheck(ctx, chatID, "file_123", "", 1024)

	if aiC.lastMime != "video/mp4" {
		t.Errorf("expected default MIME video/mp4, got %q", aiC.lastMime)
	}

	if aiC.lastAnalyze != "uri://fake_video" {
		t.Errorf("Expected AI to analyze uri://fake_video, got: %s", aiC.lastAnalyze)
	}

	if !strings.Contains(tg.lastMessage, "Stop rounding your back!") {
		t.Errorf("Expected feedback in last message, got: %s", tg.lastMessage)
	}
}
