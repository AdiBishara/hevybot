package queue

import (
	"encoding/json"
	"testing"
)

// TestJobJSON_RoundTrip ensures every Job variant survives the marshal/unmarshal
// that happens when a job is written to and read back from the Redis stream.
func TestJobJSON_RoundTrip(t *testing.T) {
	cases := []Job{
		{Type: JobWorkoutFeedback, WorkoutID: "abc-123"},
		{Type: JobTelegramCommand, ChatID: 555, Text: "give me a warmup"},
		{Type: JobPhotoWorkout, ChatID: 555, FileID: "AgACAgQ..."},
		{Type: JobCommitWorkout, ChatID: 555, DraftID: "draft:9f2a"},
	}

	for _, in := range cases {
		b, err := json.Marshal(in)
		if err != nil {
			t.Fatalf("marshal %s: %v", in.Type, err)
		}
		var out Job
		if err := json.Unmarshal(b, &out); err != nil {
			t.Fatalf("unmarshal %s: %v", in.Type, err)
		}
		if out != in {
			t.Errorf("round-trip mismatch for %s:\n got  %+v\n want %+v", in.Type, out, in)
		}
	}
}

// TestJobOmitEmpty confirms unused fields don't bloat the serialized payload.
func TestJobOmitEmpty(t *testing.T) {
	b, err := json.Marshal(Job{Type: JobPhotoWorkout, ChatID: 1, FileID: "f"})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(b)
	for _, absent := range []string{"workout_id", "text", "draft_id"} {
		if contains(s, absent) {
			t.Errorf("expected %q to be omitted, got: %s", absent, s)
		}
	}
	for _, present := range []string{"photo_workout", "file_id", "chat_id"} {
		if !contains(s, present) {
			t.Errorf("expected %q to be present, got: %s", present, s)
		}
	}
}

// TestJobTypeConstants pins the wire values so a rename can't silently break
// jobs already sitting in a Redis stream.
func TestJobTypeConstants(t *testing.T) {
	want := map[JobType]string{
		JobWorkoutFeedback: "workout_feedback",
		JobTelegramCommand: "telegram_command",
		JobPhotoWorkout:    "photo_workout",
		JobCommitWorkout:   "commit_workout",
	}
	for got, exp := range want {
		if string(got) != exp {
			t.Errorf("constant value drift: got %q want %q", string(got), exp)
		}
	}
}

func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && (indexOf(haystack, needle) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
