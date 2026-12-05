package agent

import (
	"context"

	"nekomata/internal/config"
	"nekomata/internal/store"
)

// TrustStatus reports whether the project fingerprint is confirmed.
// Fingerprints are per-workspace (opencode worktree analogue): each workspace
// path hashes its own project-scoped configs (Plan 04 §5).
func (s *Service) TrustStatus(projectID string) (bool, string, error) {
	if projectID == "" {
		projectID = "default"
	}
	fp := s.fingerprintFor(projectID)
	if projectID == "default" && s.Trusted {
		// Memory fast-path, but fingerprint drift must still force re-approval
		// (e.g. AGENTS.md edited after approval). Otherwise default would stay
		// trusted forever and never re-ask.
		if fp != "" && fp == s.Fingerprint {
			return true, s.Fingerprint, nil
		}
		// Fall through to the DB comparison below, which will report untrusted
		// and trigger a new approval request.
	}
	rec, err := s.R.st.GetTrust(context.Background(), projectID)
	if err != nil {
		return false, fp, nil
	}
	return rec.Fingerprint == fp && fp != "", fp, nil
}

// ApproveTrust records the current fingerprint after an admin confirmation.
func (s *Service) ApproveTrust(projectID, deviceID string) error {
	if projectID == "" {
		projectID = "default"
	}
	fp := s.fingerprintFor(projectID)
	if err := s.R.st.SetTrust(context.Background(), store.TrustRec{
		ProjectID: projectID, Fingerprint: fp, DecidedBy: deviceID,
	}); err != nil {
		return err
	}
	if projectID == "default" {
		s.Trusted = true
		s.Fingerprint = fp
		if s.ConfiguredPermMode != "" && s.R.PermMode == "readonly" {
			s.R.PermMode = s.ConfiguredPermMode
		}
	}
	// Notify UIs so the "只读未信任" badge clears without a manual refresh.
	// Threadless (workspace-scoped) broadcast reaches every connection.
	if s.WsManager != nil {
		if w, err := s.WsManager.Get(projectID); err == nil {
			s.Broadcast("", "workspace/updated", map[string]any{"workspace": s.workspaceView(w)})
		} else {
			s.Broadcast("", "workspace/updated", map[string]any{"workspace_id": projectID, "trusted": true})
		}
	} else if projectID == "default" {
		s.Broadcast("", "workspace/updated", map[string]any{"workspace_id": projectID, "trusted": true})
	}
	return nil
}

func (s *Service) fingerprintFor(projectID string) string {
	if projectID == "" {
		projectID = "default"
	}
	if s.WsManager == nil {
		if projectID == "default" {
			return s.Fingerprint
		}
		return ""
	}
	path := s.WsManager.PathForOrDefault(projectID)
	fp, err := config.TrustFingerprint(path)
	if err != nil {
		return ""
	}
	if fp == "" && projectID == "default" {
		return s.Fingerprint
	}
	return fp
}

// IsTrusted reports workspace trust for the agent fast-path (per-turn
// read-only downgrade). Unknown workspaces are untrusted.
func (s *Service) IsTrusted(projectID string) bool {
	if projectID == "" {
		projectID = "default"
	}
	ok, _, _ := s.TrustStatus(projectID)
	return ok
}
