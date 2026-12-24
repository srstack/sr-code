package dsh

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// Set SRCODE_TEST_DSH to a dsh launcher. Run the real agent against a
// loopback-only model fixture without opening any existing session.
func TestDSHNativeInsertion(t *testing.T) {
	cmd := os.Getenv("SRCODE_TEST_DSH")
	if cmd == "" {
		t.Skip("set SRCODE_TEST_DSH to test a local dsh installation")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	inputs := make(chan string, 8)
	proceed := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		if !strings.HasSuffix(r.URL.Path, "/messages") {
			http.NotFound(w, r)
			return
		}
		select {
		case inputs <- string(body):
		case <-ctx.Done():
			return
		}
		select {
		case <-proceed:
		case <-ctx.Done():
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, s := range []string{
			`"message_start","message":{"id":"msg_a","type":"message","role":"assistant","model":"deepseek-v4-flash","content":[],"usage":{"input_tokens":10,"output_tokens":1}}`,
			`"content_block_start","index":0,"content_block":{"type":"text","text":""}`,
			`"content_block_delta","index":0,"delta":{"type":"text_delta","text":"OK"}`,
			`"content_block_stop","index":0`,
			`"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":2}`,
			`"message_stop"`,
		} {
			fmt.Fprintf(w, "event: %s\ndata: {\"type\":%s}\n\n", strings.Trim(strings.SplitN(s, ",", 2)[0], "\""), s)
		}
	}))
	defer srv.Close()
	defer cancel()
	t.Setenv("DSH_HOME", t.TempDir())
	t.Setenv("DEEPSEEK_API_KEY", "local-test")
	t.Setenv("DEEPSEEK_BASE_URL", srv.URL)
	cwd := t.TempDir()
	conn, inject, err := openWithSteering(ctx, cmd, profile.Args, cwd, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if inject == nil {
		t.Fatal("no steering channel")
	}
	id, err := conn.SessionNew(ctx, cwd)
	if err != nil {
		t.Fatal(err)
	}
	if inject(ctx, id, "do not start") == nil {
		t.Fatal("idle session accepted an insertion")
	}
	done := make(chan error, 1)
	go func() { _, err := conn.Prompt(ctx, id, "test original"); done <- err }()
	select {
	case input := <-inputs:
		if !strings.Contains(input, "test original") {
			t.Fatal("missing first prompt")
		}
	case err := <-done:
		t.Fatalf("early exit: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := inject(ctx, id, "added while running"); err != nil {
		t.Fatal(err)
	}
	close(proceed)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case input := <-inputs:
		if strings.Count(input, "added while running") != 1 {
			t.Fatal("insert not delivered exactly once")
		}
	default:
		t.Fatal("no follow-up step")
	}
}
