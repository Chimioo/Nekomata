package eval

import (
	"context"
	"os"
	"testing"
)

func clearLiveEnv(t *testing.T) {
	t.Helper()
	keys := []string{"NEKOMATA_EVAL_PROVIDER", "NEKOMATA_EVAL_API_TYPE", "NEKOMATA_EVAL_MODEL", "NEKOMATA_EVAL_BASE_URL", "NEKOMATA_EVAL_API_KEY"}
	saved := map[string]string{}
	for _, k := range keys {
		saved[k] = os.Getenv(k)
		_ = os.Unsetenv(k)
	}
	t.Cleanup(func() {
		for _, k := range keys {
			if v, ok := saved[k]; ok && v != "" {
				_ = os.Setenv(k, v)
			} else {
				_ = os.Unsetenv(k)
			}
		}
	})
}

func TestLiveConfigFromEnv(t *testing.T) {
	clearLiveEnv(t)
	if _, ok := LiveConfigFromEnv(); ok {
		t.Fatal("absent env must mean skip")
	}
	t.Setenv("NEKOMATA_EVAL_MODEL", "m")
	t.Setenv("NEKOMATA_EVAL_BASE_URL", "http://x/v1")
	t.Setenv("NEKOMATA_EVAL_API_KEY", "k")
	cfg, ok := LiveConfigFromEnv()
	if !ok {
		t.Fatal("full env must configure")
	}
	if cfg.Model != "m" || cfg.BaseURL != "http://x/v1" || cfg.APIKey != "k" {
		t.Fatalf("config: %+v", cfg)
	}
	if cfg.APIType != "openai-chat" || cfg.ProviderID != "eval-live" {
		t.Fatalf("defaults: %+v", cfg)
	}
	t.Setenv("NEKOMATA_EVAL_MODEL", "")
	if _, ok := LiveConfigFromEnv(); ok {
		t.Fatal("missing model must mean skip")
	}
}

func TestLiveHubBuildsWithoutNetwork(t *testing.T) {
	clearLiveEnv(t)
	t.Setenv("NEKOMATA_EVAL_MODEL", "m")
	t.Setenv("NEKOMATA_EVAL_BASE_URL", "http://127.0.0.1:9/v1")
	t.Setenv("NEKOMATA_EVAL_API_KEY", "k")
	cfg, ok := LiveConfigFromEnv()
	if !ok {
		t.Fatal("env must configure")
	}
	hub, err := cfg.Hub()
	if err != nil {
		t.Fatalf("hub construction must not dial: %v", err)
	}
	if _, err := hub.Get(cfg.ProviderID, cfg.Model); err != nil {
		t.Fatalf("hub get: %v", err)
	}
}

func TestRunLiveAgentSurfacesTransportFailure(t *testing.T) {
	clearLiveEnv(t)
	t.Setenv("NEKOMATA_EVAL_MODEL", "m")
	t.Setenv("NEKOMATA_EVAL_BASE_URL", "http://127.0.0.1:9/v1")
	t.Setenv("NEKOMATA_EVAL_API_KEY", "k")
	cfg, _ := LiveConfigFromEnv()
	rep := RunLiveAgent(context.Background(), cfg, LiveAgentCase{Name: "live-unreachable"})
	if rep.Pass {
		t.Fatalf("unreachable provider must fail the case: %+v", rep)
	}
	if rep.Detail == "" || rep.Kind != "live-agent" {
		t.Fatalf("failure must be explained: %+v", rep)
	}
}

// TestLiveNightlySmoke runs only with nightly credentials; in CI it skips.
func TestLiveNightlySmoke(t *testing.T) {
	cfg, ok := RequireLive(t)
	if !ok {
		return
	}
	rep := RunLiveAgent(context.Background(), cfg, LiveAgentCase{Name: "live-smoke", Tools: []string{"echo"}})
	if !rep.Pass {
		t.Fatalf("live smoke: %+v", rep)
	}
}
