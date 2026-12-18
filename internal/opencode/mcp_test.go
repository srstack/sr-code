package opencode

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/core"
	"github.com/nexustar/usher/internal/jsonl"
)

func TestWorkspaceToolLifetime(t *testing.T) {
	for _, mode := range []string{"shared", "existing", "disabled", "unsupported", "shutdown"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("XDG_STATE_HOME", dir)
			cwd := filepath.Join(dir, "one & two")
			var gets, puts, deletes atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("location[directory]") != cwd {
					t.Errorf("wrong location %s", r.URL)
				}
				switch r.Method + " " + r.URL.Path {
				case "GET /api/mcp":
					count := gets.Add(1)
					switch {
					case mode == "unsupported":
						http.NotFound(w, r)
					case mode == "existing":
						_, _ = w.Write([]byte(`{"data":[{"name":"srcode","status":{"status":"disabled"}}]}`))
					case count == 1:
						_, _ = w.Write([]byte(`{"data":[{"name":"other"}]}`))
					case count == 2:
						_, _ = w.Write([]byte(`{"data":[{"name":"srcode","status":{"status":"pending"}}]}`))
					default:
						_, _ = w.Write([]byte(`{"data":[{"name":"srcode","status":{"status":"connected"}}]}`))
					}
				case "PUT " + mcpPath:
					puts.Add(1)
					var body struct {
						Config struct {
							Command     []string
							Type, Cwd   string
							Environment map[string]string
							Codemode    *bool
						}
					}
					err := json.NewDecoder(r.Body).Decode(&body)
					c := body.Config
					if err != nil || c.Cwd != cwd || c.Type != "local" || len(c.Command) != 2 || c.Command[0] != "/bin/srcode" || c.Command[1] != "mcp-stdio" || c.Environment["USHER_HOOK_SOCK"] != "/tmp/test.sock" || c.Codemode == nil || *c.Codemode {
						t.Errorf("bad config %+v, err=%v", c, err)
					}
					w.WriteHeader(204)
				case "DELETE " + mcpPath:
					deletes.Add(1)
					w.WriteHeader(204)
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL)
					w.WriteHeader(400)
				}
			}))
			defer srv.Close()
			if err := os.MkdirAll(filepath.Dir(v2ServicePath()), 0700); err != nil {
				t.Fatal(err)
			}
			data, _ := json.Marshal(v2Service{URL: srv.URL})
			if err := os.WriteFile(v2ServicePath(), data, 0600); err != nil {
				t.Fatal(err)
			}
			rt := NewAPIRuntime("true", dir, nil, nil, nil)
			if mode != "disabled" {
				rt.SetSRCodeTools("/bin/srcode", "/tmp/test.sock")
			}
			release := rt.acquireTools(t.Context(), cwd)
			other := rt.acquireTools(t.Context(), cwd+"/")
			release()
			if deletes.Load() != 0 {
				t.Fatal("removed a shared server")
			}
			if mode == "shutdown" {
				rt.Shutdown()
				if deletes.Load() != 1 {
					t.Fatal("leaked server on shutdown")
				}
			}
			other()
			rt.Shutdown()
			wantGet, wantWrite := int32(3), int32(1)
			if mode == "existing" || mode == "unsupported" {
				wantGet, wantWrite = 1, 0
			}
			if mode == "disabled" {
				wantGet, wantWrite = 0, 0
			}
			if gets.Load() != wantGet || puts.Load() != wantWrite || deletes.Load() != wantWrite {
				t.Fatalf("GET=%d PUT=%d DELETE=%d", gets.Load(), puts.Load(), deletes.Load())
			}
		})
	}
}

func TestWorkspaceImageEvents(t *testing.T) {
	turn := apiTurn{id: "s", path: filepath.Join(t.TempDir(), "log"), out: make(chan backend.Event, 8), toolIDs: map[string]string{}, toolInputs: map[string]json.RawMessage{}}
	for _, ev := range []sseEvent{
		{Type: "session.tool.input.started", Data: json.RawMessage(`{"sessionID":"s","id":"a","name":"srcode_show_image"}`)},
		{Type: "session.tool.called", Data: json.RawMessage(`{"sessionID":"s","id":"a","input":{"file_path":"plot.png"}}`)},
		{Type: "session.tool.success", Data: json.RawMessage(`{"sessionID":"s","id":"a","content":[{"type":"text","text":"ok"}]}`)},
	} {
		if !turn.handleEvent(t.Context(), ev) {
			t.Fatal(ev.Type)
		}
	}
	if len(turn.out) != 2 {
		t.Fatalf("expected one call/result pair, got %d events", len(turn.out))
	}
	turns, _, err := jsonl.ReadTurns(turn.path, 0)
	if err != nil || len(turns) != 1 || len(turns[0].Parts) != 1 {
		t.Fatalf("shadow: %+v err %v", turns, err)
	}
	part := turns[0].Parts[0]
	if !core.IsImageTool(part.ToolName) || part.ToolTarget != "plot.png" || part.Failed {
		t.Fatal(part)
	}
}
