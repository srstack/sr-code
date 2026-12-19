package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/core"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

func onlyCreateDraft(t *testing.T, h *Hub) createDraft {
	t.Helper()
	h.createDraftsMu.Lock()
	defer h.createDraftsMu.Unlock()
	if len(h.createDrafts) != 1 {
		t.Fatalf("create drafts = %d, want 1", len(h.createDrafts))
	}
	for _, draft := range h.createDrafts {
		return *draft
	}
	return createDraft{}
}

func createAction(chat, user, messageID, kind, id string, form map[string]any) *callback.CardActionTriggerEvent {
	return &callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: user},
		Context:  &callback.Context{OpenChatID: chat, OpenMessageID: messageID},
		Action: &callback.CallBackAction{
			Value:     map[string]any{"k": kind, "id": id},
			FormValue: form,
		},
	}}
}

func TestCreateWizardCanonicalSession(t *testing.T) {
	f, r := &fakeLark{}, newFakeRouter()
	r.sessions["recent"] = core.Session{ID: "recent", Cwd: "/recent/project", LastInputAt: time.Now()}
	r.models["codex"] = []backend.Model{{
		ID: "gpt-test", DisplayName: "GPT Test", ThinkingLevels: []string{"low", "high"}, DefaultEffort: "high",
	}}
	h := newTestHub(t, f, r, testUser)

	h.HandleMessage(context.Background(), guestMentionMessage(testChat, testUser, "", "", "", "@_user_1 new", 1000, true))
	msgs := f.messages()
	if len(msgs) != 1 || msgs[0].kind != "card" || !strings.Contains(msgs[0].body, "/recent/project") || !strings.Contains(msgs[0].body, "select_static") {
		t.Fatalf("workspace card = %+v", msgs)
	}
	draft := onlyCreateDraft(t, h)
	if draft.Guest || draft.Owner != testUser || draft.Backend != "claude" {
		t.Fatalf("draft = %+v", draft)
	}

	unauthorized := h.HandleCardAction(context.Background(), createAction(testChat, "ou_mallory", "om_wizard", "n", draft.ID, map[string]any{
		"workspace": "/recent/project", "backend": "codex",
	}))
	if unauthorized.Toast == nil || unauthorized.Toast.Content != "expired or not authorized" || len(f.messages()) != 1 {
		t.Fatalf("unauthorized response = %+v, messages = %+v", unauthorized, f.messages())
	}

	next := h.HandleCardAction(context.Background(), createAction(testChat, testUser, "om_wizard", "n", draft.ID, map[string]any{
		"workspace": "/recent/project", "custom_workspace": "", "backend": "codex",
	}))
	if next.Card == nil {
		t.Fatalf("next response = %+v", next)
	}
	msgs = f.messages()
	if len(msgs) != 2 || msgs[1].kind != "update" || !strings.Contains(msgs[1].body, "gpt-test") || strings.Contains(msgs[1].body, "gpt-test#high") {
		t.Fatalf("model card = %+v", msgs)
	}
	reasoning := h.HandleCardAction(context.Background(), createAction(testChat, testUser, "om_wizard", "m", draft.ID, map[string]any{
		"model": "gpt-test",
	}))
	reasoningJSON, _ := json.Marshal(reasoning.Card.Data)
	if !strings.Contains(string(reasoningJSON), "gpt-test#high") || strings.Contains(string(reasoningJSON), "multiline_text") {
		t.Fatalf("reasoning card = %s", reasoningJSON)
	}
	prompt := h.HandleCardAction(context.Background(), createAction(testChat, testUser, "om_wizard", "r", draft.ID, map[string]any{
		"reasoning": "gpt-test#high",
	}))
	promptJSON, _ := json.Marshal(prompt.Card.Data)
	if !strings.Contains(string(promptJSON), "multiline_text") {
		t.Fatalf("prompt card = %s", promptJSON)
	}

	created := h.HandleCardAction(context.Background(), createAction(testChat, testUser, "om_wizard", "c", draft.ID, map[string]any{
		"prompt": "fix the bug",
	}))
	if created.Card == nil || len(r.started) != 1 {
		t.Fatalf("create response = %+v, started = %+v", created, r.started)
	}
	start := r.started[0]
	if start.backend != "codex" || start.cwd != "/recent/project" || start.initial != "fix the bug" || start.model != "gpt-test#high" {
		t.Fatalf("start = %+v", start)
	}
	root, ok := h.store.root("guest_1")
	if !ok || root != draft.Meta.id {
		t.Fatalf("root = %q, %v; want %q", root, ok, draft.Meta.id)
	}
	if _, guest := h.store.guestBinding("guest_1"); guest {
		t.Fatal("canonical wizard session marked as guest")
	}
	if len(h.createDrafts) != 0 {
		t.Fatal("completed draft was not removed")
	}

	h.HandleCardAction(context.Background(), createAction(testChat, testUser, "om_wizard", "c", draft.ID, map[string]any{
		"prompt": "duplicate",
	}))
	if len(r.started) != 1 {
		t.Fatalf("duplicate submission created another session: %+v", r.started)
	}
}

