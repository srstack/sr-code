package kiro

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadSessionMetaModelAndEffort(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sess_test")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	session := `{"id":"sess_test","title":"t","workspacePaths":["/w"],"modelId":"grok-4.7","_meta":{"kiro":{"effortLevel":"low"}}}`
	if err := os.WriteFile(filepath.Join(dir, "session.json"), []byte(session), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "messages.jsonl")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	meta, err := ReadSessionMeta(path)
	if err != nil {
		t.Fatal(err)
	}
	if meta.Runtime.Model != "grok-4.7" || meta.Runtime.Effort != "low" {
		t.Fatalf("runtime = %+v, want model=grok-4.7 effort=low", meta.Runtime)
	}
}
