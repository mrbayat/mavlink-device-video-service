package recording

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/base64"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeS3 answers the few S3 calls the store makes, and records them.
type fakeS3 struct {
	mu        sync.Mutex
	buckets   map[string]bool
	policy    string
	lifecycle string
	objects   map[string][]byte
	headers   map[string]http.Header
	requests  []string
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	body, _ := io.ReadAll(r.Body)
	if strings.HasPrefix(r.Header.Get("X-Amz-Content-Sha256"), "STREAMING-") {
		body = decodeAWSChunked(body)
	}
	bucket, key, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	q := r.URL.Query()
	what := r.Method + " /" + bucket
	if key != "" {
		what += "/" + key
	}
	for _, sub := range []string{"location", "policy", "lifecycle"} {
		if q.Has(sub) {
			what += "?" + sub
		}
	}
	f.requests = append(f.requests, what)
	if !strings.HasPrefix(r.Header.Get("Authorization"), "AWS4-HMAC-SHA256 Credential=test-access/") {
		http.Error(w, "unsigned request", http.StatusForbidden)
		return
	}
	fail := func(status int, code string) {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(status)
		if r.Method != http.MethodHead {
			fmt.Fprintf(w, `<?xml version="1.0"?><Error><Code>%s</Code><Message>%s</Message></Error>`, code, code)
		}
	}
	switch {
	case key == "" && r.Method == http.MethodPut && q.Has("lifecycle"):
		f.lifecycle = string(body)
	case key == "" && r.Method == http.MethodPut:
		f.buckets[bucket] = true
	case !f.buckets[bucket]:
		fail(http.StatusNotFound, "NoSuchBucket")
	case key == "" && q.Has("location"):
		fmt.Fprint(w, `<?xml version="1.0"?><LocationConstraint xmlns="http://s3.amazonaws.com/doc/2006-03-01/"></LocationConstraint>`)
	case key == "" && q.Has("policy"):
		if f.policy == "" {
			fail(http.StatusNotFound, "NoSuchBucketPolicy")
			return
		}
		fmt.Fprint(w, f.policy)
	case key == "" && r.Method == http.MethodHead:
	case r.Method == http.MethodPut:
		sum := md5.Sum(body)
		if got := r.Header.Get("Content-Md5"); got != base64.StdEncoding.EncodeToString(sum[:]) {
			fail(http.StatusBadRequest, "BadDigest")
			return
		}
		f.objects[bucket+"/"+key] = body
		f.headers[bucket+"/"+key] = r.Header.Clone()
		w.Header().Set("ETag", fmt.Sprintf(`"%x"`, sum))
	case r.Method == http.MethodHead:
		obj, ok := f.objects[bucket+"/"+key]
		if !ok {
			fail(http.StatusNotFound, "NoSuchKey")
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(obj)))
		w.Header().Set("ETag", `"x"`)
		w.Header().Set("Last-Modified", "Tue, 15 Dec 2026 09:00:00 GMT")
	default:
		fail(http.StatusNotImplemented, "NotImplemented")
	}
}

// decodeAWSChunked strips the signed-chunk framing S3 clients use over plain HTTP:
// "<hex size>;chunk-signature=<sig>\r\n<data>\r\n" repeated, ending with a zero-size chunk.
func decodeAWSChunked(b []byte) []byte {
	var out []byte
	for len(b) > 0 {
		line, rest, ok := bytes.Cut(b, []byte("\r\n"))
		if !ok {
			break
		}
		hexSize, _, _ := bytes.Cut(line, []byte(";"))
		n, err := strconv.ParseInt(string(hexSize), 16, 64)
		if err != nil || n == 0 || int64(len(rest)) < n {
			break
		}
		out = append(out, rest[:n]...)
		b = bytes.TrimPrefix(rest[n:], []byte("\r\n"))
	}
	return out
}

