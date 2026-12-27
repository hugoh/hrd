package jj

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/hugoh/hrd/backends/git"
	"github.com/hugoh/hrd/internal/backend"
	"github.com/hugoh/hrd/internal/backend/backendtest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func jjSampleCompletion() string {
	return `
_jj() {
    local i cur prev opts cmd
    COMPREPLY=()
    case "${cmd},${i}" in
        ",$1")
            cmd="jj"
            ;;
        jj,abandon)
            cmd="jj__subcmd__abandon"
            ;;
        jj,bookmark)
            cmd="jj__subcmd__bookmark"
            ;;
        jj,commit)
            cmd="jj__subcmd__commit"
            ;;
        jj,describe)
            cmd="jj__subcmd__describe"
            ;;
        jj,diff)
            cmd="jj__subcmd__diff"
            ;;
        jj,git)
            cmd="jj__subcmd__git"
            ;;
        jj,log)
            cmd="jj__subcmd__log"
            ;;
        jj,new)
            cmd="jj__subcmd__new"
            ;;
        jj,rebase)
            cmd="jj__subcmd__rebase"
            ;;
        jj,status)
            cmd="jj__subcmd__status"
            ;;
        jj,b)
            cmd="jj__subcmd__bookmark__b"
            ;;
    esac
}
`
}

// setupJJDir creates a temp directory with a minimal .jj structure.
func setupJJDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	err := os.MkdirAll(filepath.Join(dir, ".jj"), 0o750)
	require.NoError(t, err)
	err = os.WriteFile(filepath.Join(dir, ".jj", "repo"), []byte("."), 0o644)
	require.NoError(t, err)

	return dir
}

// isolateJJConfig points JJ_CONFIG at a fresh per-test config file with a
// fixed user identity, so tests don't depend on (or corrupt) the
// developer's/CI runner's ambient jj config.
func isolateJJConfig(t *testing.T) {
	t.Helper()

	backendtest.RequireExternalBinary(t, "jj")

	cfgPath := filepath.Join(t.TempDir(), "jj-config.toml")
	require.NoError(t, os.WriteFile(cfgPath, []byte(
		"[user]\nname = \"Test\"\nemail = \"test@test.com\"\n",
	), 0o644))
	t.Setenv("JJ_CONFIG", cfgPath)
}

// stubJJOnPath writes a fake "jj" executable that prints stderrMsg to stderr
// and stdout to stdout, then exits 0, and prepends its directory to PATH so
// exec.CommandContext("jj", ...) resolves to it instead of the real jj.
func stubJJOnPath(t *testing.T, stderrMsg, stdout string) {
	t.Helper()

	binDir := t.TempDir()
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s' %q >&2\nprintf '%%s' %q\n", stderrMsg, stdout)
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "jj"), []byte(script), 0o755))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// initJJRepo initializes a real jj repository and skips the test if jj is not available.
func initJJRepo(t *testing.T) string {
	t.Helper()
	isolateJJConfig(t)

	dir := t.TempDir()
	cmd := exec.CommandContext(t.Context(), "jj", "git", "init")
	cmd.Dir = dir
	out, _ := cmd.CombinedOutput()

	backendtest.RequireToolRepo(t, "jj git", dir, ".jj", string(out))

	return dir
}

func TestBackend_Priority(t *testing.T) {
	b := &Backend{}
	assert.Positive(t, b.Priority())
}

func TestParseWorkingCopy_Empty(t *testing.T) {
	st, err := parseWorkingCopy("")
	require.Error(t, err)
	assert.Empty(t, st.Ref)
	assert.False(t, st.Dirty)
	assert.False(t, st.Conflict)
}

func TestParseWorkingCopy_Malformed(t *testing.T) {
	st, err := parseWorkingCopy("not json")
	require.Error(t, err)
	assert.Empty(t, st.Ref)
	assert.False(t, st.Dirty)
	assert.False(t, st.Conflict)
}

func TestParseWorkingCopy_ChangeIDOnly(t *testing.T) {
	input := `{"changeId":"rlkvwrto","dirty":false,"conflict":false,"description":"","ago":""}`
	st, err := parseWorkingCopy(input)
	require.NoError(t, err)
	assert.Equal(t, "rlkvwrto", st.Ref)
}

func TestParseWorkingCopy_WithDirty(t *testing.T) {
	input := `{"changeId":"rlkvwrto","dirty":true,"conflict":false,"description":"msg","ago":"time"}`
	st, err := parseWorkingCopy(input)
	require.NoError(t, err)
	assert.Equal(t, "rlkvwrto", st.Ref)
	assert.True(t, st.Dirty)
}

func TestParseWorkingCopy_WithConflict(t *testing.T) {
	input := `{"changeId":"rlkvwrto","dirty":false,"conflict":true,"description":"msg","ago":"time"}`
	st, err := parseWorkingCopy(input)
	require.NoError(t, err)
	assert.True(t, st.Conflict)
}

func TestParseWorkingCopy_FullFields(t *testing.T) {
	input := `{"changeId":"rlkvwrto","dirty":true,"conflict":true,` +
		`"description":"my commit message","ago":"3 days ago"}`
	st, err := parseWorkingCopy(input)
	require.NoError(t, err)
	assert.Equal(t, "rlkvwrto", st.Ref)
	assert.True(t, st.Dirty)
	assert.True(t, st.Conflict)
	assert.Equal(t, "my commit message", st.CommitMsg)
	assert.Equal(t, "(3 days ago)", st.CommitTime)
}

