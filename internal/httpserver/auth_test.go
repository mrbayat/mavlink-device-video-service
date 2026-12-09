package httpserver

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"mavlink-device-video-service/internal/mediamtx"
	"mavlink-device-video-service/internal/policy"
	"mavlink-device-video-service/internal/session"
	"mavlink-device-video-service/internal/token"
)

const (
	authFPDM = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	authFPG1 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func authPolicy(t *testing.T, grant bool, withDM bool) *policy.Store {
	t.Helper()
	dm := `[{"id":"device-a","fingerprint":"` + authFPDM + `"}]`
	if !withDM {
		dm = `[]`
	}
	conns := `[]`
	if grant {
		conns = `[{"dm_link":"device-a","gcs":"gcs-1","mode":"full-duplex"}]`
	}
	raw := []byte(`{"event_type":"router.policy.published","revision":1,"published_at":"2026-10-27T10:00:00Z","router_config":{"dm_link":` + dm + `,"gcs_controller":[{"id":"gcs-1","fingerprint":"` + authFPG1 + `"}],"connections":` + conns + `}}`)
	pub, err := policy.ParseMessage(raw)
	if err != nil {
		t.Fatal(err)
	}
	st := policy.NewStore("")
	if _, err := st.Apply(pub); err != nil {
		t.Fatal(err)
	}
	return st
}

func TestAuthHookAllowsAndDoesNotLogToken(t *testing.T) {
	tokens := token.New(time.Minute, 10)
	tok, _, err := tokens.Issue("device-a", "dm_link", "publish", "dm/device-a/cam0", authFPDM)
	if err != nil {
		t.Fatal(err)
	}
	sessions := session.NewTracker(10)
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	srv := New(Deps{
		Listen:     ":0",
		MTX:        mediamtx.NewClient("http://127.0.0.1:9", time.Second),
		APITimeout: time.Second,
		Log:        log,
		Policy:     authPolicy(t, true, true),
		Tokens:     tokens,
		Sessions:   sessions,
	})
	body := `{"user":"token","password":"` + tok + `","token":"","ip":"10.0.0.1","action":"publish","path":"dm/device-a/cam0","protocol":"srt","id":"sess-1","query":"","userAgent":"smoke"}`
	rr := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/v1/auth", strings.NewReader(body)))
	if rr.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", rr.Code, rr.Body.String())
	}
	if !sessions.Has("sess-1") {
		t.Fatal("session not tracked")
	}
	logged := buf.String()
	if strings.Contains(logged, tok) {
		t.Fatal("token was logged")
	}
	if strings.Contains(logged, authFPDM) {
		t.Fatal("full fingerprint was logged")
	}
	if !strings.Contains(logged, authFPDM[:8]) {
		t.Fatal("fingerprint prefix missing")
	}

	deny := `{"user":"x","password":"","token":"` + tok + `","ip":"","action":"publish","path":"dm/device-a/cam0","protocol":"webrtc","id":"nope","query":"","userAgent":""}`
	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/v1/auth", strings.NewReader(deny)))
	if rr.Code != http.StatusUnauthorized || sessions.Has("nope") {
		t.Fatalf("webrtc publish code=%d", rr.Code)
	}

	extra := `{"user":"x","password":"` + tok + `","token":"","ip":"","action":"publish","path":"dm/device-a/cam0","protocol":"srt","id":"sess-2","query":"","userAgent":"","extra":1}`
	rr = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/v1/auth", strings.NewReader(extra)))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("unknown field code=%d", rr.Code)
	}
}

func TestAuthHookReevaluatesCurrentPolicy(t *testing.T) {
	tokens := token.New(time.Minute, 10)
	pubTok, _, err := tokens.Issue("device-a", "dm_link", "publish", "dm/device-a/cam0", authFPDM)
	if err != nil {
		t.Fatal(err)
	}
	readTok, _, err := tokens.Issue("gcs-1", "gcs", "read", "dm/device-a/cam0", authFPG1)
	if err != nil {
		t.Fatal(err)
	}
	store := authPolicy(t, true, true)
	sessions := session.NewTracker(10)
	srv := New(Deps{
		Listen:     ":0",
		MTX:        mediamtx.NewClient("http://127.0.0.1:9", time.Second),
		APITimeout: time.Second,
		Log:        slog.New(slog.DiscardHandler),
		Policy:     store,
		Tokens:     tokens,
		Sessions:   sessions,
	})
	post := func(body string) int {
		rr := httptest.NewRecorder()
		srv.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/v1/auth", strings.NewReader(body)))
		return rr.Code
	}
	okBody := `{"user":"token","password":"","token":"` + readTok + `","ip":"","action":"read","path":"dm/device-a/cam0","protocol":"webrtc","id":"reader-1","query":"","userAgent":""}`
	if code := post(okBody); code != http.StatusOK {
		t.Fatalf("unchanged policy code=%d", code)
	}

	revoked, err := policy.ParseMessage([]byte(`{"event_type":"router.policy.published","revision":2,"published_at":"2026-10-27T10:00:01Z","router_config":{"dm_link":[{"id":"device-a","fingerprint":"` + authFPDM + `"}],"gcs_controller":[{"id":"gcs-1","fingerprint":"` + authFPG1 + `"}],"connections":[]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Apply(revoked); err != nil {
		t.Fatal(err)
	}
	if code := post(`{"user":"token","password":"","token":"` + readTok + `","ip":"","action":"read","path":"dm/device-a/cam0","protocol":"webrtc","id":"reader-2","query":"","userAgent":""}`); code != http.StatusUnauthorized {
		t.Fatalf("grant removed code=%d", code)
	}
	if sessions.Has("reader-2") {
		t.Fatal("revoked connect was tracked")
	}

	noDM, err := policy.ParseMessage([]byte(`{"event_type":"router.policy.published","revision":3,"published_at":"2026-10-27T10:00:02Z","router_config":{"dm_link":[],"gcs_controller":[{"id":"gcs-1","fingerprint":"` + authFPG1 + `"}],"connections":[]}}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Apply(noDM); err != nil {
		t.Fatal(err)
	}
	if code := post(`{"user":"token","password":"` + pubTok + `","token":"","ip":"","action":"publish","path":"dm/device-a/cam0","protocol":"srt","id":"pub-2","query":"","userAgent":""}`); code != http.StatusUnauthorized {
		t.Fatalf("dm_link removed code=%d", code)
	}

	empty := policy.NewStore("")
	srvNoPolicy := New(Deps{
		Listen:     ":0",
		MTX:        mediamtx.NewClient("http://127.0.0.1:9", time.Second),
		APITimeout: time.Second,
		Log:        slog.New(slog.DiscardHandler),
		Policy:     empty,
		Tokens:     tokens,
		Sessions:   session.NewTracker(10),
	})
	rr := httptest.NewRecorder()
	srvNoPolicy.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodPost, "/v1/auth", strings.NewReader(`{"user":"token","password":"`+pubTok+`","token":"","ip":"","action":"publish","path":"dm/device-a/cam0","protocol":"srt","id":"pub-3","query":"","userAgent":""}`)))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("no policy code=%d", rr.Code)
	}
}
