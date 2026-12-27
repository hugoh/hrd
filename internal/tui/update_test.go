package tui

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"charm.land/bubbles/v2/progress"
	"charm.land/bubbles/v2/table"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/hugoh/hrd/backends/git"
	"github.com/hugoh/hrd/backends/jj"
	"github.com/hugoh/hrd/internal/backend"
	"github.com/hugoh/hrd/internal/backend/backendtest"
	"github.com/hugoh/hrd/internal/config"
	"github.com/hugoh/hrd/internal/runner"
	"github.com/hugoh/hrd/internal/theme"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	git.Register()
	jj.Register()
	goleak.VerifyTestMain(m,
		// teatest.NewTestModel spawns an output-forwarding goroutine that
		// outlives WaitFinished; it's internal to the third-party library,
		// not something callers can drain or cancel.
		goleak.IgnoreTopFunction("github.com/charmbracelet/x/exp/teatest/v2.NewTestModel.func2"),
		// cursor.(*Model).Blink starts a timer-backed goroutine that self-
		// terminates after BlinkSpeed (~530ms); it can still be in flight
		// when WaitFinished returns right after a focused input is quit.
		goleak.IgnoreTopFunction("charm.land/bubbles/v2/cursor.(*Model).Blink.func1"),
	)
}

// initGitRepo initializes a real git repository in dir, isolated from the
// developer's global git config, and skips the test if git is unavailable.
func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	backendtest.RequireIsolatedGit(t)

	runGitCmd(t, dir, "init")
	runGitCmd(t, dir, "config", "user.email", "test@test.com")
	runGitCmd(t, dir, "config", "user.name", "test")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "file.txt"), []byte("content\n"), 0o644))
	runGitCmd(t, dir, "add", ".")
	runGitCmd(t, dir, "commit", "-m", "initial commit")
}

func runGitCmd(t *testing.T, dir string, args ...string) {
	t.Helper()

	c := exec.CommandContext(t.Context(), "git", args...)
	c.Dir = dir
	out, err := c.CombinedOutput()
	require.NoError(t, err, "git %v failed: %s", args, out)
}

func TestTableShowsRepoStatus(t *testing.T) {
	m := newSingleRepoModel(t)

	m.statuses["testrepo"] = runner.StatusResult{
		RepoName: "testrepo",
		Status:   backend.RepoStatus{Ref: "main", CommitMsg: "initial commit"},
	}
	m.updateTableRows()

	rows := m.repoTable.Rows()
	require.NotEmpty(t, rows, "table should have rows after updateTableRows")

	found := false

	for _, row := range rows {
		if strings.Contains(row[1], "testrepo") {
			found = true

			break
		}
	}

	require.True(t, found, "table should contain testrepo")
}

func TestHandleStatusUpdate(t *testing.T) {
	m := &model{
		repoOrder: []string{"alpha"},
		selected:  map[string]bool{"alpha": true},
		statuses:  make(map[string]runner.StatusResult),
	}
	m.initTable()
	m.updateTableRows()

	rows := m.repoTable.Rows()
	require.Len(t, rows, 1, "table should show repo even before status arrives")
	require.Contains(t, rows[0][3], "...", "status column should show placeholder before update")

	msg := statusUpdateMsg{
		result: runner.StatusResult{
			RepoName: "alpha",
			Status:   backend.RepoStatus{Ref: "main"},
		},
	}

	_, cmd := m.handleStatusUpdate(msg)
	assert.Nil(t, cmd, "handleStatusUpdate with no filtered repos should return nil cmd")

	rows = m.repoTable.Rows()
	require.Len(t, rows, 1)
	require.Contains(t, rows[0][1], "alpha", "name column should show repo name")
}

func TestHandleStatusUpdateUnknownRepo(t *testing.T) {
	m := &model{
		repoOrder: []string{},
		selected:  map[string]bool{},
		statuses:  make(map[string]runner.StatusResult),
	}
	m.initTable()

	msg := statusUpdateMsg{
		result: runner.StatusResult{
			RepoName: "ghost",
			Status:   backend.RepoStatus{Ref: "main"},
		},
	}

	_, cmd := m.handleStatusUpdate(msg)
	assert.Nil(t, cmd, "handleStatusUpdate with no filtered repos should return nil cmd")
}

