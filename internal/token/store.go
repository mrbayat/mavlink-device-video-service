// Package token issues and checks opaque in-memory bearer tokens.
package token

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"sync"
	"time"
)

var (
	ErrFull     = errors.New("map_full")
	ErrNotFound = errors.New("invalid_token")
	ErrExpired  = errors.New("expired")
	ErrMismatch = errors.New("action_path")
)

// Record is the authorization bound to one token. The secret itself is the map key.
type Record struct {
	EndpointID  string
	Role        string
	Action      string
	Path        string
	Fingerprint string
	ExpiresAt   time.Time
}

// Store is a bounded token map. Tokens are not single-use.
type Store struct {
	mu    sync.RWMutex
	ttl   time.Duration
	max   int
	now   func() time.Time
	items map[string]Record
}

// New builds a store. ttl and max must be positive.
func New(ttl time.Duration, maxActive int) *Store {
	return &Store{
		ttl:   ttl,
		max:   maxActive,
		now:   time.Now,
		items: make(map[string]Record),
	}
}

// SetClock replaces the time source. Tests use this; production does not.
func (s *Store) SetClock(now func() time.Time) {
	s.mu.Lock()
	s.now = now
	s.mu.Unlock()
}

// Issue creates a new opaque token. Expired entries are removed first.
// When the live set is still at max, ErrFull is returned.
func (s *Store) Issue(endpointID, role, action, path, fp string) (string, time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked()
	if len(s.items) >= s.max {
		return "", time.Time{}, ErrFull
	}
	exp := s.now().Add(s.ttl).UTC()
	rec := Record{
		EndpointID:  endpointID,
		Role:        role,
		Action:      action,
		Path:        path,
		Fingerprint: fp,
		ExpiresAt:   exp,
	}
	for i := 0; i < 5; i++ {
		tok, err := newSecret()
		if err != nil {
			return "", time.Time{}, err
		}
		if _, exists := s.items[tok]; exists {
			continue
		}
		s.items[tok] = rec
		return tok, exp, nil
	}
	return "", time.Time{}, ErrFull
}

// Check accepts a token only when it is unexpired and bound to action and path.
func (s *Store) Check(action, path, secret string) (Record, error) {
	if s == nil || secret == "" {
		return Record{}, ErrNotFound
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.items[secret]
	if !ok {
		return Record{}, ErrNotFound
	}
	if !s.now().Before(rec.ExpiresAt) {
		return Record{}, ErrExpired
	}
	if rec.Action != action || rec.Path != path {
		return Record{}, ErrMismatch
	}
	return rec, nil
}

// Lookup returns a live record without checking action or path.
func (s *Store) Lookup(secret string) (Record, bool) {
	if s == nil || secret == "" {
		return Record{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.items[secret]
	if !ok || !s.now().Before(rec.ExpiresAt) {
		return Record{}, false
	}
	return rec, true
}

// Len is the number of stored entries, including ones not yet swept.
func (s *Store) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.items)
}

// Sweep removes expired tokens and returns how many were deleted.
func (s *Store) Sweep() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sweepLocked()
}

func (s *Store) sweepLocked() int {
	now := s.now()
	n := 0
	for k, rec := range s.items {
		if !now.Before(rec.ExpiresAt) {
			delete(s.items, k)
			n++
		}
	}
	return n
}

// Run sweeps until ctx is cancelled.
func (s *Store) Run(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = time.Second
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.Sweep()
		}
	}
}

func newSecret() (string, error) {
	var buf [32]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf[:]), nil
}