func TestParseWorkingCopy_CommitTimeFormatting(t *testing.T) {
	input := `{"changeId":"rlkvwrto","dirty":false,"conflict":false,"description":"","ago":"3 days ago"}`
	st, err := parseWorkingCopy(input)
	require.NoError(t, err)
	assert.Equal(t, "(3 days ago)", st.CommitTime)
}

func TestParseWorkingCopy_NoFields(t *testing.T) {
	st, err := parseWorkingCopy("{}")
	require.NoError(t, err)
	assert.Empty(t, st.Ref)
	assert.False(t, st.Dirty)
	assert.False(t, st.Conflict)
}

func bookmarkRefJSON(
	name, remote string,
	tracked, present, conflict bool,
	ahead, behind int,
) string {
	b, err := json.Marshal(bookmarkRef{
		Name: name, Remote: remote, Tracked: tracked, Present: present,
		Conflict: conflict, Ahead: ahead, Behind: behind,
	})
	if err != nil {
		panic(err)
	}

	return string(b)
}

// cleanWCJSON is a detailTmpl JSON literal for a clean (non-dirty, no
// conflict, no description) working copy — the `@` query stub shared by
// tests that only care about downstream trunk-tracking queries.
const cleanWCJSON = `{"changeId":"rlkvwrto","dirty":false,"conflict":false,` +
	`"description":"","ago":"2 hours ago"}`

func TestParseBookmarkRefs_Empty(t *testing.T) {
	result := parseBookmarkRefs("", nil)
	assert.Nil(t, result)
}

func TestParseBookmarkRefs_NoRemote(t *testing.T) {
	input := bookmarkRefJSON("main", "", false, true, false, 0, 0) + "\n"
	result := parseBookmarkRefs(input, nil)
	require.Len(t, result, 1)
	assert.Equal(t, "main", result[0].Name)
	assert.Empty(t, result[0].Remote)
	assert.Equal(t, "local", result[0].State.String())
}

func TestParseBookmarkRefs_WithRemoteSynced(t *testing.T) {
	input := bookmarkRefJSON("main", "", false, true, false, 0, 0) + "\n" +
		bookmarkRefJSON("main", "origin", true, true, false, 0, 0) + "\n"
	result := parseBookmarkRefs(input, nil)
	require.Len(t, result, 1)
	assert.Equal(t, "main", result[0].Name)
	assert.Equal(t, "origin", result[0].Remote)
	assert.Equal(t, 0, result[0].Ahead)
	assert.Equal(t, 0, result[0].Behind)
	assert.Equal(t, "synced", result[0].State.String())
}

func TestParseBookmarkRefs_WithRemoteAhead(t *testing.T) {
	// Local 3 behind remote.
	input := bookmarkRefJSON("main", "", false, true, false, 0, 0) + "\n" +
		bookmarkRefJSON("main", "origin", true, true, false, 0, 3) + "\n"
	result := parseBookmarkRefs(input, nil)
	require.Len(t, result, 1)
	assert.Equal(t, "origin", result[0].Remote)
	assert.Equal(t, 0, result[0].Ahead)
	assert.Equal(t, 3, result[0].Behind)
	assert.Equal(t, "behind", result[0].State.String())
}

func TestParseBookmarkRefs_WithRemoteBehind(t *testing.T) {
	// Local 2 ahead of remote.
	input := bookmarkRefJSON("main", "", false, true, false, 0, 0) + "\n" +
		bookmarkRefJSON("main", "origin", true, true, false, 2, 0) + "\n"
	result := parseBookmarkRefs(input, nil)
	require.Len(t, result, 1)
	assert.Equal(t, 2, result[0].Ahead)
	assert.Equal(t, 0, result[0].Behind)
	assert.Equal(t, "ahead", result[0].State.String())
}

func TestParseBookmarkRefs_WithRemoteDiverged(t *testing.T) {
	input := bookmarkRefJSON("main", "", false, true, false, 0, 0) + "\n" +
		bookmarkRefJSON("main", "origin", true, true, false, 1, 2) + "\n"
	result := parseBookmarkRefs(input, nil)
	require.Len(t, result, 1)
	assert.Equal(t, 1, result[0].Ahead)
	assert.Equal(t, 2, result[0].Behind)
	assert.Equal(t, "diverged", result[0].State.String())
}

func TestParseBookmarkRefs_UntrackedRemoteResolvesAheadBehind(t *testing.T) {
	// jj only computes tracking_ahead_count/tracking_behind_count for
	// tracked remotes, so an untracked-but-present remote always carries
	// ahead=0/behind=0 in the JSON itself. resolveUntracked must be
	// consulted instead of trusting those zeroed fields.
	input := bookmarkRefJSON("main", "", false, true, false, 0, 0) + "\n" +
		bookmarkRefJSON("main", "origin", false, true, false, 0, 0) + "\n"

	var gotName, gotRemote string

	result := parseBookmarkRefs(input, func(name, remote string) (int, int) {
		gotName, gotRemote = name, remote

		return 2, 5
	})

	require.Len(t, result, 1)
	assert.Equal(t, "main", gotName)
	assert.Equal(t, "origin", gotRemote)
	assert.Equal(t, "origin", result[0].Remote)
	assert.Equal(t, 2, result[0].Ahead)
	assert.Equal(t, 5, result[0].Behind)
	assert.Equal(t, "diverged", result[0].State.String())
}

