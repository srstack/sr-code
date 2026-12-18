package hook

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
)

// Form is the form-mode elicitation shared by ACP and Codex MCP.
type Form struct {
	Mode    string `json:"mode"`
	Message string `json:"message"`
	Schema  struct {
		Properties map[string]formField `json:"properties"`
		Required   []string             `json:"required"`
	} `json:"requestedSchema"`
}

type formChoice struct {
	Value       string `json:"const"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

type formField struct {
	Type        string
	Title       string
	Description string
	Enum        []string
	OneOf       []formChoice
	Items       struct {
		Enum  []string
		AnyOf []formChoice
	}
}

func (f formField) options() []map[string]string {
	enums, choices := f.Enum, f.OneOf
	if f.Type == "array" {
		enums, choices = f.Items.Enum, f.Items.AnyOf
	}
	if f.Type == "boolean" {
		enums = []string{"true", "false"}
	}
	var out []map[string]string
	for _, v := range enums {
		out = append(out, map[string]string{"label": v, "value": v})
	}
	for _, choice := range choices {
		title := choice.Title
		if title == "" {
			title = choice.Value
		}
		out = append(out, map[string]string{"label": title, "value": choice.Value, "description": choice.Description})
	}
	return out
}

// Elicit maps native field keys to the web picker, retaining the original
// display text for clients that still reply by question instead of field ID.
func (m *Manager) Elicit(ctx context.Context, ev Event, f Form) map[string]any {
	decline := map[string]any{"action": "decline", "content": nil}
	if m == nil || (f.Mode != "form" && f.Mode != "openai/form") {
		return decline
	}
	fields := f.Schema.Properties
	var keys []string
	for key := range fields {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	questions := make([]map[string]any, 0, len(keys))
	titles := map[string]string{}
	for _, key := range keys {
		field := fields[key]
		title := field.Title
		if title == "" {
			title = key
		}
		if field.Description != "" {
			title += " — " + field.Description
		}
		titles[key] = title
		opts := field.options()
		questions = append(questions, map[string]any{"id": key, "question": title, "header": ev.ToolName,
			"multiSelect": field.Type == "array", "options": opts, "custom": len(opts) == 0,
			"optional": !slices.Contains(f.Schema.Required, key), "type": field.Type})
	}
	if len(keys) > 0 {
		ev.ToolName = "AskUserQuestion"
		ev.ToolInput, _ = json.Marshal(map[string]any{"message": f.Message, "questions": questions})
	}
	resp, err := m.Submit(ctx, ev)
	if err != nil || resp.Behavior != "allow" {
		return decline
	}
	content := map[string]any{}
	for _, key := range keys {
		field := fields[key]
		values, ok := resp.Values[key]
		if !ok {
			if a := resp.Answers[titles[key]]; a != "" {
				values = []string{a}
				if field.Type == "array" {
					values = strings.Split(a, ", ")
				}
			}
		}
		if len(values) == 0 {
			if slices.Contains(f.Schema.Required, key) {
				return decline
			}
			continue
		}
		var value any = values[0]
		switch field.Type {
		case "array":
			value = values
		case "boolean":
			value, err = strconv.ParseBool(values[0])
		case "integer":
			value, err = strconv.ParseInt(values[0], 10, 64)
		case "number":
			value, err = strconv.ParseFloat(values[0], 64)
		}
		if err != nil {
			return decline
		}
		content[key] = value
	}
	return map[string]any{"action": "accept", "content": content}
}
