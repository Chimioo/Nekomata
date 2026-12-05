package memory

import (
	"math"
	"testing"
)

func TestCosine(t *testing.T) {
	if got := Cosine([]float32{1, 0}, []float32{1, 0}); math.Abs(got-1) > 1e-6 {
		t.Fatalf("identical=%v", got)
	}
	if got := Cosine([]float32{1, 0}, []float32{0, 1}); math.Abs(got) > 1e-6 {
		t.Fatalf("orthogonal=%v", got)
	}
	if got := Cosine([]float32{1}, []float32{1, 2}); got != 0 {
		t.Fatalf("dim mismatch must be 0, got %v", got)
	}
	a := EncodeFloat32([]float32{1, 2, 3})
	b := EncodeFloat32([]float32{1, 2, 3})
	if got := CosineBytes(a, b); math.Abs(got-1) > 1e-6 {
		t.Fatalf("blob roundtrip=%v", got)
	}
}

func TestCombineFTSVector(t *testing.T) {
	if got := CombineFTSVector(1, 1); math.Abs(got-1) > 1e-9 {
		t.Fatalf("max=%v", got)
	}
	// FTS dominates: higher FTS wins even with worse vector.
	if !(CombineFTSVector(0.9, -1) > CombineFTSVector(0.1, 1)) {
		t.Fatal("fts must dominate vector")
	}
}
