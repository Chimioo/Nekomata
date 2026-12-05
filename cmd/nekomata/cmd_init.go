package main

import (
	"bufio"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"nekomata/internal/config"
)

type providerPreset struct {
	ID      string
	APIType string
	BaseURL string
	Model   string
	Header  string
	Scheme  string
	NeedsKey bool
}

var initPresets = map[string]providerPreset{
	"openai":    {ID: "openai", APIType: "openai-chat", BaseURL: "https://api.openai.com/v1", Model: "gpt-4o-mini", Header: "Authorization", Scheme: "Bearer", NeedsKey: true},
	"deepseek":  {ID: "deepseek", APIType: "openai-chat", BaseURL: "https://api.deepseek.com/v1", Model: "deepseek-chat", Header: "Authorization", Scheme: "Bearer", NeedsKey: true},
	"anthropic": {ID: "anthropic", APIType: "anthropic", BaseURL: "https://api.anthropic.com", Model: "claude-sonnet-4-20250514", Header: "x-api-key", Scheme: "", NeedsKey: true},
	"gemini":    {ID: "gemini", APIType: "gemini", BaseURL: "https://generativelanguage.googleapis.com/v1beta", Model: "gemini-2.5-flash", Header: "x-goog-api-key", Scheme: "", NeedsKey: true},
	"ollama":    {ID: "ollama", APIType: "openai-chat", BaseURL: "http://127.0.0.1:11434/v1", Model: "qwen2.5-coder:7b", NeedsKey: false},
}

func runInit(args []string) {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	providerName := fs.String("provider", "", "provider preset or id (openai|deepseek|anthropic|gemini|ollama)")
	apiType := fs.String("api-type", "", "api type override (openai-chat|openai-responses|anthropic|gemini)")
	baseURL := fs.String("base-url", "", "provider base URL override")
	model := fs.String("model", "", "default model id")
	apiKey := fs.String("api-key", "", "API key (stored in ~/.nekomata/secrets/<provider>)")
	permMode := fs.String("perm", "ask", "default permissions mode (ask|auto|readonly)")
	force := fs.Bool("force", false, "overwrite existing config.toml")
	_ = fs.Parse(args)

	home := nekomataHome()
	if err := initConfig(home, initOpts{
		Provider: *providerName,
		APIType:  *apiType,
		BaseURL:  *baseURL,
		Model:    *model,
		APIKey:   *apiKey,
		PermMode: *permMode,
		Force:    *force,
	}, bufio.NewReader(os.Stdin)); err != nil {
		fmt.Fprintln(os.Stderr, "init:", err)
		os.Exit(1)
	}
}

type initOpts struct {
	Provider string
	APIType  string
	BaseURL  string
	Model    string
	APIKey   string
	PermMode string
	Force    bool
}

func initConfig(home string, opts initOpts, in *bufio.Reader) error {
	cfgPath := filepath.Join(home, "config.toml")
	if !opts.Force {
		if _, err := os.Stat(cfgPath); err == nil {
			return fmt.Errorf("%s already exists (pass --force to overwrite)", cfgPath)
		}
	}

	pid := strings.ToLower(strings.TrimSpace(opts.Provider))
	if pid == "" {
		fmt.Print("Provider (openai/deepseek/anthropic/gemini/ollama) [deepseek]: ")
		line, _ := in.ReadString('\n')
		pid = strings.ToLower(strings.TrimSpace(line))
		if pid == "" {
			pid = "deepseek"
		}
	}
	preset, ok := initPresets[pid]
	if !ok {
		preset = providerPreset{ID: pid, APIType: "openai-chat", Header: "Authorization", Scheme: "Bearer", NeedsKey: true}
	}
	if opts.APIType != "" {
		preset.APIType = opts.APIType
	}
	if opts.BaseURL != "" {
		preset.BaseURL = opts.BaseURL
	} else if !ok {
		fmt.Printf("Base URL for %s: ", pid)
		line, _ := in.ReadString('\n')
		preset.BaseURL = strings.TrimSpace(line)
	}
	if opts.Model != "" {
		preset.Model = opts.Model
	} else if preset.Model == "" {
		fmt.Printf("Default model for %s: ", pid)
		line, _ := in.ReadString('\n')
		preset.Model = strings.TrimSpace(line)
	}

	key := strings.TrimSpace(opts.APIKey)
	if key == "" && preset.NeedsKey {
		fmt.Printf("API key for %s (leave blank to configure later): ", pid)
		line, _ := in.ReadString('\n')
		key = strings.TrimSpace(line)
	}

	if err := os.MkdirAll(filepath.Join(home, "secrets"), 0700); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(home, "data"), 0700); err != nil {
		return err
	}

	if key != "" {
		secPath := filepath.Join(home, "secrets", pid)
		if err := os.WriteFile(secPath, []byte(key), 0600); err != nil {
			return err
		}
	}

	mode := opts.PermMode
	if mode == "" {
		mode = "ask"
	}
	provMap := map[string]any{
		"api_type": preset.APIType,
		"base_url": preset.BaseURL,
		"models": map[string]any{
			preset.Model: map[string]any{},
		},
	}
	if preset.NeedsKey {
		provMap["auth"] = map[string]any{
			"secret_ref": "secret://" + pid,
			"header":     preset.Header,
			"scheme":     preset.Scheme,
		}
	}
	patch := map[string]any{
		"permissions": map[string]any{
			"mode": mode,
		},
		"providers": map[string]any{
			pid: provMap,
		},
		"profiles": map[string]any{
			"default": map[string]any{
				"provider": pid,
				"model":    preset.Model,
			},
		},
	}
	if err := config.WritePatch(cfgPath, patch); err != nil {
		return err
	}
	fmt.Printf("Initialized Nekomata config at %s (provider=%s, model=%s, permissions=%s)\n", cfgPath, pid, preset.Model, mode)
	return nil
}
