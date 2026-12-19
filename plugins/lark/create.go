package main

import (
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nexustar/usher/internal/backend"
	"github.com/nexustar/usher/internal/core"
	"github.com/nexustar/usher/internal/imutil"

	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
)

const (
	createDraftTTL         = 30 * time.Minute
	createWorkspaceCap     = 10
	createModelOptionCap   = 100
	createDefaultSelection = "default"
)

type createDraft struct {
	ID         string
	Chat       string
	Owner      string
	Meta       guestMeta
	Guest      bool
	Restricted bool
	Cwd        string
	Backend    string
	Model      string
	Models     []backend.Model
	Reasoning  string
	Creating   bool
	Updated    time.Time
}

func isCreateCommand(text string) bool {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "new", "/new", "new session", "/new-session", "新建":
		return true
	default:
		return false
	}
}

func (h *Hub) startCreateWizard(ctx context.Context, chat string, meta guestMeta, owner string) {
	backends := h.router.Backends()
	if len(backends) == 0 {
		_, _ = h.lark.ReplyText(ctx, meta.id, "⚠️ No agents are available for new sessions.")
		return
	}
	workspaces := recentWorkspaces(h.router.ListSessions(), h.defaultCwd)
	if h.trustedWorkspaces != nil {
		workspaces = slices.Clone(h.trustedWorkspaces)
	}
	if len(workspaces) == 0 {
		_, _ = h.lark.ReplyText(ctx, meta.id, "⚠️ No trusted workspaces are configured.")
		return
	}
	draft := &createDraft{
		ID:         rand.Text(),
		Chat:       chat,
		Owner:      owner,
		Meta:       meta,
		Guest:      chat != h.chat,
		Restricted: h.trustedWorkspaces != nil,
		Cwd:        workspaces[0],
		Backend:    backends[0],
		Model:      createDefaultSelection,
		Reasoning:  createDefaultSelection,
		Updated:    time.Now(),
	}
	h.putCreateDraft(draft)
	if _, err := h.lark.ReplyCard(ctx, meta.id, cardJSON(createWorkspaceCard(draft, workspaces, backends))); err != nil {
		h.deleteCreateDraft(draft.ID)
		h.logger.Warn("lark: send create wizard", "err", err)
	}
}

func recentWorkspaces(sessions []core.Session, defaultCwd string) []string {
	out := make([]string, 0, createWorkspaceCap)
	seen := map[string]bool{}
	add := func(path string) {
		path = strings.TrimSpace(path)
		if path == "" || seen[path] || len(out) >= createWorkspaceCap {
			return
		}
		seen[path] = true
		out = append(out, path)
	}
	add(defaultCwd)
	for _, sess := range sessions {
		add(sess.Cwd)
	}
	return out
}

func (h *Hub) putCreateDraft(draft *createDraft) {
	h.createDraftsMu.Lock()
	defer h.createDraftsMu.Unlock()
	now := time.Now()
	for id, existing := range h.createDrafts {
		if now.Sub(existing.Updated) > createDraftTTL {
			delete(h.createDrafts, id)
		}
	}
	h.createDrafts[draft.ID] = draft
}

func (h *Hub) createDraftForOperator(id string, req *callback.CardActionTriggerRequest) (createDraft, bool) {
	h.createDraftsMu.Lock()
	defer h.createDraftsMu.Unlock()
	draft, ok := h.createDrafts[id]
	if !ok || draft.Creating || time.Since(draft.Updated) > createDraftTTL {
		delete(h.createDrafts, id)
		return createDraft{}, false
	}
	if req == nil || req.Context == nil || req.Operator == nil || req.Context.OpenChatID != draft.Chat || req.Operator.OpenID != draft.Owner {
		return createDraft{}, false
	}
	if len(h.allowed) > 0 && !h.allowed[draft.Owner] {
		return createDraft{}, false
	}
	return *draft, true
}

