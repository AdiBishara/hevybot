package config

import (
	"os"
	"testing"
)

func TestRequireEnv(t *testing.T) {
	os.Setenv("TEST_PRESENT", "hello")
	os.Setenv("TEST_EMPTY", "")
	defer os.Clearenv()

	val, err := requireEnv("TEST_PRESENT")
	if err != nil || val != "hello" {
		t.Errorf("Expected 'hello', got %q, err %v", val, err)
	}

	_, err = requireEnv("TEST_EMPTY")
	if err == nil {
		t.Error("Expected error on empty env var, got nil")
	}

	_, err = requireEnv("TEST_MISSING_COMPLETELY")
	if err == nil {
		t.Error("Expected error on missing env var, got nil")
	}
}

func TestParseInt64List(t *testing.T) {
	cases := []struct {
		input    string
		expected int
	}{
		{"", 0},
		{"123", 1},
		{"123,456", 2},
		{"123,,456,", 2},
		{"abc,123", 1},
		{"123,123", 1}, // deduplication
	}

	for _, tc := range cases {
		result := parseInt64List(tc.input)
		if len(result) != tc.expected {
			t.Errorf("parseInt64List(%q): expected %d items, got %d (%v)", tc.input, tc.expected, len(result), result)
		}
	}
}
