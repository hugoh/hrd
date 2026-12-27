package backend

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExtractExitCode_NilError(t *testing.T) {
	code, ok := ExtractExitCode(nil)
	assert.False(t, ok)
	assert.Equal(t, 0, code)
}

func TestExtractExitCode_GenericError(t *testing.T) {
	code, ok := ExtractExitCode(assert.AnError)
	assert.False(t, ok)
	assert.Equal(t, 0, code)
}

func TestExtractExitCode_ExitError(t *testing.T) {
	err := exec.CommandContext(t.Context(), "sh", "-c", "exit 42").Run()

	var exitErr *exec.ExitError
	require.ErrorAs(t, err, &exitErr)

	code, ok := ExtractExitCode(err)
	assert.True(t, ok)
	assert.Equal(t, 42, code)
}

func TestRunCommand_Success(t *testing.T) {
	res, err := RunCommand(t.Context(), "echo", "", []string{"hello"}, false)
	require.NoError(t, err)
	assert.Equal(t, 0, res.ExitCode)
	assert.Contains(t, res.Output, "hello")
}

func TestRunCommand_ExitError(t *testing.T) {
	res, err := RunCommand(t.Context(), "sh", "", []string{"-c", "exit 7"}, false)
	require.NoError(t, err) // ExitError is unwrapped, non-zero exit is not an error
	assert.Equal(t, 7, res.ExitCode)
}

func TestRunCommand_BinaryNotFound(t *testing.T) {
	_, err := RunCommand(t.Context(), "nonexistent-binary-12345", "", nil, false)
	require.Error(t, err)
}

func TestRunCommand_Interactive(t *testing.T) {
	res, err := RunCommand(t.Context(), "echo", "", []string{"ignored"}, true)
	require.NoError(t, err)
	assert.Equal(t, 0, res.ExitCode)
	// In interactive mode, output is not captured.
	assert.Empty(t, res.Output)
}

func TestRunCommand_PWDMatchesDir(t *testing.T) {
	dir := t.TempDir()

	res, err := RunCommand(t.Context(), "sh", dir, []string{"-c", "echo $PWD"}, false)
	require.NoError(t, err)
	assert.Equal(t, dir, strings.TrimSpace(res.Output))
}

func TestRunCommand_EmptyPathKeepsRealPWD(t *testing.T) {
	wd, err := os.Getwd()
	require.NoError(t, err)

	res, err := RunCommand(t.Context(), "sh", "", []string{"-c", "echo $PWD"}, false)
	require.NoError(t, err)
	assert.Equal(t, wd, strings.TrimSpace(res.Output))
}

func TestRunCommand_NonInteractiveDisablesGitPrompting(t *testing.T) {
	res, err := RunCommand(
		t.Context(),
		"sh",
		"",
		[]string{"-c", "echo $GIT_TERMINAL_PROMPT"},
		false,
	)
	require.NoError(t, err)
	assert.Equal(t, "0", strings.TrimSpace(res.Output))
}

func TestRunCommand_NonInteractiveSetsSSHBatchMode(t *testing.T) {
	res, err := RunCommand(t.Context(), "sh", "", []string{"-c", "echo $GIT_SSH_COMMAND"}, false)
	require.NoError(t, err)
	assert.Contains(t, res.Output, "-oBatchMode=yes")
}

func TestRunCommand_NonInteractivePreservesExistingSSHCommand(t *testing.T) {
	t.Setenv("GIT_SSH_COMMAND", "ssh -F /custom/config")

	res, err := RunCommand(t.Context(), "sh", "", []string{"-c", "echo $GIT_SSH_COMMAND"}, false)
	require.NoError(t, err)
	assert.Contains(t, res.Output, "/custom/config")
	assert.Contains(t, res.Output, "-oBatchMode=yes")
}

func TestRunCommand_InteractiveDoesNotSetPromptEnv(t *testing.T) {
	t.Setenv("GIT_TERMINAL_PROMPT", "")

	// Interactive mode captures no output, so assert indirectly: run a
	// script that fails if GIT_TERMINAL_PROMPT got forced to "0".
	res, err := RunCommand(
		t.Context(),
		"sh",
		"",
		[]string{"-c", `test "$GIT_TERMINAL_PROMPT" != "0"`},
		true,
	)
	require.NoError(t, err)
	assert.Equal(t, 0, res.ExitCode)
}

