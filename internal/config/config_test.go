package config

import (
	"os"
	"testing"
)

func TestRequireEnvInt64(t *testing.T) {
	os.Setenv("TEST_VALID_INT", "123")
	os.Setenv("TEST_INVALID_INT", "123abc")
	os.Setenv("TEST_EMPTY", "")
	defer os.Clearenv()

	val, err := requireEnvInt64("TEST_VALID_INT")
	if err != nil || val != 123 {
		t.Errorf("Expected 123, got %d, err %v", val, err)
	}

	_, err = requireEnvInt64("TEST_INVALID_INT")
	if err == nil {
		t.Error("Expected error on invalid int, got nil")
	}

	_, err = requireEnvInt64("TEST_EMPTY")
	if err == nil {
		t.Error("Expected error on empty env var, got nil")
	}
}
