package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDefaultsMatchLocalServices(t *testing.T) {
	settings, err := Defaults()
	if err != nil {
		t.Fatal(err)
	}
	if err := settings.Validate(); err != nil {
		t.Fatal(err)
	}
	if settings.Agent.MaxRounds != 5 || settings.Queues.Tasks["agent.run"].Timeout != 3*time.Minute ||
		settings.Knowledge.Matches*settings.Knowledge.RecallMultiplier != 150 ||
		settings.Memory.SummaryThreshold != 20 || settings.Redis.HistoryTTL != 7*24*time.Hour {
		t.Fatalf("unexpected local defaults: %+v %+v %+v", settings.Agent, settings.Knowledge, settings.Memory)
	}
}

func TestConfigLayeringUsesEnvironmentOverrides(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "settings.yaml")
	if err := os.WriteFile(file, []byte("agent:\n  max_rounds: 3\n  output_tokens: 1024\nqueues:\n  tasks:\n    agent.run: {queue: chat, timeout: 45s, retries: 0}\nmodels:\n  chat:\n    base_url: http://127.0.0.1:8888/v1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SK_CONFIG", file)
	t.Setenv("SK_OUTPUT_TOKENS", "2048")
	t.Setenv("SK_MODEL_BASE_URL", "")
	t.Setenv("SK_EMBEDDING_BASE_URL", "")
	t.Setenv("SK_MODEL_API_KEY", "test-config-key")
	t.Setenv("SK_EMBEDDING_API_KEY", "")
	settings, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if settings.Agent.MaxRounds != 3 || settings.Agent.MaxOutput != 2048 ||
		settings.Queues.Tasks["agent.run"].Timeout != 45*time.Second || settings.Memory.RecentCount != 200 ||
		settings.Models.Embedding.BaseURL != "http://127.0.0.1:8888/v1" ||
		settings.Models.Embedding.APIKey != "test-config-key" {
		t.Fatal("configuration file or environment overrides were not applied")
	}
}

func TestRejectsUnknownSettings(t *testing.T) {
	file := filepath.Join(t.TempDir(), "invalid.yaml")
	if err := os.WriteFile(file, []byte("agent:\n  misspelled_rounds: 4\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(file); err == nil || !strings.Contains(err.Error(), "misspelled_rounds") {
		t.Fatalf("expected a useful unknown-key error, got %v", err)
	}
}