func newFakeS3(t *testing.T) (*fakeS3, *MinIOStore) {
	t.Helper()
	f := &fakeS3{buckets: map[string]bool{}, objects: map[string][]byte{}, headers: map[string]http.Header{}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	host, portStr, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	port, _ := strconv.Atoi(portStr)
	store, err := NewMinIOStore(MinIOOptions{Endpoint: host, Port: port, AccessKey: "test-access", SecretKey: "test-secret"},
		"mavlink-video-recordings", 7, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return f, store
}

func (f *fakeS3) did(what string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.requests {
		if r == what {
			n++
		}
	}
	return n
}

// A missing bucket is created, stays private, and gets the retention rule.
func TestEnsureCreatesPrivateBucketWithRetention(t *testing.T) {
	f, store := newFakeS3(t)
	if err := store.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !f.buckets["mavlink-video-recordings"] {
		t.Fatalf("bucket not created: %v", f.requests)
	}
	if f.did("PUT /mavlink-video-recordings?policy") != 0 {
		t.Fatalf("an access policy was set: %v", f.requests)
	}
	for _, want := range []string{"<ID>expire-recordings</ID>", "<Status>Enabled</Status>", "<Days>7</Days>", "<DaysAfterInitiation>1</DaysAfterInitiation>"} {
		if !strings.Contains(f.lifecycle, want) {
			t.Fatalf("lifecycle lacks %s:\n%s", want, f.lifecycle)
		}
	}
}

// A bucket that is already there is kept; only the retention rule is written again.
func TestEnsureKeepsExistingBucket(t *testing.T) {
	f, store := newFakeS3(t)
	f.buckets["mavlink-video-recordings"] = true
	f.objects["mavlink-video-recordings/dm/x/cam0/old.mp4"] = []byte("kept")
	for i := 0; i < 2; i++ {
		if err := store.Ensure(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if f.did("PUT /mavlink-video-recordings") != 0 {
		t.Fatalf("existing bucket was created again: %v", f.requests)
	}
	if len(f.objects) != 1 || !strings.Contains(f.lifecycle, "<Days>7</Days>") {
		t.Fatalf("objects %d, lifecycle %q", len(f.objects), f.lifecycle)
	}
}

func TestUploadThenSize(t *testing.T) {
	f, store := newFakeS3(t)
	ctx := context.Background()
	if err := store.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	key := "dm/01a274f8/cam0/2026-12-15/2026-12-15_08-50-00-000000.mp4"
	if _, exists, err := store.Size(ctx, key); err != nil || exists {
		t.Fatalf("before upload: exists=%v err=%v", exists, err)
	}

	content := []byte(strings.Repeat("segment ", 4096))
	path := filepath.Join(t.TempDir(), "seg.mp4")
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	meta := map[string]string{"stream-path": "dm/01a274f8/cam0", "started-at": "2026-12-15T08:50:00Z"}
	if err := store.Upload(ctx, key, path, int64(len(content)), meta); err != nil {
		t.Fatal(err)
	}
	if got := f.objects["mavlink-video-recordings/"+key]; string(got) != string(content) {
		t.Fatalf("stored %d bytes, want %d", len(got), len(content))
	}
	h := f.headers["mavlink-video-recordings/"+key]
	if h.Get("Content-Type") != "video/mp4" || h.Get("X-Amz-Meta-Stream-Path") != "dm/01a274f8/cam0" || h.Get("X-Amz-Meta-Started-At") != "2026-12-15T08:50:00Z" {
		t.Fatalf("headers %v", h)
	}
	size, exists, err := store.Size(ctx, key)
	if err != nil || !exists || size != int64(len(content)) {
		t.Fatalf("after upload: size=%d exists=%v err=%v", size, exists, err)
	}
	// The caller's idea of the size is checked against what was stored.
	if err := store.Upload(ctx, key, path, int64(len(content))+1, meta); err == nil {
		t.Fatal("size mismatch accepted")
	}
}

func TestStoreErrorsAreReported(t *testing.T) {
	bad, err := NewMinIOStore(MinIOOptions{Endpoint: "127.0.0.1", Port: 1, AccessKey: "a", SecretKey: "b"}, "mavlink-video-recordings", 7, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	if err := bad.Ensure(context.Background()); err == nil {
		t.Fatal("Ensure against a closed port succeeded")
	}
	// An unreachable server is an error, not "the object does not exist".
	if _, exists, err := bad.Size(context.Background(), "k"); err == nil || exists {
		t.Fatalf("Size against a closed port: exists=%v err=%v", exists, err)
	}
}
