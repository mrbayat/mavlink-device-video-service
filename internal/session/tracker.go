// Package session remembers MediaMTX connection ids so policy changes can kick them.
package session

import (
	"errors"
	"sync"
	"time"

	"mavlink-device-video-service/internal/authz"
	"mavlink-device-video-service/internal/policy"
)

// MissingGrace keeps a just-authorized session that MediaMTX has not listed yet.
// Reconcile must not forget it before a policy re-check can kick it.
// Revocation kicks via Reevaluate do not wait for this window.
const MissingGrace = 15 * time.Second

var (
	ErrFull = errors.New("map_full")
	ErrNoID = errors.New("no_id")
)

// Session is one authorized MediaMTX connection.
type Session struct {
	ID          string
	EndpointID  string
	Role        string
	Action      string
	Path        string
	Protocol    string
	Fingerprint string
	TrackedAt   time.Time
}

// Tracker is a bounded map of session id to Session.
type Tracker struct {
	mu    sync.Mutex
	max   int
	items map[string]Session
}

// NewTracker builds an empty tracker. max bounds the map.
func NewTracker(max int) *Tracker {
	if max < 1 {
		max = 1
	}
	return &Tracker{max: max, items: make(map[string]Session)}
}

// Track inserts or replaces a session. A new id is rejected when the map is full.
func (t *Tracker) Track(rec Session) error {
	if t == nil || rec.ID == "" {
		return ErrNoID
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, exists := t.items[rec.ID]; !exists && len(t.items) >= t.max {
		return ErrFull
	}
	t.items[rec.ID] = rec
	return nil
}

// Len is the number of tracked sessions.
func (t *Tracker) Len() int {
	if t == nil {
		return 0
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.items)
}

// Has reports whether id is tracked.
func (t *Tracker) Has(id string) bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	_, ok := t.items[id]
	return ok
}

// Reevaluate kicks sessions that the current snapshot no longer allows.
// A kick error leaves the session tracked so a later pass can retry.
func (t *Tracker) Reevaluate(view *policy.View, kick func(protocol, id string) error) {
	if t == nil {
		return
	}
	t.mu.Lock()
	doomed := make([]Session, 0)
	for _, rec := range t.items {
		if !authz.SessionAllowed(rec.Fingerprint, rec.EndpointID, rec.Role, rec.Action, rec.Path, view) {
			doomed = append(doomed, rec)
		}
	}
	t.mu.Unlock()
	for _, rec := range doomed {
		if kick != nil {
			if err := kick(rec.Protocol, rec.ID); err != nil {
				continue
			}
		}
		t.forget(rec.ID)
	}
}

// Reconcile drops tracked ids missing from the live lists and kicks unknown ids.
// Kick errors are left for the next pass; unknown ids are not tracked.
func (t *Tracker) Reconcile(srtIDs, webIDs []string, kick func(protocol, id string) error) {
	if t == nil {
		return
	}
	srtSet := setOf(srtIDs)
	webSet := setOf(webIDs)
	now := time.Now()
	t.mu.Lock()
	for id, rec := range t.items {
		var present bool
		switch rec.Protocol {
		case authz.ProtoSRT:
			_, present = srtSet[id]
		case authz.ProtoWebRTC:
			_, present = webSet[id]
		}
		if present {
			continue
		}
		if !rec.TrackedAt.IsZero() && now.Sub(rec.TrackedAt) < MissingGrace {
			continue
		}
		delete(t.items, id)
	}
	known := make(map[string]struct{}, len(t.items))
	for id := range t.items {
		known[id] = struct{}{}
	}
	t.mu.Unlock()
	kickUnknown(authz.ProtoSRT, srtIDs, known, kick)
	kickUnknown(authz.ProtoWebRTC, webIDs, known, kick)
}

func (t *Tracker) forget(id string) {
	t.mu.Lock()
	delete(t.items, id)
	t.mu.Unlock()
}

func kickUnknown(protocol string, ids []string, known map[string]struct{}, kick func(protocol, id string) error) {
	if kick == nil {
		return
	}
	for _, id := range ids {
		if id == "" {
			continue
		}
		if _, ok := known[id]; ok {
			continue
		}
		_ = kick(protocol, id)
	}
}

func setOf(ids []string) map[string]struct{} {
	out := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id != "" {
			out[id] = struct{}{}
		}
	}
	return out
}
