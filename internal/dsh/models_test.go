package dsh

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/acpsession"
	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/core"
)

// Run the test executable as an ACP peer. Its reply states the settings
// that were in force when session/prompt actually reached the process.
func testCommand(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("DSH_TEST_PEER", exe)
	path := filepath.Join(t.TempDir(), "dsh")
	if err := os.WriteFile(path, []byte("#!/bin/sh\nexec \"$DSH_TEST_PEER\" -test.run=^TestDSHPeer$\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDSHPeer(t *testing.T) {
	if os.Getenv("DSH_TEST_PEER") == "" {
		t.Skip("ACP test process")
	}
	const flash = `["deepseek-official","flash"]`
	const pro = `["deepseek-official","pro"]`
	const legacy = `["deepseek-official","legacy"]`
	model, effort := legacy, "high"
	write := json.NewEncoder(os.Stdout)
	lines := bufio.NewScanner(os.Stdin)
	for lines.Scan() {
		var msg struct {
			ID     int
			Method string
			Params struct{ ConfigID, Value string }
		}
		if err := json.Unmarshal(lines.Bytes(), &msg); err != nil {
			t.Fatal(err)
		}
		res := map[string]any{}
		switch msg.Method {
		case "session/new":
			res["sessionId"] = "new"
		case "session/resume":
			model, effort = flash, "low"
		case "session/set_config_option":
			switch msg.Params.ConfigID {
			case "model":
				if msg.Params.Value == flash {
					model, effort = flash, "low"
				}
				if msg.Params.Value == pro {
					model, effort = pro, "high"
				}
			case "reasoning_effort":
				if msg.Params.Value != "refused" {
					effort = msg.Params.Value
				}
			}
		case "session/prompt":
			update := map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]string{"type": "text", "text": model + "#" + effort}}
			write.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "new", "update": update}})
			res["stopReason"] = "end_turn"
		}
		if msg.Method == "session/new" || msg.Method == "session/resume" || msg.Method == "session/set_config_option" {
			choices := []acpsession.Choice{{Value: flash, Name: "Flash"}, {Value: pro, Name: "Pro"}}
			if model == legacy {
				choices = append(choices, acpsession.Choice{Value: legacy, Name: "Legacy"})
			}
			levels := []acpsession.Choice{{Value: "high"}, {Value: "max"}, {Value: "refused"}}
			if model == flash {
				levels = []acpsession.Choice{{Value: "off"}, {Value: "low"}}
			}
			res["configOptions"] = []acpsession.ConfigOption{
				{ID: "model", Current: model, Options: []acpsession.Choice{{Group: "deepseek-official", Options: choices}}},
				{ID: "reasoning_effort", Current: effort, Options: levels},
			}
		}
		write.Encode(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": res})
	}
}

func TestModelCatalog(t *testing.T) {
	ctx := t.Context()
	c := ModelCatalog{Cmd: testCommand(t)}
	models, err := c.Models(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 3 || models[0].ID != "flash" || models[1].DisplayName != "Pro" || models[0].CurrentOnly || !models[2].CurrentOnly || !reflect.DeepEqual(models[0].ThinkingLevels, []string{"off", "low"}) {
		t.Fatalf("models=%+v", models)
	}
	if v, err := c.DefaultModel(ctx); err != nil || v != "legacy" {
		t.Fatalf("default model %q: %v", v, err)
	}
	if v, err := c.DefaultEffort(ctx, "flash"); err != nil || v != "low" {
		t.Fatalf("default effort %q: %v", v, err)
	}
	for _, v := range []string{"pro#max", "flash#off", "legacy#high", "default", ""} {
		if err := c.ValidateModel(ctx, v); err != nil {
			t.Errorf("%q: %v", v, err)
		}
	}
	for _, v := range []string{"invalid", "flash#max", "pro#low", "flash#"} {
		if err := c.ValidateModel(ctx, v); err == nil {
			t.Errorf("accepted %q", v)
		}
	}
}

func TestSetModelBeforeNewWarmAndResumedPrompts(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	r := NewRuntime(testCommand(t), nil, nil)
	defer r.Shutdown()
	dir := t.TempDir()
	check := func(ch <-chan backend.Event, model, effort string) {
		t.Helper()
		var rt core.SessionRuntime
		var answer string
		for ev := range ch {
			switch ev.Type {
			case backend.EventRuntime:
				if err := json.Unmarshal(ev.Raw, &rt); err != nil {
					t.Fatal(err)
				}
			case backend.EventPart:
				answer = decodePartEvent(t, ev).Content
			case backend.EventError:
				t.Fatalf("error %s", ev.Raw)
			}
		}
		if rt.Model != model || rt.Effort != effort || answer != `["deepseek-official","`+model+`"]#`+effort {
			t.Fatalf("runtime=%+v answer=%q", rt, answer)
		}
	}
	id, ch, err := r.Start(ctx, backend.StartRequest{Cwd: dir, Prompt: "first", Model: "pro#max"})
	if err != nil {
		t.Fatal(err)
	}
	check(ch, "pro", "max")
	for _, bad := range []string{"pro#off", "unknown", "pro#refused"} {
		if ch, err := r.SendWithModel(ctx, id, "must not run", dir, bad); err == nil || ch != nil || r.Has(id) {
			t.Fatalf("bad selection %q: %v", bad, err)
		}
	}
	ch, err = r.SendWithModel(ctx, id, "second", dir, "flash#off")
	if err != nil {
		t.Fatal(err)
	}
	check(ch, "flash", "off")
	ch, err = r.Send(ctx, id, "continue", dir)
	if err != nil {
		t.Fatal(err)
	}
	check(ch, "flash", "off")
	if err := r.Kill(id); err != nil {
		t.Fatal(err)
	}
	ch, err = r.SendWithModel(ctx, id, "resumed", dir, "pro#max")
	if err != nil {
		t.Fatal(err)
	}
	check(ch, "pro", "max")
}
