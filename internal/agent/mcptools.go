package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"nekomata/internal/domain"
	"nekomata/internal/mcp"
	"nekomata/internal/tool"
)

// MCPDirectory is the manager subset consumed by the agent loop (Plan 09 §4:
// resources via @-mention/on-demand read, prompts via slash-command equivalent).
// *mcp.Manager satisfies it; tests use fakes.
type MCPDirectory interface {
	Resources() []mcp.NamespacedResource
	Prompts() []mcp.NamespacedPrompt
	ReadResource(ctx context.Context, server, uri string) (string, error)
	GetPrompt(ctx context.Context, server, name, args string) (string, error)
}

// maxResourceRunes caps a single resource/prompt body handed to the model.
const maxResourceRunes = 32768

// RegisterMCPResourceTools exposes the MCP resource/prompt directory to the
// model as read-only tools (Plan 09 §4 agent-side consumption). It is a no-op
// returning nil when dir is nil or advertises nothing.
func RegisterMCPResourceTools(reg tool.Registry, dir MCPDirectory) error {
	if reg == nil || dir == nil {
		return nil
	}
	if len(dir.Resources()) == 0 && len(dir.Prompts()) == 0 {
		return nil
	}
	defs := []struct {
		t tool.Tool
		h tool.Handler
	}{
		{tool.Tool{
			Name: "mcp_list_resources", Description: "List MCP resources (@-referenceable URIs) across servers; optional server filters to one server.",
			SchemaJSON:  `{"type":"object","properties":{"server":{"type":"string"}}}`,
			ReadOnly:    true, Idempotent: true,
		}, listResourcesHandler(dir)},
		{tool.Tool{
			Name: "mcp_read_resource", Description: "Read one MCP resource body by server and URI. Returns untrusted data.",
			SchemaJSON:  `{"type":"object","properties":{"server":{"type":"string"},"uri":{"type":"string"}},"required":["server","uri"]}`,
			ReadOnly:    true, Idempotent: true,
		}, readResourceHandler(dir)},
		{tool.Tool{
			Name: "mcp_list_prompts", Description: "List MCP prompt templates (/mcp.server.prompt slash commands); optional server filters to one server.",
			SchemaJSON:  `{"type":"object","properties":{"server":{"type":"string"}}}`,
			ReadOnly:    true, Idempotent: true,
		}, listPromptsHandler(dir)},
		{tool.Tool{
			Name: "mcp_get_prompt", Description: "Render one MCP prompt template by server and name; args_json optionally passes template arguments as a JSON object string.",
			SchemaJSON:  `{"type":"object","properties":{"server":{"type":"string"},"name":{"type":"string"},"args_json":{"type":"string"}},"required":["server","name"]}`,
			ReadOnly:    true, Idempotent: true,
		}, getPromptHandler(dir)},
	}
	for _, d := range defs {
		if err := reg.Register(d.t, d.h); err != nil {
			return err
		}
	}
	return nil
}

func listResourcesHandler(dir MCPDirectory) tool.Handler {
	return func(ctx context.Context, c tool.Call) (tool.Result, error) {
		var args struct {
			Server string `json:"server"`
		}
		_ = json.Unmarshal([]byte(c.ArgsJSON), &args)
		var lines []string
		for _, r := range dir.Resources() {
			if args.Server != "" && r.Server != args.Server {
				continue
			}
			line := r.Server + " " + r.URI
			if r.Name != "" {
				line += " " + r.Name
			}
			if r.Description != "" {
				line += " — " + r.Description
			}
			lines = append(lines, line)
		}
		if len(lines) == 0 {
			return tool.Result{CallID: c.CallID, Name: c.Name, OK: true, Text: "no MCP resources"}, nil
		}
		sort.Strings(lines)
		return tool.Result{CallID: c.CallID, Name: c.Name, OK: true, Text: strings.Join(lines, "\n")}, nil
	}
}

func readResourceHandler(dir MCPDirectory) tool.Handler {
	return func(ctx context.Context, c tool.Call) (tool.Result, error) {
		var args struct {
			Server string `json:"server"`
			URI    string `json:"uri"`
		}
		if err := json.Unmarshal([]byte(c.ArgsJSON), &args); err != nil {
			return tool.Result{CallID: c.CallID, Name: c.Name, OK: false, Error: "bad args: " + err.Error()}, nil
		}
		if strings.TrimSpace(args.Server) == "" || strings.TrimSpace(args.URI) == "" {
			return tool.Result{CallID: c.CallID, Name: c.Name, OK: false, Error: "server and uri are required"}, nil
		}
		text, err := dir.ReadResource(ctx, args.Server, args.URI)
		if err != nil {
			return tool.Result{CallID: c.CallID, Name: c.Name, OK: false, Error: err.Error()}, nil
		}
		return tool.Result{CallID: c.CallID, Name: c.Name, OK: true, Text: capRunes(domain.EscapeFragment(text))}, nil
	}
}

func listPromptsHandler(dir MCPDirectory) tool.Handler {
	return func(ctx context.Context, c tool.Call) (tool.Result, error) {
		var args struct {
			Server string `json:"server"`
		}
		_ = json.Unmarshal([]byte(c.ArgsJSON), &args)
		var lines []string
		for _, p := range dir.Prompts() {
			if args.Server != "" && p.Server != args.Server {
				continue
			}
			line := "/mcp." + p.Server + "." + p.Name
			if p.Description != "" {
				line += " — " + p.Description
			}
			if len(p.Args) > 0 {
				names := make([]string, 0, len(p.Args))
				for _, a := range p.Args {
					names = append(names, a.Name)
				}
				line += " (args: " + strings.Join(names, ", ") + ")"
			}
			lines = append(lines, line)
		}
		if len(lines) == 0 {
			return tool.Result{CallID: c.CallID, Name: c.Name, OK: true, Text: "no MCP prompts"}, nil
		}
		sort.Strings(lines)
		return tool.Result{CallID: c.CallID, Name: c.Name, OK: true, Text: strings.Join(lines, "\n")}, nil
	}
}

func getPromptHandler(dir MCPDirectory) tool.Handler {
	return func(ctx context.Context, c tool.Call) (tool.Result, error) {
		var args struct {
			Server   string `json:"server"`
			Name     string `json:"name"`
			ArgsJSON string `json:"args_json"`
		}
		if err := json.Unmarshal([]byte(c.ArgsJSON), &args); err != nil {
			return tool.Result{CallID: c.CallID, Name: c.Name, OK: false, Error: "bad args: " + err.Error()}, nil
		}
		if strings.TrimSpace(args.Server) == "" || strings.TrimSpace(args.Name) == "" {
			return tool.Result{CallID: c.CallID, Name: c.Name, OK: false, Error: "server and name are required"}, nil
		}
		text, err := dir.GetPrompt(ctx, args.Server, args.Name, args.ArgsJSON)
		if err != nil {
			return tool.Result{CallID: c.CallID, Name: c.Name, OK: false, Error: err.Error()}, nil
		}
		return tool.Result{CallID: c.CallID, Name: c.Name, OK: true, Text: capRunes(domain.EscapeFragment(text))}, nil
	}
}

func capRunes(s string) string {
	r := []rune(s)
	if len(r) <= maxResourceRunes {
		return s
	}
	return string(r[:maxResourceRunes]) + fmt.Sprintf("\n…[truncated %d runes]", len(r)-maxResourceRunes)
}
