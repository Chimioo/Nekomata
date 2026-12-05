package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"nekomata/internal/config"
	"nekomata/internal/domain"
	"nekomata/internal/errx"
	"nekomata/internal/exec"
)

func (s *Service) sessionForWorkspace(workspaceID string) exec.WorkspaceSession {
	if workspaceID == "" {
		workspaceID = "default"
	}
	if s.WsManager != nil {
		root := s.WsManager.PathForOrDefault(workspaceID)
		// Read-only roots stay global (skills); deny list stays home-scoped.
		return exec.WorkspaceSession{
			Roots: []string{root}, ReadOnlyRoots: s.Workspace.ReadOnlyRoots,
			DenyList: s.Workspace.DenyList,
		}
	}
	return s.Workspace
}

func (s *Service) FSList(workspaceID, path string) ([]map[string]any, error) {
	real, err := s.sessionForWorkspace(workspaceID).Resolve(path)
	if err != nil {
		return nil, errx.New(errx.KindScope, err.Error())
	}
	ents, err := os.ReadDir(real)
	if err != nil {
		return nil, err
	}
	sort.Slice(ents, func(i, j int) bool { return ents[i].Name() < ents[j].Name() })
	out := make([]map[string]any, 0, len(ents))
	for _, e := range ents {
		info, _ := e.Info()
		var size int64
		if info != nil {
			size = info.Size()
		}
		out = append(out, map[string]any{"name": e.Name(), "path": filepath.Join(path, e.Name()), "dir": e.IsDir(), "size": size})
	}
	return out, nil
}

func (s *Service) FSRead(workspaceID, path string, offset, limit int) (string, error) {
	real, err := s.sessionForWorkspace(workspaceID).Resolve(path)
	if err != nil {
		return "", errx.New(errx.KindScope, err.Error())
	}
	b, err := os.ReadFile(real)
	if err != nil {
		return "", err
	}
	if offset < 0 {
		offset = 0
	}
	if offset >= len(b) {
		return "", nil
	}
	if limit <= 0 || offset+limit > len(b) {
		limit = len(b) - offset
	}
	return string(b[offset : offset+limit]), nil
}

// FSWrite creates/overwrites a workspace file atomically (workspace-guarded,
// read-only roots rejected).
func (s *Service) FSWrite(workspaceID, path, content string) (int64, error) {
	real, err := s.sessionForWorkspace(workspaceID).ResolveForWrite(path)
	if err != nil {
		return 0, errx.New(errx.KindScope, err.Error())
	}
	if dir := filepath.Dir(real); dir != "" {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return 0, err
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(real), ".fs-write-*")
	if err != nil {
		return 0, err
	}
	tmpName := tmp.Name()
	n, werr := tmp.WriteString(content)
	cerr := tmp.Close()
	if werr != nil {
		_ = os.Remove(tmpName)
		return 0, werr
	}
	if cerr != nil {
		_ = os.Remove(tmpName)
		return 0, cerr
	}
	if err := os.Rename(tmpName, real); err != nil {
		_ = os.Remove(tmpName)
		return 0, err
	}
	if s.WsManager != nil || (s.R != nil && s.R.WorkspaceRoot != "" && s.R.WorkspaceRoot != ".") {
		s.broadcastWorkspaceDiff(workspaceID, "")
	}
	return int64(n), nil
}

func (s *Service) blobPath(sha string) string {
	dir := s.BlobDir
	if dir == "" {
		dir = filepath.Join(config.NekomataHome(), "data", "blobs")
	}
	return filepath.Join(dir, sha[:2], sha[2:4], sha)
}

func (s *Service) BlobPut(blobID string, chunkIndex int, data []byte, eof bool, mime string) (map[string]any, error) {
	s.mu.Lock()
	if s.uploads == nil {
		s.uploads = map[string]*blobUpload{}
	}
	if blobID == "" {
		blobID = string(domain.NewID())
	}
	up := s.uploads[blobID]
	if up == nil {
		up = &blobUpload{parts: map[int][]byte{}}
		s.uploads[blobID] = up
	}
	if mime != "" {
		up.mime = mime
	}
	up.parts[chunkIndex] = append([]byte(nil), data...)
	if !eof {
		s.mu.Unlock()
		return map[string]any{"blob_id": blobID, "received_bytes": len(data)}, nil
	}
	keys := make([]int, 0, len(up.parts))
	for k := range up.parts {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	var buf []byte
	for i, k := range keys {
		if k != i {
			s.mu.Unlock()
			return nil, errx.InvalidConfig(fmt.Sprintf("missing chunk %d", i))
		}
		buf = append(buf, up.parts[k]...)
	}
	delete(s.uploads, blobID)
	s.mu.Unlock()
	sum := sha256.Sum256(buf)
	sha := hex.EncodeToString(sum[:])
	p := s.blobPath(sha)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(p, buf, 0600); err != nil {
		return nil, err
	}
	if s.R != nil {
		_ = s.R.st.UpsertBlob(context.Background(), sha, int64(len(buf)), up.mime)
		_ = s.R.st.BlobRef(context.Background(), sha, 1)
	}
	return map[string]any{"blob_id": blobID, "sha256": sha, "size": len(buf)}, nil
}

func (s *Service) BlobGet(sha string, offset, length int) ([]byte, bool, int64, error) {
	b, err := os.ReadFile(s.blobPath(sha))
	if err != nil {
		return nil, false, 0, errx.NotFound("blob not found")
	}
	total := int64(len(b))
	if offset < 0 {
		offset = 0
	}
	if offset >= len(b) {
		return nil, true, total, nil
	}
	end := len(b)
	if length > 0 && offset+length < end {
		end = offset + length
	}
	return b[offset:end], end >= len(b), total, nil
}
