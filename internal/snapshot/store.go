package snapshot

import (
	"bytes"
	"compress/zlib"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

// FileEntry records one tracked file inside a snapshot manifest.
type FileEntry struct {
	Path      string `json:"path"`
	SHA256    string `json:"sha256"`
	Size      int64  `json:"size"`
	Mode      uint32 `json:"mode"`
	ModTimeNS int64  `json:"mtime_ns"`
}

// SnapshotMeta holds lightweight index metadata for a snapshot.
type SnapshotMeta struct {
	ID         string `json:"id"`
	ParentID   string `json:"parent_id,omitempty"`
	ThreadID   string `json:"thread_id,omitempty"`
	TurnID     string `json:"turn_id,omitempty"`
	Label      string `json:"label,omitempty"`
	Kind       string `json:"kind"` // baseline | checkpoint | pre_turn | post_turn | pre_rollback
	CreatedAt  int64  `json:"created_at"`
	FileCount  int    `json:"file_count"`
	TotalBytes int64  `json:"total_bytes"`
}

// Snapshot is a full snapshot metadata + sorted file manifest.
type Snapshot struct {
	Meta  SnapshotMeta `json:"meta"`
	Files []FileEntry  `json:"files"`
}

type statCacheEntry struct {
	Size      int64  `json:"size"`
	ModTimeNS int64  `json:"mtime_ns"`
	SHA256    string `json:"sha256"`
}

type snapshotIndex struct {
	BaselineID string                    `json:"baseline_id,omitempty"`
	Snapshots  []SnapshotMeta            `json:"snapshots"`
	StatCache  map[string]statCacheEntry `json:"stat_cache,omitempty"`
}

func (e *Engine) objectPath(sum string) string {
	if len(sum) < 4 {
		return filepath.Join(e.storeDir, "objects", sum)
	}
	return filepath.Join(e.storeDir, "objects", sum[:2], sum[2:])
}

func (e *Engine) manifestPath(id string) string {
	return filepath.Join(e.storeDir, "manifests", id+".json")
}

func (e *Engine) indexPath() string {
	return filepath.Join(e.storeDir, "index.json")
}

func (e *Engine) loadIndexLocked() (snapshotIndex, error) {
	var idx snapshotIndex
	raw, err := os.ReadFile(e.indexPath())
	if err != nil {
		if os.IsNotExist(err) {
			idx.StatCache = map[string]statCacheEntry{}
			return idx, nil
		}
		return idx, err
	}
	if err := json.Unmarshal(raw, &idx); err != nil {
		return idx, err
	}
	if idx.StatCache == nil {
		idx.StatCache = map[string]statCacheEntry{}
	}
	return idx, nil
}

func (e *Engine) saveIndexLocked(idx snapshotIndex) error {
	raw, err := json.Marshal(idx)
	if err != nil {
		return err
	}
	return writeFileAtomic(e.indexPath(), raw, 0644)
}

func (e *Engine) putObject(data []byte) (string, error) {
	sumBytes := sha256.Sum256(data)
	sum := hex.EncodeToString(sumBytes[:])
	dst := e.objectPath(sum)
	if _, err := os.Stat(dst); err == nil {
		return sum, nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return "", err
	}
	var buf bytes.Buffer
	zw, err := zlib.NewWriterLevel(&buf, zlib.BestSpeed)
	if err != nil {
		return "", err
	}
	if _, err := zw.Write(data); err != nil {
		_ = zw.Close()
		return "", err
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	if err := writeFileAtomic(dst, buf.Bytes(), 0644); err != nil {
		return "", err
	}
	return sum, nil
}

func (e *Engine) getObject(sum string) ([]byte, error) {
	raw, err := os.ReadFile(e.objectPath(sum))
	if err != nil {
		return nil, err
	}
	zr, err := zlib.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return io.ReadAll(zr)
}

func (e *Engine) loadManifestLocked(id string) (Snapshot, error) {
	var s Snapshot
	raw, err := os.ReadFile(e.manifestPath(id))
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return s, err
	}
	return s, nil
}

func (e *Engine) saveManifestLocked(s Snapshot) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return writeFileAtomic(e.manifestPath(s.Meta.ID), raw, 0644)
}

func newSnapshotID() string {
	return fmt.Sprintf("snap_%d", time.Now().UTC().UnixNano())
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".nk-snap-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpName, mode)
	return os.Rename(tmpName, path)
}
