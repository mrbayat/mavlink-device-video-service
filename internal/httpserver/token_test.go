package httpserver

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"mavlink-device-video-service/internal/devcert"

	"mavlink-device-video-service/internal/policy"
	"mavlink-device-video-service/internal/token"
)

func TestTokenMTLS(t *testing.T) {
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
	otherFP, err := ca.IssueClient(filepath.Join(root, "other"), "device-b", devcert.RoleDMLink, devcert.LeafValidity())
	if err != nil {
		t.Fatal(err)
	}
	otherCA, err := devcert.InitCA(filepath.Join(root, "ca2"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := otherCA.IssueClient(filepath.Join(root, "foreign"), "device-a", devcert.RoleDMLink, devcert.LeafValidity()); err != nil {
		t.Fatal(err)
	}

	raw := []byte(`{"event_type":"router.policy.published","revision":1,"published_at":"2026-10-27T10:00:00Z","router_config":{"dm_link":[{"id":"device-a","fingerprint":"` + fp + `"}],"gcs_controller":[],"connections":[]}}`)
	pub, err := policy.ParseMessage(raw)
	if err != nil {
		t.Fatal(err)
	}
	store := policy.NewStore("")
	tokens := token.New(time.Minute, 10)
	tlsCfg, err := LoadServerTLS(
		filepath.Join(root, "ca", "ca.pem"),
		filepath.Join(root, "server", "server.pem"),
		filepath.Join(root, "server", "server.key"),
	)
	if err != nil {
		t.Fatal(err)
	}
	api := NewTokenServer(":0", tlsCfg, store, tokens, slog.New(slog.DiscardHandler))
	ts := httptest.NewUnstartedServer(api.Handler())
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
	dmClient := tlsClient(t, pool, filepath.Join(root, "dm", "client.pem"), filepath.Join(root, "dm", "client.key"))
	noCert := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		MinVersion: tls.VersionTLS13,
		RootCAs:    pool,
		ServerName: "video-control",
	}}}
	if _, err := noCert.Post(ts.URL+"/v1/token", "application/json", bytes.NewReader([]byte(`{"action":"publish","path":"dm/device-a/cam0"}`))); err == nil {
		t.Fatal("missing client cert was accepted")
	}
	foreign := tlsClient(t, pool, filepath.Join(root, "foreign", "client.pem"), filepath.Join(root, "foreign", "client.key"))
	if _, err := foreign.Post(ts.URL+"/v1/token", "application/json", bytes.NewReader([]byte(`{"action":"publish","path":"dm/device-a/cam0"}`))); err == nil {
		t.Fatal("foreign CA was accepted")
	}

	res := postToken(t, dmClient, ts.URL, `{"action":"publish","path":"dm/device-a/cam0"}`)
	if res.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("policy missing code=%d body=%s", res.StatusCode, res.Body)
	}

	if _, err := store.Apply(pub); err != nil {
		t.Fatal(err)
	}
	res = postToken(t, dmClient, ts.URL, `{"action":"publish","path":"dm/device-a/cam0"}`)
	if res.StatusCode != http.StatusOK || res.Token == "" || res.ExpiresAt == "" {
		t.Fatalf("allow code=%d body=%+v", res.StatusCode, res)
	}
	if _, err := time.Parse(time.RFC3339, res.ExpiresAt); err != nil {
		t.Fatal(err)
	}
	res = postToken(t, dmClient, ts.URL, `{"action":"publish","path":"dm/device-b/cam0"}`)
	if res.StatusCode != http.StatusForbidden || res.Body != `{"error":"denied"}` && !bytes.Contains([]byte(res.Raw), []byte(`"error":"denied"`)) {
		t.Fatalf("other path code=%d raw=%s", res.StatusCode, res.Raw)
	}
	if bytes.Contains([]byte(res.Raw), []byte("path_owner")) {
		t.Fatal("denial reason leaked")
	}
	res = postToken(t, dmClient, ts.URL, `{"action":"nope","path":"dm/device-a/cam0"}`)
	if res.StatusCode != http.StatusBadRequest {
		t.Fatalf("malformed code=%d", res.StatusCode)
	}

	other := tlsClient(t, pool, filepath.Join(root, "other", "client.pem"), filepath.Join(root, "other", "client.key"))
	res = postToken(t, other, ts.URL, `{"action":"publish","path":"dm/device-b/cam0"}`)
	if res.StatusCode != http.StatusForbidden {
		t.Fatalf("unknown fp code=%d raw=%s fp=%s", res.StatusCode, res.Raw, otherFP)
	}

	old := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		MinVersion:   tls.VersionTLS12,
		MaxVersion:   tls.VersionTLS12,
		Certificates: dmClient.Transport.(*http.Transport).TLSClientConfig.Certificates,
		RootCAs:      pool,
		ServerName:   "video-control",
	}}}
	if _, err := old.Post(ts.URL+"/v1/token", "application/json", bytes.NewReader([]byte(`{}`))); err == nil {
		t.Fatal("tls 1.2 was accepted")
	}
}

type tokenResult struct {
	StatusCode int
	Token      string
	ExpiresAt  string
	Raw        string
	Body       string
}

func postToken(t *testing.T, c *http.Client, base, payload string) tokenResult {
	t.Helper()
	res, err := c.Post(base+"/v1/token", "application/json", bytes.NewReader([]byte(payload)))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	out := tokenResult{StatusCode: res.StatusCode, Raw: string(raw), Body: string(bytes.TrimSpace(raw))}
	var parsed struct {
		Token     string `json:"token"`
		ExpiresAt string `json:"expires_at"`
	}
	_ = json.Unmarshal(raw, &parsed)
	out.Token = parsed.Token
	out.ExpiresAt = parsed.ExpiresAt
	return out
}

func tlsClient(t *testing.T, pool *x509.CertPool, certPath, keyPath string) *http.Client {
	t.Helper()
	cert, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		t.Fatal(err)
	}
	return &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		RootCAs:      pool,
		ServerName:   "video-control",
	}}}
}
