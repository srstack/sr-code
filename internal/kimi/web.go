package kimi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// WebProcess supplies the current loopback child and its ephemeral startup
// credentials. The supervisor replaces both when the child restarts.
type WebProcess interface {
	Ready() bool
	ChildURL() string
	StartQuery() string
}

// Kimi Web shares the CLI visibility scope. Native import adds that scope to
// both the session and its project without copying or rewriting the transcript.
func importSession(ctx context.Context, web WebProcess, id string) error {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	for !web.Ready() {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	query, err := url.ParseQuery(strings.TrimLeft(web.StartQuery(), "#?"))
	if err != nil || query.Get("token") == "" {
		return errors.New("Kimi Web did not supply a startup token")
	}
	body, _ := json.Marshal(map[string]any{"ids": []string{id}, "target": "cli"})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, web.ChildURL()+"/api/v1/sessions:import", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+query.Get("token"))
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("Kimi Web import returned HTTP %d", resp.StatusCode)
	}
	var reply struct {
		Data struct {
			Results []struct {
				ID string
				OK bool
			}
		}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&reply); err != nil {
		return err
	}
	results := reply.Data.Results
	if len(results) != 1 || results[0].ID != id || !results[0].OK {
		return errors.New("Kimi Web did not confirm the session import")
	}
	return nil
}
