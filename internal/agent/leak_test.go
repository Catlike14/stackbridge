package agent

import (
	"encoding/base64"
	"testing"
)

func TestLeaksKey(t *testing.T) {
	const key = "sk-test-0123456789abcdefghij"
	tests := []struct {
		name string
		text string
		key  string
		want bool
	}{
		{"plain key", "bad key " + key, key, true},
		{"base64 key", "auth " + base64.StdEncoding.EncodeToString([]byte(key)), key, true},
		{"unrelated text", "model not found", key, false},
		{"short placeholder key", "model ollama not found", "ollama", false},
		{"empty key", "anything", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := leaksKey(tt.text, tt.key); got != tt.want {
				t.Fatalf("leaksKey(%q) = %v, want %v", tt.text, got, tt.want)
			}
		})
	}
}
