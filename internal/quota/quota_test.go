package quota

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/appserver"
)

func TestParseKiroUsage(t *testing.T) {
	raw := "\x1b[1mEstimated Usage | resets on 2027-01-01 | KIRO PRO\x1b[0m\n" +
		"Credits (11.41 of 1000 covered in plan), 1.1%\n" +
		"Overages: Disabled\n"
	snap, err := parseKiroUsage(raw)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Plan != "KIRO PRO" || len(snap.Windows) != 1 {
		t.Fatalf("snapshot = %+v", snap)
	}
	w := snap.Windows[0]
	if w.Label != "Monthly credits" || w.UsedPercent != 1.1 || w.Used == nil || *w.Used != 11.41 ||
		w.Limit == nil || *w.Limit != 1000 || w.Unit != "credits" || w.ResetsAt != "2027-01-01T00:00:00Z" {
		t.Fatalf("window = %+v", w)
	}
}

func TestCodexSnapshot(t *testing.T) {
	used, duration, resets := 12.5, int64(10080), int64(1798114895)
	plan := "self_serve_business_prolite"
	res := &appserver.RateLimitsResult{
		RateLimits: &appserver.RateLimit{
			LimitID:  "codex",
			Primary:  &appserver.RateLimitWindow{UsedPercent: used, WindowDurationMins: &duration, ResetsAt: &resets},
			PlanType: &plan,
			Credits:  &appserver.RateLimitCredits{HasCredits: false},
		},
	}
	snap, err := codexSnapshot(res)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Plan != "Business Prolite" || len(snap.Windows) != 1 {
		t.Fatalf("snapshot = %+v", snap)
	}
	w := snap.Windows[0]
	wantReset := time.Unix(resets, 0).UTC().Format(time.RFC3339)
	if w.Label != "Weekly" || w.UsedPercent != 12.5 || w.ResetsAt != wantReset {
		t.Fatalf("window = %+v", w)
	}
}

func TestKiroUsageCleansProbeSession(t *testing.T) {
	dir := t.TempDir()
	sessionsRoot := filepath.Join(dir, "sessions")
	cliDir := filepath.Join(sessionsRoot, "cli")
	if err := os.MkdirAll(cliDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Pre-existing user session must survive cleanup.
	existing := filepath.Join(cliDir, "existing.json")
	if err := os.WriteFile(existing, []byte(`{"session_id":"existing","cwd":"/tmp"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(dir, "fake-kiro")
	body := `#!/bin/sh
f="$FAKE_KIRO_CLI/probe.json"
printf '{"session_id":"probe","cwd":"%s","session_state":{"conversation_metadata":{"user_turn_metadatas":[]}}}' "$PWD" > "$f"
printf '' > "$FAKE_KIRO_CLI/probe.jsonl"
printf 'Estimated Usage | resets on 2027-01-01 | KIRO PRO\nCredits (11.41 of 1000 covered in plan), 1.1%%\n'
`
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_KIRO_CLI", cliDir)
	p := &Kiro{Cmd: script, SessionsRoot: sessionsRoot, TTL: 1}
	snap, err := p.Quota(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Windows) != 1 || snap.Windows[0].UsedPercent != 1.1 {
		t.Fatalf("snapshot = %+v", snap)
	}
	if _, err := os.Stat(filepath.Join(cliDir, "probe.json")); !os.IsNotExist(err) {
		t.Fatalf("probe sidecar was not removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(cliDir, "probe.jsonl")); !os.IsNotExist(err) {
		t.Fatalf("probe transcript was not removed: %v", err)
	}
	if _, err := os.Stat(existing); err != nil {
		t.Fatalf("pre-existing session was removed: %v", err)
	}
}

func TestParseKimiUsage(t *testing.T) {
	snap, err := parseKimiUsage([]byte(`{"usages":{
		"limit_5h":{"used_ratio":0.12,"reset_time":"2026-12-17T12:00:00Z"},
		"limit_7d":{"used_ratio":0.5,"reset_time":"2026-12-24T00:00:00Z"},
		"limit_month_total":{"used_ratio":0.25,"reset_time":"2027-01-01T00:00:00Z"},
		"limit_month_code":{"used_ratio":0.1,"reset_time":"2027-01-01T00:00:00Z"}
	}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Windows) != 3 || snap.Windows[0].Label != "5h" || snap.Windows[0].UsedPercent != 12 ||
		snap.Windows[1].Label != "Weekly" || snap.Windows[1].UsedPercent != 50 ||
		snap.Windows[2].Label != "Monthly" || snap.Windows[2].UsedPercent != 25 {
		t.Fatalf("windows = %+v", snap.Windows)
	}
}

func TestKimiProviderFetch(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "credentials"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "credentials", "kimi-code.json"),
		[]byte(`{"access_token":"tok","expires_at":9999999999}`), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/usages":
			_, _ = w.Write([]byte(`{"usages":{"limit_5h":{"used_ratio":0.4,"reset_time":"2026-12-17T12:00:00Z"}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	p := &Kimi{Home: dir, BaseURL: srv.URL, TTL: 1}
	snap, err := p.Quota(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Windows) != 1 || snap.Windows[0].Label != "5h" || snap.Windows[0].UsedPercent != 40 {
		t.Fatalf("snapshot = %+v", snap)
	}
}
