package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/broker"
	"github.com/nexustar/usher/internal/discovery"
	"github.com/nexustar/usher/internal/hook"
	"github.com/nexustar/usher/internal/router"
	"github.com/nexustar/usher/internal/sessionmeta"
	"github.com/nexustar/usher/internal/transcript"
)

type attachmentRuntime struct {
	stubRuntime
	prompt   string
	onPrompt func() error
}

func (rt *attachmentRuntime) Start(_ context.Context, r backend.StartRequest) (string, <-chan backend.Event, error) {
	r.PrepareSession("new")
	if rt.onPrompt != nil {
		if err := rt.onPrompt(); err != nil {
			return "", nil, err
		}
	}
	rt.prompt = r.Prompt
	ch := make(chan backend.Event)
	close(ch)
	return "new", ch, nil
}

func TestImageOnlyFirstPrompt(t *testing.T) {
	dir := t.TempDir()
	rt := new(attachmentRuntime)
	d, err := discovery.NewMulti(nil, discovery.NewClaudeSource(dir))
	if err != nil {
		t.Fatal(err)
	}
	r := router.New(d, map[string]backend.Backend{"claude": {Runtime: rt, Transcript: transcript.Claude{}}}, "claude", broker.New(), hook.New(""), sessionmeta.New(filepath.Join(dir, "meta.json"), 0), nil)
	s := &Server{router: r, attachmentsDir: filepath.Join(dir, "uploads")}
	post := func(cwd string) int {
		var buf bytes.Buffer
		w := multipart.NewWriter(&buf)
		session, _ := json.Marshal(createSessionRequest{Cwd: cwd, Backend: "claude", AutoApprove: true})
		if err := w.WriteField("session", string(session)); err != nil {
			t.Fatal(err)
		}
		for _, v := range []string{"first", "second"} {
			part, err := w.CreateFormFile("file", "image.png")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = part.Write([]byte(v)); err != nil {
				t.Fatal(err)
			}
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/sessions", &buf)
		req.Header.Set("Content-Type", w.FormDataContentType())
		rec := httptest.NewRecorder()
		s.handleCreateSession(rec, req)
		return rec.Code
	}
	if code := post(""); code != 400 {
		t.Fatalf("invalid cwd: %d", code)
	}
	entries, err := os.ReadDir(s.attachmentsDir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("failed start left files: %v %v", entries, err)
	}
	if code := post(dir); code != 202 {
		t.Fatalf("create session: %d", code)
	}
	if !r.IsAutoApprove("new") {
		t.Fatal("multipart session lost Auto selection")
	}
	deadline := time.Now().Add(time.Second)
	for r.SendState("new").Active != "" {
		if time.Now().After(deadline) {
			t.Fatal("initial turn still running")
		}
		time.Sleep(time.Millisecond)
	}
	refs := strings.Split(rt.prompt, "\n")
	if len(refs) != 2 {
		t.Fatalf("prompt %q", rt.prompt)
	}
	for i, v := range []string{"first", "second"} {
		path := strings.TrimSuffix(strings.TrimPrefix(refs[i], "[file: "), "]")
		data, err := os.ReadFile(path)
		if err != nil || string(data) != v {
			t.Fatalf("upload %d: %s %v", i, data, err)
		}
		params := url.Values{"batch": {filepath.Base(filepath.Dir(path))}, "name": {filepath.Base(path)}}
		for _, id := range []string{"new", "other"} {
			rec := httptest.NewRecorder()
			s.serveUploadImage(rec, httptest.NewRequest("GET", "/image?"+params.Encode(), nil), id, true)
			if id == "new" && (rec.Code != 200 || rec.Body.String() != v || rec.Header().Get("Content-Type") != "image/png") {
				t.Fatalf("preview %d: %d %s", i, rec.Code, rec.Body)
			}
			if id != "new" && rec.Code != 404 {
				t.Fatal("cross-session image")
			}
		}
	}
}

func TestNewSessionApproval(t *testing.T) {
	for _, tc := range []struct {
		name, choice string
		auto, fail   bool
	}{
		{"auto", `,"auto_approve":true`, true, false},
		{"ask", `,"auto_approve":false`, false, false},
		{"legacy client", "", false, false},
		{"failed first send", `,"auto_approve":true`, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			d, err := discovery.NewMulti(nil, discovery.NewClaudeSource(dir))
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "approvals.json")
			h := hook.New(path)
			h.SetAutoApprove("existing", true)
			var sent bool
			rt := &attachmentRuntime{onPrompt: func() error {
				sent = true
				got, ok := h.QuickDecide(hook.Event{SessionID: "new", ToolName: "Bash"})
				if ok != tc.auto || ok && got.Behavior != "allow" {
					t.Fatalf("first call got %+v, decided=%v", got, ok)
				}
				if _, ok := h.QuickDecide(hook.Event{SessionID: "new", ToolName: "AskUserQuestion"}); ok {
					t.Error("question was auto-answered")
				}
				if tc.fail {
					return errors.New("cannot send")
				}
				return nil
			}}
			r := router.New(d, map[string]backend.Backend{"claude": {Runtime: rt, Transcript: transcript.Claude{}}}, "claude", broker.New(), h, sessionmeta.New(filepath.Join(dir, "meta.json"), 0), nil)
			s := &Server{router: r}
			req := httptest.NewRequest(http.MethodPost, "/api/sessions", strings.NewReader(`{"cwd":"`+dir+`","initial_message":"hello"`+tc.choice+`}`))
			rec := httptest.NewRecorder()
			s.handleCreateSession(rec, req)
			want := http.StatusAccepted
			if tc.fail {
				want = http.StatusBadRequest
			}
			if !sent || rec.Code != want {
				t.Fatalf("sent=%v status=%d body=%s", sent, rec.Code, rec.Body)
			}
			saved := hook.New(path)
			if saved.IsAutoApprove("new") != (tc.auto && !tc.fail) || !saved.IsAutoApprove("existing") || saved.IsAutoApprove("other") {
				t.Fatal("incorrect persisted session policy")
			}
			r.SetAutoApprove("new", false)
			if hook.New(path).IsAutoApprove("new") {
				t.Fatal("manual Ask did not persist")
			}
		})
	}
}

func TestUploadPreviewScope(t *testing.T) {
	s := &Server{attachmentsDir: t.TempDir()}
	for _, batch := range []string{"chat-a", "s"} {
		dir := filepath.Join(s.attachmentsDir, batch)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		for _, file := range []string{"photo.JPG", "unsafe.svg"} {
			if err := os.WriteFile(filepath.Join(dir, file), []byte("sample"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(filepath.Join(dir, "photo.JPG"), filepath.Join(dir, "link.png")); err != nil {
			t.Fatal(err)
		}
	}
	for _, tt := range []struct {
		id, batch, name string
		code            int
	}{
		{"s", "s", "photo.JPG", 200}, {"chat-a", "chat-a", "photo.JPG", 200},
		{"s", "chat-a", "photo.JPG", 404}, {"chat-a", "s", "photo.JPG", 404},
		{"s", "s", "link.png", 404}, {"s", "s", "unsafe.svg", 403},
		{"s", "s", "../chat-a/photo.JPG", 404}, {"s", "../s", "photo.JPG", 404},
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", "/image?batch="+tt.batch+"&name="+tt.name, nil)
		s.serveUploadImage(rec, req, tt.id, tt.id == "s")
		if rec.Code != tt.code {
			t.Fatalf("%+v: %d", tt, rec.Code)
		}
	}
}
