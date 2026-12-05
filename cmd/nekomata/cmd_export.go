package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
)

type exportRecord struct {
	Type   string          `json:"type"`
	Thread json.RawMessage `json:"thread,omitempty"`
	Item   json.RawMessage `json:"item,omitempty"`
	Blob   string          `json:"blob,omitempty"`
	Data   string          `json:"data,omitempty"`
}

func runExport(args []string) {
	fs := flag.NewFlagSet("export", flag.ExitOnError)
	threadID := fs.String("thread", "", "thread id")
	out := fs.String("out", "", "output JSONL file")
	withBlobs := fs.Bool("with-blobs", false, "include referenced blobs (base64)")
	_ = fs.Parse(args)
	if *threadID == "" || *out == "" {
		fmt.Fprintln(os.Stderr, "export: --thread and --out required")
		os.Exit(2)
	}
	b, err := buildCore(".")
	if err != nil {
		fmt.Fprintln(os.Stderr, "export:", err)
		os.Exit(1)
	}
	defer b.St.Close()
	th, err := b.St.GetThread(context.Background(), *threadID)
	if err != nil {
		fmt.Fprintln(os.Stderr, "export:", err)
		os.Exit(1)
	}
	items, err := b.St.ListItems(context.Background(), *threadID, 0, 4000)
	if err != nil {
		fmt.Fprintln(os.Stderr, "export:", err)
		os.Exit(1)
	}
	f, err := os.Create(*out)
	if err != nil {
		fmt.Fprintln(os.Stderr, "export:", err)
		os.Exit(1)
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	tb, _ := json.Marshal(th)
	_ = enc.Encode(exportRecord{Type: "thread", Thread: tb})
	blobSet := map[string]bool{}
	for _, it := range items {
		ib, _ := json.Marshal(it)
		_ = enc.Encode(exportRecord{Type: "item", Item: ib})
		for _, sha := range referencedBlobs(it.Payload) {
			blobSet[sha] = true
		}
	}
	if *withBlobs {
		for sha := range blobSet {
			p := filepath.Join(b.Home, "data", "blobs", sha[:2], sha[2:4], sha)
			raw, err := os.ReadFile(p)
			if err != nil {
				continue
			}
			_ = enc.Encode(exportRecord{Type: "blob", Blob: sha, Data: base64.StdEncoding.EncodeToString(raw)})
		}
	}
	fmt.Printf("exported thread %s (%d items) -> %s\n", th.ID, len(items), *out)
}

func referencedBlobs(payload map[string]any) []string {
	var out []string
	if atts, ok := payload["attachments"].([]any); ok {
		for _, a := range atts {
			if m, ok := a.(map[string]any); ok {
				if s, ok := m["blob"].(string); ok && s != "" {
					out = append(out, s)
					continue
				}
				if s, ok := m["sha256"].(string); ok && s != "" {
					out = append(out, s)
				}
			}
		}
	}
	if blobs, ok := payload["blobs"].([]any); ok {
		for _, b := range blobs {
			if s, ok := b.(string); ok && s != "" {
				out = append(out, s)
			}
		}
	}
	if s, ok := payload["blob"].(string); ok && s != "" {
		out = append(out, s)
	}
	return out
}