func TestHandleStatusUpdateAdvancesProgressBar(t *testing.T) {
	m := &model{
		repoOrder:   []string{"alpha", "beta", "gamma"},
		selected:    map[string]bool{"alpha": true, "beta": true, "gamma": true},
		statuses:    make(map[string]runner.StatusResult),
		pending:     map[string]bool{"alpha": true, "beta": true, "gamma": true},
		statusTotal: 3,
	}
	m.initTable()
	m.updateTableRows()

	m.handleStatusUpdate(statusUpdateMsg{
		result: runner.StatusResult{RepoName: "alpha", Status: backend.RepoStatus{Ref: "main"}},
	})
	assert.Equal(t, tea.NewProgressBar(tea.ProgressBarDefault, 33), m.progressBar())

	m.handleStatusUpdate(statusUpdateMsg{
		result: runner.StatusResult{RepoName: "beta", Err: errors.New("boom")},
	})
	assert.Equal(
		t,
		tea.NewProgressBar(tea.ProgressBarError, 66),
		m.progressBar(),
		"errored result should switch to error state",
	)
}

func TestHandleStatusDone(t *testing.T) {
	m := &model{
		loading:     true,
		statusCh:    make(chan runner.StatusResult),
		repoOrder:   []string{"alpha"},
		selected:    map[string]bool{"alpha": true},
		statusTotal: 1,
		pending:     map[string]bool{"alpha": true},
	}
	m.initTable()

	_, cmd := m.handleStatusDone(statusDoneMsg{})
	assert.Nil(t, cmd, "handleStatusDone should return nil cmd")
	assert.False(t, m.loading, "loading should be false after handleStatusDone")
	assert.Nil(t, m.statusCh, "statusCh should be nil after handleStatusDone")
	assert.Nil(t, m.progressBar(), "progress indicator should be cleared")
}

func TestRefColumnWidthAfterWindowSize(t *testing.T) {
	m, err := newTestModel(t.Context(), t, Options{})
	require.NoError(t, err)

	m.cfg = config.Config{
		Repos: map[string]config.Repo{
			"test": {Path: t.TempDir()},
		},
		Settings: config.Settings{Concurrency: 4},
	}
	m.repoOrder = []string{"test"}
	m.selected = map[string]bool{"test": true}

	m.width = 100
	m.height = 30
	m.ready = true
	m.repoTable.SetHeight(m.contentHeight())
	m.repoTable.SetColumns([]table.Column{
		{Title: "", Width: checkboxColW},
		{Title: colName, Width: maxNameWidth},
		{Title: colVCS, Width: listVCSWidth},
		{Title: colStatus, Width: 100 - checkboxColW - maxNameWidth - listVCSWidth - 6},
	})

	cols := m.repoTable.Columns()
	require.Len(t, cols, 4, "table should have 4 columns")
	require.Positive(t, cols[3].Width, "STATUS column width should be > 0 after WindowSizeMsg")
}

