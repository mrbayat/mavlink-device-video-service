// Package policy parses router.policy.published snapshots.
// The schema and hash are copied from mavlink-device-router-service/internal/policy
// (that package is not importable). Keep ParseMessage and Hash compatible.
package policy

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"
	"time"
)

const (
	EventPublished = "router.policy.published"
	RoleDMLink     = "dm_link"
	RoleGCS        = "gcs"
	modeFullDuplex = "full-duplex"
	fingerprintLen = 64
)

var ErrInvalidSnapshot = errors.New("policy: invalid snapshot")

// Endpoint is one DM Link or GCS Controller.
type Endpoint struct {
	ID          string `json:"id"`
	Fingerprint string `json:"fingerprint"`
}

// Connection is one dm_link to gcs grant.
type Connection struct {
	DMLink string `json:"dm_link"`
	GCS    string `json:"gcs"`
	Mode   string `json:"mode"`
}

// RouterConfig is the router-facing policy body.
type RouterConfig struct {
	DMLink        []Endpoint   `json:"dm_link"`
	GCSController []Endpoint   `json:"gcs_controller"`
	Connections   []Connection `json:"connections"`
}

// Snapshot is the normalized, hashed document.
type Snapshot struct {
	RouterConfig RouterConfig `json:"router_config"`
}

// Published is one validated router.policy.published message.
type Published struct {
	Revision    int64
	PublishedAt time.Time
	Snapshot    Snapshot
	Hash        string
}

type wireMessage struct {
	EventType    string       `json:"event_type"`
	Revision     int64        `json:"revision"`
	PublishedAt  string       `json:"published_at"`
	RouterConfig RouterConfig `json:"router_config"`
}

// ParseMessage reads one published policy. Unknown fields are rejected.
func ParseMessage(raw []byte) (Published, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var msg wireMessage
	if err := dec.Decode(&msg); err != nil {
		return Published{}, ErrInvalidSnapshot
	}
	var extra json.RawMessage
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return Published{}, ErrInvalidSnapshot
	}
	if msg.EventType != EventPublished || msg.Revision < 1 {
		return Published{}, ErrInvalidSnapshot
	}
	publishedAt, err := time.Parse(time.RFC3339, msg.PublishedAt)
	if err != nil {
		return Published{}, ErrInvalidSnapshot
	}
	snap, err := normalize(msg.RouterConfig)
	if err != nil {
		return Published{}, err
	}
	return Published{
		Revision:    msg.Revision,
		PublishedAt: publishedAt.UTC(),
		Snapshot:    snap,
		Hash:        Hash(snap),
	}, nil
}

func (p Published) marshal() ([]byte, error) {
	msg := wireMessage{
		EventType:    EventPublished,
		Revision:     p.Revision,
		PublishedAt:  p.PublishedAt.UTC().Format(time.RFC3339),
		RouterConfig: p.Snapshot.RouterConfig,
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func normalize(cfg RouterConfig) (Snapshot, error) {
	if cfg.DMLink == nil {
		cfg.DMLink = []Endpoint{}
	}
	if cfg.GCSController == nil {
		cfg.GCSController = []Endpoint{}
	}
	if cfg.Connections == nil {
		cfg.Connections = []Connection{}
	}

	byID := make(map[string]string, len(cfg.DMLink)+len(cfg.GCSController))
	seenFP := make(map[string]struct{}, len(cfg.DMLink)+len(cfg.GCSController))

	outDM := make([]Endpoint, 0, len(cfg.DMLink))
	for _, ep := range cfg.DMLink {
		ep.ID = strings.TrimSpace(ep.ID)
		fp, err := normalizeFingerprint(ep.Fingerprint)
		if err != nil || ep.ID == "" {
			return Snapshot{}, ErrInvalidSnapshot
		}
		if _, dup := byID[ep.ID]; dup {
			return Snapshot{}, ErrInvalidSnapshot
		}
		if _, dup := seenFP[fp]; dup {
			return Snapshot{}, ErrInvalidSnapshot
		}
		ep.Fingerprint = fp
		byID[ep.ID] = RoleDMLink
		seenFP[fp] = struct{}{}
		outDM = append(outDM, ep)
	}
	sort.Slice(outDM, func(i, j int) bool { return outDM[i].ID < outDM[j].ID })

	outGCS := make([]Endpoint, 0, len(cfg.GCSController))
	for _, ep := range cfg.GCSController {
		ep.ID = strings.TrimSpace(ep.ID)
		fp, err := normalizeFingerprint(ep.Fingerprint)
		if err != nil || ep.ID == "" {
			return Snapshot{}, ErrInvalidSnapshot
		}
		if _, dup := byID[ep.ID]; dup {
			return Snapshot{}, ErrInvalidSnapshot
		}
		if _, dup := seenFP[fp]; dup {
			return Snapshot{}, ErrInvalidSnapshot
		}
		ep.Fingerprint = fp
		byID[ep.ID] = RoleGCS
		seenFP[fp] = struct{}{}
		outGCS = append(outGCS, ep)
	}
	sort.Slice(outGCS, func(i, j int) bool { return outGCS[i].ID < outGCS[j].ID })

	outConns := make([]Connection, 0, len(cfg.Connections))
	seenPair := make(map[string]struct{}, len(cfg.Connections))
	for _, c := range cfg.Connections {
		c.DMLink = strings.TrimSpace(c.DMLink)
		c.GCS = strings.TrimSpace(c.GCS)
		c.Mode = strings.TrimSpace(c.Mode)
		dmRole, okDM := byID[c.DMLink]
		gcsRole, okGCS := byID[c.GCS]
		key := c.DMLink + "\x00" + c.GCS
		if c.Mode != modeFullDuplex || !okDM || !okGCS || dmRole != RoleDMLink || gcsRole != RoleGCS {
			return Snapshot{}, ErrInvalidSnapshot
		}
		if _, dup := seenPair[key]; dup {
			return Snapshot{}, ErrInvalidSnapshot
		}
		seenPair[key] = struct{}{}
		outConns = append(outConns, c)
	}
	sort.Slice(outConns, func(i, j int) bool {
		if outConns[i].DMLink != outConns[j].DMLink {
			return outConns[i].DMLink < outConns[j].DMLink
		}
		return outConns[i].GCS < outConns[j].GCS
	})

	return Snapshot{RouterConfig: RouterConfig{
		DMLink:        outDM,
		GCSController: outGCS,
		Connections:   outConns,
	}}, nil
}

func normalizeFingerprint(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	raw, err := hex.DecodeString(s)
	if err != nil || len(s) != fingerprintLen || len(raw) != sha256.Size {
		return "", ErrInvalidSnapshot
	}
	return s, nil
}

// Hash is lowercase hex SHA-256 of compact JSON {"router_config":{...}}.
func Hash(snap Snapshot) string {
	cfg := snap.RouterConfig
	if cfg.DMLink == nil {
		cfg.DMLink = []Endpoint{}
	}
	if cfg.GCSController == nil {
		cfg.GCSController = []Endpoint{}
	}
	if cfg.Connections == nil {
		cfg.Connections = []Connection{}
	}
	snap.RouterConfig = cfg
	raw, err := json.Marshal(snap)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
