// Command schemagen writes api/schema.json from the Go wire types.
package main

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"

	"nekomata/api"
)

func main() {
	out := outputPath()
	b, err := json.MarshalIndent(api.Schema(), "", "  ")
	if err != nil {
		log.Fatalf("schemagen: marshal schema: %v", err)
	}
	b = append(b, '\n')
	if err := os.WriteFile(out, b, 0644); err != nil {
		log.Fatalf("schemagen: write %s: %v", out, err)
	}
}

// outputPath resolves api/schema.json regardless of the caller working
// directory. `go generate ./api` runs with cwd set to the api/ package dir,
// while `go run ./cmd/schemagen` runs from the repo root; both must land on
// the same file (Plan 00 §3.3 requires schema freshness checks to be stable).
func outputPath() string {
	if len(os.Args) > 1 && os.Args[1] != "" {
		return os.Args[1]
	}
	if st, err := os.Stat("api"); err == nil && st.IsDir() {
		return filepath.Join("api", "schema.json")
	}
	return "schema.json"
}
