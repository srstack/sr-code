package discovery

import (
	"path/filepath"
	"strings"

	"github.com/nexustar/usher/internal/core"
	"github.com/nexustar/usher/internal/kimi"
)

// KimiSource recognizes native 2.x per-agent wire logs.
// Logs from child agents must not compete for the parent session's ID.
type KimiSource struct{ root string }

func NewKimiSource(root string) KimiSource          { return KimiSource{root: root} }
func (s KimiSource) Root() string                   { return s.root }
func (KimiSource) Backend() string                  { return "kimi" }
func (s KimiSource) IsSessionFile(path string) bool { return s.SessionID(path) != "" }

func (s KimiSource) LookupSession(id string) string { return kimi.MainWire(s.root, id) }

func (s KimiSource) SessionID(path string) string {
	if filepath.Base(path) != "wire.jsonl" {
		return ""
	}
	rel, err := filepath.Rel(s.root, path)
	if err != nil {
		return ""
	}
	p := strings.Split(filepath.ToSlash(rel), "/")
	if len(p) != 5 || strings.HasPrefix(p[0], ".") || !strings.HasPrefix(p[1], "session_") || p[2] != "agents" || strings.HasPrefix(p[3], ".") {
		return ""
	}
	if p[3] != "main" {
		return p[1] + "::" + p[3]
	}
	return p[1]
}

func (KimiSource) ReadMetaTail(path string) (core.SessionMeta, error) { return kimi.ReadMetaTail(path) }

func (s KimiSource) ReadMeta(path string) (core.SessionMeta, error) {
	meta, err := kimi.ReadMeta(path)
	if err == nil && (meta.ID != s.SessionID(path) || meta.Cwd == "" || !meta.IsSubagent && meta.LastInputAt.IsZero()) {
		return core.SessionMeta{}, ErrSkipSession
	}
	return meta, err
}