func TestCreateWizardGuestSession(t *testing.T) {
	f, r := &fakeLark{}, newFakeRouter()
	r.models["claude"] = []backend.Model{{ID: "sonnet-test"}}
	h := newTestHub(t, f, r, testUser)

	h.HandleMessage(context.Background(), guestMentionMessage("oc_foreign", testUser, "", "", "", "@_user_1 新建", 2000, true))
	draft := onlyCreateDraft(t, h)
	if !draft.Guest || draft.Chat != "oc_foreign" {
		t.Fatalf("guest draft = %+v", draft)
	}
	h.HandleCardAction(context.Background(), createAction("oc_foreign", testUser, "om_guest_wizard", "n", draft.ID, map[string]any{
		"workspace": "/tmp", "custom_workspace": "", "backend": "claude",
	}))
	h.HandleCardAction(context.Background(), createAction("oc_foreign", testUser, "om_guest_wizard", "m", draft.ID, map[string]any{
		"model": "default",
	}))
	h.HandleCardAction(context.Background(), createAction("oc_foreign", testUser, "om_guest_wizard", "r", draft.ID, map[string]any{
		"reasoning": "default",
	}))
	h.HandleCardAction(context.Background(), createAction("oc_foreign", testUser, "om_guest_wizard", "c", draft.ID, map[string]any{
		"prompt": "summarize this",
	}))

	if len(r.started) != 1 || r.started[0].model != "" || r.started[0].initial != "summarize this" {
		t.Fatalf("guest start = %+v", r.started)
	}
	binding, ok := h.store.guestBinding("guest_1")
	if !ok || binding.Chat != "oc_foreign" || binding.Root != draft.Meta.id || binding.WMTime != 2000 {
		t.Fatalf("guest binding = %+v, %v", binding, ok)
	}
}

func TestCreateWizardTrustedWorkspaces(t *testing.T) {
	f, r := &fakeLark{}, newFakeRouter()
	r.sessions["recent"] = core.Session{ID: "recent", Cwd: "/untrusted/recent"}
	r.models["codex"] = []backend.Model{{ID: "gpt-test"}}
	h := newTestHub(t, f, r, testUser)
	h.trustedWorkspaces = []string{"/trusted/one", "/trusted/two"}

	h.HandleMessage(context.Background(), guestMentionMessage(testChat, testUser, "", "", "", "@_user_1 new", 1000, true))
	draft := onlyCreateDraft(t, h)
	msgs := f.messages()
	if !draft.Restricted || draft.Cwd != "/trusted/one" || strings.Contains(msgs[0].body, "custom_workspace") || strings.Contains(msgs[0].body, "/untrusted/recent") {
		t.Fatalf("restricted card = %+v, draft = %+v", msgs, draft)
	}
	response := h.HandleCardAction(context.Background(), createAction(testChat, testUser, "om_wizard", "n", draft.ID, map[string]any{
		"workspace": "/trusted/one", "custom_workspace": "/untrusted/recent", "backend": "codex",
	}))
	if response.Toast == nil || response.Toast.Content != "workspace is not trusted" || len(f.messages()) != 1 {
		t.Fatalf("untrusted selection response = %+v, messages = %+v", response, f.messages())
	}
	h.HandleCardAction(context.Background(), createAction(testChat, testUser, "om_wizard", "n", draft.ID, map[string]any{
		"workspace": "/trusted/two", "custom_workspace": "", "backend": "codex",
	}))
	if len(f.messages()) != 2 {
		t.Fatalf("trusted selection did not advance: %+v", f.messages())
	}
}

func TestGuestFlagsRejectUntrustedWorkspace(t *testing.T) {
	f, r := &fakeLark{}, newFakeRouter()
	h := newTestHub(t, f, r, testUser)
	h.trustedWorkspaces = []string{"/trusted"}
	h.HandleMessage(context.Background(), guestMentionMessage("oc_foreign", testUser, "", "", "", "@_user_1 --cwd /untrusted do it", 1000, true))
	if len(r.started) != 0 {
		t.Fatalf("untrusted guest session started: %+v", r.started)
	}
	msgs := f.messages()
	if len(msgs) != 1 || !strings.Contains(msgs[0].body, "workspace is not trusted") {
		t.Fatalf("rejection = %+v", msgs)
	}
}

func TestCreateSubmitHasFormComponentName(t *testing.T) {
	for _, kind := range []string{"n", "m", "r", "c"} {
		submit := createSubmit("Submit", decisionValue{Kind: kind, ID: "draft"})
		if submit["name"] != "submit_"+kind || submit["form_action_type"] != "submit" {
			t.Errorf("submit %q = %+v", kind, submit)
		}
	}
}

func TestCreateModelOptions(t *testing.T) {
	options := createModelOptions([]backend.Model{
		{ID: "plain"},
		{ID: "reasoning", ThinkingLevels: []string{"low", "high"}},
		{ID: "configured", CurrentOnly: true},
	})
	if len(options) != 3 {
		t.Fatalf("options = %+v", options)
	}
	for _, option := range options {
		if strings.Contains(option.Value, "configured") {
			t.Fatalf("current-only model exposed: %+v", options)
		}
	}
	if options[0].Value != "default" || options[1].Value != "plain" || options[2].Value != "reasoning" {
		t.Fatalf("options = %+v", options)
	}
}

func TestCreateReasoningOptions(t *testing.T) {
	draft := &createDraft{Model: "reasoning", Models: []backend.Model{{
		ID: "reasoning", ThinkingLevels: []string{"low", "high"},
	}}}
	options := createReasoningOptions(draft)
	if len(options) != 3 || options[0].Value != "reasoning" || options[1].Value != "reasoning#low" || options[2].Value != "reasoning#high" {
		t.Fatalf("reasoning options = %+v", options)
	}
}

func TestAgentDisplayNames(t *testing.T) {
	want := map[string]string{
		"agy": "Antigravity", "claude": "Claude Code", "codex": "Codex",
		"dsh": "DeepSeek Harness", "kimi": "Kimi Code", "kiro": "Kiro", "opencode2": "OpenCode",
	}
	for backendName, label := range want {
		if got := agentDisplayName(backendName); got != label {
			t.Errorf("agentDisplayName(%q) = %q, want %q", backendName, got, label)
		}
	}
}