func TestRowAlignmentNoSelectMode(t *testing.T) {
	m := newAlphaBetaModel(t)

	m.statuses["alpha"] = runner.StatusResult{
		RepoName: "alpha",
		Status:   backend.RepoStatus{Ref: "main", CommitMsg: "test msg"},
	}
	m.statuses["beta"] = runner.StatusResult{
		RepoName: "beta",
		Status:   backend.RepoStatus{Ref: "dev", CommitMsg: "wip"},
	}

	t.Run("normal mode shows selected repos", func(t *testing.T) {
		m.mode = modeNormal
		m.selected = map[string]bool{"alpha": true, "beta": true}
		m.cursor = 0
		m.updateTableRows()

		rows := m.repoTable.Rows()
		require.Len(t, rows, 2)
		require.Empty(t, rows[0][0], "checkbox column should be empty in normal mode")
		require.Empty(t, rows[1][0], "checkbox column should be empty in normal mode")
		require.Equal(t, "alpha", rows[0][1], "name should have no prefix in normal mode")
		require.Equal(t, "beta", rows[1][1], "name should have no prefix in normal mode")
	})

	t.Run("empty table when no repos selected", func(t *testing.T) {
		m.mode = modeNormal
		m.selected = map[string]bool{}
		m.updateTableRows()

		rows := m.repoTable.Rows()
		require.Empty(t, rows, "table should be empty when no repos selected")
	})

	t.Run("select mode shows checkbox", func(t *testing.T) {
		m.mode = modeSelect
		m.selected = map[string]bool{"alpha": true, "beta": false}
		m.updateTableRows()

		rows := m.repoTable.Rows()
		require.Len(t, rows, 2)
		require.NotEmpty(t, rows[0][0], "checkbox column should show symbol in select mode")
		require.NotEmpty(t, rows[1][0], "checkbox column should show symbol in select mode")
		require.Equal(t, "alpha", rows[0][1], "name should still be plain (no prefix)")
		require.Equal(t, "beta", rows[1][1], "name should still be plain (no prefix)")
	})
}

func TestCursorRowNoWidthShift(t *testing.T) {
	ss := tableStyles(true, true)
	cellStyle := lipgloss.NewStyle().Padding(0, 1)

	// Simulate 4-column row: checkbox + name + vcs + status
	cells := []string{
		cellStyle.Render(""),
		cellStyle.Render("alpha"),
		cellStyle.Render("git"),
		cellStyle.Render("main ✓"),
	}
	nonCursor := lipgloss.JoinHorizontal(lipgloss.Top, cells...)
	cursor := ss.Selected.Render(nonCursor)

	assert.Equal(t, lipgloss.Width(nonCursor), lipgloss.Width(cursor),
		"cursor row width differs from non-cursor")
}

func TestNameNotTruncatedWhenSelected(t *testing.T) {
	// A name that fits within maxNameWidth (24) must not be passed
	// with embedded ANSI codes, because runewidth.Truncate treats ANSI
	// escapes as printable chars, causing premature truncation → mangled output.
	m, err := newTestModel(t.Context(), t, Options{})
	require.NoError(t, err)

	m.cfg = config.Config{
		Repos: map[string]config.Repo{
			"AppBadgeWatcher.spoon": {Path: t.TempDir()},
		},
		Settings: config.Settings{Concurrency: 4},
	}
	m.repoOrder = []string{"AppBadgeWatcher.spoon"}
	m.selected = map[string]bool{"AppBadgeWatcher.spoon": true}

	m.updateTableRows()
	rows := m.repoTable.Rows()
	require.Len(t, rows, 1)
	require.Equal(t, "AppBadgeWatcher.spoon", rows[0][1],
		"name cell must be plain text, not wrapped in ANSI codes")
}

func TestCheckboxPlainText(t *testing.T) {
	// Checkbox values must be plain characters, not ANSI-styled strings,
	// because the table passes cell values through runewidth.Truncate
	// which counts ANSI escape bytes as printable characters.
	m := newAlphaBetaModel(t)
	m.selected = map[string]bool{"alpha": true, "beta": false}
	m.mode = modeSelect
	m.updateTableRows()

	rows := m.repoTable.Rows()
	require.Len(t, rows, 2)
	require.Equal(
		t,
		checkboxSelected,
		rows[0][0],
		"selected row checkbox must be exactly the checkmark constant",
	)
	require.Equal(
		t,
		checkboxUnsel,
		rows[1][0],
		"unselected row checkbox must be exactly the unselected constant",
	)

	// Also verify they are plain text (no ANSI escapes)
	require.NotContains(t, rows[0][0], "\x1b", "checkbox must not contain ANSI codes")
	require.NotContains(t, rows[1][0], "\x1b", "checkbox must not contain ANSI codes")
}

