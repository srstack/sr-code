package acp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestStringRequestIDClosesPermissionLoop exercises agy's ACP convention of
// string server→client request ids: the id must survive parsing and be echoed
// verbatim in the response.
func TestStringRequestIDClosesPermissionLoop(t *testing.T) {
	dir := t.TempDir()
	script := `printf '%s\n' '{"jsonrpc":"2.0","id":"1","method":"session/request_permission","params":{"sessionId":"s","options":[{"optionId":"allow","kind":"allow_once"}]}}'
IFS= read -r line
printf '%s\n' "$line" > resp.json
`
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	reqs := make(chan ServerRequest, 1)
	conn, err := Start(ctx, "sh", []string{"-c", script}, dir, nil, func(_ json.RawMessage, m ServerRequest) {
		reqs <- m
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	select {
	case m := <-reqs:
		if m.Method != "session/request_permission" || string(m.ID) != `"1"` {
			t.Fatalf("request = %+v id=%s", m, m.ID)
		}
		if err := conn.Respond(m.ID, map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": "allow"}}); err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for server request")
	}

	deadline := time.Now().Add(3 * time.Second)
	for {
		raw, err := os.ReadFile(filepath.Join(dir, "resp.json"))
		if err == nil && len(raw) > 0 {
			var got struct {
				ID     json.RawMessage `json:"id"`
				Result struct {
					Outcome struct {
						Outcome  string `json:"outcome"`
						OptionID string `json:"optionId"`
					} `json:"outcome"`
				} `json:"result"`
			}
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatalf("bad response %s: %v", raw, err)
			}
			if string(got.ID) != `"1"` || got.Result.Outcome.Outcome != "selected" || got.Result.Outcome.OptionID != "allow" {
				t.Fatalf("response = %s", raw)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for response file: %v", err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
