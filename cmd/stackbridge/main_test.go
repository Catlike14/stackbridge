package main

import (
	"bytes"
	"context"
	"testing"

	"github.com/Catlike14/stackbridge/internal/agent"
)

func TestParseFault(t *testing.T) {
	tests := []struct {
		in      string
		want    agent.FaultMode
		wantErr bool
	}{
		{"", agent.NoFault, false},
		{"error", agent.FaultError, false},
		{"timeout", agent.FaultTimeout, false},
		{"garbage", agent.FaultGarbage, false},
		{"boom", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, err := parseFault(tt.in)
			if (err != nil) != tt.wantErr || got != tt.want {
				t.Errorf("parseFault(%q) = %q, %v", tt.in, got, err)
			}
		})
	}
}

func TestEnvOr(t *testing.T) {
	env := map[string]string{"SET": "v"}
	get := func(k string) string { return env[k] }
	if got := envOr(get, "SET", "d"); got != "v" {
		t.Errorf("set = %q", got)
	}
	if got := envOr(get, "UNSET", "d"); got != "d" {
		t.Errorf("unset = %q", got)
	}
}

func TestRunHelp(t *testing.T) {
	var out bytes.Buffer
	if err := run(context.Background(), []string{"-h"}, func(string) string { return "" }, &out); err != nil {
		t.Fatalf("run -h: %v", err)
	}
	if !bytes.Contains(out.Bytes(), []byte("-addr")) {
		t.Errorf("usage missing flags: %q", out.String())
	}
}
