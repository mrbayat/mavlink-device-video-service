package httpserver

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"time"

	"mavlink-device-video-service/internal/mediamtx"
)

// Server is the Phase 1 video-control HTTP surface.
type Server struct {
	log     *slog.Logger
	mtx     *mediamtx.Client
	srv     *http.Server
	listen  string
	timeout time.Duration
}

// New builds the HTTP server (not started).
func New(listen string, mtx *mediamtx.Client, apiTimeout time.Duration, log *slog.Logger) *Server {
	if apiTimeout <= 0 {
		apiTimeout = 2 * time.Second
	}
	s := &Server{log: log, mtx: mtx, listen: listen, timeout: apiTimeout}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.handleHealthz)
	mux.HandleFunc("GET /readyz", s.handleReadyz)
	mux.HandleFunc("GET /v1/streams", s.handleStreams)
	s.srv = &http.Server{
		Addr:              listen,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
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

// Shutdown stops the server with a bounded timeout from ctx.
func (s *Server) Shutdown(ctx context.Context) error {
	return s.srv.Shutdown(ctx)
}

func (s *Server) handleHealthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok"})
}

func (s *Server) handleReadyz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), s.timeout)
	defer cancel()
	if err := s.mtx.Health(ctx); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"status": "not_ready",
			"reason": err.Error(),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ready"})
}

type streamView struct {
	Name          string   `json:"name"`
	Ready         bool     `json:"ready"`
	Tracks        []string `json:"tracks"`
	BytesReceived uint64   `json:"bytesReceived"`
	Readers       int      `json:"readers"`
}

func (s *Server) handleStreams(w http.ResponseWriter, r *http.Request) {
	// DEV ONLY — no auth in Phase 1.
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
