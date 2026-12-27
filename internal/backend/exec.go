package backend

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ErrNoArgs is returned by Backend.Run when called with no arguments.
var ErrNoArgs = errors.New("no arguments provided")

// defaultNonInteractiveTimeout bounds how long a non-interactive subprocess
// may run. It exists as defense-in-depth against a credential/host-key
// prompt that isn't caught by the GIT_TERMINAL_PROMPT/GIT_SSH_COMMAND
// guards below (e.g. a credential helper that ignores them), so a single
// stuck repo can't stall an entire bulk operation forever.
const defaultNonInteractiveTimeout = 2 * time.Minute

type timeoutKey struct{}

// WithTimeout returns a context in which RunCommand's time limit is timeout
// instead of the default; 0 means none.
func WithTimeout(ctx context.Context, timeout time.Duration) context.Context {
	return context.WithValue(ctx, timeoutKey{}, timeout)
}

func timeoutFrom(ctx context.Context) time.Duration {
	if timeout, ok := ctx.Value(timeoutKey{}).(time.Duration); ok {
		return timeout
	}

	return defaultNonInteractiveTimeout
}

// gitSSHCommandEnv returns the GIT_SSH_COMMAND value to use for
// non-interactive runs in path: ssh's own -oBatchMode=yes, which makes ssh
// fail immediately on a passphrase prompt or an unknown/changed host key
// instead of blocking on /dev/tty. GIT_SSH_COMMAND overrides every other way
// to configure ssh, so the command git would have used is looked up in git's
// own order (GIT_SSH_COMMAND, core.sshCommand, GIT_SSH) and extended rather
// than replaced. It returns "" when only GIT_SSH is set: that program may not
// accept ssh's options, so it is left alone.
func gitSSHCommandEnv(ctx context.Context, path string) string {
	existing := os.Getenv("GIT_SSH_COMMAND")
	if existing == "" {
		existing = configuredSSHCommand(ctx, path)
	}

	if existing == "" {
		if os.Getenv("GIT_SSH") != "" {
			return ""
		}

		existing = "ssh"
	}

	return existing + " -oBatchMode=yes"
}

// configuredSSHCommand returns git's core.sshCommand for the repo at path, or
// "" when it isn't set or can't be read.
func configuredSSHCommand(ctx context.Context, path string) string {
	args := []string{"config", "--get", "core.sshCommand"}

	// A jj repo that isn't colocated keeps its git repo here. git has to be
	// pointed at it to apply that repo's config and any includeIf "gitdir:".
	jjStore := filepath.Join(path, ".jj", "repo", "store", "git")
	if _, err := os.Stat(filepath.Join(path, ".git")); err != nil {
		if info, err := os.Stat(jjStore); err == nil && info.IsDir() {
			args = append([]string{"--git-dir=" + jjStore}, args...)
		}
	}

	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = path

	out, err := cmd.Output()
	if err != nil {
		return ""
	}

	return strings.TrimSpace(string(out))
}

// commandEnv builds the environment for cmd.Env: os.Environ() plus PWD
// tracking cmd.Dir (see below), plus, for non-interactive runs,
// GIT_TERMINAL_PROMPT=0 and a batch-mode GIT_SSH_COMMAND so git/ssh fail
// fast on a credential or host-key prompt instead of blocking on /dev/tty.
func commandEnv(ctx context.Context, path string, interactive bool) []string {
	env := os.Environ()
	if path != "" {
		// mise shims resolve the tool version from $PWD, not the process cwd, so it must track cmd.Dir.
		env = append(env, "PWD="+path)
	}

	if !interactive {
		env = append(env, "GIT_TERMINAL_PROMPT=0")

		if ssh := gitSSHCommandEnv(ctx, path); ssh != "" {
			env = append(env, "GIT_SSH_COMMAND="+ssh)
		}
	}

	return env
}

// ExtractExitCode returns the exit code from an exec.ExitError.
// Returns ok=false if err is nil or not an ExitError.
func ExtractExitCode(err error) (int, bool) {
	if err == nil {
		return 0, false
	}

	if ee, ok := errors.AsType[*exec.ExitError](err); ok {
		return ee.ExitCode(), true
	}

	return 0, false
}

// RunCommand executes a binary with args in the given directory.
// When interactive, it passes through stdin/stdout/stderr to the terminal
// and the caller is responsible for letting the subprocess prompt (e.g.
// for credentials) directly on the terminal.
// Otherwise it captures combined stdout+stderr into the returned RunResult,
// and disables git/ssh credential and host-key prompting
// (GIT_TERMINAL_PROMPT=0, GIT_SSH_COMMAND with -oBatchMode=yes) so a repo
// needing auth fails fast instead of blocking on /dev/tty — which callers
// running many repos concurrently (or under a TUI that owns the terminal)
// could never satisfy anyway. A bounded timeout (defaultNonInteractiveTimeout,
// unless ctx is from WithTimeout) backstops any prompt path these env vars
// don't cover.
// ExitError is unwrapped: the exit code is set on the result and the error is
// cleared (non-zero exit is not considered an infrastructure failure).
func RunCommand(
	ctx context.Context,
	binary string,
	path string,
	args []string,
	interactive bool,
) (RunResult, error) {
	return runCommandTimeout(ctx, binary, path, args, interactive, timeoutFrom(ctx))
}

