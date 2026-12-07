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

func TestLoadConfigStrictBooleans(t *testing.T) {
	keys := []string{"STACKBRIDGE_ALLOW_NO_AUTH", "STACKBRIDGE_COOKIE_SECURE", "STACKBRIDGE_DEMO", "STACKBRIDGE_FAULT_INJECTION"}
	for _, key := range keys {
		for _, tt := range []struct {
			val     string
			want    bool
			wantErr bool
		}{
			{"", false, false}, {"0", false, false}, {"false", false, false}, {"FALSE", false, false},
			{"1", true, false}, {"true", true, false}, {"True", true, false},
			{"yes", false, true}, {"on", false, true}, {"2", false, true}, {"1 ", false, true},
		} {
			c, err := loadConfig(nil, envMap(map[string]string{key: tt.val}))
			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), key) {
					t.Errorf("%s=%q: err = %v, want error naming the variable", key, tt.val, err)
				}
				continue
			}
			if err != nil {
				t.Errorf("%s=%q: %v", key, tt.val, err)
				continue
			}
			got := map[string]bool{
				"STACKBRIDGE_ALLOW_NO_AUTH": c.AllowNoAuth, "STACKBRIDGE_COOKIE_SECURE": c.CookieSecure,
				"STACKBRIDGE_DEMO": c.Demo, "STACKBRIDGE_FAULT_INJECTION": c.FaultInjection,
			}[key]
			if got != tt.want {
				t.Errorf("%s=%q: got %v, want %v", key, tt.val, got, tt.want)
			}
		}
	}
}

func TestLoadConfigLLMFaultNeedsGate(t *testing.T) {
	for name, tt := range map[string]struct {
		env     map[string]string
		wantErr bool
	}{
		"ungated":         {map[string]string{"STACKBRIDGE_LLM_FAULT": "error"}, true},
		"fault injection": {map[string]string{"STACKBRIDGE_LLM_FAULT": "error", "STACKBRIDGE_FAULT_INJECTION": "1"}, false},
		"demo":            {map[string]string{"STACKBRIDGE_LLM_FAULT": "timeout", "STACKBRIDGE_DEMO": "true"}, false},
		"no fault":        {map[string]string{}, false},
	} {
		_, err := loadConfig(nil, envMap(tt.env))
		if (err != nil) != tt.wantErr {
			t.Errorf("%s: err = %v, wantErr %v", name, err, tt.wantErr)
		}
		if tt.wantErr && (err == nil || !strings.Contains(err.Error(), "STACKBRIDGE_LLM_FAULT requires STACKBRIDGE_FAULT_INJECTION=1 or STACKBRIDGE_DEMO=1")) {
			t.Errorf("%s: message = %v", name, err)
		}
	}
}

func TestServerWriteTimeout(t *testing.T) {
	for _, tt := range []struct{ topics, deadline, want time.Duration }{
		{60 * time.Second, 60 * time.Second, 150 * time.Second},
		{5 * time.Second, 5 * time.Second, 120 * time.Second},
		{0, 0, 120 * time.Second},
		{5 * time.Minute, 5 * time.Minute, 10*time.Minute + 30*time.Second},
	} {
		if got := serverWriteTimeout(tt.topics, tt.deadline); got != tt.want {
			t.Errorf("serverWriteTimeout(%v, %v) = %v, want %v", tt.topics, tt.deadline, got, tt.want)
		}
	}
}

func TestWarnPlainHTTP(t *testing.T) {
	for _, tt := range []struct {
		addr, password string
		secure, want   bool
	}{
		{":8080", "pw", false, true},
		{"0.0.0.0:8080", "pw", false, true},
		{"192.168.1.5:8080", "pw", false, true},
		{"127.0.0.1:8080", "pw", false, false},
		{"localhost:8080", "pw", false, false},
		{"[::1]:8080", "pw", false, false},
		{":8080", "pw", true, false},
		{":8080", "", false, false},
	} {
		if got := warnPlainHTTP(tt.addr, tt.password, tt.secure); got != tt.want {
			t.Errorf("warnPlainHTTP(%q, %q, %v) = %v, want %v", tt.addr, tt.password, tt.secure, got, tt.want)
		}
	}
}