func (h *Hub) updateCreateDraft(id, cwd, backendName string) {
	h.createDraftsMu.Lock()
	defer h.createDraftsMu.Unlock()
	if draft, ok := h.createDrafts[id]; ok {
		draft.Cwd = cwd
		draft.Backend = backendName
		draft.Updated = time.Now()
	}
}

func (h *Hub) updateCreateDraftModels(id string, models []backend.Model) {
	h.createDraftsMu.Lock()
	defer h.createDraftsMu.Unlock()
	if draft, ok := h.createDrafts[id]; ok {
		draft.Models = models
		draft.Updated = time.Now()
	}
}

func (h *Hub) updateCreateDraftModel(id, model string) {
	h.createDraftsMu.Lock()
	defer h.createDraftsMu.Unlock()
	if draft, ok := h.createDrafts[id]; ok {
		draft.Model = model
		draft.Updated = time.Now()
	}
}

func (h *Hub) updateCreateDraftReasoning(id, reasoning string) {
	h.createDraftsMu.Lock()
	defer h.createDraftsMu.Unlock()
	if draft, ok := h.createDrafts[id]; ok {
		draft.Reasoning = reasoning
		draft.Updated = time.Now()
	}
}

func (h *Hub) claimCreateDraft(id string) (createDraft, bool) {
	h.createDraftsMu.Lock()
	defer h.createDraftsMu.Unlock()
	draft, ok := h.createDrafts[id]
	if !ok || draft.Creating || time.Since(draft.Updated) > createDraftTTL {
		return createDraft{}, false
	}
	draft.Creating = true
	draft.Updated = time.Now()
	return *draft, true
}

func (h *Hub) deleteCreateDraft(id string) {
	h.createDraftsMu.Lock()
	delete(h.createDrafts, id)
	h.createDraftsMu.Unlock()
}

func (h *Hub) hasCreateDraft(id string) bool {
	h.createDraftsMu.Lock()
	defer h.createDraftsMu.Unlock()
	draft, ok := h.createDrafts[id]
	return ok && !draft.Creating && time.Since(draft.Updated) <= createDraftTTL
}

func formString(values map[string]any, name string) string {
	value, _ := values[name].(string)
	return strings.TrimSpace(value)
}

func createSelect(name, placeholder, initial string, options []createOption) obj {
	items := make(arr, 0, len(options))
	for _, option := range options {
		items = append(items, obj{"text": plainText(option.Label), "value": option.Value})
	}
	return obj{
		"tag":            "select_static",
		"name":           name,
		"required":       true,
		"placeholder":    plainText(placeholder),
		"initial_option": initial,
		"options":        items,
	}
}

func createInput(name, placeholder string, multiline, required bool) obj {
	input := obj{
		"tag":         "input",
		"name":        name,
		"required":    required,
		"placeholder": plainText(placeholder),
	}
	if multiline {
		input["input_type"] = "multiline_text"
		input["rows"] = 4
	}
	return input
}

func createSubmit(label string, value decisionValue) obj {
	button := button(label, "primary", value)
	button["name"] = "submit_" + value.Kind
	button["form_action_type"] = "submit"
	return button
}

type createOption struct {
	Label string
	Value string
}

func createFormCard(draft *createDraft, title string, elements arr) obj {
	form := obj{"tag": "form", "name": "create_" + draft.ID, "elements": elements}
	return card(title, "blue", arr{
		form,
		button("Cancel", "default", decisionValue{Kind: "x", ID: draft.ID}),
	})
}

func agentDisplayName(name string) string {
	switch name {
	case "agy":
		return "Antigravity"
	case "claude":
		return "Claude Code"
	case "codex":
		return "Codex"
	case "dsh":
		return "DeepSeek Harness"
	case "kimi":
		return "Kimi Code"
	case "kiro":
		return "Kiro"
	case "opencode2":
		return "OpenCode"
	case "pi":
		return "Pi"
	default:
		return name
	}
}

