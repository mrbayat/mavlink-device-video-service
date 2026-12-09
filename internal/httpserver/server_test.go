package httpserver

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mavlink-device-video-service/internal/mediamtx"
	"mavlink-device-video-service/internal/policy"
)

func testServer(mtx *mediamtx.Client) *Server {
	return New(Deps{Listen: ":0", MTX: mtx, APITimeout: time.Second, Log: slog.New(slog.DiscardHandler)})
}

func TestHealthz(t *testing.T) {
	srv := testServer(NewClientForTest(t, http.StatusOK, `{"items":[]}`))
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
	store := policy.NewStore("")
	pub, err := policy.ParseMessage([]byte(`{"event_type":"router.policy.published","revision":7,"published_at":"2026-10-27T10:00:00Z","router_config":{"dm_link":[{"id":"device-a","fingerprint":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}],"gcs_controller":[],"connections":[]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Apply(pub); err != nil {
		t.Fatal(err)
	}
	srv := New(Deps{
		Listen:        ":0",
		MTX:           client,
		APITimeout:    time.Second,
		Log:           slog.New(slog.DiscardHandler),
		Policy:        store,
		RequirePolicy: true,
	})
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	raw := rr.Body.String()
	if rr.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rr.Code, raw)
	}
	var body map[string]any
	if err := json.Unmarshal([]byte(raw), &body); err != nil {
		t.Fatal(err)
	}
	if body["ready"] != true || body["policy_revision"] != float64(7) || body["policy_source"] != "kafka" {
		t.Fatalf("%+v", body)
	}
	if _, ok := body["policy_rejected_total"]; !ok {
		t.Fatal("missing policy_rejected_total")
	}
	if strings.Contains(raw, "fingerprint") || strings.Contains(raw, "aaaaaaaa") {
		t.Fatal("readyz leaked identity material")
	}
}

func TestReadyz503(t *testing.T) {
	mtxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusInternalServerError)
	}))
	defer mtxSrv.Close()
	client := mediamtx.NewClient(mtxSrv.URL, time.Second)
	srv := testServer(client)
	req := httptest.NewRequest(http.MethodGet, "/readyz", nil)
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("code=%d", rr.Code)
	}
	if !strings.Contains(rr.Body.String(), `"ready":false`) {
		t.Fatalf("body=%s", rr.Body.String())
	}
}

func TestReadyzPolicyNotLoaded(t *testing.T) {
	mtxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("mediamtx was called before policy was loaded")
	}))
	defer mtxSrv.Close()
	srv := New(Deps{
		Listen:        ":0",
		MTX:           mediamtx.NewClient(mtxSrv.URL, time.Second),
		APITimeout:    time.Second,
		Log:           slog.New(slog.DiscardHandler),
		Policy:        policy.NewStore(""),
		RequirePolicy: true,
	})
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if rr.Code != http.StatusServiceUnavailable || !strings.Contains(rr.Body.String(), "policy_not_loaded") {
		t.Fatalf("code=%d body=%s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), `"ready":false`) || !strings.Contains(rr.Body.String(), `"policy_rejected_total":0`) {
		t.Fatalf("body=%s", rr.Body.String())
	}
}

func TestStreams(t *testing.T) {
	mtxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"items":[{"name":"dm/a/cam0","ready":true,"tracks":["H264"],"bytesReceived":9,"readers":[{},{}]}]}`))
	}))
	defer mtxSrv.Close()
	client := mediamtx.NewClient(mtxSrv.URL, time.Second)
	srv := testServer(client)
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

func NewClientForTest(t *testing.T, status int, body string) *mediamtx.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return mediamtx.NewClient(srv.URL, time.Second)
}
