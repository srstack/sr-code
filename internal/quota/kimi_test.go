package quota

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func writeKimiLogin(t *testing.T, home, token string) {
	t.Helper()
	dir := filepath.Join(home, "credentials")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "kimi-code.json"), []byte(`{"access_token":"`+token+`"}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestKimiRenewOnceAcrossConcurrentRequests(t *testing.T) {
	home := t.TempDir()
	writeKimiLogin(t, home, "expired")
	cli := filepath.Join(home, "kimi")
	if err := os.WriteFile(cli, []byte(`#!/bin/sh
set -eu
[ "$KIMI_CODE_HOME/kimi" = "$0" ]
[ "$*" = "session list --json --limit 1" ]
[ -z "$(ls -A)" ]
echo run >> "$KIMI_CODE_HOME/calls"
echo '{"access_token":"renewed"}' > "$KIMI_CODE_HOME/credentials/kimi-code.json"
`), 0o700); err != nil {
		t.Fatal(err)
	}

	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/usages" {
			t.Errorf("unexpected request for %s", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer renewed" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"usages":{"limit_5h":{"used_ratio":"0.4"}}}`))
	}))
	defer srv.Close()
	p := &Kimi{Home: home, Cmd: cli, BaseURL: srv.URL}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			s, err := p.Quota(t.Context())
			if err != nil || len(s.Windows) != 1 || s.Windows[0].UsedPercent != 40 {
				t.Errorf("snapshot = %+v, err = %v", s, err)
			}
		})
	}
	wg.Wait()
	if calls, err := os.ReadFile(filepath.Join(home, "calls")); err != nil || string(calls) != "run\n" || requests.Load() != 2 {
		t.Fatalf("CLI calls = %q, err = %v, requests = %d", calls, err, requests.Load())
	}
}

func TestKimiUnavailableAndLoginChange(t *testing.T) {
	for _, tc := range []struct {
		code int
		note string
	}{
		{401, "kimi login"},
		{403, "does not have access"},
		{503, "temporarily unavailable"},
	} {
		t.Run(http.StatusText(tc.code), func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Header.Get("Authorization") != "Bearer new" {
					http.Error(w, "private detail", tc.code)
					return
				}
				if r.URL.Path == "/usages" {
					_, _ = w.Write([]byte(`{}`))
				} else {
					_, _ = w.Write([]byte(`{"user_level_name":"Example"}`))
				}
			}))
			defer srv.Close()
			p := &Kimi{Home: t.TempDir(), BaseURL: srv.URL, Cmd: filepath.Join(t.TempDir(), "missing-cli")}
			writeKimiLogin(t, p.Home, "first")
			for range 2 {
				s, err := p.Quota(t.Context())
				if err != nil || s.Title != "Kimi Code" || !strings.Contains(s.Note, tc.note) ||
					strings.Contains(s.Note, "private detail") || len(s.Windows) != 0 || s.Plan != "" {
					t.Fatalf("snapshot = %+v, err = %v", s, err)
				}
			}
			if requests.Load() != 1 || time.Until(p.cacheUntil) > time.Minute {
				t.Fatal("errors should be cached briefly")
			}

			writeKimiLogin(t, p.Home, "new")
			s, err := p.Quota(t.Context())
			if err != nil || s.Plan != "Example" || s.Note == "" || len(s.Windows) != 0 {
				t.Fatalf("empty usage = %+v, err = %v", s, err)
			}
			writeKimiLogin(t, p.Home, "another")
			s, err = p.Quota(t.Context())
			if err != nil || s.Plan != "" || !strings.Contains(s.Note, tc.note) {
				t.Fatalf("wrong cached plan = %+v, err = %v", s, err)
			}
		})
	}
}

func TestKimiExplicitHomeDoesNotFallBack(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("KIMI_CODE_HOME", filepath.Join(home, "custom"))
	writeKimiLogin(t, filepath.Join(home, ".kimi"), "other")
	p := &Kimi{BaseURL: "http://127.0.0.1:1"}
	if _, err := p.Quota(t.Context()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected no managed credentials, got %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.Quota(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}
