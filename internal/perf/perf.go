// Package perf freezes the performance baseline (Plan 17 §5, Plan 03 §8,
// Plan 15 §1). The three benchmark operations must stay under the ceilings
// in Baselines; TestFrozenBaseline enforces them on every `go test ./...`
// run (default build and -tags nosqlite).
//
// Reference profile (dev machine, Windows/amd64, AMD Ryzen 7 255,
// 2026-11; ARCHITECTURE §7 keeps the headline numbers). Backend is
// selected by store.OpenMemory — SQLite :memory: on the default build,
// pure-memory under -tags nosqlite:
//
//	                       default (sqlite-mem)   nosqlite (pure-mem)
//	BuildRequest10k        ~1.1–1.4 ms/op         ~1.1–1.2 ms/op
//	                       ~10 allocs/op          ~10 allocs/op
//	ListItemsPage100       ~0.33–0.48 ms/op       ~1.96 ms/op
//	                       ~4335 allocs/op        ~23 allocs/op
//	SearchItemsLimit50     ~0.32–0.46 ms/op       ~0.005 ms/op
//	                       ~430 allocs/op         ~7 allocs/op
//
// Note the pure-memory ListItems is slower than SQLite here (no index),
// so the ListItems time ceiling is sized for the slower backend.
//
// Gate policy (why the ceilings look loose):
//
//   - Time ceilings carry 4–6x headroom over the worst reference so the
//     gate is stable across machines, OSes and loaded CI runners. They
//     catch catastrophic regressions, not 10% wiggles.
//   - Allocation caps are machine-independent and catch algorithmic
//     regressions precisely (accidental copies, lost batching, N+1
//     reads). Entry-level caps leave headroom for small future additions
//     while still failing any per-message allocation regression.
//   - Plan 17's ">10% regression alarm" stays informational until
//     multi-machine data exists; ceilings only ever decrease, and any
//     tightening must cite new reference numbers here.
package perf

// Ceiling is one frozen gate row: wall time per op and allocations per op.
type Ceiling struct {
	Name string
	// MaxNsPerOp bounds BenchmarkResult.NsPerOp().
	MaxNsPerOp int64
	// MaxAllocsPerOp bounds BenchmarkResult.AllocsPerOp().
	MaxAllocsPerOp int64
}

// Baselines is the frozen gate table. Order matches TestFrozenBaseline.
var Baselines = []Ceiling{
	// 10k-item BuildRequest over a fully loaded projection (ctxeng).
	// Preallocated projections keep the reference at ~10 allocs/op; the cap
	// still catches a return to per-message allocation.
	{Name: "BuildRequest10k", MaxNsPerOp: 8_000_000, MaxAllocsPerOp: 200},
	// Single page of 100 items after seq 0 (store). Sized for the slower
	// pure-memory backend (~2ms); SQLite runs ~0.4ms.
	{Name: "ListItemsPage100", MaxNsPerOp: 6_000_000, MaxAllocsPerOp: 9_000},
	// FTS query with LIMIT 50 (store).
	{Name: "SearchItemsLimit50", MaxNsPerOp: 3_000_000, MaxAllocsPerOp: 1_000},
}
