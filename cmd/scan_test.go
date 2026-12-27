package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/hugoh/hrd/internal/backend"
	"github.com/hugoh/hrd/internal/config"
	"github.com/hugoh/hrd/internal/discover/discovertest"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// scanTreeWithTrackedApp builds a discovertest.Tree and a config that
// already tracks its "oss/app" repo (named "app") — used by scan-list tests
// that assert on tracked/untracked filtering.
func scanTreeWithTrackedApp(t *testing.T) (string, string) {
	t.Helper()
	backend.ResetDetectCache()

	root := discovertest.Tree(t)
	ossApp := filepath.Join(root, "oss", "app")
	cfgPath := setupTestConfig(t, config.Config{
		Repos: map[string]config.Repo{
			"app": {Path: ossApp},
		},
	})

	return root, cfgPath
}

func TestRepoScanAdd(t *testing.T) {
	backend.ResetDetectCache()

	root := discovertest.Tree(t)
	cfgPath := setupTestConfig(t, config.Config{})

	err := runHRD(t, cfgPath, []string{"repo", cmdNameScan, cmdNameScanAdd, root})
	require.NoError(t, err)

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)

	assert.Len(t, cfg.Repos, 2)
	assert.Equal(t, filepath.Join(root, "oss", "app"), cfg.Repos["app"].Path)
	assert.Equal(t, filepath.Join(root, "work", "app"), cfg.Repos["work-app"].Path)
}

func TestRepoScanAddIdempotent(t *testing.T) {
	backend.ResetDetectCache()

	root := discovertest.Tree(t)
	cfgPath := setupTestConfig(t, config.Config{})

	require.NoError(t, runHRD(t, cfgPath, []string{"repo", cmdNameScan, cmdNameScanAdd, root}))
	require.NoError(t, runHRD(t, cfgPath, []string{"repo", cmdNameScan, cmdNameScanAdd, root}))

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	assert.Len(t, cfg.Repos, 2)
}

func TestRepoScanAddGroup(t *testing.T) {
	backend.ResetDetectCache()

	root := discovertest.Tree(t)
	cfgPath := setupTestConfig(t, config.Config{})

	require.NoError(
		t,
		runHRD(t, cfgPath, []string{"repo", cmdNameScan, cmdNameScanAdd, "-g", "work", root}),
	)

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"app", "work-app"}, cfg.Groups["work"].Repos)
}

func TestRepoScanAddDepthLimit(t *testing.T) {
	backend.ResetDetectCache()

	root := t.TempDir()
	deep := filepath.Join(root, "a", "b", "c", "repo")
	require.NoError(t, os.MkdirAll(deep, 0o750))
	discovertest.FakeGitDirAt(t, deep)

	cfgPath := setupTestConfig(t, config.Config{})

	require.NoError(
		t,
		runHRD(t, cfgPath, []string{"repo", cmdNameScan, cmdNameScanAdd, "--depth", "2", root}),
	)

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	assert.Empty(t, cfg.Repos, "repo below --depth should not be added")

	require.NoError(t, runHRD(t, cfgPath, []string{"repo", cmdNameScan, cmdNameScanAdd, root}))

	cfg, err = config.Load(cfgPath)
	require.NoError(t, err)
	assert.Len(t, cfg.Repos, 1)
}

func TestRepoScanAddNoArgs(t *testing.T) {
	cfgPath := setupTestConfig(t, config.Config{})
	err := runHRD(t, cfgPath, []string{"repo", cmdNameScan, cmdNameScanAdd})
	require.ErrorIs(t, err, errAtLeastOnePath)
}

func TestRepoScanAddNameConflictSkipped(t *testing.T) {
	backend.ResetDetectCache()

	root := t.TempDir()

	// Three repos named "app" whose parents are all named "x": the first
	// takes "app", the second the "x-app" fallback, the third has no
	// available name and must be skipped.
	for _, p := range []string{"a/x/app", "b/x/app", "c/x/app"} {
		dir := filepath.Join(root, p)
		require.NoError(t, os.MkdirAll(dir, 0o750))
		discovertest.FakeGitDirAt(t, dir)
	}

	cfgPath := setupTestConfig(t, config.Config{})
	require.NoError(t, runHRD(t, cfgPath, []string{"repo", cmdNameScan, cmdNameScanAdd, root}))

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	assert.Len(t, cfg.Repos, 2)
	assert.Contains(t, cfg.Repos, "app")
	assert.Contains(t, cfg.Repos, "x-app")
}

func TestRepoScanAddPattern(t *testing.T) {
	backend.ResetDetectCache()

	root := discovertest.Tree(t)
	cfgPath := setupTestConfig(t, config.Config{})

	// "app" matches both repos by basename; filter to confirm both are found
	require.NoError(
		t,
		runHRD(t, cfgPath, []string{"repo", cmdNameScan, cmdNameScanAdd, "--pattern", "app", root}),
	)

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	assert.Len(t, cfg.Repos, 2)

	cfgPath2 := setupTestConfig(t, config.Config{})
	require.NoError(
		t,
		runHRD(
			t,
			cfgPath2,
			[]string{"repo", cmdNameScan, cmdNameScanAdd, "--pattern", "nomatch*", root},
		),
	)

	cfg2, err := config.Load(cfgPath2)
	require.NoError(t, err)
	assert.Empty(t, cfg2.Repos)
}

