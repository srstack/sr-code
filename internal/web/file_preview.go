package web

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Compare the already-read file to its committed blob. Use a private directory
// for the comparison so worktree filters and external diff drivers never run
// on the workspace file.
func diffFilePreview(ctx context.Context, cwd, full string, source []byte) ([]byte, string, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	git, err := exec.LookPath("git")
	if err != nil {
		return nil, "", false, errors.New("Git is unavailable")
	}
	realCwd, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return nil, "", false, errors.New("workspace is unavailable")
	}
	rel, err := filepath.Rel(realCwd, full)
	if err != nil || !filepath.IsLocal(rel) {
		return nil, "", false, errors.New("outside workspace")
	}
	prefix, cut, err := fileGitOutput(ctx, git, realCwd, 16384, "rev-parse", "--show-prefix", "--is-inside-work-tree")
	if err != nil || cut || !bytes.HasSuffix(prefix, []byte("\ntrue\n")) {
		return nil, "", false, errors.New("this workspace is outside a Git working tree")
	}
	repoPath := strings.TrimSuffix(string(prefix), "\ntrue\n") + filepath.ToSlash(rel)
	before, err := fileGitBaseline(ctx, git, realCwd, repoPath)
	if err != nil {
		return nil, "", false, err
	}
	baseline := "HEAD"
	if before == nil {
		baseline = "new"
	} else if bytes.Equal(before, source) {
		return nil, baseline, false, nil
	}

	tmp, err := os.MkdirTemp("", "usher-file-diff-")
	if err != nil {
		return nil, "", false, errors.New("could not prepare file comparison")
	}
	defer os.RemoveAll(tmp)

	if err := os.WriteFile(filepath.Join(tmp, "current"), source, 0o600); err != nil {
		return nil, "", false, errors.New("could not prepare file comparison")
	}
	old := os.DevNull
	if before != nil {
		old = "previous"
		if err := os.WriteFile(filepath.Join(tmp, old), before, 0o600); err != nil {
			return nil, "", false, errors.New("could not prepare file comparison")
		}
	}
	patch, cut, err := fileGitOutput(ctx, git, tmp, maxFilePreviewBytes, "diff", "--no-index",
		"--no-ext-diff", "--no-textconv", "--no-color", "--", old, "current")
	if err != nil && !gitExitOne(err) {
		return nil, "", false, errors.New("could not compute file diff")
	}
	// The file header in the UI identifies the path and baseline. Keep only
	// hunks here, so the scratch file names never appear in the preview.
	if hunk := bytes.Index(patch, []byte("\n@@ ")); hunk >= 0 {
		return patch[hunk+1:], baseline, cut, nil
	}
	return nil, baseline, cut, nil
}

// A nil baseline denotes a file absent from HEAD. An empty tracked file has
// an empty non-nil baseline and still compares against HEAD.
func fileGitBaseline(ctx context.Context, git, cwd, path string) ([]byte, error) {
	head, cut, err := fileGitOutput(ctx, git, cwd, 128, "rev-parse", "--verify", "-q", "HEAD^{tree}")
	if gitExitOne(err) {
		return nil, nil
	}
	if err != nil || cut {
		return nil, errors.New("could not read Git HEAD")
	}
	object, cut, err := fileGitOutput(ctx, git, cwd, 128, "rev-parse", "--verify", "-q", strings.TrimSpace(string(head))+":"+path)
	if gitExitOne(err) {
		return nil, nil
	}
	if err != nil || cut {
		return nil, errors.New("could not read file version at HEAD")
	}
	before, cut, err := fileGitOutput(ctx, git, cwd, maxFilePreviewBytes, "cat-file", "blob", strings.TrimSpace(string(object)))
	if err != nil || cut || bytes.IndexByte(before, 0) >= 0 {
		return nil, errors.New("the version at HEAD is unavailable, binary, or too large")
	}
	if before == nil {
		before = []byte{}
	}
	return before, nil
}

func fileGitOutput(ctx context.Context, git, dir string, limit int, args ...string) ([]byte, bool, error) {
	cmd := exec.CommandContext(ctx, git, append([]string{"--no-pager", "--no-optional-locks", "-c", "core.fsmonitor=false"}, args...)...)
	cmd.Dir = dir
	for _, variable := range os.Environ() {
		if !strings.HasPrefix(variable, "GIT_") {
			cmd.Env = append(cmd.Env, variable)
		}
	}
	cmd.Env = append(cmd.Env,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_NO_LAZY_FETCH=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_TERMINAL_PROMPT=0",
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, false, err
	}
	if err := cmd.Start(); err != nil {
		return nil, false, err
	}
	output, readErr := io.ReadAll(io.LimitReader(stdout, int64(limit)+1))
	if len(output) > limit || readErr != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		if readErr != nil {
			return nil, false, readErr
		}
		return output[:limit], true, nil
	}
	return output, false, cmd.Wait()
}

func gitExitOne(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == 1
}
