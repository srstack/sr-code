package quota

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestParseDeepSeekBalance(t *testing.T) {
	snap, err := parseDeepSeekBalance([]byte(`{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"43.86","granted_balance":"0.00","topped_up_balance":"43.86"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if snap.Title != "DeepSeek Harness" || snap.Plan != "API key" || snap.Extra == nil ||
		snap.Extra.Remaining == nil || *snap.Extra.Remaining != 43.86 || snap.Extra.Currency != "CNY" {
		t.Fatalf("snapshot = %+v", snap)
	}
	if snap.Note != "Topped up 43.86 CNY · Granted 0.00 CNY" {
		t.Fatalf("note = %q", snap.Note)
	}
}

func TestDeepSeekProviderUsesStoredRefAndEndpoint(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".credentials.yaml"),
		[]byte("version: 1\nrefs:\n  DEEPSEEK_API_KEY: sk-from-file\nrecords: {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DEEPSEEK_API_KEY", "sk-from-env")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/user/balance" || r.Header.Get("Authorization") != "Bearer sk-from-file" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"12.5","granted_balance":"0.00","topped_up_balance":"12.5"}]}`))
	}))
	defer srv.Close()
	p := &DeepSeek{Home: dir, BaseURL: srv.URL, TTL: 1}
	snap, err := p.Quota(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if snap.Extra == nil || snap.Extra.Remaining == nil || *snap.Extra.Remaining != 12.5 {
		t.Fatalf("snapshot = %+v", snap)
	}
}
