package session

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"mavlink-device-video-service/internal/mediamtx"
	"mavlink-device-video-service/internal/policy"
)

const (
	fpDM = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	fpG1 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

var errKick = errors.New("kick")

func mustView(t *testing.T, grant bool) *policy.View {
	t.Helper()
	return mustViewRaw(t, grant, true)
}

func mustViewRaw(t *testing.T, grant, withDM bool) *policy.View {
	t.Helper()
	dm := `[{"id":"device-a","fingerprint":"` + fpDM + `"}]`
	if !withDM {
		dm = `[]`
	}
	conns := `[]`
	if grant {
		conns = `[{"dm_link":"device-a","gcs":"gcs-1","mode":"full-duplex"}]`
	}
	raw := []byte(`{"event_type":"router.policy.published","revision":1,"published_at":"2026-10-27T10:00:00Z","router_config":{"dm_link":` + dm + `,"gcs_controller":[{"id":"gcs-1","fingerprint":"` + fpG1 + `"}],"connections":` + conns + `}}`)
	pub, err := policy.ParseMessage(raw)
	if err != nil {
		t.Fatal(err)
	}
	st := policy.NewStore("")
	if _, err := st.Apply(pub); err != nil {
		t.Fatal(err)
	}
	return st.Current()
}

func TestRevokeAgainstFakeControlAPI(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	kicks := []string{}
	fail := map[string]int{"reader-retry": 1}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/v3/srtconns/list"):
			_, _ = w.Write([]byte(`{"pageCount":1,"items":[{"id":"stranger","state":"publish","path":"dm/device-a/cam0"}]}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/v3/webrtcsessions/list"):
			_, _ = w.Write([]byte(`{"pageCount":1,"items":[{"id":"reader","state":"read","path":"dm/device-a/cam0"}]}`))
		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/kick/"):
			id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
			mu.Lock()
			if fail[id] > 0 {
				fail[id]--
				mu.Unlock()
				http.Error(w, "nope", http.StatusInternalServerError)
				return
			}
			kicks = append(kicks, r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	client := mediamtx.NewClient(srv.URL, 0)

	tr := NewTracker(10)
	_ = tr.Track(publisher())
	_ = tr.Track(reader("reader"))
	kick := func(protocol, id string) error {
		ctx := context.Background()
		if protocol == "srt" {
			return client.KickSRT(ctx, id)
		}
		return client.KickWebRTC(ctx, id)
	}
	tr.Reevaluate(mustView(t, false), kick)
	if tr.Has("reader") || !tr.Has("pub") {
		t.Fatalf("after grant removal pub=%v reader=%v", tr.Has("pub"), tr.Has("reader"))
	}
	if !hasKick(&mu, kicks, "/v3/webrtcsessions/kick/reader") {
		t.Fatalf("kicks=%v", kicks)
	}
	if hasKick(&mu, kicks, "/v3/srtconns/kick/pub") {
		t.Fatal("publisher was kicked")
	}

	_ = tr.Track(reader("reader"))
	tr.Reevaluate(mustViewRaw(t, false, false), kick)
	if tr.Has("pub") || tr.Has("reader") {
		t.Fatal("removing the dm link should kick both")
	}

	_ = tr.Track(reader("reader-retry"))
	tr.Reevaluate(mustView(t, false), kick)
	if !tr.Has("reader-retry") {
		t.Fatal("failed kick dropped the session")
	}
	tr.Reevaluate(mustView(t, false), kick)
	if tr.Has("reader-retry") {
		t.Fatal("kick was not retried")
	}

	srt, err := client.ListSRTConns(context.Background())
	if err != nil || len(srt) != 1 {
		t.Fatalf("srt=%v err=%v", srt, err)
	}
	web, err := client.ListWebRTCSessions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	ids := func(items []mediamtx.Conn) []string {
		out := make([]string, len(items))
		for i, it := range items {
			out[i] = it.ID
		}
		return out
	}
	before := len(kicks)
	tr.Reconcile(ids(srt), ids(web), kick)
	if tr.Has("gone-not-listed") {
		t.Fatal("unexpected")
	}
	if !hasKick(&mu, kicks[before:], "/v3/srtconns/kick/stranger") {
		t.Fatalf("unknown not kicked: %v", kicks[before:])
	}
}

func publisher() Session {
	return Session{
		ID: "pub", EndpointID: "device-a", Role: policy.RoleDMLink, Action: "publish",
		Path: "dm/device-a/cam0", Protocol: "srt", Fingerprint: fpDM,
	}
}

func reader(id string) Session {
	return Session{
		ID: id, EndpointID: "gcs-1", Role: policy.RoleGCS, Action: "read",
		Path: "dm/device-a/cam0", Protocol: "webrtc", Fingerprint: fpG1,
	}
}

func hasKick(mu *sync.Mutex, kicks []string, suffix string) bool {
	mu.Lock()
	defer mu.Unlock()
	for _, k := range kicks {
		if strings.Contains(k, suffix) {
			return true
		}
	}
	return false
}
