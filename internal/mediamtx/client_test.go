package mediamtx

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestGetPathsOK(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v3/paths/list" {
			t.Fatalf("path=%s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"itemCount":1,"pageCount":1,"items":[{"name":"dm/smoke/cam0","ready":true,"tracks":["H264"],"bytesReceived":100,"readers":[]}]}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, time.Second)
	items, err := c.GetPaths(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 || items[0].Name != "dm/smoke/cam0" || !items[0].Ready {
		t.Fatalf("%+v", items)
	}
	if err := c.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestGetPathsTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(200 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, 50*time.Millisecond)
	_, err := c.GetPaths(context.Background())
	if err == nil {
		t.Fatal("expected timeout error")
	}
}

func TestGetPaths5xx(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := NewClient(srv.URL, time.Second)
	_, err := c.GetPaths(context.Background())
	if err == nil {
		t.Fatal("expected error")
	}
}

func TestListAndKick(t *testing.T) {
	var kicks []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v3/srtconns/list"):
			_, _ = w.Write([]byte(`{"pageCount":1,"items":[{"id":"s1","state":"publish","path":"dm/a/cam0"}]}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v3/webrtcsessions/list"):
			_, _ = w.Write([]byte(`{"pageCount":1,"items":[{"id":"w1","state":"read","path":"dm/a/cam0"}]}`))
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/kick/missing"):
			http.NotFound(w, r)
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/kick/"):
			kicks = append(kicks, r.URL.Path)
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := NewClient(srv.URL, time.Second)
	srt, err := c.ListSRTConns(context.Background())
	if err != nil || len(srt) != 1 || srt[0].ID != "s1" {
		t.Fatalf("srt=%+v err=%v", srt, err)
	}
	web, err := c.ListWebRTCSessions(context.Background())
	if err != nil || len(web) != 1 || web[0].ID != "w1" {
		t.Fatalf("web=%+v err=%v", web, err)
	}
	if err := c.KickSRT(context.Background(), "s1"); err != nil {
		t.Fatal(err)
	}
	if err := c.KickWebRTC(context.Background(), "missing"); err != nil {
		t.Fatal(err)
	}
	if err := c.KickSRT(context.Background(), ""); err == nil {
		t.Fatal("empty id")
	}
	if len(kicks) != 1 || kicks[0] != "/v3/srtconns/kick/s1" {
		t.Fatalf("kicks=%v", kicks)
	}
}

func TestKickServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "nope", http.StatusInternalServerError)
	}))
	defer srv.Close()
	c := NewClient(srv.URL, time.Second)
	if err := c.KickWebRTC(context.Background(), "w1"); err == nil {
		t.Fatal("expected error")
	}
}

func TestGetPathsMalformedJSON(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{not-json`))
	}))
	defer srv.Close()

	c := NewClient(srv.URL, time.Second)
	_, err := c.GetPaths(context.Background())
	if err == nil {
		t.Fatal("expected error")
	}
}