func createWorkspaceCard(draft *createDraft, workspaces, backends []string) obj {
	workspaceOptions := make([]createOption, 0, len(workspaces))
	for _, workspace := range workspaces {
		workspaceOptions = append(workspaceOptions, createOption{Label: imutil.Truncate(workspace, 100), Value: workspace})
	}
	backendOptions := make([]createOption, 0, len(backends))
	for _, backendName := range backends {
		backendOptions = append(backendOptions, createOption{Label: agentDisplayName(backendName), Value: backendName})
	}
	elements := arr{
		markdownEl("**Workspace**"),
		createSelect("workspace", "Select a workspace", draft.Cwd, workspaceOptions),
	}
	if !draft.Restricted {
		elements = append(elements, createInput("custom_workspace", "Optional: another absolute path or ~/project", false, false))
	}
	elements = append(elements,
		markdownEl("**Agent**"),
		createSelect("backend", "Select an agent", draft.Backend, backendOptions),
		createSubmit("Continue", decisionValue{Kind: "n", ID: draft.ID}),
	)
	return createFormCard(draft, "New session · 1/4", elements)
}

func createModelOptions(models []backend.Model) []createOption {
	options := []createOption{{Label: "Default model", Value: createDefaultSelection}}
	for _, model := range models {
		if model.ID == "" || model.ID == createDefaultSelection || model.CurrentOnly {
			continue
		}
		name := model.DisplayName
		if name == "" {
			name = model.ID
		}
		options = append(options, createOption{Label: name, Value: model.ID})
		if len(options) >= createModelOptionCap {
			return options[:createModelOptionCap]
		}
	}
	return options
}

func selectedModel(draft *createDraft) (backend.Model, bool) {
	if draft.Model == createDefaultSelection {
		return backend.Model{}, true
	}
	for _, model := range draft.Models {
		if model.ID == draft.Model && !model.CurrentOnly {
			return model, true
		}
	}
	return backend.Model{}, false
}

func createReasoningOptions(draft *createDraft) []createOption {
	model, ok := selectedModel(draft)
	if !ok {
		return nil
	}
	if draft.Model == createDefaultSelection {
		return []createOption{{Label: "Agent default", Value: createDefaultSelection}}
	}
	options := []createOption{{Label: "Model default", Value: model.ID}}
	for _, effort := range model.ThinkingLevels {
		options = append(options, createOption{Label: effort, Value: model.ID + "#" + effort})
	}
	return options
}

func createModelDisplayName(draft *createDraft) string {
	model, ok := selectedModel(draft)
	if !ok || draft.Model == createDefaultSelection {
		return "Default model"
	}
	if model.DisplayName != "" {
		return model.DisplayName
	}
	return model.ID
}

func createModelCard(draft *createDraft, models []backend.Model, warning string) obj {
	options := createModelOptions(models)
	elements := arr{
		textDiv("Workspace: " + draft.Cwd + " · Agent: " + agentDisplayName(draft.Backend)),
	}
	if warning != "" {
		elements = append(elements, textDiv(warning))
	}
	elements = append(elements,
		markdownEl("**Model**"),
		createSelect("model", "Select a model", createDefaultSelection, options),
		createSubmit("Continue", decisionValue{Kind: "m", ID: draft.ID}),
	)
	return createFormCard(draft, "New session · 2/4", elements)
}

func createReasoningCard(draft *createDraft) obj {
	options := createReasoningOptions(draft)
	return createFormCard(draft, "New session · 3/4", arr{
		textDiv("Workspace: " + draft.Cwd + " · Agent: " + agentDisplayName(draft.Backend) + " · Model: " + createModelDisplayName(draft)),
		markdownEl("**Reasoning effort**"),
		createSelect("reasoning", "Select a reasoning effort", options[0].Value, options),
		createSubmit("Continue", decisionValue{Kind: "r", ID: draft.ID}),
	})
}

