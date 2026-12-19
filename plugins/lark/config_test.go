package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/broker"
	"github.com/nexustar/usher/internal/core"
)

func TestLoadLarkConfig(t *testing.T) {
	dir := t.TempDir()
	trusted := filepath.Join(dir, "trusted")
	if err := os.Mkdir(trusted, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "lark-config.json")
	data := `{"trusted_workspaces":["` + trusted + `","` + trusted + `"]}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := loadLarkConfig(path)
	if err != nil || len(got) != 1 || got[0] != trusted {
		t.Fatalf("loadLarkConfig = %v, %v", got, err)
	}
	missing, err := loadLarkConfig(filepath.Join(dir, "missing.json"))
	if err != nil || missing != nil {
		t.Fatalf("missing config = %v, %v", missing, err)
	}
	if err := os.WriteFile(path, []byte(`{"trusted_workspaces":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadLarkConfig(path); err == nil {
		t.Fatal("empty trusted workspace list should fail")
	}
}

func TestWorkspaceTrustBoundariesAndSymlinks(t *testing.T) {
	dir := t.TempDir()
	trusted := filepath.Join(dir, "trusted")
	outside := filepath.Join(dir, "outside")
	for _, path := range []string{trusted, outside, filepath.Join(dir, "trusted-other")} {
		if err := os.Mkdir(path, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(trusted, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	h := &Hub{trustedWorkspaces: []string{trusted}}
	for _, path := range []string{trusted, filepath.Join(trusted, "child")} {
		if !h.workspaceTrusted(path) {
			t.Errorf("%q should be trusted", path)
		}
	}
	for _, path := range []string{outside, filepath.Join(dir, "trusted-other"), link, filepath.Join(link, "child")} {
		if h.workspaceTrusted(path) {
			t.Errorf("%q should not be trusted", path)
		}
	}
}

func TestTrustedWorkspaceMonitoringAndInbound(t *testing.T) {
	f, r := &fakeLark{}, newFakeRouter()
	r.sessions["trusted"] = core.Session{ID: "trusted", Title: "trusted", Cwd: "/trusted"}
	r.sessions["outside"] = core.Session{ID: "outside", Title: "outside", Cwd: "/outside"}
	h := newTestHub(t, f, r, testUser)
	h.trustedWorkspaces = []string{"/trusted"}
	if err := h.store.put("outside", "om_outside"); err != nil {
		t.Fatal(err)
	}
	h.HandleMessage(context.Background(), inboundMessage(testChat, testUser, "", "om_outside", "must not run"))
	if len(r.sent["outside"]) != 0 {
		t.Fatal("untrusted inbound message reached the session")
	}

	runHub(t, h)
	waitFor(t, "trusted mirror", func() bool {
		r.broker.Publish(broker.Event{SessionID: "outside", Type: "part", Raw: jsonPart("outside secret")})
		r.broker.Publish(broker.Event{SessionID: "trusted", Type: "part", Raw: jsonPart("visible")})
		return len(f.messages()) >= 2
	})
	time.Sleep(50 * time.Millisecond)
	for _, msg := range f.messages() {
		if strings.Contains(msg.body, "outside") {
			t.Fatalf("untrusted session was mirrored: %+v", msg)
		}
	}
}

func jsonPart(text string) []byte {
	return []byte(`{"role":"assistant","part":{"type":"text","content":"` + text + `"}}`)
}
