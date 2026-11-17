package httpserver

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"mavlink-device-video-service/internal/mediamtx"
)

func TestHealthz(t *testing.T) {
	srv := New(":0", NewClientForTest(t, http.StatusOK, `{"items":[]}`), time.Second, slog.Default())
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("code=%d", rr.Code)
	}
}

func TestReadyzOK(t *testing.T) {
	mtxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer mtxSrv.Close()
	client := mediamtx.NewClient(mtxSrv.URL, time.Second)
	srv := New(":0", client, time.Second, slog.Default())
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rr.Code, rr.Body.String())
	}
}

func TestReadyz503(t *testing.T) {
	mtxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusInternalServerError)
	}))
	defer mtxSrv.Close()
	client := mediamtx.NewClient(mtxSrv.URL, time.Second)
	srv := New(":0", client, time.Second, slog.Default())
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("code=%d", rr.Code)
	}
}

func TestStreams(t *testing.T) {
	mtxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"items":[{"name":"dm/a/cam0","ready":true,"tracks":["H264"],"bytesReceived":9,"readers":[{},{}]}]}`))
	}))
	defer mtxSrv.Close()
	client := mediamtx.NewClient(mtxSrv.URL, time.Second)
	srv := New(":0", client, time.Second, slog.Default())
	req := httptest.NewRequest(http.MethodGet, "/v1/streams", nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("code=%d", rr.Code)
	}
	var body struct {
		Streams []struct {
			Name    string `json:"name"`
			Readers int    `json:"readers"`
		} `json:"streams"`
	}
	if err := json.NewDecoder(rr.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	if len(body.Streams) != 1 || body.Streams[0].Name != "dm/a/cam0" || body.Streams[0].Readers != 2 {
		t.Fatalf("%+v", body)
	}
}

// NewClientForTest is unused helper kept for clarity in healthz (no MTX call).
func NewClientForTest(t *testing.T, status int, body string) *mediamtx.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return mediamtx.NewClient(srv.URL, time.Second)
}
