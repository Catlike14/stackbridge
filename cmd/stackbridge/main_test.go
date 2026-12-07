package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Catlike14/stackbridge/internal/agent"
	"github.com/Catlike14/stackbridge/internal/store"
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

func noEnv(string) string { return "" }

func TestRunVersion(t *testing.T) {
	var out bytes.Buffer
	if err := run(context.Background(), []string{"version"}, noEnv, &out); err != nil {
		t.Fatalf("run version: %v", err)
	}
	if strings.TrimSpace(out.String()) == "" {
		t.Error("version printed nothing")
	}
}

func TestRunBackup(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "src.db")
	dst := filepath.Join(dir, "copy.db")
	var out bytes.Buffer
	if err := run(context.Background(), []string{"-db", db, "-seed", "-seed-only"}, noEnv, &out); err != nil {
		t.Fatalf("seeding: %v", err)
	}
	if err := run(context.Background(), []string{"backup", "-db", db, dst}, noEnv, &out); err != nil {
		t.Fatalf("run backup: %v", err)
	}
	if fi, err := os.Stat(dst); err != nil || fi.Size() == 0 {
		t.Errorf("backup file: %v, %v", fi, err)
	}
	if err := run(context.Background(), []string{"backup", "-db", db, dst}, noEnv, &out); !errors.Is(err, store.ErrExists) {
		t.Errorf("second backup err = %v, want store.ErrExists", err)
	}
	if err := run(context.Background(), []string{"backup", "-db", db}, noEnv, &out); err == nil {
		t.Error("backup without DEST succeeded")
	}
}

func TestRunHealthcheck(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		wantErr bool
	}{
		{"ok", http.StatusOK, false},
		{"unhealthy", http.StatusInternalServerError, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/healthz" {
					t.Errorf("path = %q", r.URL.Path)
				}
				w.WriteHeader(tt.status)
			}))
			defer srv.Close()
			addr := strings.TrimPrefix(srv.URL, "http://")
			err := run(context.Background(), []string{"healthcheck", "-addr", addr}, noEnv, &bytes.Buffer{})
			if (err != nil) != tt.wantErr {
				t.Errorf("err = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestDialAddr(t *testing.T) {
	tests := map[string]string{
		":8080":           "127.0.0.1:8080",
		"0.0.0.0:8080":    "127.0.0.1:8080",
		"[::]:8080":       "[::1]:8080",
		"10.1.2.3:9000":   "10.1.2.3:9000",
		"localhost:18080": "localhost:18080",
	}
	for in, want := range tests {
		t.Run(in, func(t *testing.T) {
			if got := dialAddr(in); got != want {
				t.Errorf("dialAddr(%q) = %q, want %q", in, got, want)
			}
		})
	}
}

func TestRunRejectsUnknownArgument(t *testing.T) {
	err := run(context.Background(), []string{"stackbrige", "backup"}, noEnv, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), `"stackbrige"`) {
		t.Errorf("err = %v, want unknown command error", err)
	}
}

func TestHelpListsSubcommands(t *testing.T) {
	var out bytes.Buffer
	if err := run(context.Background(), []string{"-h"}, noEnv, &out); err != nil {
		t.Fatal(err)
	}
	s := out.String()
	last := -1
	for _, w := range []string{"serve", "backup", "version", "healthcheck", "-addr"} {
		i := strings.Index(s, w)
		if i < 0 || i < last {
			t.Fatalf("%q missing or out of order in:\n%s", w, s)
		}
		last = i
	}
}
