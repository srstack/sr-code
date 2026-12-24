package dsh

import (
	"log/slog"

	"github.com/nexustar/usher/internal/acpsession"
	"github.com/nexustar/usher/internal/hook"
)

var profile = acpsession.Profile{
	Name: "dsh", Args: []string{"--profile", "acp"},
	EffortID: "reasoning_effort", ModelChoice: modelChoice, Open: openWithSteering,
}

type Runtime = acpsession.Runtime

func NewRuntime(cmd string, hooks *hook.Manager, logger *slog.Logger) *Runtime {
	return NewRuntimeWithMaxLive(cmd, hooks, 8, logger)
}

// DSH sessions are single-writer. An open session in the embedded UI must
// be closed there before it can be resumed over ACP.
func NewRuntimeWithMaxLive(cmd string, hooks *hook.Manager, maxLive int, logger *slog.Logger) *Runtime {
	return acpsession.NewRuntime(profile, cmd, hooks, maxLive, logger)
}
