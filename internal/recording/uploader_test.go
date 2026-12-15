package recording

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type fakeStore struct {
	ensureErr error
	sizeErr   error
	uploadErr error
	objects   map[string]int64
	meta      map[string]map[string]string
	calls     []string
}

func newFakeStore() *fakeStore {
	return &fakeStore{objects: map[string]int64{}, meta: map[string]map[string]string{}}
}

func (f *fakeStore) Ensure(context.Context) error {
	f.calls = append(f.calls, "ensure")
	return f.ensureErr
}

func (f *fakeStore) Size(_ context.Context, key string) (int64, bool, error) {
	f.calls = append(f.calls, "size "+key)
	if f.sizeErr != nil {
		return 0, false, f.sizeErr
	}
	n, ok := f.objects[key]
	return n, ok, nil
}

func (f *fakeStore) Upload(_ context.Context, key, path string, size int64, meta map[string]string) error {
	f.calls = append(f.calls, "upload "+key)
	if f.uploadErr != nil {
		return f.uploadErr
	}
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if st.Size() != size {
		return errors.New("size changed")
	}
	f.objects[key] = size
	f.meta[key] = meta
	return nil
}

func (f *fakeStore) uploads() []string {
	var out []string
	for _, c := range f.calls {
		if len(c) > 7 && c[:7] == "upload " {
			out = append(out, c[7:])
		}
	}
	return out
}

const (
	testStream = "dm/01a274f8-e9f3-7606-8807-64f60e1b66f7/cam0"
	testSettle = 30 * time.Second
)

type rig struct {
	t     *testing.T
	dir   string
	store *fakeStore
	up    *Uploader
	now   time.Time
}

func newRig(t *testing.T) *rig {
	r := &rig{t: t, dir: t.TempDir(), store: newFakeStore(), now: time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)}
	r.up = NewUploader(r.dir, r.store, 15*time.Second, testSettle, slog.New(slog.NewTextHandler(io.Discard, nil)))
	r.up.now = func() time.Time { return r.now }
	return r
}

// segment writes a file that was last written to `age` ago.
func (r *rig) segment(stream, name string, size int, age time.Duration) string {
	r.t.Helper()
	path := filepath.Join(r.dir, filepath.FromSlash(stream), name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, size), 0o644); err != nil {
		r.t.Fatal(err)
	}
	mod := r.now.Add(-age)
	if err := os.Chtimes(path, mod, mod); err != nil {
		r.t.Fatal(err)
	}
	return path
}

func (r *rig) scan() { r.up.Scan(context.Background()) }

func TestFinishedSegmentIsUploadedOnce(t *testing.T) {
	r := newRig(t)
	r.segment(testStream, "2026-12-15_08-50-00-123456.mp4", 1000, time.Minute)
	r.scan()

	key := testStream + "/2026-12-15/08-50-00-123456.mp4"
	if got := r.store.objects[key]; got != 1000 {
		t.Fatalf("object %s = %d bytes; calls %v", key, got, r.store.calls)
	}
	if m := r.store.meta[key]; m["stream-path"] != testStream || m["started-at"] != "2026-12-15T08:50:00Z" {
		t.Fatalf("metadata %v", m)
	}
	for i := 0; i < 5; i++ {
		r.now = r.now.Add(15 * time.Second)
		r.scan()
	}
	if n := len(r.store.uploads()); n != 1 {
		t.Fatalf("uploaded %d times: %v", n, r.store.calls)
	}
}