func createReasoningDisplayName(draft *createDraft) string {
	switch {
	case draft.Reasoning == createDefaultSelection:
		return "Agent default"
	case draft.Reasoning == draft.Model:
		return "Model default"
	default:
		return strings.TrimPrefix(draft.Reasoning, draft.Model+"#")
	}
}

func createPromptCard(draft *createDraft) obj {
	return createFormCard(draft, "New session · 4/4", arr{
		textDiv("Workspace: " + draft.Cwd + " · Agent: " + agentDisplayName(draft.Backend) + " · Model: " + createModelDisplayName(draft) + " · Reasoning: " + createReasoningDisplayName(draft)),
		markdownEl("**First task**"),
		createInput("prompt", "What should the agent do?", true, true),
		createSubmit("Create session", decisionValue{Kind: "c", ID: draft.ID}),
	})
}

func createLoadingCard(title, message string) obj {
	return card(title, "blue", arr{textDiv(message)})
}

func createResultCard(title, message string) obj {
	return card(title, "grey", arr{textDiv(message)})
}

func createCallbackResponse(message string, content obj) *callback.CardActionTriggerResponse {
	resp := toast(message)
	resp.Card = &callback.Card{Type: "raw", Data: content}
	return resp
}

func (h *Hub) handleCreateAction(event *callback.CardActionTriggerEvent, value decisionValue) *callback.CardActionTriggerResponse {
	req := event.Event
	draft, ok := h.createDraftForOperator(value.ID, req)
	if !ok {
		return toast("expired or not authorized")
	}
	if value.Kind == "x" {
		h.deleteCreateDraft(value.ID)
		return createCallbackResponse("cancelled", createResultCard("New session cancelled", "No session was created."))
	}
	messageID := req.Context.OpenMessageID
	switch value.Kind {
	case "n":
		cwd := formString(req.Action.FormValue, "custom_workspace")
		if cwd == "" {
			cwd = formString(req.Action.FormValue, "workspace")
		}
		cwd, err := expandGuestCwd(cwd)
		if err != nil || strings.TrimSpace(cwd) == "" {
			return toast("workspace is required")
		}
		if !h.workspaceTrusted(cwd) {
			return toast("workspace is not trusted")
		}
		backendName := formString(req.Action.FormValue, "backend")
		if !slices.Contains(h.router.Backends(), backendName) {
			return toast("agent is unavailable")
		}
		h.updateCreateDraft(value.ID, cwd, backendName)
		draft.Cwd = cwd
		draft.Backend = backendName
		h.spawn(func() { h.showCreateModels(messageID, draft) })
		return createCallbackResponse("loading models", createLoadingCard("New session · 2/4", "Loading models for "+agentDisplayName(backendName)+"…"))
	case "m":
		selection := formString(req.Action.FormValue, "model")
		if selection == "" {
			return toast("model is required")
		}
		draft.Model = selection
		if _, ok := selectedModel(&draft); !ok {
			return toast("model is unavailable")
		}
		h.updateCreateDraftModel(value.ID, selection)
		return createCallbackResponse("select reasoning", createReasoningCard(&draft))
	case "r":
		selection := formString(req.Action.FormValue, "reasoning")
		if selection == "" {
			return toast("reasoning effort is required")
		}
		valid := false
		for _, option := range createReasoningOptions(&draft) {
			if option.Value == selection {
				valid = true
				break
			}
		}
		if !valid {
			return toast("reasoning effort is unavailable for this model")
		}
		h.updateCreateDraftReasoning(value.ID, selection)
		draft.Reasoning = selection
		return createCallbackResponse("enter first task", createPromptCard(&draft))
	case "c":
		prompt := formString(req.Action.FormValue, "prompt")
		if prompt == "" {
			return toast("first task is required")
		}
		selection := draft.Reasoning
		valid := false
		for _, option := range createReasoningOptions(&draft) {
			if option.Value == selection {
				valid = true
				break
			}
		}
		if !valid {
			return toast("reasoning effort is unavailable for this model")
		}
		draft, ok := h.claimCreateDraft(value.ID)
		if !ok {
			return toast("already creating or expired")
		}
		if selection == createDefaultSelection {
			selection = ""
		}
		h.spawn(func() { h.finishCreateSession(messageID, draft, selection, prompt) })
		return createCallbackResponse("creating session", createLoadingCard("Creating session", "Starting "+agentDisplayName(draft.Backend)+" in "+draft.Cwd+"…"))
	default:
		return &callback.CardActionTriggerResponse{}
	}
}

