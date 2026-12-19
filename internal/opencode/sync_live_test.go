package opencode

// Live end-to-end checks against the machine's real opencode stores, gated
// behind USHER_LIVE_TEST=1 (they hit the local OpenCode 2 service and so
// only run on demand, never in CI). Shadows are written to a
// temp dir; the native stores are only read.

import (
	"context"
	"os"
	"testing"
	"time"
)

func liveRuntime(t *testing.T) (*Runtime, string) {
	t.Helper()
	if os.Getenv("USHER_LIVE_TEST") == "" {
		t.Skip("set USHER_LIVE_TEST=1 to run against the real opencode stores")
	}
	root := t.TempDir()
	return NewRuntimeV2("opencode2", root, nil), root
}

// TestLiveV2FetchInflight fetches a session that is mid-turn and expects the
// sync meta to mark it inflight — the signal that keeps the sync refetching
// while the native updated timestamp is frozen.
func TestLiveV2FetchInflight(t *testing.T) {
	rt, root := liveRuntime(t)
	id := os.Getenv("USHER_LIVE_V2_SESSION")
	if id == "" {
		t.Skip("set USHER_LIVE_V2_SESSION to a currently-running v2 session id")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	s, err := rt.sessionEntryFor(ctx, id)
	if err != nil || s == nil {
		t.Fatalf("sessionEntryFor: s=%v err=%v", s, err)
	}
	path := logPath(root, s.Directory, id)
	if err := v2FetchSession(ctx, rt, *s, path); err != nil {
		t.Fatal(err)
	}
	m, ok := readSyncMeta(path)
	if !ok {
		t.Fatal("no sync meta written")
	}
	if m.version != syncMetaVersion {
		t.Errorf("meta version = %d", m.version)
	}
	if !m.inflight {
		t.Error("inflight = false for a session that is mid-turn")
	}
	if m.inflightSince == 0 {
		t.Error("inflightSince not set")
	}
	t.Logf("meta: %+v", m)
	// A session mid-turn must never look fresh, however old updated is.
	if shadowFresh(path, *s) {
		t.Error("shadowFresh = true for a mid-turn session")
	}
}

// TestLiveV2Children uses the native service as the source of truth. Mirror
// only children, and only into this test's temporary shadow directory.
func TestLiveV2Children(t *testing.T) {
	rt, root := liveRuntime(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	entries, err := v2ListSessions(ctx, rt.Cmd())
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, s := range entries {
		if s.ParentID == "" {
			continue
		}
		path := logPath(root, s.Directory, s.ID)
		if err := v2FetchSession(ctx, rt, s, path); err != nil {
			t.Fatal(err)
		}
		if parent, _ := ShadowParent(path); parent != s.ParentID {
			t.Fatal("child lost parent in mirror")
		}
		seen++
	}
	if seen == 0 {
		t.Skip("no native child sessions")
	}
	t.Logf("mirrored %d children out of %d sessions", seen, len(entries))
}
