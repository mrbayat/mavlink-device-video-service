package recording

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

const (
	testRule = "~^dm/[A-Za-z0-9_-]{1,64}/cam[0-9]{1,2}$"
	linkA    = "01a274f8-e9f3-7606-8807-64f60e1b66f7"
	linkB    = "bbbbbbbb-0000-0000-0000-000000000002"
)

// fakeMTX holds path configurations the way MediaMTX does.
type fakeMTX struct {
	recordPath string
	conf       map[string]bool
	sets       []Change
	listErr    error
	setErr     error
}

func newFakeMTX() *fakeMTX { return &fakeMTX{conf: map[string]bool{testRule: true}} }

func (f *fakeMTX) DefaultRecordPath(context.Context) (string, error) {
	if f.recordPath != "" {
		return f.recordPath, nil
	}
	return "/recordings/%path/%Y-%m-%d_%H-%M-%S-%f_%z", nil
}

func (f *fakeMTX) PathRecords(context.Context) (map[string]bool, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	out := make(map[string]bool, len(f.conf))
	for k, v := range f.conf {
		out[k] = v
	}
	return out, nil
}

func (f *fakeMTX) SetPathRecord(_ context.Context, name string, record bool) error {
	if f.setErr != nil {
		return f.setErr
	}
	f.conf[name] = record
	f.sets = append(f.sets, Change{name, record})
	return nil
}

// recorded says what MediaMTX would do with a stream: its own configuration
// if it has one, otherwise the rule.
func (f *fakeMTX) recorded(id string) bool {
	if r, ok := f.conf[linkPath(id)]; ok {
		return r
	}
	return f.conf[testRule]
}

func apply(t *testing.T, st State, f *fakeMTX) []Change {
	t.Helper()
	changes, err := Apply(context.Background(), st, "/recordings", f)
	if err != nil {
		t.Fatal(err)
	}
	return changes
}

func TestDefaultRecordsEverythingAndChangesNothing(t *testing.T) {
	f := newFakeMTX()
	if changes := apply(t, DefaultState(), f); len(changes) != 0 {
		t.Fatalf("changes %v", changes)
	}
	if !f.recorded(linkA) {
		t.Fatal("a link nobody decided about is not recorded")
	}
}

func TestMainSwitch(t *testing.T) {
	f := newFakeMTX()
	apply(t, State{Enabled: false}, f)
	if f.recorded(linkA) || f.recorded(linkB) {
		t.Fatalf("still recording with the main switch off: %v", f.conf)
	}
	apply(t, State{Enabled: true}, f)
	if !f.recorded(linkA) || !f.recorded(linkB) {
		t.Fatalf("not recording with the main switch on: %v", f.conf)
	}
}

func TestOneLinkOffOthersOn(t *testing.T) {
	f := newFakeMTX()
	st := DefaultState().SetLink(linkA, false)
	apply(t, st, f)
	if f.recorded(linkA) || !f.recorded(linkB) {
		t.Fatalf("A=%v B=%v", f.recorded(linkA), f.recorded(linkB))
	}
	// Applying again, as the service does every few seconds, changes nothing.
	if changes := apply(t, st, f); len(changes) != 0 {
		t.Fatalf("second apply changed %v", changes)
	}
	// And back on.
	apply(t, st.SetLink(linkA, true), f)
	if !f.recorded(linkA) {
		t.Fatal("A not recorded after switching it on again")
	}
}

// A link that once had its own setting no longer falls under the rule in
// MediaMTX. The main switch must still reach it, in both directions.
func TestMainSwitchReachesLinksWithTheirOwnSetting(t *testing.T) {
	f := newFakeMTX()
	st := DefaultState().SetLink(linkA, false)
	apply(t, st, f)
	st = st.SetLink(linkA, true) // on again: its own configuration stays in MediaMTX
	apply(t, st, f)

	st.Enabled = false
	apply(t, st, f)
	if f.recorded(linkA) || f.recorded(linkB) {
		t.Fatalf("main switch off, but A=%v B=%v", f.recorded(linkA), f.recorded(linkB))
	}
	st.Enabled = true
	apply(t, st, f)
	if !f.recorded(linkA) || !f.recorded(linkB) {
		t.Fatalf("main switch on, but A=%v B=%v", f.recorded(linkA), f.recorded(linkB))
	}
}