func TestParseBookmarkRefs_UntrackedRemoteNilResolver(t *testing.T) {
	// A nil resolver (e.g. from a bare parseBookmarkRefs(raw, nil) call)
	// must not panic, and simply leaves ahead/behind at zero.
	input := bookmarkRefJSON("main", "", false, true, false, 0, 0) + "\n" +
		bookmarkRefJSON("main", "origin", false, true, false, 0, 0) + "\n"
	result := parseBookmarkRefs(input, nil)
	require.Len(t, result, 1)
	assert.Equal(t, 0, result[0].Ahead)
	assert.Equal(t, 0, result[0].Behind)
	assert.Equal(t, "synced", result[0].State.String())
}

func TestParseBookmarkRefs_Gone(t *testing.T) {
	input := bookmarkRefJSON("main", "", false, true, false, 0, 0) + "\n" +
		bookmarkRefJSON("main", "origin", true, false, false, 0, 0) + "\n"
	result := parseBookmarkRefs(input, nil)
	require.Len(t, result, 1)
	assert.Equal(t, "main", result[0].Name)
	assert.Equal(t, "origin", result[0].Remote)
	assert.Equal(t, "gone", result[0].State.String())
}

func TestParseBookmarkRefs_ConflictedAndGoneKeepsDiverged(t *testing.T) {
	// A bookmark that is both locally conflicted and whose tracked remote
	// has been deleted must report "diverged" (the more specific signal),
	// not have it clobbered by the "gone" remote state.
	input := bookmarkRefJSON("main", "", false, true, true, 0, 0) + "\n" +
		bookmarkRefJSON("main", "origin", true, false, false, 0, 0) + "\n"
	result := parseBookmarkRefs(input, nil)
	require.Len(t, result, 1)
	assert.True(t, result[0].Conflict)
	assert.Equal(t, "origin", result[0].Remote)
	assert.Equal(t, "diverged", result[0].State.String())
}

func TestParseBookmarkRefs_Conflicted(t *testing.T) {
	input := bookmarkRefJSON("main", "", false, true, true, 0, 0) + "\n" +
		bookmarkRefJSON("main", "origin", true, true, false, 0, 0) + "\n"
	result := parseBookmarkRefs(input, nil)
	require.Len(t, result, 1)
	assert.True(t, result[0].Conflict)
	assert.Equal(t, "diverged", result[0].State.String())
}

func TestParseBookmarkRefs_ConflictedNoRemote(t *testing.T) {
	input := bookmarkRefJSON("main", "", false, true, true, 0, 0) + "\n"
	result := parseBookmarkRefs(input, nil)
	require.Len(t, result, 1)
	assert.True(t, result[0].Conflict)
	assert.Equal(t, "diverged", result[0].State.String())
}

func TestParseBookmarkRefs_MultipleBookmarks(t *testing.T) {
	input := bookmarkRefJSON("main", "", false, true, false, 0, 0) + "\n" +
		bookmarkRefJSON("main", "origin", true, true, false, 0, 0) + "\n" +
		bookmarkRefJSON("feature", "", false, true, false, 0, 0) + "\n" +
		bookmarkRefJSON("feature", "origin", true, true, false, 0, 1) + "\n"
	result := parseBookmarkRefs(input, nil)
	require.Len(t, result, 2)
	assert.Equal(t, "main", result[0].Name)
	assert.Equal(t, "feature", result[1].Name)
}

func TestParseBookmarkRefs_MultipleBookmarksDifferentStates(t *testing.T) {
	input := bookmarkRefJSON("main", "", false, true, false, 0, 0) + "\n" +
		bookmarkRefJSON("main", "origin", true, true, false, 0, 0) + "\n" +
		bookmarkRefJSON("feature", "", false, true, false, 0, 0) + "\n" +
		bookmarkRefJSON("feature", "origin", true, false, false, 0, 0) + "\n" +
		bookmarkRefJSON("old", "", false, true, false, 0, 0) + "\n"
	result := parseBookmarkRefs(input, nil)
	require.Len(t, result, 3)
	assert.Equal(t, "synced", result[0].State.String())
	assert.Equal(t, "gone", result[1].State.String())
	assert.Equal(t, "local", result[2].State.String())
}

func TestParseBookmarkRefs_FirstRemoteOnly(t *testing.T) {
	input := bookmarkRefJSON("main", "", false, true, false, 0, 0) + "\n" +
		bookmarkRefJSON("main", "origin", true, true, false, 0, 0) + "\n" +
		bookmarkRefJSON("main", "upstream", true, true, false, 0, 0) + "\n"
	result := parseBookmarkRefs(input, nil)
	require.Len(t, result, 1)
	assert.Equal(t, "origin", result[0].Remote)
}

func TestParseBookmarkRefs_EmptyBookmarkName(t *testing.T) {
	input := bookmarkRefJSON("", "", false, true, false, 0, 0) + "\n" +
		bookmarkRefJSON("", "origin", true, true, false, 0, 0) + "\n"
	result := parseBookmarkRefs(input, nil)
	require.Len(t, result, 1)
	assert.Empty(t, result[0].Name)
}

func TestParseBookmarkRefs_SkipGitRemote(t *testing.T) {
	// Colocated jj+git repos have a synthetic @git remote that always
	// appears before @origin in the output. We must skip @git and
	// use @origin as the true remote.
	input := bookmarkRefJSON("main", "", false, true, false, 0, 0) + "\n" +
		bookmarkRefJSON("main", "git", true, true, false, 0, 0) + "\n" +
		bookmarkRefJSON("main", "origin", true, true, false, 1, 1) + "\n"
	result := parseBookmarkRefs(input, nil)
	require.Len(t, result, 1)
	assert.Equal(t, "origin", result[0].Remote)
	assert.Equal(t, 1, result[0].Ahead)
	assert.Equal(t, 1, result[0].Behind)
	assert.Equal(t, "diverged", result[0].State.String())
}

