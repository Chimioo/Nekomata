package memory

import (
	"encoding/binary"
	"math"
)

// Vector helpers (Plan 12 §4: FTS default, optional vector cosine).
// Embeddings persist as little-endian float32 blobs (store.MemoryEntry.Embedding
// stays nullable; P1 ships FTS-only). When a query embedding is available the
// caller can rerank with CombineFTSVector; no embedder is bundled, so this
// stays opt-in and dependency-free (brute-force cosine per Plan §804).

// EncodeFloat32 packs f as LE float32 bytes for Embedding storage.
func EncodeFloat32(f []float32) []byte {
	b := make([]byte, 4*len(f))
	for i, v := range f {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(v))
	}
	return b
}

// decodeFloat32 unpacks LE float32 blobs; trailing partial words are dropped.
func decodeFloat32(b []byte) []float32 {
	n := len(b) / 4
	out := make([]float32, n)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return out
}

// Cosine returns cosine similarity in [-1,1] (0 when degenerate or dim mismatch).
func Cosine(a, b []float32) float64 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / (math.Sqrt(na) * math.Sqrt(nb))
}

// CosineBytes is Cosine over stored blobs.
func CosineBytes(a, b []byte) float64 {
	return Cosine(decodeFloat32(a), decodeFloat32(b))
}

// CombineFTSVector mixes normalized FTS [0,1] with cosine [-1,1] (mapped to
// [0,1]) per Plan 12 §4 weighting style: vector is a bounded rerank signal,
// FTS stays dominant. Weights: fts 0.7, vector 0.3.
func CombineFTSVector(ftsNorm, cosine float64) float64 {
	if ftsNorm < 0 {
		ftsNorm = 0
	}
	if ftsNorm > 1 {
		ftsNorm = 1
	}
	v := (cosine + 1) / 2
	if v < 0 {
		v = 0
	}
	if v > 1 {
		v = 1
	}
	return ftsNorm*0.7 + v*0.3
}
