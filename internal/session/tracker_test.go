package session

import (
	"testing"
	"time"

	"mavlink-device-video-service/internal/policy"
)

func TestTrackBoundAndReplace(t *testing.T) {
	t.Parallel()
	tr := NewTracker(1)
	if err := tr.Track(Session{}); err == nil {
		t.Fatal("empty id")
	}
	if err := tr.Track(Session{ID: "a"}); err != nil {
		t.Fatal(err)
	}
	if err := tr.Track(Session{ID: "b"}); err != ErrFull {
		t.Fatalf("err=%v", err)
	}
	if err := tr.Track(Session{ID: "a", Path: "dm/a/cam0"}); err != nil {
		t.Fatal(err)
	}
	if tr.Len() != 1 || !tr.Has("a") {
		t.Fatalf("len=%d", tr.Len())
	}
}

func TestReevaluateKeepsAuthorized(t *testing.T) {
	t.Parallel()
	view := mustView(t, true)
	tr := NewTracker(10)
	_ = tr.Track(Session{
		ID: "pub", EndpointID: "device-a", Role: policy.RoleDMLink, Action: "publish",
		Path: "dm/device-a/cam0", Protocol: "srt", Fingerprint: fpDM,
	})
	_ = tr.Track(Session{
		ID: "sub", EndpointID: "gcs-1", Role: policy.RoleGCS, Action: "read",
		Path: "dm/device-a/cam0", Protocol: "webrtc", Fingerprint: fpG1,
	})
	var kicked []string
	tr.Reevaluate(view, func(protocol, id string) error {
		kicked = append(kicked, protocol+"/"+id)
		return nil
	})
	if len(kicked) != 0 || tr.Len() != 2 {
		t.Fatalf("kicked=%v len=%d", kicked, tr.Len())
	}
	tr.Reevaluate(mustView(t, false), func(protocol, id string) error {
		kicked = append(kicked, id)
		return nil
	})
	if tr.Has("sub") || !tr.Has("pub") {
		t.Fatalf("pub=%v sub=%v", tr.Has("pub"), tr.Has("sub"))
	}
}

func TestKickFailureRetried(t *testing.T) {
	t.Parallel()
	tr := NewTracker(10)
	_ = tr.Track(Session{
		ID: "sub", EndpointID: "gcs-1", Role: policy.RoleGCS, Action: "read",
		Path: "dm/device-a/cam0", Protocol: "webrtc", Fingerprint: fpG1,
	})
	fails := 1
	calls := 0
	kick := func(string, string) error {
		calls++
		if fails > 0 {
			fails--
			return errKick
		}
		return nil
	}
	tr.Reevaluate(mustView(t, false), kick)
	if !tr.Has("sub") || calls != 1 {
		t.Fatalf("has=%v calls=%d", tr.Has("sub"), calls)
	}
	tr.Reevaluate(mustView(t, false), kick)
	if tr.Has("sub") || calls != 2 {
		t.Fatalf("has=%v calls=%d", tr.Has("sub"), calls)
	}
}

func TestReconcileDropsMissingAndKicksUnknown(t *testing.T) {
	t.Parallel()
	tr := NewTracker(10)
	_ = tr.Track(Session{ID: "keep", Protocol: "srt"})
	_ = tr.Track(Session{ID: "gone", Protocol: "webrtc"})
	var kicked []string
	tr.Reconcile([]string{"keep", "stranger"}, nil, func(protocol, id string) error {
		kicked = append(kicked, protocol+":"+id)
		return nil
	})
	if tr.Has("gone") || !tr.Has("keep") {
		t.Fatalf("keep=%v gone=%v", tr.Has("keep"), tr.Has("gone"))
	}
	if len(kicked) != 1 || kicked[0] != "srt:stranger" {
		t.Fatalf("kicked=%v", kicked)
	}
	calls := 0
	tr.Reconcile([]string{"keep", "stranger"}, nil, func(string, string) error {
		calls++
		return errKick
	})
	if calls != 1 || tr.Has("stranger") {
		t.Fatalf("calls=%d", calls)
	}
	tr.Reconcile([]string{"keep", "stranger"}, nil, func(string, string) error {
		calls++
		return nil
	})
	if calls != 2 {
		t.Fatalf("retry calls=%d", calls)
	}
}

func TestReconcileKeepsFreshUnlistedSession(t *testing.T) {
	t.Parallel()
	tr := NewTracker(10)
	_ = tr.Track(Session{ID: "fresh", Protocol: "webrtc", TrackedAt: time.Now()})
	_ = tr.Track(Session{ID: "stale", Protocol: "webrtc", TrackedAt: time.Now().Add(-time.Minute)})
	tr.Reconcile(nil, nil, func(string, string) error { return nil })
	if !tr.Has("fresh") || tr.Has("stale") {
		t.Fatalf("fresh=%v stale=%v", tr.Has("fresh"), tr.Has("stale"))
	}
}

func TestRevocationKickDoesNotWaitForGrace(t *testing.T) {
	t.Parallel()
	tr := NewTracker(10)
	now := time.Now()
	_ = tr.Track(Session{
		ID: "reader", EndpointID: "gcs-1", Role: policy.RoleGCS, Action: "read",
		Path: "dm/device-a/cam0", Protocol: "webrtc", Fingerprint: fpG1, TrackedAt: now,
	})
	_ = tr.Track(Session{
		ID: "pub", EndpointID: "device-a", Role: policy.RoleDMLink, Action: "publish",
		Path: "dm/device-a/cam0", Protocol: "srt", Fingerprint: fpDM, TrackedAt: now,
	})
	var kicked []string
	tr.Reevaluate(mustView(t, false), func(protocol, id string) error {
		kicked = append(kicked, protocol+":"+id)
		return nil
	})
	if len(kicked) != 1 || kicked[0] != "webrtc:reader" {
		t.Fatalf("immediate revoke kicks=%v", kicked)
	}
	if tr.Has("reader") || !tr.Has("pub") {
		t.Fatalf("after revoke pub=%v reader=%v", tr.Has("pub"), tr.Has("reader"))
	}
	tr.Reconcile(nil, nil, func(string, string) error {
		t.Fatal("reconcile must not kick tracked sessions during grace")
		return nil
	})
	if !tr.Has("pub") {
		t.Fatal("grace dropped the publisher before MediaMTX listed it")
	}
	if MissingGrace != 15*time.Second {
		t.Fatalf("MissingGrace=%s", MissingGrace)
	}
}
