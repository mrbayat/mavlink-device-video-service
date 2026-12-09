package policy

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"mavlink-device-video-service/internal/kafka"
)

func TestApply_RevisionOrder(t *testing.T) {
	t.Parallel()
	st := NewStore("")
	first, err := ParseMessage(validBody(2, `[]`, `[]`, `[]`))
	if err != nil {
		t.Fatal(err)
	}
	dec, err := st.Apply(first)
	if err != nil || dec != DecisionApplied || !st.Loaded() {
		t.Fatalf("dec=%s err=%v", dec, err)
	}
	dec, err = st.Apply(first)
	if err != nil || dec != DecisionUnchanged {
		t.Fatalf("same dec=%s err=%v", dec, err)
	}
	older, err := ParseMessage(validBody(1, `[]`, `[]`, `[]`))
	if err != nil {
		t.Fatal(err)
	}
	dec, err = st.Apply(older)
	if err != nil || dec != DecisionIgnoredOlder {
		t.Fatalf("older dec=%s err=%v", dec, err)
	}
	if st.Current().Published.Revision != 2 {
		t.Fatalf("rev=%d", st.Current().Published.Revision)
	}
	conflict, err := ParseMessage(validBody(2, `[{"id":"device-a","fingerprint":"`+fpA+`"}]`, `[]`, `[]`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Apply(conflict); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("conflict err=%v", err)
	}
	if st.Current().Published.Hash != first.Hash {
		t.Fatal("conflict replaced the snapshot")
	}
	newer, err := ParseMessage(validBody(3, `[]`, `[]`, `[]`))
	if err != nil {
		t.Fatal(err)
	}
	dec, err = st.Apply(newer)
	if err != nil || dec != DecisionApplied || st.Current().Published.Revision != 3 {
		t.Fatalf("newer dec=%s err=%v", dec, err)
	}
	id, role, ok := st.Current().LookupByFingerprint(fpA)
	if ok || id != "" || role != "" {
		t.Fatal("fp from conflict must not be visible")
	}
}

func TestCacheRoundTripAndCorrupt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "policy.json")
	st := NewStore(path)
	pub, err := ParseMessage(validBody(4, `[{"id":"device-a","fingerprint":"`+fpA+`"}]`, `[]`, `[]`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Apply(pub); err != nil {
		t.Fatal(err)
	}
	again := NewStore(path)
	ok, err := again.LoadCache()
	if err != nil || !ok {
		t.Fatalf("load ok=%v err=%v", ok, err)
	}
	if again.Current().Published.Revision != 4 || again.Current().Published.Hash != pub.Hash {
		t.Fatalf("cache rev=%d", again.Current().Published.Revision)
	}
	id, role, found := again.Current().LookupByFingerprint(fpA)
	if !found || id != "device-a" || role != RoleDMLink {
		t.Fatalf("lookup id=%s role=%s ok=%v", id, role, found)
	}

	bad := NewStore(filepath.Join(dir, "corrupt.json"))
	if err := os.WriteFile(bad.cachePath, []byte("{not-json"), 0o600); err != nil {
		t.Fatal(err)
	}
	ok, err = bad.LoadCache()
	if !errors.Is(err, ErrCorruptCache) || ok || bad.Loaded() {
		t.Fatalf("corrupt ok=%v err=%v loaded=%v", ok, err, bad.Loaded())
	}

	missing := NewStore(filepath.Join(dir, "missing.json"))
	ok, err = missing.LoadCache()
	if err != nil || ok || missing.Loaded() {
		t.Fatalf("missing ok=%v err=%v", ok, err)
	}
}

func TestHandleKafka_SkipsOlderAndInvalid(t *testing.T) {
	t.Parallel()
	st := NewStore("")
	var applied int
	log := slog.New(slog.DiscardHandler)
	h := func(_ context.Context, v []byte) error {
		return st.HandleKafka(v, log, func(Published) { applied++ })
	}
	newer := validBody(5, `[]`, `[]`, `[]`)
	older := validBody(4, `[]`, `[]`, `[]`)
	invalid := []byte(`{"event_type":"nope"}`)
	if err := kafka.Deliver(context.Background(), h, newer, older, invalid); err != nil {
		t.Fatal(err)
	}
	if applied != 1 || st.Current().Published.Revision != 5 {
		t.Fatalf("applied=%d rev=%d", applied, st.Current().Published.Revision)
	}
	if st.Status().RejectedTotal != 1 {
		t.Fatalf("rejected=%d", st.Status().RejectedTotal)
	}
	conflict := validBody(5, `[{"id":"device-a","fingerprint":"`+fpA+`"}]`, `[]`, `[]`)
	if err := kafka.Deliver(context.Background(), h, conflict); err != nil {
		t.Fatal(err)
	}
	st2 := st.Status()
	if st2.RejectedTotal != 2 || st2.Revision != 5 || st2.Source != SourceKafka {
		t.Fatalf("after conflict %+v", st2)
	}
	boom := func(context.Context, []byte) error { return errors.New("down") }
	if err := kafka.Deliver(context.Background(), boom, []byte("a"), []byte("b")); err == nil {
		t.Fatal("expected handler error to stop delivery")
	}
}

func TestApply_SaveFailureDoesNotPublish(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	blocker := filepath.Join(dir, "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	st := NewStore(filepath.Join(blocker, "policy.json"))
	pub, err := ParseMessage(validBody(1, `[]`, `[]`, `[]`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.Apply(pub); err == nil || st.Loaded() {
		t.Fatalf("err=%v loaded=%v", err, st.Loaded())
	}
}