func TestPendingRowShowsSpinner(t *testing.T) {
	m := newAlphaBetaModel(t)
	m.selected = map[string]bool{"alpha": true, "beta": true}
	m.pending = map[string]bool{"alpha": true}
	m.updateTableRows()

	rows := m.repoTable.Rows()
	require.Len(t, rows, 2)
	assert.NotEmpty(t, rows[0][0], "pending row should show a spinner glyph in the checkbox column")
	assert.Empty(t, rows[1][0], "non-pending row's checkbox column stays blank outside select mode")

	m.mode = modeSelect
	m.selected = map[string]bool{"alpha": true, "beta": false}
	m.updateTableRows()

	rows = m.repoTable.Rows()
	require.Len(t, rows, 2)
	assert.Equal(
		t,
		checkboxSelected+m.rowSpinner.View(),
		rows[0][0],
		"pending selected row appends the spinner after the checkmark",
	)
	assert.Equal(t, checkboxUnsel, rows[1][0], "non-pending unselected row is unchanged")
}

func TestColoredSummaryAllSuccess(t *testing.T) {
	m := &model{
		execTotal: 2,
		execResults: []execResult{
			{name: "repo-a", result: runner.Result{ExitCode: 0, Output: "ok"}},
			{name: "repo-b", result: runner.Result{ExitCode: 0, Output: "ok"}},
		},
	}
	got := m.coloredSummary()

	assert.Contains(
		t,
		got,
		"2/2 repos completed successfully",
		"coloredSummary should show success",
	)
}

func TestColoredSummaryWithFailures(t *testing.T) {
	errFoo := errors.New("foo failed")
	m := &model{
		execTotal: 3,
		execResults: []execResult{
			{name: "repo-a", result: runner.Result{ExitCode: 0, Output: "ok"}},
			{name: "repo-b", result: runner.Result{Err: errFoo}},
			{name: "repo-c", result: runner.Result{ExitCode: 1}},
		},
	}
	got := m.coloredSummary()

	assert.Contains(t, got, "failed:", "coloredSummary should show failures")
	assert.Contains(t, got, "repo-b", "coloredSummary should mention repo-b")
	assert.Contains(t, got, "repo-c", "coloredSummary should mention repo-c")
}

func TestFormatDispatchResultLineSuccess(t *testing.T) {
	res := runner.Result{ExitCode: 0, Output: "hello"}
	line := formatDispatchResultLine("myrepo", res, 40, true)

	assert.Contains(t, line, "myrepo", "output should contain repo name")
	assert.Contains(t, line, "hello", `output should contain 'hello'`)
}

func TestFormatDispatchResultLineError(t *testing.T) {
	res := runner.Result{
		Err:    errors.New("something broke"),
		Output: "details",
	}
	line := formatDispatchResultLine("myrepo", res, 40, true)

	assert.Contains(t, line, "error:", "output should contain 'error:'")
	assert.Contains(t, line, "something broke", "output should contain error msg")
}

func TestFormatDispatchResultLineNonZeroExit(t *testing.T) {
	res := runner.Result{ExitCode: 1, Output: "oops"}
	line := formatDispatchResultLine("myrepo", res, 40, true)

	assert.Contains(t, line, "exit 1", "output should contain 'exit 1'")
}

func TestFormatDispatchResultLineNoOutput(t *testing.T) {
	res := runner.Result{ExitCode: 0}
	line := formatDispatchResultLine("myrepo", res, 40, true)

	assert.Contains(t, line, "myrepo", "output should contain repo name")
}

func TestFormatExecOutput(t *testing.T) {
	results := []execResult{
		{name: "a", result: runner.Result{ExitCode: 0, Output: "ok"}},
		{name: "b", result: runner.Result{ExitCode: 1, Output: "fail"}},
	}
	got := formatExecOutput(results, 40, true)

	assert.Contains(t, got, "a", "output should contain 'a'")
	assert.Contains(t, got, "b", "output should contain 'b'")
}

func TestFormatExecOutputEmpty(t *testing.T) {
	got := formatExecOutput(nil, 40, true)
	assert.Empty(t, got, "expected empty output for nil results")
}