// RunShell runs shellCmd through the given shell binary and command flag,
// with output captured and prompts disabled as in RunCommand. There is no
// time limit: a user's own command (a build, a test suite) may well take
// longer than any VCS operation should.
func RunShell(ctx context.Context, bin, flag, path, shellCmd string) (RunResult, error) {
	return runCommandTimeout(ctx, bin, path, []string{flag, shellCmd}, false, 0)
}

// runCommandTimeout is RunCommand with the non-interactive timeout
// overridable; 0 means none.
func runCommandTimeout(
	ctx context.Context,
	binary string,
	path string,
	args []string,
	interactive bool,
	timeout time.Duration,
) (RunResult, error) {
	if !interactive && timeout > 0 {
		var cancel context.CancelFunc

		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	//nolint:gosec // controlled command execution, args from user input
	cmd := exec.CommandContext(ctx, binary, args...)

	cmd.Dir = path
	cmd.Env = commandEnv(ctx, path, interactive)

	if !interactive {
		// A subprocess that backgrounds a grandchild (e.g. a shell running
		// `cmd &`) can exit itself while that grandchild keeps the
		// inherited stdout/stderr pipe open. Wait() then blocks draining
		// that pipe for the grandchild's entire lifetime, regardless of
		// ctx cancellation — WaitDelay bounds that drain the same way the
		// context above bounds the process itself.
		cmd.WaitDelay = timeout
		if timeout == 0 {
			cmd.WaitDelay = defaultNonInteractiveTimeout
		}
	}

	var buf bytes.Buffer

	if interactive {
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
	} else {
		cmd.Stdin = nil
		cmd.Stdout = &buf
		cmd.Stderr = &buf
	}

	exitCode := 0

	err := cmd.Run()

	if ctxErr := contextError(ctx, err, timeout); ctxErr != nil {
		// The subprocess was killed by our own deadline (or an ancestor
		// context), not a plain non-zero exit: surface it as an
		// infrastructure failure rather than unwrapping an exit code.
		return RunResult{Output: buf.String()}, fmt.Errorf("%s: %w", binary, ctxErr)
	}

	if ec, ok := ExtractExitCode(err); ok {
		exitCode = ec
		err = nil
	}

	if interactive {
		return RunResult{ExitCode: exitCode}, err
	}

	return RunResult{Output: buf.String(), ExitCode: exitCode}, err
}

// contextError returns why ctx ended the command that failed with err, or nil
// if it didn't. WaitDelay equals timeout and starts after it, so once that
// expires the deadline has passed too, though ctx may not have noticed yet.
func contextError(ctx context.Context, err error, timeout time.Duration) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr //nolint:wrapcheck // the caller adds the context
	}

	if timeout > 0 && errors.Is(err, exec.ErrWaitDelay) {
		return context.DeadlineExceeded
	}

	return nil
}

// RunTool validates args and runs binary via RunCommand, wrapping any
// infrastructure error with the binary name and failing subcommand. The result
// then holds the output up to the failure, e.g. a timeout. It
// implements the common case of Backend.Run: reject empty args, run, wrap
// errors. Backends with extra dispatch logic (e.g. multi-step ops) should
// perform that logic first and fall through to RunTool for the common path.
func RunTool(
	ctx context.Context,
	binary string,
	path string,
	args []string,
	interactive bool,
) (RunResult, error) {
	if len(args) == 0 {
		return RunResult{}, ErrNoArgs
	}

	res, err := RunCommand(ctx, binary, path, args, interactive)
	if err != nil {
		return res, fmt.Errorf("%s %s: %w", binary, args[0], err)
	}

	return res, nil
}

// QueryError describes a failed status query by the reason the tool gave on
// stderr, on one line since it is shown in a table cell. Without a reason, it
// is described by err alone.
func QueryError(binary, subcmd string, err error, stderr string) error {
	reason := failureReason(stderr)
	if reason == "" {
		return fmt.Errorf("%s %s: %w", binary, subcmd, err)
	}

	return fmt.Errorf("%s %s: %s (%w)", binary, subcmd, reason, err)
}

// failureReason picks the line of stderr that says what went wrong: the first
// one marked as an error, as warnings may precede it and hints follow it, or
// else the first one.
func failureReason(stderr string) string {
	first := ""

	for line := range strings.Lines(stderr) {
		line = strings.TrimSpace(line)

		for _, prefix := range []string{"fatal: ", "error: ", "Error: "} {
			if reason, ok := strings.CutPrefix(line, prefix); ok {
				return reason
			}
		}

		if first == "" {
			first = line
		}
	}

	return first
}

// DetectDir returns true if the directory at path contains a directory with
// the given marker name (e.g. ".git" or ".jj").
func DetectDir(path, marker string) (bool, error) {
	_, err := os.Stat(filepath.Join(path, marker))
	if os.IsNotExist(err) {
		return false, nil
	}

	if err != nil {
		return false, fmt.Errorf("stating %s: %w", marker, err)
	}

	return true, nil
}