func (h *Hub) showCreateModels(messageID string, draft createDraft) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	models, err := h.router.Models(ctx, draft.Backend)
	warning := ""
	if err != nil {
		h.logger.Warn("lark: load create models", "backend", draft.Backend, "err", err)
		warning = "Model catalog unavailable. Only the server default is available."
	}
	h.updateCreateDraftModels(draft.ID, models)
	draft.Models = models
	if messageID != "" && h.hasCreateDraft(draft.ID) {
		if err := h.lark.UpdateCard(ctx, messageID, cardJSON(createModelCard(&draft, models, warning))); err != nil {
			h.logger.Warn("lark: update create models", "err", err)
		}
	}
}

func (h *Hub) finishCreateSession(messageID string, draft createDraft, model, prompt string) {
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if !h.workspaceTrusted(draft.Cwd) {
		h.deleteCreateDraft(draft.ID)
		if messageID != "" {
			_ = h.lark.UpdateCard(ctx, messageID, cardJSON(createResultCard("Could not create session", "Workspace is not trusted: "+draft.Cwd)))
		}
		return
	}
	initial := prompt
	if draft.Guest && draft.Meta.threadID != "" {
		pulled, truncated, err := h.lark.ThreadMessages(ctx, draft.Meta.threadID, 0, guestCapMsgs)
		if err != nil {
			h.logger.Warn("lark: pull wizard create context", "thread", draft.Meta.threadID, "err", err)
		} else {
			transcript, trunc := h.transcriptLines(ctx, draft.Chat, "", pulled, draft.Meta.id, binding{})
			initial = buildGuestPrompt(transcript, prompt, truncated || trunc)
		}
	}

	h.createMu.Lock()
	sessionID, err := h.router.StartSessionWithBackend(draft.Backend, draft.Cwd, initial, model)
	if err == nil {
		if draft.Guest {
			err = h.store.putGuest(sessionID, binding{
				Root:   draft.Meta.id,
				Thread: draft.Meta.threadID,
				Chat:   draft.Chat,
				WMTime: draft.Meta.createTime,
				WMID:   draft.Meta.id,
			})
		} else {
			err = h.store.put(sessionID, draft.Meta.id)
		}
	}
	h.createMu.Unlock()
	h.deleteCreateDraft(draft.ID)
	if err != nil {
		h.logger.Warn("lark: create session from card", "err", err)
		if messageID != "" {
			_ = h.lark.UpdateCard(ctx, messageID, cardJSON(createResultCard("Could not create session", imutil.Truncate(err.Error(), 500))))
		}
		return
	}
	h.recordSent(sessionID, initial)
	h.ack(ctx, draft.Meta.id)
	modelLabel := model
	if modelLabel == "" {
		modelLabel = "default"
	}
	summary := fmt.Sprintf("Session %s · %s · %s · %s", imutil.ShortID(sessionID), agentDisplayName(draft.Backend), draft.Cwd, modelLabel)
	if messageID != "" {
		if err := h.lark.UpdateCard(ctx, messageID, cardJSON(createResultCard("Session created", summary))); err != nil {
			h.logger.Warn("lark: finish create card", "session", sessionID, "err", err)
		}
	}
	thread, err := h.lark.ReplyText(ctx, draft.Meta.id, "▷ "+summary)
	if err != nil {
		h.logger.Warn("lark: wizard status reply", "session", sessionID, "err", err)
		return
	}
	h.recordThread(sessionID, thread)
}
