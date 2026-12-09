package httpserver

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"time"

	"mavlink-device-video-service/internal/mediamtx"
	"mavlink-device-video-service/internal/policy"
	"mavlink-device-video-service/internal/session"
	"mavlink-device-video-service/internal/token"
)

// Deps is everything the plain HTTP listener needs.
type Deps struct {
	Listen        string
	MTX           *mediamtx.Client
	APITimeout    time.Duration
	Log           *slog.Logger
	Policy        *policy.Store
	Tokens        *token.Store
	Sessions      *session.Tracker
	RequirePolicy bool
}

// Server is the loopback HTTP surface: health, streams, and the MediaMTX auth hook.
type Server struct {
	log           *slog.Logger
	mtx           *mediamtx.Client
	policy        *policy.Store
	tokens        *token.Store
	sessions      *session.Tracker
	requirePolicy bool
	srv           *http.Server
	listen        string
	timeout       time.Duration
}

// New builds the plain HTTP server (not started).
func New(d Deps) *Server {
	if d.APITimeout <= 0 {
		d.APITimeout = 2 * time.Second
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	s := &Server{
		log:           d.Log,
		mtx:           d.MTX,
		policy:        d.Policy,
		tokens:        d.Tokens,
		sessions:      d.Sessions,
		requirePolicy: d.RequirePolicy,
		listen:        d.Listen,
		timeout:       d.APITimeout,
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /readyz", s.handleReadyz)
	mux.HandleFunc("GET /v1/streams", s.handleStreams)
	mux.HandleFunc("POST /v1/auth", s.handleAuth)
	s.srv = &http.Server{
		Addr:              d.Listen,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
	}
	return s
}

// Handler exposes the mux for unit tests.
func (s *Server) Handler() http.Handler {
	return s.srv.Handler
}

// ListenAndServe starts serving until Shutdown is called.
func (s *Server) ListenAndServe() error {
	ln, err := net.Listen("tcp", s.listen)
	if err != nil {
		return err
	}
	s.log.Info("http listen", "addr", ln.Addr().String())
	err = s.srv.Serve(ln)
	if err == http.ErrServerClosed {
		return nil
	}
	return err
}

// Shutdown stops the server with the deadline in ctx.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.srv.Shutdown(ctx)
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	body := s.readyBody("")
	if s.requirePolicy && (s.policy == nil || !s.policy.Loaded()) {
		body["ready"] = false
		body["reason"] = "policy_not_loaded"
		writeJSON(w, http.StatusServiceUnavailable, body)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.timeout)
	defer cancel()
	if err := s.mtx.Health(ctx); err != nil {
		body["ready"] = false
		body["reason"] = err.Error()
		writeJSON(w, http.StatusServiceUnavailable, body)
		return
	}
	body["ready"] = true
	body["reason"] = ""
	writeJSON(w, http.StatusOK, body)
}

func (s *Server) readyBody(reason string) map[string]any {
	st := policy.Status{}
	if s.policy != nil {
		st = s.policy.Status()
	}
	loadedAt := ""
	if !st.LoadedAt.IsZero() {
		loadedAt = st.LoadedAt.UTC().Format(time.RFC3339)
	}
	source := string(st.Source)
	return map[string]any{
		"ready":                 false,
		"reason":                reason,
		"policy_revision":       st.Revision,
		"policy_loaded_at":      loadedAt,
		"policy_source":         source,
		"endpoints":             st.Endpoints,
		"grants":                st.Grants,
		"policy_rejected_total": st.RejectedTotal,
	}
}

type streamView struct {
	Name          string   `json:"name"`
	Ready         bool     `json:"ready"`
	Tracks        []string `json:"tracks"`
	BytesReceived uint64   `json:"bytesReceived"`
	Readers       int      `json:"readers"`
}

func (s *Server) handleStreams(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), s.timeout)
	defer cancel()
	items, err := s.mtx.GetPaths(ctx)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": err.Error()})
		return
	}
	out := make([]streamView, 0, len(items))
	for _, it := range items {
		out = append(out, streamView{
			Name:          it.Name,
			Ready:         it.Ready,
			Tracks:        it.Tracks,
			BytesReceived: it.BytesReceived,
			Readers:       len(it.Readers),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"streams": out})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fpPrefix(fp string) string {
	if len(fp) >= 8 {
		return fp[:8]
	}
	return fp
}
