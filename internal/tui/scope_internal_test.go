package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/hugoh/hrd/internal/backend"
	"github.com/hugoh/hrd/internal/config"
	"github.com/hugoh/hrd/internal/runner"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// markedDir creates a directory that is detected as a repo of the given kind.
func markedDir(t *testing.T, path, marker string) string {
	t.Helper()
	backend.ResetDetectCache()
	require.NoError(t, os.MkdirAll(filepath.Join(path, marker), 0o750))

	return path
}

// mixedModel has a git repo "g", a jj repo "j" and an alias "both" with a
// variant for each of variants.
func mixedModel(t *testing.T, variants map[string]string) *model {
	t.Helper()

	m := readyModel([]string{"g", "j"}, map[string]bool{"g": true, "j": true})
	m.initInput()
	m.initOutput()
	m.cfg.Repos = map[string]config.Repo{
		"g": {Path: markedDir(t, t.TempDir(), ".git")},
		"j": {Path: markedDir(t, t.TempDir(), ".jj")},
	}
	m.cfg.Aliases = map[string]config.AliasSpec{"both": {Backends: variants}}

	return m
}

func runInput(t *testing.T, m *model, input string) map[string]runner.Result {
	t.Helper()
	m.input.SetValue(input)
	m.handleInputEnter()
	require.NotNil(t, m.resultsCh)
	t.Cleanup(m.execCancelAll)

	results := make(map[string]runner.Result)
	for res := range m.resultsCh {
		results[res.RepoName] = res
	}

	return results
}

func TestCommandBar_AliasRunsEachBackendsVariant(t *testing.T) {
	m := mixedModel(t, map[string]string{"git": "!echo for-git", "jj": "!echo for-jj"})

	results := runInput(t, m, "both extra")
	assert.Equal(t, "for-git extra\n", results["g"].Output)
	assert.Equal(t, "for-jj extra\n", results["j"].Output)
	assert.Equal(t, 2, m.execTotal)
	assert.Equal(t, HistoryEntry{Command: "both extra"}, m.persState.History[0],
		"history should keep the alias, not one backend's expansion")
}

func TestCommandBar_AliasSkipsBackendWithoutVariant(t *testing.T) {
	m := mixedModel(t, map[string]string{"jj": "!echo for-jj"})

	results := runInput(t, m, "both")
	assert.Contains(t, results["g"].Output, "skipped")
	assert.Equal(t, "for-jj\n", results["j"].Output)
	assert.Equal(t, 2, m.execTotal)
}

func TestCommandBar_AliasWithoutAnyVariantAlerts(t *testing.T) {
	m := mixedModel(t, map[string]string{"hg": "!echo"})
	m.input.SetValue("both")
	m.handleInputEnter()
	assert.Equal(t, modalAlert, m.modal)
	assert.Nil(t, m.resultsCh)
}

// Run in a jj-only repo, git would act on a git repo further up the tree.
func TestCommandBar_BackendCommandSkipsOtherRepos(t *testing.T) {
	m := mixedModel(t, nil)

	results := runInput(t, m, "git version")
	assert.Contains(t, results["g"].Output, "git version")
	assert.Contains(t, results["j"].Output, "skipped")
	assert.Equal(t, HistoryEntry{Prefix: "git", Command: "version"}, m.persState.History[0])
}

func TestCommandBar_BackendCommandWithoutMatchingRepoAlerts(t *testing.T) {
	m := mixedModel(t, nil)
	m.selected = map[string]bool{"j": true}
	m.input.SetValue("git version")
	m.handleInputEnter()
	assert.Equal(t, modalAlert, m.modal)
	assert.Nil(t, m.resultsCh)
}

func TestCommandBar_AliasCannotShadowBuiltin(t *testing.T) {
	m := mixedModel(t, map[string]string{"git": "!echo"})
	m.cfg.Aliases["push"] = config.AliasSpec{Command: "!echo shadowed"}
	m.opts.Builtins = map[string]bool{"push": true}

	plan := m.planUnifiedCmd([]string{"g"}, "push --tags")
	assert.Equal(t, []execRun{{names: []string{"g"}, cmd: "push --tags"}}, plan.runs)

	suggestions := m.unifiedSuggestions()
	assert.Contains(t, suggestions, "both")
	assert.Len(
		t,
		suggestions,
		len(vcsSubcommands)+2,
		"push is listed once; both and up are aliases",
	)
}