func TestParseBookmarkRefs_BlankLines(t *testing.T) {
	input := "\n" + bookmarkRefJSON("main", "", false, true, false, 0, 0) + "\n\n" +
		bookmarkRefJSON("main", "origin", true, true, false, 0, 0) + "\n\n"
	result := parseBookmarkRefs(input, nil)
	require.Len(t, result, 1)
	assert.Equal(t, "main", result[0].Name)
}

func TestParseBookmarkRefs_MalformedLine(t *testing.T) {
	input := "not json\n" + bookmarkRefJSON("main", "", false, true, false, 0, 0) + "\n"
	result := parseBookmarkRefs(input, nil)
	require.Len(t, result, 1)
	assert.Equal(t, "main", result[0].Name)
}

func TestBackend_Name_JJ(t *testing.T) {
	b := &Backend{}
	assert.Equal(t, "jj", b.Name())
}

func TestBackend_SubcommandArgs_JJ(t *testing.T) {
	backendtest.AssertSubcommandArgs(t, &Backend{}, []backendtest.SubcommandArgsCase{
		{Op: "status", Want: []string{"status"}},
		{Op: "fetch", Want: []string{"git", "fetch"}},
		{Op: "push", Want: []string{"git", "push"}},
		{Op: "pull", Want: []string{"pull"}},
		{Op: "log", Want: []string{"log"}},
		{Op: "diff", Want: []string{"diff"}},
	})
}

func TestBackend_Detect(t *testing.T) {
	backendtest.AssertDetect(t, func() backend.Backend { return &Backend{} }, ".jj")
}

func TestBackend_Detect_NonColocated(t *testing.T) {
	isolateJJConfig(t)
	dir := t.TempDir()
	cmd := exec.CommandContext(t.Context(), "jj", "git", "init", "--no-colocate")
	cmd.Dir = dir
	out, _ := cmd.CombinedOutput()

	backendtest.RequireToolRepo(t, "jj git init --no-colocate", dir, ".jj", string(out))

	t.Run("jj detects non-colocated repo", func(t *testing.T) {
		b := &Backend{}
		ok, err := b.Detect(dir)
		require.NoError(t, err)
		assert.True(t, ok)
	})

	t.Run("git does not detect non-colocated repo", func(t *testing.T) {
		b := &git.Backend{}
		ok, err := b.Detect(dir)
		require.NoError(t, err)
		assert.False(t, ok)
	})

	_, err := os.Stat(filepath.Join(dir, ".git"))
	assert.True(t, os.IsNotExist(err), "non-colocated jj repo should not have a .git directory")
}

func TestBackend_Run_Interactive(t *testing.T) {
	dir := setupJJDir(t)

	b := &Backend{}
	_, err := b.Run(t.Context(), dir, []string{"log", "-r:", "-n1"}, true)
	assert.NoError(t, err)
}

func TestBackend_Run_InteractiveNonZero(t *testing.T) {
	dir := setupJJDir(t)

	b := &Backend{}
	res, err := b.Run(t.Context(), dir, []string{"nonexistent-command"}, true)
	require.NoError(t, err)
	assert.NotEqual(t, 0, res.ExitCode)
}

func TestRegister_JJ(t *testing.T) {
	backendtest.AssertRegisterPanicsOnDouble(t, Register)
}

func TestBackend_Status(t *testing.T) {
	dir := initJJRepo(t)

	b := &Backend{}
	st, err := b.Status(t.Context(), dir)
	require.NoError(t, err)
	assert.NotEmpty(t, st.Ref)
}

func TestBackend_Status_AncestorWithDescription(t *testing.T) {
	dir := initJJRepo(t)

	setup := func(args ...string) {
		c := exec.CommandContext(t.Context(), "jj", args...)
		c.Dir = dir
		_ = c.Run()
	}
	setup("describe", "-m", "feat: initial")
	setup("bookmark", "set", "main")
	setup("new")

	b := &Backend{}
	st, err := b.Status(t.Context(), dir)
	require.NoError(t, err)
	assert.Equal(t, "feat: initial", st.CommitMsg)
	assert.NotEmpty(
		t,
		st.CommitTime,
		"ancestor CommitTime must be filled in the same '(...)' form as the working copy",
	)
	assert.Len(t, st.Bookmarks, 1)
	assert.Equal(t, "main", st.Bookmarks[0].Name)
}

func TestBackend_Status_LocalAheadIgnoresEmptyCommits(t *testing.T) {
	dir := initJJRepo(t)

	setup := func(args ...string) {
		c := exec.CommandContext(t.Context(), "jj", args...)
		c.Dir = dir
		out, err := c.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	setup("describe", "-m", "feat: initial")
	setup("bookmark", "set", "main")
	setup("new", "-m", "empty")
	setup("new")

	b := &Backend{}
	st, err := b.Status(t.Context(), dir)
	require.NoError(t, err)
	assert.Equal(t, 0, st.LocalAhead)

	require.NoError(t, os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0o644))
	setup("commit", "-m", "feat: change")

	st, err = b.Status(t.Context(), dir)
	require.NoError(t, err)
	assert.Equal(t, 1, st.LocalAhead)
}