// The segment MediaMTX is writing right now must be left alone.
func TestSegmentStillBeingWrittenWaits(t *testing.T) {
	r := newRig(t)
	path := r.segment(testStream, "2026-12-15_08-59-00-000000.mp4", 500, 2*time.Second)
	r.scan()
	if n := len(r.store.uploads()); n != 0 {
		t.Fatalf("uploaded a segment that is still growing: %v", r.store.calls)
	}
	// It keeps growing for a while, then MediaMTX moves on to the next file.
	if err := os.WriteFile(path, make([]byte, 900), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(path, r.now, r.now)
	r.now = r.now.Add(testSettle + time.Second)
	r.scan()
	if got := r.store.objects[testStream+"/2026-12-15/08-59-00-000000.mp4"]; got != 900 {
		t.Fatalf("stored %d bytes, want the final 900", got)
	}
}

func TestOldestFirstAndOnlyOurFiles(t *testing.T) {
	r := newRig(t)
	other := "dm/another-link/cam1"
	r.segment(testStream, "2026-12-15_08-10-00-000000.mp4", 10, time.Hour)
	r.segment(other, "2026-12-15_08-05-00-000000.mp4", 10, time.Hour)
	r.segment(testStream, "2026-12-14_23-55-00-000000.mp4", 10, 10*time.Hour)
	// None of these is a recording of ours.
	r.segment(testStream, "notes.txt", 10, time.Hour)
	r.segment(testStream, "not-a-date.mp4", 10, time.Hour)
	r.segment(testStream, "2026-12-15_08-20-00-000000.mp4", 0, time.Hour)
	r.segment("other/place", "2026-12-15_08-00-00-000000.mp4", 10, time.Hour)
	r.segment("dm/x/cam0/deeper", "2026-12-15_08-00-00-000000.mp4", 10, time.Hour)
	r.scan()

	want := []string{
		testStream + "/2026-12-14/23-55-00-000000.mp4",
		other + "/2026-12-15/08-05-00-000000.mp4",
		testStream + "/2026-12-15/08-10-00-000000.mp4",
	}
	if got := r.store.uploads(); !slices.Equal(got, want) {
		t.Fatalf("uploads\n got %v\nwant %v", got, want)
	}
}

// MediaMTX writes the server's local time and zone into the file name; the
// object is named in UTC, also across midnight.
func TestObjectNamesAreUTC(t *testing.T) {
	r := newRig(t)
	r.segment(testStream, "2026-12-15_12-22-48-818187_+0330.mp4", 10, time.Minute)
	r.segment(testStream, "2026-12-16_01-10-00-000001_+0330.mp4", 10, time.Minute)
	r.segment(testStream, "2026-12-15_20-00-00-000002_-0500.mp4", 10, time.Minute)
	// A server whose clock is UTC: MediaMTX writes "Z", not "+0000". These are
	// the names from the first deployment, which were silently left on disk.
	r.segment(testStream, "2026-12-15_10-34-59-401712_Z.mp4", 10, time.Minute)
	r.scan()
	want := []string{
		testStream + "/2026-12-15/08-52-48-818187.mp4",
		testStream + "/2026-12-15/10-34-59-401712.mp4",
		testStream + "/2026-12-15/21-40-00-000001.mp4",
		testStream + "/2026-12-16/01-00-00-000002.mp4",
	}
	if got := r.store.uploads(); !slices.Equal(got, want) {
		t.Fatalf("uploads\n got %v\nwant %v", got, want)
	}
	if got := r.store.meta[want[0]]["started-at"]; got != "2026-12-15T08:52:48Z" {
		t.Fatalf("started-at %q", got)
	}
}

// After a restart nothing is remembered; the store says what is already there.
func TestRestartDoesNotUploadAgain(t *testing.T) {
	r := newRig(t)
	r.segment(testStream, "2026-12-15_08-50-00-000000.mp4", 1000, time.Minute)
	r.segment(testStream, "2026-12-15_08-55-00-000000.mp4", 2000, time.Minute)
	r.scan()

	again := NewUploader(r.dir, r.store, 15*time.Second, testSettle, slog.New(slog.NewTextHandler(io.Discard, nil)))
	again.now = func() time.Time { return r.now }
	again.Scan(context.Background())
	if n := len(r.store.uploads()); n != 2 {
		t.Fatalf("uploads after restart: %v", r.store.calls)
	}
}

// An object of another size is a cut-off or stale upload and is replaced.
func TestObjectOfAnotherSizeIsReplaced(t *testing.T) {
	r := newRig(t)
	r.segment(testStream, "2026-12-15_08-50-00-000000.mp4", 1000, time.Minute)
	key := testStream + "/2026-12-15/08-50-00-000000.mp4"
	r.store.objects[key] = 400
	r.scan()
	if got := r.store.objects[key]; got != 1000 {
		t.Fatalf("object is %d bytes", got)
	}
}

// A store that is down delays uploads and is asked less and less often.
func TestStoreDownBacksOffThenCatchesUp(t *testing.T) {
	r := newRig(t)
	r.segment(testStream, "2026-12-15_08-50-00-000000.mp4", 1000, time.Minute)
	r.store.ensureErr = errors.New("connection refused")

	for i := 0; i < 40; i++ { // ten minutes of scans
		r.scan()
		r.now = r.now.Add(15 * time.Second)
	}
	// 15 s, 30 s, 1 m, 2 m, then every 5 m: far fewer than 40 attempts.
	if n := len(r.store.calls); n < 4 || n > 7 {
		t.Fatalf("%d attempts in ten minutes: %v", n, r.store.calls)
	}

	r.store.ensureErr = nil
	r.now = r.now.Add(backoffMax)
	r.scan()
	if n := len(r.store.uploads()); n != 1 {
		t.Fatalf("did not catch up: %v", r.store.calls)
	}
}

func TestUploadFailureIsRetried(t *testing.T) {
	r := newRig(t)
	r.segment(testStream, "2026-12-15_08-50-00-000000.mp4", 1000, time.Minute)
	r.segment(testStream, "2026-12-15_08-55-00-000000.mp4", 1000, time.Minute)
	r.store.uploadErr = errors.New("timeout")
	r.scan()
	if n := len(r.store.uploads()); n != 1 {
		t.Fatalf("went on after a failure: %v", r.store.calls)
	}
	r.store.uploadErr = nil
	r.now = r.now.Add(backoffStart)
	r.scan()
	if len(r.store.objects) != 2 {
		t.Fatalf("objects %v", r.store.objects)
	}
}

// MediaMTX deletes old segments itself; what is gone is forgotten here too.
func TestDeletedSegmentsAreForgotten(t *testing.T) {
	r := newRig(t)
	path := r.segment(testStream, "2026-12-15_08-50-00-000000.mp4", 1000, time.Minute)
	r.scan()
	if len(r.up.uploaded) != 1 {
		t.Fatalf("remembered %v", r.up.uploaded)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	r.now = r.now.Add(15 * time.Second)
	r.scan()
	if len(r.up.uploaded) != 0 {
		t.Fatalf("still remembers %v", r.up.uploaded)
	}
}

// Files that look like recordings but cannot be used are reported, once, not
// passed over in silence.
func TestUnusableFilesAreReportedOnce(t *testing.T) {
	r := newRig(t)
	var logs strings.Builder
	r.up.log = slog.New(slog.NewTextHandler(&logs, nil))
	r.segment(testStream, "2026-12-15_10-34-59-401712_UTC.mp4", 10, time.Minute)
	r.segment(testStream, "2026-12-15_10-39-59-000000_Z.mp4", 10, time.Minute)
	for i := 0; i < 4; i++ {
		r.scan()
		r.now = r.now.Add(15 * time.Second)
	}
	if n := strings.Count(logs.String(), "recording files are not being uploaded"); n != 1 {
		t.Fatalf("reported %d times:\n%s", n, logs.String())
	}
	if !strings.Contains(logs.String(), "401712_UTC.mp4") || len(r.store.uploads()) != 1 {
		t.Fatalf("log:\n%s\nuploads %v", logs.String(), r.store.uploads())
	}
}

func TestMissingDirectoryIsNotAnError(t *testing.T) {
	r := newRig(t)
	r.up.dir = filepath.Join(r.dir, "does-not-exist")
	r.scan()
	r.scan()
	if n := len(r.store.uploads()); n != 0 {
		t.Fatalf("uploads %v", r.store.calls)
	}
}