func TestRepoScanAddConfirm(t *testing.T) {
	backend.ResetDetectCache()

	root := discovertest.Tree(t)
	cfgPath := setupTestConfig(t, config.Config{})

	// WalkDir visits oss/app before work/app (lexicographic order).
	// Accept the first repo, reject the second.
	responses := []bool{true, false}
	i := 0
	old := confirmFn
	confirmFn = func(string) bool {
		r := responses[i]
		i++

		return r
	}

	t.Cleanup(func() { confirmFn = old })

	require.NoError(
		t,
		runHRD(t, cfgPath, []string{"repo", cmdNameScan, cmdNameScanAdd, "--confirm", root}),
	)

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	assert.Len(t, cfg.Repos, 1)
	assert.Contains(t, cfg.Repos, "app", "only the confirmed repo should be added")
}

func TestRepoScanListNoArgs(t *testing.T) {
	cfgPath := setupTestConfig(t, config.Config{})
	err := runHRD(t, cfgPath, []string{"repo", cmdNameScan, cmdNameScanLs})
	require.ErrorIs(t, err, errAtLeastOnePath)
}

func TestRepoScanList(t *testing.T) {
	root, cfgPath := scanTreeWithTrackedApp(t)

	out := runAppCapture(t, cfgPath, []string{"repo", cmdNameScan, cmdNameScanLs, root})

	// Both status values and both names should appear in the output.
	assert.Contains(t, out, "tracked")
	assert.Contains(t, out, "untracked")
	assert.Contains(t, out, "work-app")
}

// scan reports resolved paths, while a repo added by hand may be tracked
// through a symlink.
func TestRepoScanRecognizesSymlinkedRepo(t *testing.T) {
	backend.ResetDetectCache()

	root := discovertest.Tree(t)
	link := filepath.Join(t.TempDir(), "link")
	require.NoError(t, os.Symlink(root, link))

	cfgPath := setupTestConfig(t, config.Config{Repos: map[string]config.Repo{
		"mine": {Path: filepath.Join(link, "oss", "app")},
	}})

	out := runAppCapture(
		t,
		cfgPath,
		[]string{"repo", cmdNameScan, cmdNameScanLs, "--tracked", root},
	)
	assert.Contains(t, out, "mine")

	require.NoError(t, runHRD(t, cfgPath, []string{"repo", cmdNameScan, cmdNameScanAdd, root}))

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	assert.Len(t, cfg.Repos, 2, "only work/app is new")
}

func TestRepoScanListTracked(t *testing.T) {
	root, cfgPath := scanTreeWithTrackedApp(t)

	out := runAppCapture(
		t,
		cfgPath,
		[]string{"repo", cmdNameScan, cmdNameScanLs, "--tracked", root},
	)

	// Only the tracked repo ("app") should appear; work-app is untracked.
	assert.NotContains(t, out, "work-app")
	assert.NotContains(t, out, "untracked")
}

func TestRepoScanListUntracked(t *testing.T) {
	root, cfgPath := scanTreeWithTrackedApp(t)

	out := runAppCapture(
		t,
		cfgPath,
		[]string{"repo", cmdNameScan, cmdNameScanLs, "--untracked", root},
	)

	// Only the untracked repo should appear; "app" (ossApp) is already tracked.
	assert.Contains(t, out, "work-app")
}

// TestRepoScanListReadOnly is a regression test: "scan ls" used to assign
// tracked matches to a group as a side effect of listing when -g was passed.
// That flag was removed — scan ls must never write to config, regardless of
// what it finds. Grouping happens via "scan add -g" instead.
func TestRepoScanListReadOnly(t *testing.T) {
	backend.ResetDetectCache()

	root := discovertest.Tree(t)
	ossApp := filepath.Join(root, "oss", "app")
	cfgPath := setupTestConfig(t, config.Config{
		Repos: map[string]config.Repo{
			"app":      {Path: ossApp},
			"work-app": {Path: filepath.Join(root, "work", "app")},
		},
	})

	before, err := os.ReadFile(cfgPath)
	require.NoError(t, err)

	args := []string{"repo", cmdNameScan, cmdNameScanLs, "-p", "app", "--tracked", root}
	require.NoError(t, runHRD(t, cfgPath, args))

	after, err := os.ReadFile(cfgPath)
	require.NoError(t, err)
	assert.Equal(t, before, after, "scan ls must not modify config")
}

func TestRepoAddWithGroup(t *testing.T) {
	backend.ResetDetectCache()

	repoDir := setupFakeGitRepo(t)
	cfgPath := setupTestConfig(t, config.Config{})

	require.NoError(t, runHRD(t, cfgPath, []string{"repo", "add", "-g", "@work", repoDir}))

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	require.Len(t, cfg.Repos, 1)
	assert.Equal(t, []string{filepath.Base(repoDir)}, cfg.Groups["work"].Repos)
}

func TestRepoAddWithMultipleGroups(t *testing.T) {
	backend.ResetDetectCache()

	repoDir := setupFakeGitRepo(t)
	cfgPath := setupTestConfig(t, config.Config{})

	require.NoError(
		t,
		runHRD(t, cfgPath, []string{"repo", "add", "-g", "public", "-g", "@spoon,tools", repoDir}),
	)

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)

	name := filepath.Base(repoDir)
	for _, g := range []string{"public", "spoon", "tools"} {
		assert.Equal(t, []string{name}, cfg.Groups[g].Repos, g)
	}
}

func TestRepoScanAddMultipleGroups(t *testing.T) {
	backend.ResetDetectCache()

	root := discovertest.Tree(t)
	cfgPath := setupTestConfig(t, config.Config{})

	require.NoError(
		t,
		runHRD(
			t,
			cfgPath,
			[]string{"repo", cmdNameScan, cmdNameScanAdd, "-g", "work", "-g", "all", root},
		),
	)

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"app", "work-app"}, cfg.Groups["work"].Repos)
	assert.ElementsMatch(t, []string{"app", "work-app"}, cfg.Groups["all"].Repos)
}