func TestBackend_Status_AncestorCommitTimeFormat(t *testing.T) {
	// fillCommitMsgFromAncestors reuses parseWorkingCopy to decode ancestor
	// output, so it must apply the same "(...)" CommitTime formatting.
	b := &Backend{}
	b.runJJFn = func(_ context.Context, _ string, args []string) (string, error) {
		switch {
		case slices.Contains(args, "@") && slices.Contains(args, "--template"):
			return `{"changeId":"rlkvwrto","dirty":false,"conflict":false,"description":"","ago":""}`, nil
		case slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "ancestors(@") }):
			return `{"changeId":"qzkswnpm","dirty":false,"conflict":false,` +
				`"description":"feat: ancestor","ago":"5 minutes ago"}`, nil
		case slices.Contains(args, headTmpl):
			return "", nil
		default:
			return "", nil
		}
	}

	st, err := b.Status(t.Context(), "/tmp")
	require.NoError(t, err)
	assert.Equal(t, "feat: ancestor", st.CommitMsg)
	assert.Equal(t, "(5 minutes ago)", st.CommitTime)
}

func TestBackend_Status_AncestorWalkError(t *testing.T) {
	dir := initJJRepo(t)

	// Make the working copy have no description so the ancestor walk runs,
	// then cause runJJ to fail on ancestor revs.
	b := &Backend{}
	b.runJJFn = func(ctx context.Context, _ string, args []string) (string, error) {
		// Let the working copy query (@) succeed, fail on ancestor queries (@- etc).
		if slices.Contains(args, "@") {
			return defaultRunJJ(ctx, dir, args)
		}

		return "", assert.AnError
	}
	st, err := b.Status(t.Context(), dir)
	// The ancestor walk should not hard-error — it breaks on first failure
	// and returns whatever the working copy gave us.
	require.NoError(t, err)
	assert.NotEmpty(t, st.Ref)
}

func TestBackend_Status_ParallelizesIndependentCalls(t *testing.T) {
	const delay = 60 * time.Millisecond

	b := &Backend{}
	b.runJJFn = func(_ context.Context, _ string, args []string) (string, error) {
		time.Sleep(delay)

		switch {
		case slices.Contains(args, "@") && slices.Contains(args, "--template"):
			return `{"changeId":"sxoqvoon","dirty":false,"conflict":false,"description":"msg","ago":"now"}`, nil
		case slices.Contains(args, headTmpl):
			return "main\n", nil
		case slices.Contains(args, "bookmark") && slices.Contains(args, "list"):
			return bookmarkRefJSON("main", "", false, true, false, 0, 0) + "\n", nil
		default:
			return "0", nil
		}
	}

	backendtest.AssertStatusFasterThan(
		t,
		b,
		"/tmp",
		3*delay,
		"wc/head query and bookmark-list/local-ahead query should each run concurrently, not sequentially",
	)
}

//nolint:cyclop // runJJFn dispatch switch covers several distinct jj subcommands
func TestBackend_Status_ColocatedRemoteFromSingleQuery(t *testing.T) {
	// In colocated jj/git repos, a single `bookmark list --all-remotes <name>`
	// call already returns the @git and @origin entries together — no second
	// query is needed to discover the real remote. @origin is untracked here
	// (the common colocated-repo case), so jj itself reports ahead=0/behind=0
	// for it and Status must fall back to countRevs to get the real counts.
	b := &Backend{}
	b.runJJFn = func(_ context.Context, _ string, args []string) (string, error) {
		switch {
		case slices.Contains(args, "@") && slices.Contains(args, "--template"):
			return `{"changeId":"sxoqvoon","dirty":false,"conflict":false,"description":"msg","ago":"now"}`, nil
		case slices.Contains(args, headTmpl):
			return "main\n", nil
		case slices.Contains(args, "bookmark") && slices.Contains(args, "list"):
			return bookmarkRefJSON("main", "", false, true, false, 0, 0) + "\n" +
				bookmarkRefJSON("main", "git", true, true, false, 0, 0) + "\n" +
				bookmarkRefJSON("main", "origin", false, true, false, 0, 0) + "\n", nil
		case slices.Contains(args, "main@origin..main") && slices.Contains(args, "--count"):
			return "0", nil
		case slices.Contains(args, "main..main@origin") && slices.Contains(args, "--count"):
			return "1", nil
		default:
			return "0", nil
		}
	}

	st, err := b.Status(t.Context(), "/tmp")
	require.NoError(t, err)
	require.Len(t, st.Bookmarks, 1)
	assert.Equal(t, "origin", st.Bookmarks[0].Remote)
	assert.Equal(t, 0, st.Bookmarks[0].Ahead)
	assert.Equal(t, 1, st.Bookmarks[0].Behind)
	assert.Equal(t, "behind", st.Bookmarks[0].State.String())
}

func TestCountRevs(t *testing.T) {
	tests := []struct {
		name   string
		output string
		err    error
		want   int
	}{
		{"no commits", "0", nil, 0},
		{"one commit", "1", nil, 1},
		{"two commits", "2", nil, 2},
		{"empty string error path", "", nil, 0},
		{"non-numeric output", "abc", nil, 0},
		{"runJJ error", "", assert.AnError, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &Backend{}
			b.runJJFn = func(_ context.Context, _ string, _ []string) (string, error) {
				return tt.output, tt.err
			}

			assert.Equal(t, tt.want, b.countRevs(t.Context(), "/tmp", "main..main@origin"))
		})
	}
}

func TestBackend_Status_NotAJJRepo(t *testing.T) {
	dir := t.TempDir()
	b := &Backend{}
	// When jj is not available or dir is not a jj repo, it may return empty output
	st, _ := b.Status(t.Context(), dir)
	// Should get empty or error status
	_ = st
}

