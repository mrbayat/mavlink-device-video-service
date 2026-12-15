package authz

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	"mavlink-device-video-service/internal/policy"
	"mavlink-device-video-service/internal/token"
)

const (
	fpDM = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	fpG1 = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	fpG2 = "cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc"
)

func viewWithGrant(t *testing.T, grant bool) *policy.View {
	t.Helper()
	conns := `[]`
	if grant {
		conns = `[{"dm_link":"device-a","gcs":"gcs-1","mode":"full-duplex"}]`
	}
	raw := []byte(`{"event_type":"router.policy.published","revision":1,"published_at":"2026-10-27T10:00:00Z","router_config":{"dm_link":[{"id":"device-a","fingerprint":"` + fpDM + `"}],"gcs_controller":[{"id":"gcs-1","fingerprint":"` + fpG1 + `"},{"id":"gcs-2","fingerprint":"` + fpG2 + `"}],"connections":` + conns + `}}`)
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

func TestDecideTokenTable(t *testing.T) {
	t.Parallel()
	granted := viewWithGrant(t, true)
	open := viewWithGrant(t, false)
	cases := []struct {
		name   string
		fp     string
		action string
		path   string
		view   *policy.View
		allow  bool
		reason error
	}{
		{"dm own publish", fpDM, ActionPublish, "dm/device-a/cam0", granted, true, nil},
		{"dm other path", fpDM, ActionPublish, "dm/device-b/cam0", granted, false, ErrOwner},
		{"dm read", fpDM, ActionRead, "dm/device-a/cam0", granted, false, ErrRole},
		{"gcs read grant", fpG1, ActionRead, "dm/device-a/cam0", granted, true, nil},
		{"gcs read no grant", fpG1, ActionRead, "dm/device-a/cam0", open, false, ErrGrant},
		{"gcs2 read", fpG2, ActionRead, "dm/device-a/cam1", granted, false, ErrGrant},
		{"gcs publish", fpG1, ActionPublish, "dm/device-a/cam0", granted, false, ErrRole},
		{"unknown fp", "dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd", ActionPublish, "dm/device-a/cam0", granted, false, ErrUnknown},
		{"bad path", fpDM, ActionPublish, "foo/bar", granted, false, ErrBadPath},
		{"bad action", fpDM, "playback", "dm/device-a/cam0", granted, false, ErrBadAction},
		{"no policy", fpDM, ActionPublish, "dm/device-a/cam0", nil, false, ErrNoPolicy},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			id, role, reason, allow := DecideToken(tc.fp, tc.action, tc.path, tc.view)
			if allow != tc.allow || !errors.Is(reason, tc.reason) {
				t.Fatalf("allow=%v reason=%v id=%s role=%s", allow, reason, id, role)
			}
			if allow && (id == "" || role == "") {
				t.Fatal("missing identity")
			}
		})
	}
}

func TestSessionAllowed(t *testing.T) {
	t.Parallel()
	v := viewWithGrant(t, true)
	if !SessionAllowed(fpDM, "device-a", "dm_link", ActionPublish, "dm/device-a/cam0", v) {
		t.Fatal("publisher")
	}
	if SessionAllowed(fpG1, "gcs-1", "gcs", ActionRead, "dm/device-a/cam0", viewWithGrant(t, false)) {
		t.Fatal("reader without grant")
	}
	if SessionAllowed(fpDM, "device-a", "dm_link", ActionPublish, "dm/device-a/cam0", nil) {
		t.Fatal("nil view")
	}
}

func TestDecideMediaMTXMatrix(t *testing.T) {
	t.Parallel()
	clock := time.Now().UTC()
	tokens := token.New(time.Minute, 10)
	tokens.SetClock(func() time.Time { return clock })
	pub, _, err := tokens.Issue("device-a", "dm_link", ActionPublish, "dm/device-a/cam0", fpDM)
	if err != nil {
		t.Fatal(err)
	}
	rd, _, err := tokens.Issue("gcs-1", "gcs", ActionRead, "dm/device-a/cam0", fpG1)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		req  MediaMTXRequest
		ok   bool
	}{
		{"srt publish token", MediaMTXRequest{Protocol: ProtoSRT, Action: ActionPublish, Path: "dm/device-a/cam0", Token: pub}, true},
		{"srt publish password", MediaMTXRequest{Protocol: ProtoSRT, Action: ActionPublish, Path: "dm/device-a/cam0", Password: pub}, true},
		{"token wins over password", MediaMTXRequest{Protocol: ProtoSRT, Action: ActionPublish, Path: "dm/device-a/cam0", Token: "nope", Password: pub}, false},
		{"srt read", MediaMTXRequest{Protocol: ProtoSRT, Action: ActionRead, Path: "dm/device-a/cam0", Token: rd}, false},
		{"srt publish read token", MediaMTXRequest{Protocol: ProtoSRT, Action: ActionPublish, Path: "dm/device-a/cam0", Password: rd}, false},
		{"srt wrong path", MediaMTXRequest{Protocol: ProtoSRT, Action: ActionPublish, Path: "dm/device-a/cam1", Password: pub}, false},
		{"webrtc read", MediaMTXRequest{Protocol: ProtoWebRTC, Action: ActionRead, Path: "dm/device-a/cam0", Token: rd}, true},
		{"webrtc read password fallback", MediaMTXRequest{Protocol: ProtoWebRTC, Action: ActionRead, Path: "dm/device-a/cam0", Password: rd}, true},
		{"webrtc publish", MediaMTXRequest{Protocol: ProtoWebRTC, Action: ActionPublish, Path: "dm/device-a/cam0", Token: pub}, false},
		{"webrtc publish token", MediaMTXRequest{Protocol: ProtoWebRTC, Action: ActionRead, Path: "dm/device-a/cam0", Token: pub}, false},
		{"rtsp", MediaMTXRequest{Protocol: "rtsp", Action: ActionPublish, Path: "dm/device-a/cam0", Token: pub}, false},
		{"playback", MediaMTXRequest{Protocol: ProtoSRT, Action: "playback", Path: "dm/device-a/cam0", Token: pub}, false},
		{"api", MediaMTXRequest{Protocol: "http", Action: "api", Path: "dm/device-a/cam0"}, false},
		{"empty", MediaMTXRequest{Protocol: ProtoSRT, Action: ActionPublish, Path: "dm/device-a/cam0"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := DecideMediaMTX(tc.req, tokens)
			if tc.ok && err != nil {
				t.Fatal(err)
			}
			if !tc.ok && err == nil {
				t.Fatal("expected deny")
			}
		})
	}
	clock = clock.Add(2 * time.Minute)
	if _, err := DecideMediaMTX(MediaMTXRequest{Protocol: ProtoSRT, Action: ActionPublish, Path: "dm/device-a/cam0", Password: pub}, tokens); err == nil {
		t.Fatal("expired token allowed")
	}
}

// The Router (mtls.Fingerprint) and Management use this exact form; the policy
// snapshot is matched against it.
func TestFingerprintIsLowercaseHexSHA256OfDER(t *testing.T) {
	t.Parallel()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Minute),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(cert.Raw)
	got := Fingerprint(cert)
	if got != hex.EncodeToString(sum[:]) || len(got) != 64 || got != strings.ToLower(got) || strings.Contains(got, ":") {
		t.Fatalf("fingerprint %q", got)
	}
}