func TestRunCommand_NonInteractiveTimesOut(t *testing.T) {
	_, err := runCommandTimeout(
		t.Context(),
		"sh",
		"",
		[]string{"-c", "sleep 60"},
		false,
		50*time.Millisecond,
	)
	require.Error(t, err)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestRunCommand_TimeoutFromContext(t *testing.T) {
	assert.Equal(t, defaultNonInteractiveTimeout, timeoutFrom(t.Context()))
	assert.Zero(t, timeoutFrom(WithTimeout(t.Context(), 0)))

	ctx := WithTimeout(t.Context(), 50*time.Millisecond)

	_, err := RunCommand(ctx, "sleep", "", []string{"60"}, false)
	require.ErrorIs(t, err, context.DeadlineExceeded)

	res, err := RunCommand(ctx, "sleep", "", []string{"0.2"}, true)
	require.NoError(t, err, "interactive commands have no limit")
	assert.Zero(t, res.ExitCode)
}

func TestRunCommand_NonInteractiveDoesNotHangOnOrphanedChild(t *testing.T) {
	// A backgrounded grandchild ("sleep 3 &") outlives its parent shell,
	// which exits almost immediately, and inherits the same stdout/stderr
	// pipe. cmd.Wait() blocks draining that pipe until every holder closes
	// it — including the orphan — regardless of context cancellation
	// (a documented os/exec limitation, not specific to this codebase).
	// Without a WaitDelay bound, RunCommand would block for the orphan's
	// full lifetime even though the context deadline fired immediately.
	start := time.Now()

	_, err := runCommandTimeout(
		t.Context(),
		"sh",
		"",
		[]string{"-c", "sleep 3 &"},
		false,
		50*time.Millisecond,
	)
	elapsed := time.Since(start)

	require.Error(t, err)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(
		t,
		elapsed,
		2*time.Second,
		"RunCommand must not block waiting on an orphaned backgrounded child holding the output pipe open",
	)
}

func TestContextError(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()

	require.ErrorIs(t, contextError(canceled, nil, time.Second), context.Canceled)
	require.ErrorIs(t, contextError(t.Context(), exec.ErrWaitDelay, time.Second),
		context.DeadlineExceeded, "the deadline has passed even if ctx hasn't noticed")
	require.NoError(t, contextError(t.Context(), exec.ErrWaitDelay, 0), "there was no deadline")
	require.NoError(t, contextError(t.Context(), assert.AnError, time.Second))
}

func TestRunTool_NoArgs(t *testing.T) {
	_, err := RunTool(t.Context(), "echo", "", nil, false)
	assert.ErrorIs(t, err, ErrNoArgs)
}

func TestRunTool_Success(t *testing.T) {
	res, err := RunTool(t.Context(), "echo", "", []string{"hello"}, false)
	require.NoError(t, err)
	assert.Equal(t, 0, res.ExitCode)
	assert.Contains(t, res.Output, "hello")
}

func TestRunTool_ErrorKeepsOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()

	res, err := RunTool(ctx, "sh", "", []string{"-c", "echo partial; exec sleep 60"}, false)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Equal(t, "partial\n", res.Output)
}

func TestRunTool_BinaryNotFound(t *testing.T) {
	_, err := RunTool(t.Context(), "nonexistent-binary-12345", "", []string{"arg"}, false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nonexistent-binary-12345 arg")
}

func TestDetectDir_MarkerExists(t *testing.T) {
	dir := t.TempDir()
	err := os.MkdirAll(filepath.Join(dir, ".testmarker"), 0o750)
	require.NoError(t, err)

	ok, err := DetectDir(dir, ".testmarker")
	require.NoError(t, err)
	assert.True(t, ok)
}

func TestDetectDir_MarkerMissing(t *testing.T) {
	dir := t.TempDir()

	ok, err := DetectDir(dir, ".nonexistent")
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestDetectDir_PathDoesNotExist(t *testing.T) {
	ok, err := DetectDir("/nonexistent/path/12345", ".git")
	require.NoError(t, err)
	assert.False(t, ok)
}

func gitConfigRepo(t *testing.T, dir, sshCommand string) {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)

	for _, args := range [][]string{
		{"init", "-q", dir},
		{"-C", dir, "config", "core.sshCommand", sshCommand},
	} {
		out, err := exec.CommandContext(t.Context(), "git", args...).CombinedOutput()
		if err != nil {
			t.Skipf("git unavailable: %v: %s", err, out)
		}
	}
}

func sshCommandIn(t *testing.T, dir string) string {
	t.Helper()

	res, err := RunCommand(
		t.Context(), "sh", dir, []string{"-c", "echo ${GIT_SSH_COMMAND-unset}"}, false,
	)
	require.NoError(t, err)

	return strings.TrimSpace(res.Output)
}

func TestRunCommand_NonInteractiveKeepsConfiguredSSHCommand(t *testing.T) {
	t.Setenv("GIT_SSH_COMMAND", "")
	t.Setenv("GIT_SSH", "")

	dir := t.TempDir()
	gitConfigRepo(t, dir, "ssh -i ~/.ssh/work")
	assert.Equal(t, "ssh -i ~/.ssh/work -oBatchMode=yes", sshCommandIn(t, dir))

	jjDir := t.TempDir()
	store := filepath.Join(jjDir, ".jj", "repo", "store")
	require.NoError(t, os.MkdirAll(store, 0o750))
	gitConfigRepo(t, filepath.Join(store, "tmp"), "ssh -i ~/.ssh/jj")
	require.NoError(t, os.Rename(filepath.Join(store, "tmp", ".git"), filepath.Join(store, "git")))
	assert.Equal(t, "ssh -i ~/.ssh/jj -oBatchMode=yes", sshCommandIn(t, jjDir))
}

func TestRunCommand_NonInteractiveLeavesGitSSHAlone(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_SSH", "/usr/bin/plink")
	require.NoError(t, os.Unsetenv("GIT_SSH_COMMAND"))

	assert.Equal(t, "unset", sshCommandIn(t, t.TempDir()))
}

func TestQueryError(t *testing.T) {
	for _, tt := range []struct {
		name, stderr, want string
	}{
		{name: "no reason", want: "git status: " + assert.AnError.Error()},
		{
			name:   "marked line among others",
			stderr: "warning: odd config\nfatal: not a git repository\nhint: try init\n",
			want:   "git status: not a git repository (" + assert.AnError.Error() + ")",
		},
		{
			name:   "unmarked",
			stderr: "\nsomething broke\nmore\n",
			want:   "git status: something broke (" + assert.AnError.Error() + ")",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := QueryError("git", "status", assert.AnError, tt.stderr)
			require.ErrorIs(t, err, assert.AnError)
			assert.Equal(t, tt.want, err.Error())
		})
	}
}