func TestCommandBar_InvalidVariantFailsOnlyItsRepos(t *testing.T) {
	m := mixedModel(t, map[string]string{"git": `git log "`, "jj": "!echo for-jj"})

	results := runInput(t, m, "both")
	require.Error(t, results["g"].Err)
	assert.Equal(t, "for-jj\n", results["j"].Output)
}

func TestSaveGroup_KeepsRootRepos(t *testing.T) {
	root := t.TempDir()
	markedDir(t, filepath.Join(root, "one"), ".git")
	markedDir(t, filepath.Join(root, "two"), ".git")

	path := filepath.Join(t.TempDir(), "config.toml")
	writeConfigFile(t, path, fmt.Sprintf("[roots.src]\npath = %q\ngroups = [\"src\"]\n", root))

	m, err := newTestModel(t.Context(), t, Options{ConfigPath: path, Repos: []string{"one"}})
	require.NoError(t, err)

	msg, ok := m.saveGroupCmd("fav")().(groupSavedMsg)
	require.True(t, ok)
	require.NoError(t, msg.err)
	m.handleGroupSaved(msg)

	assert.Len(t, m.cfg.Repos, 2, "repos found under a root should stay")
	assert.Equal(t, []string{"one"}, m.cfg.Groups["fav"].Repos)
	assert.Equal(t, []string{"one", "two"}, m.cfg.Groups["src"].Repos)

	saved, err := config.Load(path)
	require.NoError(t, err)
	assert.Equal(t, map[string]config.Repo{
		"one": {Path: filepath.Join(root, "one"), Groups: []string{"fav"}},
	}, saved.Repos, "only the repo with a group of its own should be written")
}

func TestNewModel_ExplicitReposIgnoreLastGroup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	writeConfigFile(t, path, "[repos.a]\npath = '/a'\n[repos.b]\npath = '/b'\ngroups = ['g']\n")

	statePath := filepath.Join(dir, "state.json")
	require.NoError(t, saveState(statePath, PersistentState{LastGroup: "g"}))

	m, err := newTestModel(t.Context(), t, Options{ConfigPath: path, StatePath: statePath})
	require.NoError(t, err)
	assert.Equal(t, "g", m.groupFilter)

	m, err = newTestModel(t.Context(), t, Options{
		ConfigPath: path, StatePath: statePath, Repos: []string{"a"},
	})
	require.NoError(t, err)
	assert.Empty(t, m.groupFilter)
	assert.Contains(t, m.tableRepos(), "a")
}

// Clicking any row of a scrolled table must select the repo shown there.
func TestMouseClick_ScrolledTable(t *testing.T) {
	m, err := newTestModel(t.Context(), t, Options{})
	require.NoError(t, err)

	const repos = 30

	m.cfg.Repos = make(map[string]config.Repo, repos)
	for i := range repos {
		m.cfg.Repos[fmt.Sprintf("repo%02d", i)] = config.Repo{Path: t.TempDir()}
	}

	m.repoOrder = sortedRepoKeys(m.cfg.Repos)
	m.selected = makeSelectedMap(m.repoOrder)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m.repoTable.SetHeight(8)
	m.updateTableRows()

	for cursor := range repos {
		m.cursor = cursor
		m.setTableCursor(cursor)

		for line, want := range m.renderedRows() {
			if want < 0 {
				continue
			}

			m.cursor = cursor
			m.setTableCursor(cursor)
			m.Update(mouseClick(line + 3))
			require.Equal(t, want, m.cursor, "cursor %d, line %d", cursor, line)
		}
	}

	first, last := m.visibleRowRange()
	require.Positive(t, first, "the table should have scrolled")
	assert.Equal(t, repos-1, last)
}
