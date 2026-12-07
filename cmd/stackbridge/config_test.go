package main

import (
	"bytes"
	"errors"
	"flag"
	"strings"
	"testing"
	"time"
)

func envMap(m map[string]string) getenvFunc { return func(k string) string { return m[k] } }

func TestLoadConfig(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		c, err := loadConfig(nil, envMap(nil))
		if err != nil {
			t.Fatal(err)
		}
		if c.Addr != "127.0.0.1:8080" || c.DBPath != "stackbridge.db" || c.AttemptTimeout != 30*time.Second ||
			c.Deadline != 60*time.Second || c.MaxConcurrent != 2 || c.Providers != "auto" ||
			c.AnthropicModel != "claude-opus-5-5" || c.AnthropicEffort != "low" ||
			c.OpenAIModel != "gpt-5.4-mini" || c.ClaudeModel != "haiku" || c.LogFormat != "text" || c.LogLevel != "info" ||
			c.Demo || c.FaultInjection || c.Password != "" || c.AllowNoAuth || c.Seed || c.SeedOnly {
			t.Errorf("defaults = %+v", c)
		}
	})
	t.Run("env overrides", func(t *testing.T) {
		c, err := loadConfig(nil, envMap(map[string]string{
			"STACKBRIDGE_ADDR": ":9", "STACKBRIDGE_DB": "x.db", "STACKBRIDGE_PROVIDERS": "claude",
			"STACKBRIDGE_AI_ATTEMPT_TIMEOUT": "5s", "STACKBRIDGE_AI_DEADLINE": "1m30s", "STACKBRIDGE_AI_MAX_CONCURRENT": "4",
			"STACKBRIDGE_ANTHROPIC_MODEL": "am", "STACKBRIDGE_ANTHROPIC_EFFORT": "high",
			"STACKBRIDGE_OPENAI_BASE_URL": "http://h/v1", "STACKBRIDGE_OPENAI_MODEL": "om", "OPENAI_API_KEY": "sk",
			"STACKBRIDGE_MODEL_CLAUDE": "sonnet", "STACKBRIDGE_MODEL_CODEX": "cx",
			"STACKBRIDGE_PASSWORD": "pw", "STACKBRIDGE_ALLOW_NO_AUTH": "1", "STACKBRIDGE_DEMO": "1",
			"STACKBRIDGE_FAULT_INJECTION": "1", "STACKBRIDGE_LLM_FAULT": "error",
			"STACKBRIDGE_LOG_FORMAT": "json", "STACKBRIDGE_LOG_LEVEL": "debug",
		}))
		if err != nil {
			t.Fatal(err)
		}
		want := config{
			Addr: ":9", DBPath: "x.db", Providers: "claude",
			AttemptTimeout: 5 * time.Second, Deadline: 90 * time.Second, MaxConcurrent: 4,
			AnthropicModel: "am", AnthropicEffort: "high", OpenAIBaseURL: "http://h/v1", OpenAIModel: "om", OpenAIKey: "sk",
			ClaudeModel: "sonnet", CodexModel: "cx", Password: "pw", AllowNoAuth: true, Demo: true,
			FaultInjection: true, LLMFault: "error", LogFormat: "json", LogLevel: "debug",
		}
		if c != want {
			t.Errorf("got  %+v\nwant %+v", c, want)
		}
	})
	t.Run("flags override env", func(t *testing.T) {
		c, err := loadConfig([]string{"-addr", ":7", "-db", "f.db", "-seed", "-seed-only"},
			envMap(map[string]string{"STACKBRIDGE_ADDR": ":9", "STACKBRIDGE_DB": "x.db"}))
		if err != nil {
			t.Fatal(err)
		}
		if c.Addr != ":7" || c.DBPath != "f.db" || !c.Seed || !c.SeedOnly {
			t.Errorf("got %+v", c)
		}
	})
	t.Run("errors", func(t *testing.T) {
		for name, env := range map[string]map[string]string{
			"bad duration":   {"STACKBRIDGE_AI_DEADLINE": "soon"},
			"zero duration":  {"STACKBRIDGE_AI_ATTEMPT_TIMEOUT": "0s"},
			"bad int":        {"STACKBRIDGE_AI_MAX_CONCURRENT": "many"},
			"zero int":       {"STACKBRIDGE_AI_MAX_CONCURRENT": "0"},
			"bad log format": {"STACKBRIDGE_LOG_FORMAT": "xml"},
			"bad log level":  {"STACKBRIDGE_LOG_LEVEL": "trace"},
			"bad fault":      {"STACKBRIDGE_LLM_FAULT": "boom"},
		} {
			if _, err := loadConfig(nil, envMap(env)); err == nil {
				t.Errorf("%s: want error", name)
			}
		}
		if _, err := loadConfig([]string{"stray"}, envMap(nil)); err == nil {
			t.Error("stray argument: want error")
		}
		if _, err := loadConfig([]string{"-h"}, envMap(nil)); !errors.Is(err, flag.ErrHelp) {
			t.Errorf("-h err = %v", err)
		}
	})
}

func TestNewLogger(t *testing.T) {
	for _, tt := range []struct {
		format, level, wantPrefix string
		debug                     bool
	}{
		{"json", "info", "{", false},
		{"text", "debug", "time=", true},
	} {
		var buf bytes.Buffer
		log := newLogger(&buf, config{LogFormat: tt.format, LogLevel: tt.level})
		log.Debug("dbg")
		log.Info("inf")
		out := buf.String()
		if !strings.HasPrefix(out, tt.wantPrefix) || strings.Contains(out, "dbg") != tt.debug || !strings.Contains(out, "inf") {
			t.Errorf("%s/%s output = %q", tt.format, tt.level, out)
		}
	}
}

func TestLoadConfigCookieSecure(t *testing.T) {
	for val, want := range map[string]bool{"": false, "0": false, "1": true} {
		c, err := loadConfig(nil, envMap(map[string]string{"STACKBRIDGE_COOKIE_SECURE": val}))
		if err != nil || c.CookieSecure != want {
			t.Errorf("value %q: CookieSecure = %v, err %v", val, c.CookieSecure, err)
		}
	}
}
