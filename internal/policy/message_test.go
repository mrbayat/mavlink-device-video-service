package policy

import (
	"errors"
	"strconv"
	"strings"
	"testing"
)

const (
	fpA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	fpB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	// routerHash is SHA-256 of the normalized router_config JSON for the fixture below.
	// It matches mavlink-device-router-service/internal/policy.Hash for the same bytes.
	routerHash = "2e1c74d610387b7e7087c3c3dd0f2545b677f04794e1c85546f2ce7e69af16e5"
)

func validBody(rev int64, dmLink, gcs, connections string) []byte {
	return []byte(`{
  "event_type": "router.policy.published",
  "revision": ` + strconv.FormatInt(rev, 10) + `,
  "published_at": "2026-10-27T10:00:00Z",
  "router_config": {
    "dm_link": ` + dmLink + `,
    "gcs_controller": ` + gcs + `,
    "connections": ` + connections + `
  }
}`)
}

func TestParseMessage_RouterFixture(t *testing.T) {
	t.Parallel()
	raw := []byte(`{"event_type":"router.policy.published","revision":1,"published_at":"2026-10-27T10:00:00Z","router_config":{"dm_link":[{"id":"device-a","fingerprint":"` + fpA + `"}],"gcs_controller":[{"id":"gcs-a","fingerprint":"` + fpB + `"}],"connections":[{"dm_link":"device-a","gcs":"gcs-a","mode":"full-duplex"}]}}`)
	pub, err := ParseMessage(raw)
	if err != nil {
		t.Fatal(err)
	}
	if pub.Revision != 1 || pub.Hash != routerHash {
		t.Fatalf("rev=%d hash=%s", pub.Revision, pub.Hash)
	}
	if len(pub.Snapshot.RouterConfig.DMLink) != 1 || pub.Snapshot.RouterConfig.DMLink[0].ID != "device-a" {
		t.Fatalf("dm=%+v", pub.Snapshot.RouterConfig.DMLink)
	}
	if pub.Snapshot.RouterConfig.DMLink[0].Fingerprint != fpA {
		t.Fatal("fingerprint not normalized")
	}
	if len(pub.Snapshot.RouterConfig.Connections) != 1 || pub.Snapshot.RouterConfig.Connections[0].GCS != "gcs-a" {
		t.Fatalf("conns=%+v", pub.Snapshot.RouterConfig.Connections)
	}
	upper := strings.ReplaceAll(string(raw), fpA, strings.ToUpper(fpA))
	got, err := ParseMessage([]byte(upper))
	if err != nil {
		t.Fatal(err)
	}
	if got.Hash != pub.Hash || got.Snapshot.RouterConfig.DMLink[0].Fingerprint != fpA {
		t.Fatalf("upper hash %s fp %s", got.Hash, got.Snapshot.RouterConfig.DMLink[0].Fingerprint)
	}
}

func TestHash_OrderIndependent(t *testing.T) {
	t.Parallel()
	dmUnordered := `[{"id":"device-b","fingerprint":"dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"},{"id":"device-a","fingerprint":"` + fpA + `"}]`
	dmOrdered := `[{"id":"device-a","fingerprint":"` + fpA + `"},{"id":"device-b","fingerprint":"dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"}]`
	gcs := `[{"id":"gcs-a","fingerprint":"` + fpB + `"}]`
	connsUnordered := `[{"dm_link":"device-b","gcs":"gcs-a","mode":"full-duplex"},{"dm_link":"device-a","gcs":"gcs-a","mode":"full-duplex"}]`
	connsOrdered := `[{"dm_link":"device-a","gcs":"gcs-a","mode":"full-duplex"},{"dm_link":"device-b","gcs":"gcs-a","mode":"full-duplex"}]`
	a, err := ParseMessage(validBody(1, dmUnordered, gcs, connsUnordered))
	if err != nil {
		t.Fatal(err)
	}
	b, err := ParseMessage(validBody(1, dmOrdered, gcs, connsOrdered))
	if err != nil {
		t.Fatal(err)
	}
	if a.Hash == "" || a.Hash != b.Hash {
		t.Fatalf("hash %q vs %q", a.Hash, b.Hash)
	}
}

func TestParseMessage_RejectsInvalid(t *testing.T) {
	t.Parallel()
	okDM := `[{"id":"device-a","fingerprint":"` + fpA + `"}]`
	okGCS := `[{"id":"gcs-a","fingerprint":"` + fpB + `"}]`
	okConns := `[{"dm_link":"device-a","gcs":"gcs-a","mode":"full-duplex"}]`
	emptyCfg := `{"dm_link":[],"gcs_controller":[],"connections":[]}`
	cases := []string{
		`{`,
		`{"event_type":"identity.created","revision":1,"published_at":"2026-10-27T10:00:00Z","router_config":` + emptyCfg + `}`,
		`{"event_type":"router.policy.published","revision":0,"published_at":"2026-10-27T10:00:00Z","router_config":` + emptyCfg + `}`,
		`{"event_type":"router.policy.published","revision":1,"published_at":"not-a-time","router_config":` + emptyCfg + `}`,
		`{"event_type":"router.policy.published","revision":1,"published_at":"2026-10-27T10:00:00Z","router_config":` + emptyCfg + `,"extra":1}`,
		`{"event_type":"router.policy.published","revision":1,"published_at":"2026-10-27T10:00:00Z","router_config":{"dm_link":[{"id":"d","fingerprint":"zzzz"}],"gcs_controller":[],"connections":[]}}`,
		`{"event_type":"router.policy.published","revision":1,"published_at":"2026-10-27T10:00:00Z","router_config":{"dm_link":` + okDM + `,"gcs_controller":` + okGCS + `,"connections":[{"dm_link":"device-a","gcs":"gcs-a","mode":"half"}]}}`,
		`{"event_type":"router.policy.published","revision":1,"published_at":"2026-10-27T10:00:00Z","router_config":{"dm_link":` + okDM + `,"gcs_controller":` + okGCS + `,"connections":[{"dm_link":"gcs-a","gcs":"device-a","mode":"full-duplex"}]}}`,
		`{"event_type":"router.policy.published","revision":1,"published_at":"2026-10-27T10:00:00Z","router_config":{"dm_link":` + okDM + `,"gcs_controller":` + okGCS + `,"connections":[{"dm_link":"missing","gcs":"gcs-a","mode":"full-duplex"}]}}`,
		`{"event_type":"router.policy.published","revision":1,"published_at":"2026-10-27T10:00:00Z","identities":[],"grants":[]}`,
		`{"event_type":"router.policy.published","revision":1,"published_at":"2026-10-27T10:00:00Z","identities":[{"id":"device-a","role":"device","fingerprint":"` + fpA + `"}],"grants":[]}`,
	}
	for i, raw := range cases {
		if _, err := ParseMessage([]byte(raw)); !errors.Is(err, ErrInvalidSnapshot) {
			t.Fatalf("case %d err=%v", i, err)
		}
	}
	if _, err := ParseMessage(validBody(1, `[]`, `[]`, `[]`)); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseMessage(validBody(1, okDM, okGCS, okConns)); err != nil {
		t.Fatal(err)
	}
}
