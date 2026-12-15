package recording

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Switching recording on and off.
//
// What is recorded is decided by MediaMTX, per path configuration: the one
// rule for all streams ("~^dm/…") and, for a stream that is treated
// differently, a configuration with that stream's own name. MediaMTX takes a
// changed "record" without interrupting the stream, but it forgets everything
// set through its API when it restarts. So the wanted state lives in a small
// file, and Apply makes MediaMTX match it: at once when the operator changes
// it, and again every few seconds from the running service.

// State is what the operator wants.
type State struct {
	// Enabled is the switch for everything. Off, nothing is recorded.
	Enabled bool `json:"enabled"`
	// Off lists DM Link ids that are not recorded while Enabled is on.
	Off []string `json:"off"`
}

// DefaultState records everything: a link nobody has decided about is recorded.
func DefaultState() State { return State{Enabled: true} }

var linkIDRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ValidLinkID reports whether id can be a DM Link id in a stream path.
func ValidLinkID(id string) bool { return linkIDRE.MatchString(id) }

// Records reports whether the streams of this DM Link are recorded.
func (s State) Records(id string) bool { return s.Enabled && !slices.Contains(s.Off, id) }

// SetLink switches recording for one DM Link, leaving the main switch alone.
func (s State) SetLink(id string, record bool) State {
	off := slices.DeleteFunc(slices.Clone(s.Off), func(x string) bool { return x == id })
	if !record {
		off = append(off, id)
	}
	sort.Strings(off)
	return State{Enabled: s.Enabled, Off: off}
}

// LoadState reads the state file. A missing file is the default state.
func LoadState(path string) (State, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return DefaultState(), nil
	}
	if err != nil {
		return State{}, err
	}
	st := DefaultState()
	if err := json.Unmarshal(raw, &st); err != nil {
		return State{}, fmt.Errorf("%s: %w", path, err)
	}
	for _, id := range st.Off {
		if !ValidLinkID(id) {
			return State{}, fmt.Errorf("%s: %q is not a DM Link id", path, id)
		}
	}
	return st, nil
}

// SaveState writes the state file so that a reader sees the old or the new one, never half.
func SaveState(path string, st State) error {
	if st.Off == nil {
		st.Off = []string{}
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".recording-state-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		tmp.Close()
		return err
	}
	// The service runs as another user than the operator's command.
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// PathConfig is the part of the MediaMTX API that Apply needs.
type PathConfig interface {
	DefaultRecordPath(ctx context.Context) (string, error)
	PathRecords(ctx context.Context) (map[string]bool, error)
	SetPathRecord(ctx context.Context, name string, record bool) error
}

const (
	// The rule for all streams in the MediaMTX configuration starts like this.
	streamRulePrefix = "~^dm/"
	// Management issues one camera per DM Link.
	linkCamera = "cam0"
)

var linkPathRE = regexp.MustCompile(`^dm/([A-Za-z0-9_-]{1,64})/` + linkCamera + `$`)

func linkPath(id string) string { return "dm/" + id + "/" + linkCamera }

// Change is one path configuration that Apply switched.
type Change struct {
	Name   string
	Record bool
}

// Apply makes MediaMTX record what st says and returns what it had to change.
// It is safe to call again and again; with nothing to do it only reads.
// dir is the directory the uploader reads recordings from.
func Apply(ctx context.Context, st State, dir string, mtx PathConfig) ([]Change, error) {
	// A stream with its own configuration takes its recording place from
	// MediaMTX's defaults. If those point elsewhere (a MediaMTX still running
	// an older configuration file), its recordings would be written where
	// nobody uploads them. Change nothing then.
	def, err := mtx.DefaultRecordPath(ctx)
	if err != nil {
		return nil, err
	}
	if !strings.HasPrefix(def, strings.TrimRight(dir, "/")+"/") {
		return nil, fmt.Errorf("MediaMTX writes recordings to %q by default, not under %s: "+
			"it runs with an older configuration and must be restarted", def, dir)
	}
	have, err := mtx.PathRecords(ctx)
	if err != nil {
		return nil, err
	}
	want := make(map[string]bool)
	rule := false
	for name := range have {
		switch {
		case strings.HasPrefix(name, streamRulePrefix):
			want[name] = st.Enabled
			rule = true
		case linkPathRE.MatchString(name):
			// A stream that once got its own configuration keeps it; it must
			// follow the main switch too, because it no longer falls under the rule.
			want[name] = st.Records(linkPathRE.FindStringSubmatch(name)[1])
		}
	}
	if !rule {
		return nil, errors.New("MediaMTX has no path rule starting with " + streamRulePrefix + "; recording cannot be switched")
	}
	for _, id := range st.Off {
		want[linkPath(id)] = false
	}

	names := make([]string, 0, len(want))
	for name := range want {
		names = append(names, name)
	}
	sort.Strings(names)
	var changes []Change
	for _, name := range names {
		if record, ok := have[name]; ok && record == want[name] {
			continue
		}
		if err := mtx.SetPathRecord(ctx, name, want[name]); err != nil {
			return changes, err
		}
		changes = append(changes, Change{Name: name, Record: want[name]})
	}
	return changes, nil
}
