package mediamtx

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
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

// pathConfServer imitates the configuration part of the MediaMTX API.
func pathConfServer(t *testing.T, conf map[string]bool) (*Client, *[]string) {
	t.Helper()
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.EscapedPath())
		var body struct {
			Source string `json:"source"`
			Record *bool  `json:"record"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		name := func(prefix string) string {
			n, _ := url.PathUnescape(strings.TrimPrefix(r.URL.EscapedPath(), prefix))
			return n
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v3/config/paths/list":
			type item struct {
				Name   string `json:"name"`
				Record bool   `json:"record"`
			}
			out := struct {
				PageCount int    `json:"pageCount"`
				Items     []item `json:"items"`
			}{PageCount: 1}
			for n, rec := range conf {
				out.Items = append(out.Items, item{n, rec})
			}
			_ = json.NewEncoder(w).Encode(out)
		case r.Method == http.MethodGet && r.URL.Path == "/v3/config/pathdefaults/get":
			_, _ = w.Write([]byte(`{"record":false,"recordPath":"/recordings/%path/x"}`))
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/v3/config/paths/patch/"):
			n := name("/v3/config/paths/patch/")
			if _, ok := conf[n]; !ok {
				http.Error(w, `{"status":"error","error":"path not found"}`, http.StatusNotFound)
				return
			}
			conf[n] = *body.Record
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/v3/config/paths/add/"):
			n := name("/v3/config/paths/add/")
			if _, ok := conf[n]; ok || body.Source != "publisher" || body.Record == nil {
				http.Error(w, `{"status":"error","error":"path already exists"}`, http.StatusBadRequest)
				return
			}
			conf[n] = *body.Record
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return NewClient(srv.URL, 2*time.Second), &calls
}

func TestPathRecordsAndSetPathRecord(t *testing.T) {
	const rule = "~^dm/[A-Za-z0-9_-]{1,64}/cam[0-9]{1,2}$"
	const one = "dm/01a274f8-e9f3-7606-8807-64f60e1b66f7/cam0"
	conf := map[string]bool{rule: true}
	c, calls := pathConfServer(t, conf)
	ctx := context.Background()

	got, err := c.PathRecords(ctx)
	if err != nil || len(got) != 1 || !got[rule] {
		t.Fatalf("list: %v %v", got, err)
	}
	if def, err := c.DefaultRecordPath(ctx); err != nil || def != "/recordings/%path/x" {
		t.Fatalf("default record path: %q %v", def, err)
	}
	// The rule exists: one PATCH, with the name escaped as one path element.
	if err := c.SetPathRecord(ctx, rule, false); err != nil || conf[rule] {
		t.Fatalf("patch rule: %v conf=%v", err, conf)
	}
	// A single stream has no configuration of its own yet: PATCH says 404, then it is added.
	if err := c.SetPathRecord(ctx, one, false); err != nil {
		t.Fatal(err)
	}
	if rec, ok := conf[one]; !ok || rec {
		t.Fatalf("stream configuration: %v", conf)
	}
	// Now it exists: PATCH is enough.
	before := len(*calls)
	if err := c.SetPathRecord(ctx, one, true); err != nil || !conf[one] || len(*calls) != before+1 {
		t.Fatalf("patch stream: %v conf=%v calls=%v", err, conf, (*calls)[before:])
	}
	for _, call := range *calls {
		if strings.Count(call, "/") > 5 {
			t.Fatalf("name not escaped as one element: %s", call)
		}
	}
	if err := c.SetPathRecord(ctx, "", true); err == nil {
		t.Fatal("empty name accepted")
	}
}
