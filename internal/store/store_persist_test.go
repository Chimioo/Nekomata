//go:build !nosqlite

package store

import (
	"context"
	"path/filepath"
	"testing"

	"nekomata/internal/domain"
)

// File-backed reopen semantics are SQLite-only: the nosqlite backend is
// in-memory and Open(path) intentionally ignores the path.
func TestStoreFilePersistsAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nekomata.db")
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := st.CreateProject(ctx, "p", "P", "."); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateThread(ctx, Thread{ID: "t1", ProjectID: "p", Title: "x", MemoryMode: "inherit", CreatedAt: 1, UpdatedAt: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AppendItem(ctx, Item{ThreadID: "t1", Kind: domain.KindUserMessage, Origin: domain.OriginUser, ModelRole: domain.RoleUser, Vis: 15, Status: "completed", Payload: map[string]any{"text": "persisted"}}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	st2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	items, err := st2.ListItems(ctx, "t1", 0, 10)
	if err != nil || len(items) != 1 || items[0].Payload["text"] != "persisted" {
		t.Fatalf("reopen: %+v %v", items, err)
	}
}
