package main

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nekomata/api"
	"nekomata/internal/config"
	"nekomata/internal/provider"
)

func TestInitConfigAndForce(t *testing.T) {
	home := t.TempDir()
	err := initConfig(home, initOpts{
		Provider: "openai",
		APIKey:   "sk-test-123",
		Model:    "gpt-4o-mini",
		PermMode: "auto",
	}, bufio.NewReader(strings.NewReader("")))
	if err != nil {
		t.Fatalf("initConfig: %v", err)
	}

	cfgBytes, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if err != nil {
		t.Fatalf("read config.toml: %v", err)
	}
	if !strings.Contains(string(cfgBytes), "gpt-4o-mini") || !strings.Contains(string(cfgBytes), "secret://openai") {
		t.Fatalf("unexpected config.toml:\n%s", string(cfgBytes))
	}
	secBytes, err := os.ReadFile(filepath.Join(home, "secrets", "openai"))
	if err != nil || string(secBytes) != "sk-test-123" {
		t.Fatalf("unexpected secret: %q err=%v", string(secBytes), err)
	}

	if err := initConfig(home, initOpts{Provider: "openai", APIKey: "x"}, bufio.NewReader(strings.NewReader(""))); err == nil {
		t.Fatal("expected error when config.toml exists without --force")
	}
	if err := initConfig(home, initOpts{Provider: "deepseek", APIKey: "sk-ds", Force: true}, bufio.NewReader(strings.NewReader(""))); err != nil {
		t.Fatalf("initConfig --force: %v", err)
	}
}

func TestRegisterEnvProvider(t *testing.T) {
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "sk-env-openai")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "")

	hub := provider.NewHub()
	secrets := &config.SecretStore{Mem: map[string]string{}}
	if !registerEnvProvider(hub, secrets) {
		t.Fatal("expected registerEnvProvider to succeed")
	}
	list := hub.List()
	if len(list) != 1 || list[0].ID != "openai" {
		t.Fatalf("unexpected hub list: %+v", list)
	}
}

func TestStandaloneChatFlowAndRPCError(t *testing.T) {
	home := t.TempDir()
	proj := t.TempDir()
	t.Setenv("NEKOMATA_HOME", home)
	t.Setenv("DEEPSEEK_API_KEY", "")
	t.Setenv("OPENAI_API_KEY", "")
	t.Setenv("ANTHROPIC_API_KEY", "")
	t.Setenv("GEMINI_API_KEY", "")

	fc, cleanup, err := startStandaloneChat(proj, true)
	if err != nil {
		t.Fatalf("startStandaloneChat: %v", err)
	}
	defer cleanup()

	c := &chatClient{conn: fc, pending: map[string]chan rpcReply{}}
	go c.eventLoop()

	if err := c.call("initialize", map[string]any{
		"protocol": api.Protocol,
		"client":   map[string]any{"name": "test", "version": "0.1"},
	}, nil); err != nil {
		t.Fatalf("initialize: %v", err)
	}

	// Verify RPC error is surfaced as Go error.
	if err := c.call("thread/read", map[string]any{"thread_id": "missing"}, nil); err == nil {
		t.Fatal("expected RPC error for missing thread")
	}

	var created struct {
		ID string `json:"id"`
	}
	if err := c.call("thread/create", map[string]any{"project_id": "default", "title": "t1"}, &created); err != nil {
		t.Fatalf("thread/create: %v", err)
	}
	if err := c.attachThread(created.ID); err != nil {
		t.Fatalf("attachThread: %v", err)
	}

	if err := c.call("turn/start", map[string]any{"thread_id": created.ID, "message": "hello"}, nil); err != nil {
		t.Fatalf("turn/start: %v", err)
	}

	// Wait briefly for fake provider turn to complete and verify items exist.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var rd struct {
			Items []api.Item `json:"items"`
		}
		if err := c.call("thread/read", map[string]any{"thread_id": created.ID, "limit": 50}, &rd); err == nil && len(rd.Items) >= 2 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("timed out waiting for assistant reply in standalone chat")
}