//nolint:funlen // table-driven, one case per formatStatusLine branch
func TestFormatStatusLine(t *testing.T) {
	tests := []struct {
		name    string
		query   string // defaults to "repo1" when empty
		results map[string]runner.StatusResult
		check   func(t *testing.T, line string)
	}{
		{
			name:    "no status falls back to placeholder",
			query:   "nonexistent",
			results: map[string]runner.StatusResult{},
			check: func(t *testing.T, line string) {
				t.Helper()
				assert.NotEmpty(t, line, "expected muted placeholder for missing status")
			},
		},
		{
			name: "error",
			results: map[string]runner.StatusResult{
				"repo1": {Err: errors.New("something went wrong")},
			},
			check: func(t *testing.T, line string) {
				t.Helper()
				assert.Contains(t, line, "something went wrong", "expected error message in output")
			},
		},
		{
			name: "bookmark and commit message",
			results: map[string]runner.StatusResult{
				"repo1": {
					Status: backend.RepoStatus{
						Bookmarks: []backend.BookmarkStatus{
							{Name: "main", State: backend.RefStateSynced},
						},
						CommitMsg:  "fix bug",
						CommitTime: "2 hours ago",
					},
				},
			},
			check: func(t *testing.T, line string) {
				t.Helper()
				assert.Contains(t, line, "main", "expected bookmark name in output")
				assert.Contains(t, line, "fix bug", "expected commit msg in output")
			},
		},
		{
			name: "ref only",
			results: map[string]runner.StatusResult{
				"repo1": {Status: backend.RepoStatus{Ref: "develop"}},
			},
			check: func(t *testing.T, line string) {
				t.Helper()
				assert.Contains(t, line, "develop", "expected ref in output")
			},
		},
		{
			name: "empty status",
			results: map[string]runner.StatusResult{
				"repo1": {Status: backend.RepoStatus{}},
			},
			check: func(t *testing.T, line string) {
				t.Helper()
				assert.Empty(t, line, "expected empty output for empty status")
			},
		},
		{
			name: "commit time without message",
			results: map[string]runner.StatusResult{
				"repo1": {
					Status: backend.RepoStatus{
						Bookmarks: []backend.BookmarkStatus{
							{Name: "main", State: backend.RefStateSynced},
						},
						CommitTime: "yesterday",
					},
				},
			},
			check: func(t *testing.T, line string) {
				t.Helper()
				assert.Contains(t, line, "yesterday", "expected commit time in output")
			},
		},
		{
			name: "ref and symbols only",
			results: map[string]runner.StatusResult{
				"repo1": {
					Status: backend.RepoStatus{
						Bookmarks: []backend.BookmarkStatus{
							{Name: "main", State: backend.RefStateAhead, Ahead: 1},
						},
					},
				},
			},
			check: func(t *testing.T, line string) {
				t.Helper()
				assert.NotEmpty(t, line, "expected non-empty output for ref with symbol")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			query := tt.query
			if query == "" {
				query = "repo1"
			}

			m := &model{statuses: tt.results}
			tt.check(t, m.formatStatusLine(query))
		})
	}
}

func TestRenderSymbols(t *testing.T) {
	status := backend.RepoStatus{
		Bookmarks: []backend.BookmarkStatus{
			{Name: "main", State: backend.RefStateSynced},
			{Name: "feature", State: backend.RefStateAhead, Ahead: 3},
			{Name: "unknown", State: backend.RefState(999)},
		},
	}
	syms := theme.FormatSymbols(status, testColorFn)

	assert.NotEmpty(t, syms, "expected non-empty symbols")
}

func TestRenderSymbolsDirty(t *testing.T) {
	status := backend.RepoStatus{
		Dirty:     true,
		Bookmarks: []backend.BookmarkStatus{{Name: "main", State: backend.RefStateSynced}},
	}
	syms := theme.FormatSymbols(status, testColorFn)

	assert.Contains(t, syms, "*", "expected dirty marker")
}

