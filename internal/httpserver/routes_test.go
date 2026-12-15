package httpserver

import (
	"crypto/x509"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mavlink-device-video-service/internal/devcert"

	"mavlink-device-video-service/internal/mediamtx"
	"mavlink-device-video-service/internal/policy"
	"mavlink-device-video-service/internal/token"
)

func TestRouteIsolation(t *testing.T) {
	root := t.TempDir()
	ca, err := devcert.InitCA(filepath.Join(root, "ca"))
	if err != nil {
		t.Fatal(err)
	}
	if err := ca.IssueServer(filepath.Join(root, "server"), "video-control", devcert.LeafValidity()); err != nil {
		t.Fatal(err)
	}
	fp, err := ca.IssueClient(filepath.Join(root, "dm"), "device-a", devcert.RoleDMLink, devcert.LeafValidity())
	if err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"event_type":"router.policy.published","revision":1,"published_at":"2026-10-27T10:00:00Z","router_config":{"dm_link":[{"id":"device-a","fingerprint":"` + fp + `"}],"gcs_controller":[],"connections":[]}}`)
	pub, err := policy.ParseMessage(raw)
	if err != nil {
		t.Fatal(err)
	}
	store := policy.NewStore("")
	if _, err := store.Apply(pub); err != nil {
		t.Fatal(err)
	}
	tokens := token.New(time.Minute, 10)
	tlsCfg, err := LoadServerTLS(
		filepath.Join(root, "ca", "ca.pem"),
		filepath.Join(root, "server", "server.pem"),
		filepath.Join(root, "server", "server.key"),
	)
	if err != nil {
		t.Fatal(err)
	}
	tokenAPI := NewTokenServer(":0", tlsCfg, store, tokens, slog.New(slog.DiscardHandler))
	ts := httptest.NewUnstartedServer(tokenAPI.Handler())
	ts.TLS = tlsCfg
	ts.StartTLS()
	t.Cleanup(ts.Close)

	caPEM, err := os.ReadFile(filepath.Join(root, "ca", "ca.pem"))
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		t.Fatal("ca pool")
	}
	client := tlsClient(t, pool, filepath.Join(root, "dm", "client.pem"), filepath.Join(root, "dm", "client.key"))

	internalRoutes := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/healthz"},
		{http.MethodGet, "/readyz"},
		{http.MethodGet, "/v1/streams"},
		{http.MethodPost, "/v1/auth"},
	}
	for _, rt := range internalRoutes {
		req, err := http.NewRequest(rt.method, ts.URL+rt.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatalf("%s %s: %v", rt.method, rt.path, err)
		}
		_, _ = io.Copy(io.Discard, res.Body)
		_ = res.Body.Close()
		if res.StatusCode != http.StatusNotFound {
			t.Fatalf("mTLS %s %s code=%d want 404", rt.method, rt.path, res.StatusCode)
		}
	}

	plain := New(Deps{
		Listen:     ":0",
		MTX:        mediamtx.NewClient("http://127.0.0.1:9", time.Second),
		APITimeout: time.Second,
		Log:        slog.New(slog.DiscardHandler),
		Policy:     store,
		Tokens:     tokens,
	})
	rr := httptest.NewRecorder()
	plain.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/v1/token", nil))
	if rr.Code != http.StatusNotFound {
		t.Fatalf("internal /v1/token code=%d want 404", rr.Code)
	}
}