func TestBackend_Run(t *testing.T) {
	dir := setupJJDir(t)

	backendtest.AssertRunOutputNotEmpty(t, &Backend{}, dir, []string{"log", "-r:", "-n1"})
}

func TestBackend_Run_NoArgs(t *testing.T) {
	backendtest.AssertRunNoArgs(t, &Backend{})
}

func TestBackend_Run_NonZeroExit(t *testing.T) {
	dir := setupJJDir(t)

	backendtest.AssertRunNonZeroExit(t, &Backend{}, dir, []string{"nonexistent"})
}

func TestBackend_Run_NoExecutable(t *testing.T) {
	dir := setupJJDir(t)

	b := &Backend{}

	t.Setenv("PATH", "")

	_, err := b.Run(t.Context(), dir, []string{"log"}, false)
	assert.Error(t, err)
}

func TestRunJJ_Failure(t *testing.T) {
	dir := setupJJDir(t)

	b := &Backend{runJJFn: defaultRunJJ}
	_, err := b.runJJ(
		t.Context(),
		dir,
		[]string{"log", "-r", "@", "--template", "invalid_template"},
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "jj log")
}

func TestBackend_Status_JjLogFailure(t *testing.T) {
	dir := setupJJDir(t)

	b := &Backend{}

	t.Setenv("PATH", "")

	_, err := b.Status(t.Context(), dir)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "jj log")
}

func TestDefaultRunJJ_StderrDoesNotCorruptStdout(t *testing.T) {
	// Regression test: defaultRunJJ used to write stdout and stderr into the
	// same buffer, so a warning jj prints to stderr while re-snapshotting the
	// working copy (exit code 0) would corrupt the JSON read from stdout.
	stubJJOnPath(t, "Warning: something jj printed to stderr\n", `{"changeId":"abc"}`)

	out, err := defaultRunJJ(t.Context(), t.TempDir(), []string{"log"})
	require.NoError(t, err)
	assert.JSONEq(t, `{"changeId":"abc"}`, out)
}

func TestDefaultRunJJ_ErrorSaysWhyOnOneLine(t *testing.T) {
	backendtest.RequireExternalBinary(t, "jj")

	_, err := defaultRunJJ(t.Context(), t.TempDir(), []string{"log"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "jj log: There is no jj repo in")
	assert.NotContains(t, err.Error(), "\n")
}

func TestBackend_Status_MalformedWorkingCopyOutput(t *testing.T) {
	// A stray warning line in runJJFn's output (e.g. from a jj version that
	// still emits one on stdout) must corrupt the JSON. Status must
	// surface this as an error, not silently return a zeroed status.
	b := &Backend{}
	b.runJJFn = func(_ context.Context, _ string, args []string) (string, error) {
		if slices.Contains(args, "@") && slices.Contains(args, "--template") {
			return "Warning: something jj printed to stderr\n{\"changeId\":\"abc\"}", nil
		}

		return "", nil
	}

	st, err := b.Status(t.Context(), "/tmp")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "jj log")
	assert.Empty(t, st.Ref)
}

//nolint:funlen // table-driven test with 3 cases
func TestBackend_Status_LocalAhead(t *testing.T) {
	tests := []struct {
		name      string
		wcOutput  string
		wantAhead int
		wantDirty bool
		wantMsg   string
	}{
		{
			name: "described",
			wcOutput: `{"changeId":"rlkvwrto","dirty":false,"conflict":false,` +
				`"description":"feat: initial","ago":"2 hours ago"}`,
			wantAhead: 2,
			wantMsg:   "feat: initial",
		},
		{
			name: "undescribed",
			wcOutput: `{"changeId":"rlkvwrto","dirty":false,"conflict":false,` +
				`"description":"","ago":"2 hours ago"}`,
			wantAhead: 2,
		},
		{
			name: "undescribed dirty",
			wcOutput: `{"changeId":"rlkvwrto","dirty":true,"conflict":false,` +
				`"description":"","ago":"2 hours ago"}`,
			wantAhead: 2,
			wantDirty: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &Backend{}
			b.runJJFn = func(_ context.Context, _ string, args []string) (string, error) {
				if slices.Contains(args, "@") && slices.Contains(args, "--template") {
					return tt.wcOutput, nil
				}

				if slices.Contains(args, headTmpl) {
					return "main\n", nil
				}

				if slices.Contains(args, "bookmark") && slices.Contains(args, "list") {
					return bookmarkRefJSON("main", "", false, true, false, 0, 0) + "\n", nil
				}

				if slices.Contains(args, "main..@- ~ empty()") && slices.Contains(args, "--count") {
					return "2", nil
				}

				return "", nil
			}

			st, err := b.Status(t.Context(), "/tmp")
			require.NoError(t, err)

			assert.Equal(t, tt.wantAhead, st.LocalAhead)
			assert.Equal(t, "main", st.Bookmarks[0].Name)
			assert.Equal(t, tt.wantDirty, st.Dirty)

			if tt.wantMsg != "" {
				assert.Equal(t, tt.wantMsg, st.CommitMsg)
			}
		})
	}
}

func TestBackend_Status_TrunkAhead(t *testing.T) {
	tests := []struct {
		name          string
		trunkCount    string
		wantTrunkHead int
	}{
		{name: "on trunk, nothing unmerged", trunkCount: "1", wantTrunkHead: 0},
		{name: "two unmerged commits", trunkCount: "3", wantTrunkHead: 2},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &Backend{}
			b.runJJFn = func(_ context.Context, _ string, args []string) (string, error) {
				if slices.Contains(args, "@") && slices.Contains(args, "--template") {
					return cleanWCJSON, nil
				}

				if slices.Contains(args, trunkTmpl) {
					return "trunk\n", nil
				}

				if slices.Contains(args, "trunk()..@") && slices.Contains(args, "--count") {
					return tt.trunkCount, nil
				}

				return "", nil
			}

			st, err := b.Status(t.Context(), "/tmp")
			require.NoError(t, err)
			assert.Equal(t, tt.wantTrunkHead, st.TrunkAhead)
		})
	}
}

