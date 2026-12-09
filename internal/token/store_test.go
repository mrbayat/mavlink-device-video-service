package token

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestIssueCheckExpiryAndSweep(t *testing.T) {
	t.Parallel()
	s := New(time.Minute, 10)
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	now := start
	s.SetClock(func() time.Time { return now })

	tok, exp, err := s.Issue("device-a", "dm_link", "publish", "dm/device-a/cam0", "abcdabcd")
	if err != nil {
		t.Fatal(err)
	}
	if len(tok) < 40 {
		t.Fatalf("token len=%d", len(tok))
	}
	if !exp.Equal(start.Add(time.Minute)) {
		t.Fatalf("exp=%s", exp)
	}
	rec, err := s.Check("publish", "dm/device-a/cam0", tok)
	if err != nil || rec.EndpointID != "device-a" || rec.Role != "dm_link" {
		t.Fatalf("rec=%+v err=%v", rec, err)
	}
	if _, err := s.Check("read", "dm/device-a/cam0", tok); !errors.Is(err, ErrMismatch) {
		t.Fatalf("mismatch err=%v", err)
	}
	if _, ok := s.Lookup(tok); !ok {
		t.Fatal("lookup")
	}

	now = start.Add(time.Minute)
	if _, err := s.Check("publish", "dm/device-a/cam0", tok); !errors.Is(err, ErrExpired) {
		t.Fatalf("expired err=%v", err)
	}
	if n := s.Sweep(); n != 1 || s.Len() != 0 {
		t.Fatalf("swept=%d len=%d", n, s.Len())
	}
	if _, ok := s.Lookup(tok); ok {
		t.Fatal("lookup after sweep")
	}
}

func TestBoundedAndSweepFreesSlot(t *testing.T) {
	t.Parallel()
	s := New(time.Second, 2)
	now := time.Now().UTC()
	s.SetClock(func() time.Time { return now })
	if _, _, err := s.Issue("a", "dm_link", "publish", "dm/a/cam0", "aa"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Issue("b", "dm_link", "publish", "dm/b/cam0", "bb"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Issue("c", "dm_link", "publish", "dm/c/cam0", "cc"); !errors.Is(err, ErrFull) {
		t.Fatalf("err=%v", err)
	}
	now = now.Add(2 * time.Second)
	if _, _, err := s.Issue("c", "dm_link", "publish", "dm/c/cam0", "cc"); err != nil {
		t.Fatal(err)
	}
	if s.Len() != 1 {
		t.Fatalf("len=%d", s.Len())
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	t.Parallel()
	s := New(time.Millisecond, 10)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		s.Run(ctx, 10*time.Millisecond)
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("sweeper did not stop")
	}
}
