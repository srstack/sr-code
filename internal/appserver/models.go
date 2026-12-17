package appserver

import "context"

// ModelOption is one entry from the app-server `model/list` response.
type ModelOption struct {
	ID                        string `json:"id"`
	Model                     string `json:"model"`
	DisplayName               string `json:"displayName"`
	Hidden                    bool   `json:"hidden"`
	IsDefault                 bool   `json:"isDefault"`
	DefaultReasoningEffort    string `json:"defaultReasoningEffort"`
	SupportedReasoningEfforts []struct {
		ReasoningEffort string `json:"reasoningEffort"`
	} `json:"supportedReasoningEfforts"`
}

// ListModels asks the official app-server driver for its picker-visible model
// catalog. This is the same source the Codex UI consumes, so account
// availability, display names, ordering, defaults, and reasoning levels stay
// in sync with the installed CLI (including config.toml overrides and
// model_catalog_json).
func (c *Client) ListModels(ctx context.Context) ([]ModelOption, error) {
	if err := c.ensure(ctx); err != nil {
		return nil, err
	}
	var out []ModelOption
	cursor := ""
	seen := map[string]bool{}
	for {
		params := map[string]any{"limit": 100, "includeHidden": false}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var page struct {
			Data       []ModelOption `json:"data"`
			NextCursor *string       `json:"nextCursor"`
		}
		if err := c.call(ctx, "model/list", params, &page); err != nil {
			return nil, err
		}
		out = append(out, page.Data...)
		if page.NextCursor == nil || *page.NextCursor == "" || *page.NextCursor == cursor || seen[*page.NextCursor] {
			break
		}
		cursor = *page.NextCursor
		seen[cursor] = true
	}
	return out, nil
}