func TestBackend_Status_NotOnTrunk(t *testing.T) {
	tests := []struct {
		name           string
		headName       string
		trunkName      string
		wantNotOnTrunk bool
	}{
		{name: "on trunk bookmark", headName: "main", trunkName: "main", wantNotOnTrunk: false},
		{name: "on feature bookmark", headName: "feature", trunkName: "main", wantNotOnTrunk: true},
		{name: "no bookmark under @", headName: "", trunkName: "main", wantNotOnTrunk: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := &Backend{}
			b.runJJFn = func(_ context.Context, _ string, args []string) (string, error) {
				if slices.Contains(args, "@") && slices.Contains(args, "--template") {
					return cleanWCJSON, nil
				}

				switch {
				case slices.Contains(args, headTmpl):
					return tt.headName + "\n", nil
				case slices.Contains(args, trunkTmpl):
					return "trunk\n" + tt.trunkName + "\torigin\n", nil
				}

				return "", nil
			}

			st, err := b.Status(t.Context(), "/tmp")
			require.NoError(t, err)
			assert.Equal(t, tt.wantNotOnTrunk, st.NotOnTrunk)
		})
	}
}

// Without a trunk, nothing can be unmerged into it.
func TestBackend_Status_NoTrunk(t *testing.T) {
	dir := initJJRepo(t)

	for _, args := range [][]string{
		{"commit", "-m", "one"}, {"commit", "-m", "two"}, {"bookmark", "create", "main", "-r", "@-"},
	} {
		c := exec.CommandContext(t.Context(), "jj", args...)
		c.Dir = dir
		out, err := c.CombinedOutput()
		require.NoError(t, err, string(out))
	}

	st, err := (&Backend{}).Status(t.Context(), dir)
	require.NoError(t, err)
	assert.Zero(t, st.TrunkAhead)
	assert.False(t, st.NeedsAttention())
}

func TestTrunkBookmark(t *testing.T) {
	for _, tt := range []struct {
		name, raw, head, want string
	}{
		{name: "none"},
		{name: "well-known name wins", raw: "aaa\torigin\nmain\torigin\n", head: "aaa", want: "main"},
		{name: "remote over local", raw: "develop\torigin\nfeature\n", head: "feature", want: "develop"},
		{name: "ignores colocated git refs", raw: "feature\tgit\ndev\torigin\nfeature\n", want: "dev"},
		{name: "head among several", raw: "a\torigin\ndev\torigin\n", head: "dev", want: "dev"},
		{name: "head not among several", raw: "a\torigin\ndev\torigin\n", head: "x", want: "a"},
		{name: "local only", raw: "feature\nmain\n", head: "feature", want: "main"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, trunkBookmark(tt.raw, tt.head))
		})
	}
}

// cloneWithExtraBookmark returns a jj clone whose origin has a bookmark "aaa",
// not present locally, at the same commit as main.
func cloneWithExtraBookmark(t *testing.T) (string, func(args ...string)) {
	t.Helper()
	backendtest.RequireIsolatedGit(t)
	isolateJJConfig(t)

	base := t.TempDir()
	clone := filepath.Join(base, "clone")

	run := func(dir, tool string, args ...string) {
		t.Helper()

		c := exec.CommandContext(t.Context(), tool, args...)
		c.Dir = dir
		out, err := c.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	run(base, "git", "init", "-q", "-b", "main", "origin")
	run(filepath.Join(base, "origin"), "git", "-c", "user.name=T", "-c", "user.email=t@t",
		"commit", "-q", "--allow-empty", "-m", "base")
	run(filepath.Join(base, "origin"), "git", "branch", "aaa")
	run(base, "jj", "git", "clone", "--colocate", "origin", clone)

	return clone, func(args ...string) {
		t.Helper()
		run(clone, "jj", args...)
	}
}

func TestBackend_Status_IgnoresRemoteBookmarkAtSameCommit(t *testing.T) {
	dir, jj := cloneWithExtraBookmark(t)

	st, err := (&Backend{}).Status(t.Context(), dir)
	require.NoError(t, err)
	require.Len(t, st.Bookmarks, 1)
	assert.Equal(t, "main", st.Bookmarks[0].Name)
	assert.Equal(t, backend.RefStateSynced, st.Bookmarks[0].State)
	assert.False(t, st.NotOnTrunk)

	jj("bookmark", "create", "a-feature", "-r", "@-")

	st, err = (&Backend{}).Status(t.Context(), dir)
	require.NoError(t, err)
	assert.Equal(t, "a-feature", st.Bookmarks[0].Name)
	assert.True(t, st.NotOnTrunk)
}

func TestMultiStepOps_Table(t *testing.T) {
	steps, ok := multiStepOps["pull"]
	require.True(t, ok, "pull must be a multi-step op")
	require.Len(t, steps, 2, "pull must have 2 steps")

	assert.Equal(t, []string{"git", "fetch"}, steps[0])
	assert.Equal(t, []string{"rebase", "-d", "trunk()"}, steps[1])
}

func TestBackend_Run_Pull(t *testing.T) {
	dir := initJJRepo(t)

	b := &Backend{}
	res, err := b.Run(t.Context(), dir, []string{"pull"}, false)
	require.NoError(t, err)

	// In a fresh repo there's no remote, so fetch fails with exit 1.
	// That's fine — the multi-step path was taken and returned the failure.
	assert.NotZero(t, res.ExitCode, "fetch should fail in repo with no remote")
	assert.Contains(t, res.Output, "No git remotes", "fetch error should mention no remotes")
}

func TestBackend_Run_Pull_FirstStepFails(t *testing.T) {
	dir := initJJRepo(t)
	b := &Backend{}

	orig := multiStepOps["pull"]
	multiStepOps["pull"] = [][]string{{"nonexistent-command"}, {"log"}}

	t.Cleanup(func() { multiStepOps["pull"] = orig })

	res, err := b.Run(t.Context(), dir, []string{"pull"}, false)
	require.NoError(t, err)
	assert.NotZero(t, res.ExitCode, "should fail on first step and not attempt step 2")
	assert.Contains(t, res.Output, "error", "output should contain error from nonexistent command")
}

func TestRunSteps_AllSucceed(t *testing.T) {
	dir := initJJRepo(t)

	res, err := runSteps(t.Context(), dir, "test",
		[][]string{{"log", "-r", "@", "-n1", "--no-graph", "--color=never"}}, false)

	require.NoError(t, err)
	assert.Zero(t, res.ExitCode)
}

func TestRunSteps_AccumulatesOutput(t *testing.T) {
	const stepOutput = "step-output\n"

	dir := initJJRepo(t)

	logStep := []string{
		"log", "-r", "@", "-n1", "--no-graph", "--color=never",
		"--template", `"step-output\n"`,
	}

	res, err := runSteps(t.Context(), dir, "test",
		[][]string{logStep, logStep}, false)

	require.NoError(t, err)
	assert.Zero(t, res.ExitCode)
	assert.Equal(t, stepOutput+stepOutput, res.Output,
		"output from every step should be returned, not dropped")
}

func TestRunSteps_InfraError(t *testing.T) {
	dir := initJJRepo(t)

	t.Setenv("PATH", "")

	_, err := runSteps(t.Context(), dir, "test",
		[][]string{{"log"}}, false)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "jj test")
}

