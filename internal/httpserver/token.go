package httpserver

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"time"

	"mavlink-device-router-service/mtls"

	"mavlink-device-video-service/internal/authz"
	"mavlink-device-video-service/internal/policy"
	"mavlink-device-video-service/internal/token"
)

// TokenServer is the mTLS POST /v1/token listener.
type TokenServer struct {
	log    *slog.Logger
	policy *policy.Store
	tokens *token.Store
	srv    *http.Server
	listen string
	tlsCfg *tls.Config
}

// NewTokenServer builds the token listener (not started).
func NewTokenServer(listen string, tlsCfg *tls.Config, pol *policy.Store, tokens *token.Store, log *slog.Logger) *TokenServer {
	if log == nil {
		log = slog.Default()
	}
	s := &TokenServer{
		log:    log,
		policy: pol,
		tokens: tokens,
		listen: listen,
		tlsCfg: tlsCfg,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/token", s.handleToken)
	s.srv = &http.Server{
		Addr:              listen,
		Handler:           mux,
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
	}
	return s
}

// Handler exposes the mux for unit tests.
func (s *TokenServer) Handler() http.Handler {
	return s.srv.Handler
}

// ListenAndServe starts the TLS listener until Shutdown.
func (s *TokenServer) ListenAndServe() error {
	ln, err := net.Listen("tcp", s.listen)
	if err != nil {
		return err
	}
	tlsLn := tls.NewListener(ln, s.tlsCfg)
	s.log.Info("token listen", "addr", ln.Addr().String())
	err = s.srv.Serve(tlsLn)
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

// Shutdown stops the token listener.
func (s *TokenServer) Shutdown(ctx context.Context) error {
	return s.srv.Shutdown(ctx)
}

type tokenRequest struct {
	Action string `json:"action"`
	Path   string `json:"path"`
}

type tokenResponse struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expires_at"`
}

func (s *TokenServer) handleToken(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		s.log.Warn("token denied", "decision", "deny", "reason", "no_cert")
		writeJSON(w, http.StatusForbidden, map[string]any{"error": "denied"})
		return
	}
	fp := mtls.Fingerprint(r.TLS.PeerCertificates[0])
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<14))
	if err != nil {
		s.denyMalformed(fp, "", "")
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "malformed"})
		return
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	var req tokenRequest
	if err := dec.Decode(&req); err != nil {
		s.denyMalformed(fp, "", "")
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "malformed"})
		return
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); err != io.EOF {
		s.denyMalformed(fp, req.Action, req.Path)
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "malformed"})
		return
	}
	if _, ok := authz.DMLinkID(req.Path); !ok || (req.Action != authz.ActionPublish && req.Action != authz.ActionRead) {
		s.denyMalformed(fp, req.Action, req.Path)
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "malformed"})
		return
	}
	view := (*policy.View)(nil)
	if s.policy != nil {
		view = s.policy.Current()
	}
	endpointID, role, reason, allow := authz.DecideToken(fp, req.Action, req.Path, view)
	if !allow {
		code := http.StatusForbidden
		bodyErr := "denied"
		logReason := "denied"
		if reason != nil {
			logReason = reason.Error()
		}
		switch {
		case errors.Is(reason, authz.ErrNoPolicy):
			code = http.StatusServiceUnavailable
			bodyErr = "policy_not_loaded"
		case errors.Is(reason, authz.ErrBadPath), errors.Is(reason, authz.ErrBadAction):
			code = http.StatusBadRequest
			bodyErr = "malformed"
		}
		s.log.Warn("token denied",
			"decision", "deny",
			"reason", logReason,
			"endpoint_id", endpointID,
			"role", role,
			"action", req.Action,
			"path", req.Path,
			"fingerprint", fpPrefix(fp),
		)
		writeJSON(w, code, map[string]any{"error": bodyErr})
		return
	}
	tok, exp, err := s.tokens.Issue(endpointID, role, req.Action, req.Path, fp)
	if errors.Is(err, token.ErrFull) {
		s.log.Warn("token denied",
			"decision", "deny",
			"reason", "map_full",
			"endpoint_id", endpointID,
			"role", role,
			"action", req.Action,
			"path", req.Path,
			"fingerprint", fpPrefix(fp),
		)
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "unavailable"})
		return
	}
	if err != nil {
		s.log.Error("token issue", "err", err.Error(), "endpoint_id", endpointID, "fingerprint", fpPrefix(fp))
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": "unavailable"})
		return
	}
	s.log.Info("token issued",
		"decision", "allow",
		"endpoint_id", endpointID,
		"role", role,
		"action", req.Action,
		"path", req.Path,
		"fingerprint", fpPrefix(fp),
	)
	writeJSON(w, http.StatusOK, tokenResponse{
		Token:     tok,
		ExpiresAt: exp.UTC().Format(time.RFC3339),
	})
}

func (s *TokenServer) denyMalformed(fp, action, path string) {
	s.log.Warn("token denied",
		"decision", "deny",
		"reason", "malformed",
		"action", action,
		"path", path,
		"fingerprint", fpPrefix(fp),
	)
}
