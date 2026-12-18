// Package kimi integrates Kimi Code 2.x. ACP drives turns, while session
// discovery and historical messages use only the agent's native wire log.
package kimi

import (
	"log/slog"
	"os"
	"path/filepath"

	"github.com/nexustar/usher/internal/acpsession"
	"github.com/nexustar/usher/internal/hook"
)

func Home() (string, error) {
	if home := os.Getenv("KIMI_CODE_HOME"); home != "" {
		return filepath.Abs(home)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".kimi-code"), nil
}

func NewRuntime(cmd string, hooks *hook.Manager, maxLive int, logger *slog.Logger) *acpsession.Runtime {
	return acpsession.NewRuntime(acpsession.Profile{
		Name: "Kimi Code", Args: []string{"acp"}, EffortID: "thinking", TextDeltas: true,
	}, cmd, hooks, maxLive, logger)
}