func TestRunSteps_ErrorKeepsOutput(t *testing.T) {
	binDir := t.TempDir()
	script := "#!/bin/sh\necho \"$1\"\n[ \"$1\" = one ] || exec sleep 60\n"
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "jj"), []byte(script), 0o755))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	res, err := runSteps(ctx, t.TempDir(), "test", [][]string{{"one"}, {"two"}}, false)
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Equal(t, "one\ntwo\n", res.Output)
}

func TestBackend_Subcommands(t *testing.T) {
	backendtest.RequireExternalBinary(t, "jj")

	b := &Backend{}

	cmds, err := b.Subcommands(t.Context())
	require.NoError(t, err)

	require.NotEmpty(t, cmds)

	expect := []string{"status", "log", "diff", "new", "describe", "commit", "git"}

	for _, want := range expect {
		assert.Contains(t, cmds, want)
	}
}

func TestBackend_Subcommands_Error(t *testing.T) {
	backendtest.AssertSubcommandsErrorsOnCanceledContext(t, &Backend{})
}

func TestParseJjCmdList(t *testing.T) {
	got := parseJjCmdList(jjSampleCompletion())
	want := []string{
		"abandon", "b", "bookmark", "commit",
		"describe", "diff", "git", "log",
		"new", "rebase", "status",
	}

	require.Len(t, got, len(want))
	assert.Equal(t, want, got)
}

func TestParseJjCmdListAliases(t *testing.T) {
	sample := `
        jj,status)
                cmd="jj__subcmd__status"
        jj,st)
                cmd="jj__subcmd__status__st"
        jj,diff)
                cmd="jj__subcmd__diff"
        jj,d)
                cmd="jj__subcmd__diff__d"
`

	got := parseJjCmdList(sample)
	assert.Len(t, got, 4)
}

func TestParseJjCmdListEmpty(t *testing.T) {
	assert.Empty(t, parseJjCmdList(""))
}

func TestParseJjCmdListNoEntries(t *testing.T) {
	assert.Empty(t, parseJjCmdList("some random bash code\nno jj entries here\n"))
}

func TestParseJjCmdListSkipsEmptySub(t *testing.T) {
	got := parseJjCmdList("        jj,)\n        jj,status)\n")
	assert.Equal(t, []string{"status"}, got)
}

func TestParseJjCmdListDeduplicates(t *testing.T) {
	input := `        jj,status)
                cmd="x"
        jj,status)
                cmd="y"
        jj,log)
                cmd="z"
`

	got := parseJjCmdList(input)
	assert.Len(t, got, 2)
}

func TestParseJjCmdListSorted(t *testing.T) {
	got := parseJjCmdList(`
        jj,status)
        jj,log)
        jj,abandon)
`)
	assert.True(t, slices.IsSorted(got))
}

func TestBackend_Run_Pull_Args(t *testing.T) {
	dir := initJJRepo(t)
	b := &Backend{}

	_, err := b.Run(t.Context(), dir, []string{"pull", "--tags"}, false)
	require.ErrorIs(t, err, errUnsupportedArg)
	require.ErrorContains(t, err, "--tags")

	_, err = b.Run(t.Context(), dir, []string{"pull", "--rebase", "--autostash"}, false)
	assert.NoError(t, err, "flags for what jj's pull does anyway should be accepted")
}
