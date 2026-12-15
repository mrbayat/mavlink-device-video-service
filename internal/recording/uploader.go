// Package recording moves finished recording segments from the local disk,
// where MediaMTX writes them, to an object store.
//
// MediaMTX owns the local files: it creates them, and it deletes them after
// its own recordDeleteAfter, so the disk stays bounded whether or not uploads
// work. This package only reads. It finds segments that are no longer being
// written, uploads each one once, and remembers nothing on disk: after a
// restart the object store itself says what is already there.
package recording

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Store is the object store, reduced to what the uploader needs.
type Store interface {
	// Ensure makes the bucket ready: private, with the retention rule.
	Ensure(ctx context.Context) error
	// Size returns the size of an object and whether it exists.
	Size(ctx context.Context, key string) (int64, bool, error)
	// Upload stores the file under key. It must fail unless the whole file is stored.
	Upload(ctx context.Context, key, path string, size int64, meta map[string]string) error
}

const (
	ensureTimeout = 20 * time.Second
	statTimeout   = 10 * time.Second
	uploadTimeout = 10 * time.Minute

	// After a failure the store is left alone for a while, longer each time.
	backoffStart = 15 * time.Second
	backoffMax   = 5 * time.Minute

	segmentExt = ".mp4"
)

var (
	// Same shape as the MediaMTX path rule; anything else in the directory is not ours.
	streamPathRE = regexp.MustCompile(`^dm/[A-Za-z0-9_-]{1,64}/cam[0-9]{1,2}$`)
	// Segment file names as written with recordPath ".../%Y-%m-%d_%H-%M-%S-%f_%z":
	// start time, microseconds, time zone. MediaMTX writes the zone as "+0330",
	// or as "Z" when the clock is UTC. Without a zone the time is taken as UTC.
	segmentNameRE = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2}_\d{2}-\d{2}-\d{2})-(\d{6})(?:_(Z|[+-]\d{4}))?\.mp4$`)
)

// segmentStart reads the start time out of a segment file name.
func segmentStart(name string) (started time.Time, micros string, ok bool) {
	m := segmentNameRE.FindStringSubmatch(name)
	if m == nil {
		return time.Time{}, "", false
	}
	layout, value := "2006-01-02_15-04-05", m[1]
	if m[3] != "" && m[3] != "Z" {
		layout, value = layout+"-0700", value+m[3]
	}
	t, err := time.Parse(layout, value)
	if err != nil {
		return time.Time{}, "", false
	}
	return t.UTC(), m[2], true
}

// Uploader scans the recording directory and uploads finished segments.
type Uploader struct {
	dir      string
	store    Store
	interval time.Duration
	settle   time.Duration
	log      *slog.Logger
	now      func() time.Time

	ready    bool             // Ensure has succeeded
	uploaded map[string]int64 // object key -> size, for segments still on disk
	skipped  string           // what the last scan could not use, to say it once
	backoff  time.Duration
	retryAt  time.Time
}

// NewUploader returns an uploader for dir. A segment counts as finished when
// it has not been written to for settle.
func NewUploader(dir string, store Store, interval, settle time.Duration, log *slog.Logger) *Uploader {
	return &Uploader{
		dir:      dir,
		store:    store,
		interval: interval,
		settle:   settle,
		log:      log,
		now:      time.Now,
		uploaded: make(map[string]int64),
	}
}

// Run scans until ctx is cancelled. Nothing it does can fail the caller: a
// store that is down only delays uploads.
func (u *Uploader) Run(ctx context.Context) {
	t := time.NewTicker(u.interval)
	defer t.Stop()
	for {
		u.Scan(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

type segment struct {
	key  string
	path string
	size int64
	meta map[string]string
}

// Scan does one pass. It uploads one segment at a time, oldest first, and
// stops at the first failure.
func (u *Uploader) Scan(ctx context.Context) {
	now := u.now()
	if now.Before(u.retryAt) {
		return
	}
	if !u.ready {
		ectx, cancel := context.WithTimeout(ctx, ensureTimeout)
		err := u.store.Ensure(ectx)
		cancel()
		if err != nil {
			u.failed("recording bucket not ready", "", err, now)
			return
		}
		u.ready = true
		u.log.Info("recording bucket ready")
	}

	segments, skipped := u.finished(now)
	// A recording that is on disk and never uploaded must not go unnoticed.
	if skipped != u.skipped {
		u.skipped = skipped
		if skipped != "" {
			u.log.Warn("recording files are not being uploaded", "why", skipped)
		}
	}
	seen := make(map[string]bool, len(segments))
	for _, s := range segments {
		seen[s.key] = true
		if u.uploaded[s.key] == s.size {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		sctx, cancel := context.WithTimeout(ctx, statTimeout)
		have, exists, err := u.store.Size(sctx, s.key)
		cancel()
		if err != nil {
			u.failed("recording upload failed", s.key, err, now)
			return
		}
		if !exists || have != s.size {
			start := time.Now()
			uctx, cancel := context.WithTimeout(ctx, uploadTimeout)
			err := u.store.Upload(uctx, s.key, s.path, s.size, s.meta)
			cancel()
			if err != nil {
				u.failed("recording upload failed", s.key, err, now)
				return
			}
			u.log.Info("recording uploaded", "key", s.key, "bytes", s.size,
				"ms", time.Since(start).Milliseconds())
		}
		u.uploaded[s.key] = s.size
	}
	// Forget segments MediaMTX has deleted, so the map stays as small as the disk.
	for key := range u.uploaded {
		if !seen[key] {
			delete(u.uploaded, key)
		}
	}
	u.backoff = 0
}

func (u *Uploader) failed(msg, key string, err error, now time.Time) {
	if u.backoff == 0 {
		u.backoff = backoffStart
	} else {
		u.backoff = min(2*u.backoff, backoffMax)
	}
	u.retryAt = now.Add(u.backoff)
	u.log.Warn(msg, "key", key, "err", err.Error(), "retry_in", u.backoff.String())
}

// finished lists the segments that are complete, oldest first, and says in a
// few words what it found but could not use ("" when there is nothing).
func (u *Uploader) finished(now time.Time) (out []segment, skipped string) {
	unreadable, badName := 0, 0
	example := ""
	note := func(n *int, path string) {
		*n++
		if example == "" {
			example = path
		}
	}
	_ = filepath.WalkDir(u.dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// A missing recording directory is normal before the first stream.
			if !errors.Is(err, fs.ErrNotExist) {
				note(&unreadable, path)
			}
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), segmentExt) {
			return nil
		}
		rel, err := filepath.Rel(u.dir, path)
		if err != nil {
			return nil
		}
		stream := filepath.ToSlash(filepath.Dir(rel))
		if !streamPathRE.MatchString(stream) {
			return nil
		}
		started, micros, ok := segmentStart(d.Name())
		if !ok {
			note(&badName, path)
			return nil
		}
		info, err := d.Info()
		if err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				note(&unreadable, path)
			}
			return nil
		}
		if info.Size() == 0 || now.Sub(info.ModTime()) < u.settle {
			return nil // empty, or still being written
		}
		out = append(out, segment{
			// <stream>/<UTC date>/<UTC time>-<microseconds>.mp4: sorts by time,
			// and does not depend on the time zone of the server that recorded it.
			key:  stream + "/" + started.Format("2006-01-02") + "/" + started.Format("15-04-05") + "-" + micros + segmentExt,
			path: path,
			size: info.Size(),
			meta: map[string]string{
				"stream-path": stream,
				"started-at":  started.Format(time.RFC3339),
			},
		})
		return nil
	})
	sort.Slice(out, func(i, j int) bool {
		return out[i].meta["started-at"]+out[i].key < out[j].meta["started-at"]+out[j].key
	})
	if unreadable+badName > 0 {
		skipped = fmt.Sprintf("%d with a file name that is not understood, %d unreadable, for example %s", badName, unreadable, example)
	}
	return out, skipped
}
