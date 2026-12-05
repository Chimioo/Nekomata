package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"nekomata/internal/domain"
)

func runImport(args []string) {
	fs := flag.NewFlagSet("import", flag.ExitOnError)
	in := fs.String("in", "", "input JSONL file")
	_ = fs.Parse(args)
	if *in == "" {
		fmt.Fprintln(os.Stderr, "import: --in required")
		os.Exit(2)
	}
	f, err := os.Open(*in)
	if err != nil {
		fmt.Fprintln(os.Stderr, "import:", err)
		os.Exit(1)
	}
	defer f.Close()
	b, err := buildCore(".")
	if err != nil {
		fmt.Fprintln(os.Stderr, "import:", err)
		os.Exit(1)
	}
	defer b.St.Close()
	ctx := context.Background()
	nt, err := b.Svc.CreateThread("default", "imported")
	if err != nil {
		fmt.Fprintln(os.Stderr, "import:", err)
		os.Exit(1)
	}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 4*1024*1024), 4*1024*1024)
	n := 0
	for sc.Scan() {
		var rec exportRecord
		if json.Unmarshal(sc.Bytes(), &rec) != nil {
			continue
		}
		if rec.Type == "blob" && rec.Blob != "" {
			raw, err := base64.StdEncoding.DecodeString(rec.Data)
			if err != nil {
				continue
			}
			p := filepath.Join(b.Home, "data", "blobs", rec.Blob[:2], rec.Blob[2:4], rec.Blob)
			_ = os.MkdirAll(filepath.Dir(p), 0700)
			_ = os.WriteFile(p, raw, 0600)
			_ = b.St.UpsertBlob(ctx, rec.Blob, int64(len(raw)), "application/octet-stream")
			_ = b.St.BlobRef(ctx, rec.Blob, 1)
			continue
		}
		if rec.Type != "item" {
			continue
		}
		var it domain.Item
		if json.Unmarshal(rec.Item, &it) != nil {
			continue
		}
		it.ID = string(domain.NewID())
		it.ThreadID = nt.ID
		it.TurnID = nil
		it.Seq = 0
		it.SupersededBy = nil
		if _, err := b.St.AppendItem(ctx, it); err != nil {
			fmt.Fprintln(os.Stderr, "import item:", err)
			os.Exit(1)
		}
		n++
	}
	fmt.Printf("imported %d items into thread %s\n", n, nt.ID)
}
