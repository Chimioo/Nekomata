package provider

import (
	"testing"
)

func TestExpandTemplates(t *testing.T) {
	out := ExpandTemplates("k={{secret.A}} e={{env.NOPE_X}} t={{thread.id}}", map[string]string{"A": "vv"}, "th1")
	if out != "k=vv e= t=th1" {
		t.Fatalf("got %s", out)
	}
}

func TestMergeBody(t *testing.T) {
	base := map[string]any{"a": 1, "b": map[string]any{"c": 1, "d": 2}}
	patch := map[string]any{"b": map[string]any{"c": nil, "e": 3}}
	out := MergeBody(base, patch)
	bm := out["b"].(map[string]any)
	if _, ok := bm["c"]; ok {
		t.Fatal("null should delete")
	}
	if bm["e"] != 3 {
		t.Fatal("merge failed")
	}
}