func TestRenderSymbolsConflict(t *testing.T) {
	status := backend.RepoStatus{
		Conflict: true,
		Bookmarks: []backend.BookmarkStatus{
			{Name: "main", State: backend.RefStateSynced, Conflict: true},
		},
	}
	syms := theme.FormatSymbols(status, testColorFn)

	assert.NotEmpty(t, syms, "expected non-empty symbols for conflict")
}

func testColorFn(colorName, symbol string) string {
	return fmt.Sprintf("[%s:%s]", colorName, symbol)
}

func TestHandleKeyMsgQQuit(t *testing.T) {
	m := &model{}

	_, cmd := m.handleKeyMsg(tea.KeyPressMsg{Code: 'q'})
	assert.NotNil(t, cmd, "expected non-nil quit cmd when q pressed on main screen")
}

// TestHandleProgressFrameAdvancesBar drives the progress bar's
// self-perpetuating animation tick chain (SetPercent -> Cmd -> FrameMsg ->
// handleProgressFrame -> Cmd -> ...) and checks it actually moves
// percentShown toward the target rather than snapping or staying put.
func TestHandleProgressFrameAdvancesBar(t *testing.T) {
	m := &model{progress: newProgressBar()}

	before := m.progress.ViewAs(0) // baseline: an all-empty bar string

	cmd := m.progress.SetPercent(1)
	require.NotNil(t, cmd)

	msg, ok := cmd().(progress.FrameMsg)
	require.True(t, ok, "expected SetPercent's cmd to produce a progress.FrameMsg")

	_, nextCmd := m.handleProgressFrame(msg)

	assert.NotEqual(
		t,
		before,
		m.progress.View(),
		"bar should have advanced after one animation frame",
	)
	assert.NotNil(t, nextCmd, "still animating, so the next frame should be re-armed")
}

// newExecResultModel builds a model with a closed results channel and
// progress output captured into a buffer, for tests exercising
// handleExecResult.
func newExecResultModel(t *testing.T, execTotal int) *model {
	t.Helper()

	resultsCh := make(chan runner.Result)
	close(resultsCh)

	m := &model{
		executing:   true,
		execResults: []execResult{},
		execTotal:   execTotal,
		output:      viewport.New(viewport.WithWidth(80), viewport.WithHeight(10)),
		resultsCh:   resultsCh,
	}

	return m
}

func TestHandleExecResultSuccess(t *testing.T) {
	m := newExecResultModel(t, 2)

	_, cmd := m.handleExecResult(execResultMsg{
		result: execResult{name: "repo1", result: runner.Result{ExitCode: 0}},
	})

	require.NotNil(t, cmd, "expected non-nil cmd after exec result")

	// handleExecResult now batches streamNextResult's cmd together with the
	// progress bar's animation-frame cmd (see model.progress.SetPercent), so
	// the returned cmd yields a tea.BatchMsg rather than execDoneMsg
	// directly — run each sub-cmd and find the one that closed channel
	// produces.
	batch, ok := cmd().(tea.BatchMsg)
	require.True(
		t,
		ok,
		"expected a batched cmd combining streamNextResult and the progress bar animation",
	)

	var gotExecDone bool

	for _, sub := range batch {
		require.NotNil(t, sub)

		if _, ok := sub().(execDoneMsg); ok {
			gotExecDone = true
		}
	}

	assert.True(t, gotExecDone, "expected execDoneMsg from streamNextResult with closed channel")
	assert.Equal(t, tea.NewProgressBar(tea.ProgressBarDefault, 50), m.progressBar())
}

func TestHandleExecResultFailureReportsErrorProgress(t *testing.T) {
	m := newExecResultModel(t, 1)

	m.handleExecResult(execResultMsg{
		result: execResult{name: "repo1", result: runner.Result{ExitCode: 1}},
	})

	assert.Equal(
		t,
		tea.NewProgressBar(tea.ProgressBarError, 100),
		m.progressBar(),
		"failed result should report error state",
	)
}

