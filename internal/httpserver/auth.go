package httpserver

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"mavlink-device-video-service/internal/authz"
	"mavlink-device-video-service/internal/policy"
	"mavlink-device-video-service/internal/session"
)

func (s *Server) handleAuth(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil {
		s.log.Warn("auth denied", "decision", "deny", "reason", "malformed")
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "denied"})
		return
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	var req authz.MediaMTXRequest
	if err := dec.Decode(&req); err != nil {
		s.log.Warn("auth denied", "decision", "deny", "reason", "malformed")
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "denied"})
		return
	}
	rec, err := authz.DecideMediaMTX(req, s.tokens)
	if err != nil {
		s.log.Warn("auth denied",
			"decision", "deny",
			"reason", err.Error(),
			"protocol", req.Protocol,
			"action", req.Action,
			"path", req.Path,
			"session_id", req.ID,
		)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "denied"})
		return
	}
	view := (*policy.View)(nil)
	if s.policy != nil {
		view = s.policy.Current()
	}
	if !authz.SessionAllowed(rec.Fingerprint, rec.EndpointID, rec.Role, rec.Action, rec.Path, view) {
		reason := "policy_revoked"
		if view == nil {
			reason = "policy_not_loaded"
		}
		s.log.Warn("auth denied",
			"decision", "deny",
			"reason", reason,
			"endpoint_id", rec.EndpointID,
			"role", rec.Role,
			"action", rec.Action,
			"path", rec.Path,
			"protocol", req.Protocol,
			"session_id", req.ID,
			"fingerprint", fpPrefix(rec.Fingerprint),
		)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "denied"})
		return
	}
	if s.sessions == nil {
		s.log.Warn("auth denied", "decision", "deny", "reason", "no_tracker", "path", req.Path)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "denied"})
		return
	}
	trackErr := s.sessions.Track(session.Session{
		ID:          req.ID,
		EndpointID:  rec.EndpointID,
		Role:        rec.Role,
		Action:      rec.Action,
		Path:        rec.Path,
		Protocol:    req.Protocol,
		Fingerprint: rec.Fingerprint,
		TrackedAt:   time.Now(),
	})
	if trackErr != nil {
		reason := "track"
		if errors.Is(trackErr, session.ErrFull) {
			reason = "map_full"
		} else if errors.Is(trackErr, session.ErrNoID) {
			reason = "no_id"
		}
		s.log.Warn("auth denied",
			"decision", "deny",
			"reason", reason,
			"endpoint_id", rec.EndpointID,
			"role", rec.Role,
			"action", rec.Action,
			"path", rec.Path,
			"protocol", req.Protocol,
			"fingerprint", fpPrefix(rec.Fingerprint),
		)
		writeJSON(w, http.StatusUnauthorized, map[string]any{"error": "denied"})
		return
	}
	s.log.Info("auth allowed",
		"decision", "allow",
		"endpoint_id", rec.EndpointID,
		"role", rec.Role,
		"action", rec.Action,
		"path", rec.Path,
		"protocol", req.Protocol,
		"session_id", req.ID,
		"fingerprint", fpPrefix(rec.Fingerprint),
	)
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}
