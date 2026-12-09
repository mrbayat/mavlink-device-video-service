package policy

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

var (
	ErrRevisionConflict = errors.New("policy: revision hash conflict")
	ErrCorruptCache     = errors.New("policy: corrupt cache")
)

// Decision is the result of applying one snapshot.
type Decision int

const (
	DecisionApplied Decision = iota + 1
	DecisionUnchanged
	DecisionIgnoredOlder
)

// Source is where the current snapshot came from.
type Source string

const (
	SourceCache Source = "cache"
	SourceKafka Source = "kafka"
)

func (d Decision) String() string {
	switch d {
	case DecisionApplied:
		return "applied"
	case DecisionUnchanged:
		return "unchanged"
	case DecisionIgnoredOlder:
		return "ignored_older"
	default:
		return "unknown"
	}
}

type endpoint struct {
	ID          string
	Role        string
	Fingerprint string
}

// View is an immutable lookup table for one applied snapshot.
type View struct {
	Published Published
	byFP      map[string]endpoint
	grants    map[string]struct{}
}

// LookupByFingerprint returns the active endpoint for a certificate fingerprint.
func (v *View) LookupByFingerprint(fp string) (id, role string, ok bool) {
	if v == nil {
		return "", "", false
	}
	ep, ok := v.byFP[fp]
	if !ok {
		return "", "", false
	}
	return ep.ID, ep.Role, true
}

// HasGrant reports an active full-duplex connection from gcsID to dmLinkID.
func (v *View) HasGrant(gcsID, dmLinkID string) bool {
	if v == nil {
		return false
	}
	_, ok := v.grants[gcsID+"\x00"+dmLinkID]
	return ok
}

// Counts returns endpoint and grant sizes for readiness reporting.
func (v *View) Counts() (endpoints, grants int) {
	if v == nil {
		return 0, 0
	}
	return len(v.byFP), len(v.grants)
}

func newView(pub Published) *View {
	cfg := pub.Snapshot.RouterConfig
	byFP := make(map[string]endpoint, len(cfg.DMLink)+len(cfg.GCSController))
	for _, ep := range cfg.DMLink {
		byFP[ep.Fingerprint] = endpoint{ID: ep.ID, Role: RoleDMLink, Fingerprint: ep.Fingerprint}
	}
	for _, ep := range cfg.GCSController {
		byFP[ep.Fingerprint] = endpoint{ID: ep.ID, Role: RoleGCS, Fingerprint: ep.Fingerprint}
	}
	grants := make(map[string]struct{}, len(cfg.Connections))
	for _, c := range cfg.Connections {
		grants[c.GCS+"\x00"+c.DMLink] = struct{}{}
	}
	return &View{Published: pub, byFP: byFP, grants: grants}
}

// Status is a non-secret summary of the loaded policy for /readyz.
type Status struct {
	Revision      int64
	LoadedAt      time.Time
	Source        Source
	Endpoints     int
	Grants        int
	RejectedTotal uint64
	Loaded        bool
}

// Store keeps the newest applied snapshot and an on-disk copy of it.
type Store struct {
	mu        sync.Mutex
	cur       atomic.Pointer[View]
	cachePath string
	source    Source
	loadedAt  time.Time
	rejected  atomic.Uint64
}

// NewStore builds an empty store. cachePath may be empty (memory only).
func NewStore(cachePath string) *Store {
	return &Store{cachePath: cachePath}
}

// Current is the latest view, or nil when nothing has been applied.
func (s *Store) Current() *View {
	if s == nil {
		return nil
	}
	return s.cur.Load()
}

// Loaded reports whether a snapshot is available for authorization.
func (s *Store) Loaded() bool {
	return s.Current() != nil
}

// Status returns readiness fields without identities or fingerprints.
func (s *Store) Status() Status {
	if s == nil {
		return Status{}
	}
	out := Status{RejectedTotal: s.rejected.Load()}
	s.mu.Lock()
	out.Source = s.source
	out.LoadedAt = s.loadedAt
	s.mu.Unlock()
	if v := s.Current(); v != nil {
		out.Loaded = true
		out.Revision = v.Published.Revision
		out.Endpoints, out.Grants = v.Counts()
	}
	return out
}

// LoadCache installs a previously saved snapshot. A missing file is not an error.
// A file that does not parse is ErrCorruptCache and is not applied.
func (s *Store) LoadCache() (bool, error) {
	if s.cachePath == "" {
		return false, nil
	}
	raw, err := os.ReadFile(s.cachePath)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	pub, err := ParseMessage(raw)
	if err != nil {
		return false, ErrCorruptCache
	}
	s.mu.Lock()
	s.cur.Store(newView(pub))
	s.source = SourceCache
	s.loadedAt = time.Now().UTC()
	s.mu.Unlock()
	return true, nil
}

// Apply installs pub when its revision is newer. Older revisions are ignored.
// The cache file is replaced only after a successful apply, via temp file and rename.
func (s *Store) Apply(pub Published) (Decision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur := s.cur.Load(); cur != nil {
		have := cur.Published
		switch {
		case pub.Revision < have.Revision:
			return DecisionIgnoredOlder, nil
		case pub.Revision == have.Revision && pub.Hash == have.Hash:
			return DecisionUnchanged, nil
		case pub.Revision == have.Revision:
			return 0, ErrRevisionConflict
		}
	}
	if err := s.save(pub); err != nil {
		return 0, err
	}
	s.cur.Store(newView(pub))
	s.source = SourceKafka
	s.loadedAt = time.Now().UTC()
	return DecisionApplied, nil
}

// HandleKafka parses one consumer payload. Invalid and conflicting revisions are
// skipped so a poison message cannot stall a newer snapshot. Cache write errors
// are returned so the caller can retry.
func (s *Store) HandleKafka(raw []byte, log *slog.Logger, onApplied func(Published)) error {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	pub, err := ParseMessage(raw)
	if err != nil {
		n := s.rejected.Add(1)
		log.Error("policy message rejected", "err", ErrInvalidSnapshot.Error(), "policy_rejected_total", n)
		return nil
	}
	dec, err := s.Apply(pub)
	if errors.Is(err, ErrRevisionConflict) {
		n := s.rejected.Add(1)
		log.Error("policy revision conflict", "revision", pub.Revision, "policy_rejected_total", n)
		return nil
	}
	if err != nil {
		log.Error("policy apply failed", "err", err.Error(), "revision", pub.Revision)
		return err
	}
	if dec == DecisionApplied {
		log.Info("policy applied", "revision", pub.Revision)
		if onApplied != nil {
			onApplied(pub)
		}
		return nil
	}
	log.Debug("policy not applied", "decision", dec.String(), "revision", pub.Revision)
	return nil
}

func (s *Store) save(pub Published) error {
	if s.cachePath == "" {
		return nil
	}
	raw, err := pub.marshal()
	if err != nil {
		return err
	}
	return writeAtomic(s.cachePath, raw)
}

func writeAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("policy cache dir: %w", err)
	}
	f, err := os.CreateTemp(dir, ".policy-*.tmp")
	if err != nil {
		return fmt.Errorf("policy cache temp: %w", err)
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("policy cache write: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("policy cache sync: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("policy cache close: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("policy cache rename: %w", err)
	}
	ok = true
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}