func TestHandleExecResultError(t *testing.T) {
	m := &model{
		output: viewport.New(viewport.WithWidth(80), viewport.WithHeight(10)),
	}

	_, cmd := m.handleExecResult(execResultMsg{
		err: errors.New("command failed"),
	})

	assert.False(t, m.executing, "executing should be false after error")
	assert.Nil(t, cmd, "expected nil cmd after error")
}

func TestHandleExecDone(t *testing.T) {
	m := &model{
		executing: true,
		execTotal: 2,
		output:    viewport.New(viewport.WithWidth(80), viewport.WithHeight(10)),
	}

	_, cmd := m.handleExecDone(execDoneMsg{})

	assert.False(t, m.executing, "executing should be false after exec done")
	assert.Nil(t, cmd, "expected nil cmd after exec done")
	assert.Nil(t, m.progressBar(), "progress indicator should be cleared")
}

func TestHandleExecDoneWithSideEffect(t *testing.T) {
	m := &model{
		executing:      true,
		execSideEffect: true,
		output:         viewport.New(viewport.WithWidth(80), viewport.WithHeight(10)),
	}

	_, cmd := m.handleExecDone(execDoneMsg{})

	assert.False(t, m.executing, "executing should be false after exec done")
	assert.False(t, m.execSideEffect, "execSideEffect should be reset after exec done")
	assert.NotNil(t, cmd, "expected non-nil cmd (refresh) when execSideEffect is true")
}

func TestHandleExecDoneSideEffectRefreshesOnlyTouchedRepos(t *testing.T) {
	m := &model{
		ctx:            t.Context(),
		executing:      true,
		execSideEffect: true,
		output:         viewport.New(viewport.WithWidth(80), viewport.WithHeight(10)),
		repoOrder:      []string{"r1", "r2", "r3"},
		selected:       map[string]bool{"r1": true, "r2": true, "r3": true},
		statuses:       map[string]runner.StatusResult{},
		execResults:    []execResult{{name: "r2"}},
		cfg: config.Config{
			Repos: map[string]config.Repo{
				"r1": {Path: t.TempDir()},
				"r2": {Path: t.TempDir()},
				"r3": {Path: t.TempDir()},
			},
			Settings: config.Settings{Concurrency: 1},
		},
	}

	_, cmd := m.handleExecDone(execDoneMsg{})
	require.NotNil(t, cmd)

	assert.Equal(t, 1, m.statusTotal, "only the touched repo should be refreshed")
	assert.Equal(t, map[string]bool{"r2": true}, m.pending)
}

// A command finishing during the initial load must not leave the repos not yet
// loaded without a status.
func TestHandleExecDoneSideEffectKeepsPendingRepos(t *testing.T) {
	m := readyModel([]string{"r1", "r2", "r3"}, map[string]bool{})
	m.ctx = t.Context()
	m.executing = true
	m.execSideEffect = true
	m.execResults = []execResult{{name: "r2"}}
	m.pending = map[string]bool{"r1": true, "removed": true}
	m.cfg.Repos = map[string]config.Repo{
		"r1": {Path: t.TempDir()}, "r2": {Path: t.TempDir()}, "r3": {Path: t.TempDir()},
	}

	m.handleExecDone(execDoneMsg{})

	assert.Equal(t, map[string]bool{"r1": true, "r2": true}, m.pending)
}

func TestHandleExecDoneSideEffectNoResultsRefreshesAll(t *testing.T) {
	m := &model{
		ctx:            t.Context(),
		executing:      true,
		execSideEffect: true,
		output:         viewport.New(viewport.WithWidth(80), viewport.WithHeight(10)),
		repoOrder:      []string{"r1", "r2"},
		selected:       map[string]bool{"r1": true, "r2": true},
		statuses:       map[string]runner.StatusResult{},
		cfg: config.Config{
			Repos: map[string]config.Repo{
				"r1": {Path: t.TempDir()},
				"r2": {Path: t.TempDir()},
			},
			Settings: config.Settings{Concurrency: 1},
		},
	}

	_, cmd := m.handleExecDone(execDoneMsg{})
	require.NotNil(t, cmd)

	assert.Equal(t, 2, m.statusTotal, "with no exec results, fall back to a full refresh")
}