// The main switch off wins; switching it on again brings back each link's own setting.
func TestLinkSettingSurvivesTheMainSwitch(t *testing.T) {
	f := newFakeMTX()
	st := State{Enabled: false}.SetLink(linkA, false)
	apply(t, st, f)
	st.Enabled = true
	apply(t, st, f)
	if f.recorded(linkA) || !f.recorded(linkB) {
		t.Fatalf("A=%v B=%v", f.recorded(linkA), f.recorded(linkB))
	}
}

// MediaMTX forgets API changes when it restarts; the next apply puts them back.
func TestApplyRestoresAfterMediaMTXRestart(t *testing.T) {
	f := newFakeMTX()
	st := DefaultState().SetLink(linkA, false)
	apply(t, st, f)
	f.conf = map[string]bool{testRule: true} // restarted: only its file is left
	changes := apply(t, st, f)
	if f.recorded(linkA) || len(changes) != 1 {
		t.Fatalf("A=%v changes=%v", f.recorded(linkA), changes)
	}
}

func TestApplyErrors(t *testing.T) {
	f := newFakeMTX()
	f.listErr = errors.New("connection refused")
	if _, err := Apply(context.Background(), DefaultState(), "/recordings", f); err == nil {
		t.Fatal("list error swallowed")
	}
	f = newFakeMTX()
	f.setErr = errors.New("boom")
	if _, err := Apply(context.Background(), State{Enabled: false}, "/recordings", f); err == nil {
		t.Fatal("set error swallowed")
	}
	// A MediaMTX whose configuration has no rule for our streams: say so.
	f = &fakeMTX{conf: map[string]bool{"all_others": false}}
	if _, err := Apply(context.Background(), DefaultState(), "/recordings", f); err == nil {
		t.Fatal("missing rule not reported")
	}
	// A MediaMTX still running a configuration without the recording
	// defaults: a stream switched on by itself would record to nowhere.
	f = newFakeMTX()
	f.recordPath = "./recordings/%path/%Y-%m-%d_%H-%M-%S-%f"
	if _, err := Apply(context.Background(), State{Enabled: false}, "/recordings", f); err == nil || len(f.sets) != 0 {
		t.Fatalf("old MediaMTX configuration: err=%v sets=%v", err, f.sets)
	}
}

func TestStateFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "recording-state.json")
	st, err := LoadState(path)
	if err != nil || !reflect.DeepEqual(st, DefaultState()) {
		t.Fatalf("missing file: %+v %v", st, err)
	}
	want := State{Enabled: false}.SetLink(linkB, false).SetLink(linkA, false).SetLink(linkB, false)
	if !reflect.DeepEqual(want.Off, []string{linkA, linkB}) {
		t.Fatalf("off list %v", want.Off)
	}
	if err := SaveState(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := LoadState(path)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	if info, _ := os.Stat(path); info.Mode().Perm() != 0o644 {
		t.Fatalf("mode %v", info.Mode().Perm())
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".recording-state-*")); len(left) != 0 {
		t.Fatalf("temp files left: %v", left)
	}
	for _, bad := range []string{"{not json", `{"enabled":true,"off":["../etc"]}`} {
		if err := os.WriteFile(path, []byte(bad), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadState(path); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
}

func TestValidLinkID(t *testing.T) {
	for id, want := range map[string]bool{linkA: true, "a_b-C9": true, "": false, "a/b": false, "a b": false, "..": false} {
		if ValidLinkID(id) != want {
			t.Fatalf("ValidLinkID(%q) != %v", id, want)
		}
	}
}
