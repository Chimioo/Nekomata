package tool

import (
	"strings"
	"testing"
)

func TestStagingBudgetAndStrip(t *testing.T) {
	mk := func(name string, schemaSize int) Tool {
		return Tool{Name: name, Description: "desc " + name, SchemaJSON: strings.Repeat("s", schemaSize)}
	}
	small := []Tool{mk("read", 10), mk("write", 10)}
	if NeedsStaging(small) {
		t.Fatal("small catalog must not need staging")
	}
	var big []Tool
	for i := 0; i < 40; i++ {
		big = append(big, mk("mcp__srv__tool"+string(rune('a'+i%26))+itoa(i), 2000))
	}
	if !NeedsStaging(big) {
		t.Fatalf("big catalog must exceed budget, got %d tokens", TotalTokens(big))
	}
	staged := StagedForModel(big, nil)
	if len(staged) != len(big) {
		t.Fatalf("staged length %d != %d", len(staged), len(big))
	}
	for _, s := range staged {
		if s.SchemaJSON != "" {
			t.Fatalf("unexpanded tool %s must be stripped", s.Name)
		}
		if s.Description == "" || s.Name == "" {
			t.Fatal("name+description must survive staging")
		}
	}
	for i := 1; i < len(staged); i++ {
		if staged[i-1].Name >= staged[i].Name {
			t.Fatal("staged view must be name-sorted")
		}
	}
	expanded := map[string]bool{staged[0].Name: true}
	restaged := StagedForModel(big, expanded)
	found := false
	for _, s := range restaged {
		if s.Name == staged[0].Name {
			found = true
			if s.SchemaJSON == "" {
				t.Fatal("expanded tool must keep its schema")
			}
		}
	}
	if !found {
		t.Fatal("expanded tool missing from staged view")
	}
}

func TestSearchRanking(t *testing.T) {
	tools := []Tool{
		{Name: "read", Description: "read files"},
		{Name: "shell", Description: "run commands"},
		{Name: "web_fetch", Description: "read web pages"},
		{Name: "grep", Description: "search text"},
	}
	hits := Search(tools, "read", 10)
	if len(hits) < 2 {
		t.Fatalf("expected >=2 hits, got %v", hits)
	}
	if hits[0].Name != "read" {
		t.Fatalf("name hit must rank first, got %v", hits[0].Name)
	}
	empty := Search(tools, "", 2)
	if len(empty) != 2 || empty[0].Name != "grep" || empty[1].Name != "read" {
		t.Fatalf("empty query must return name-sorted head, got %v", empty)
	}
	none := Search(tools, "zzzz-no-match", 10)
	if len(none) != 0 {
		t.Fatalf("no-match query must be empty, got %v", none)
	}
	limited := Search(tools, "e", 1)
	if len(limited) != 1 {
		t.Fatalf("limit must apply, got %v", limited)
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b []byte
	for i > 0 {
		b = append([]byte{byte('0' + i%10)}, b...)
		i /= 10
	}
	return string(b)
}
