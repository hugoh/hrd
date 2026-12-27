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
	"github.com/zenizh/go-capturer"
)

func groupListConfig() config.Config {
	return config.Config{
		Repos: map[string]config.Repo{
			"repo1": {Path: "/tmp/repo1", Groups: []string{"work"}},
			"repo2": {Path: "/tmp/repo2", Groups: []string{"work"}},
			"repo3": {Path: "/tmp/repo3"},
		},
	}
}

func TestGroupList(t *testing.T) { //nolint:funlen
	tests := []struct {
		name        string
		cfg         config.Config
		args        []string
		wantErr     error
		wantOutput  string
		wantContent string
		wantErrText string
	}{
		{
			name:        "TestGroupListWithPanel",
			cfg:         groupListConfig(),
			args:        []string{"group", "ls"},
			wantContent: "work",
		},
		{
			name:        "TestGroupListNoGroups",
			cfg:         config.Config{Repos: map[string]config.Repo{}},
			args:        []string{"group", "ls"},
			wantContent: "no groups defined",
		},
		{
			name:        "TestGroupListShowsReservedGroups",
			cfg:         groupListConfig(),
			args:        []string{"group", "ls"},
			wantContent: "@@none",
		},
		{
			// Without --live, @@attention shows a hint instead of computing
			// live status, keeping the default listing a fast config-only read.
			name:        "TestGroupListShowsAttentionHintWithoutLive",
			cfg:         groupListConfig(),
			args:        []string{"group", "ls"},
			wantContent: "@@attention  (pass --live to compute)",
		},
		{
			name:        "TestGroupListNoGroupsStillShowsReservedGroups",
			cfg:         config.Config{Repos: map[string]config.Repo{}},
			args:        []string{"group", "ls"},
			wantContent: "@@none",
		},
		{
			// Every repo is grouped, so @@none's membership is empty and
			// must be shown explicitly, not as a blank/missing line.
			name: "TestGroupListReservedNoneShowsNoneWhenEmpty",
			cfg: config.Config{
				Repos: map[string]config.Repo{
					"repo1": {Path: "/tmp/repo1", Groups: []string{"work"}},
				},
			},
			args:        []string{"group", "ls"},
			wantContent: "@@none\n  (none)",
		},
		{
			name:       "TestGroupListWithName",
			cfg:        groupListConfig(),
			args:       []string{"group", "ls", "work"},
			wantOutput: "repo1\nrepo2\n",
		},
		{
			name:       "TestGroupListWithNameAtPrefix",
			cfg:        groupListConfig(),
			args:       []string{"group", "ls", "@work"},
			wantOutput: "repo1\nrepo2\n",
		},
		{
			name: "TestGroupListUnknownName",
			cfg: config.Config{
				Repos: map[string]config.Repo{
					"repo1": {Path: "/tmp/repo1", Groups: []string{"work"}},
				},
			},
			args:    []string{"group", "ls", "nonexistent"},
			wantErr: errUnknownGroup,
		},
		{
			name:       "TestGroupListReservedNone",
			cfg:        groupListConfig(),
			args:       []string{"group", "ls", "@@none"},
			wantOutput: "repo3\n",
		},
		{
			name: "TestGroupListUnknownAtName",
			cfg: config.Config{
				Repos: map[string]config.Repo{
					"repo1": {Path: "/tmp/repo1", Groups: []string{"work"}},
				},
			},
			args:        []string{"group", "ls", "@nonexistent"},
			wantErr:     errUnknownGroup,
			wantErrText: "@nonexistent",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfgPath := setupTestConfig(t, tt.cfg)

			app := newTestApp()

			var err error

			stdout := capturer.CaptureStdout(func() {
				fullArgs := append([]string{"hrd", "--config", cfgPath}, tt.args...)
				err = RunApp(t.Context(), app, fullArgs)
			})

			if tt.wantErr != nil {
				require.ErrorIs(t, err, tt.wantErr)

				if tt.wantErrText != "" {
					assert.Contains(t, err.Error(), tt.wantErrText)
				}

				return
			}

			require.NoError(t, err)

			if tt.wantOutput != "" {
				assert.Equal(t, tt.wantOutput, stdout)
			}

			if tt.wantContent != "" {
				assert.Contains(t, stdout, tt.wantContent)
			}
		})
	}
}

// twoRepoConfig writes a config with two ungrouped repos, for tests
// exercising group membership commands.
func twoRepoConfig(t *testing.T) string {
	t.Helper()

	return setupTestConfig(t, config.Config{
		Repos: map[string]config.Repo{
			"repo1": {Path: "/tmp/repo1"},
			"repo2": {Path: "/tmp/repo2"},
		},
	})
}

func TestGroupAdd(t *testing.T) {
	cfgPath := twoRepoConfig(t)

	err := runHRD(t, cfgPath, []string{"group", "add", "work", "repo1"})
	require.NoError(t, err)

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	assert.Equal(t, []string{"work"}, cfg.Repos["repo1"].Groups)
	assert.Contains(t, cfg.Groups, "work")
	assert.Equal(t, []string{"repo1"}, cfg.Groups["work"].Repos)

	err = runHRD(t, cfgPath, []string{"group", "add", "work", "repo1"})
	require.NoError(t, err)

	cfg, err = config.Load(cfgPath)
	require.NoError(t, err)
	assert.Equal(t, []string{"work"}, cfg.Repos["repo1"].Groups)
}

// TestGroupAddMultipleRepos verifies the group-first argument order allows
// adding several repos to one group in a single invocation.
func TestGroupAddMultipleRepos(t *testing.T) {
	cfgPath := twoRepoConfig(t)

	err := runHRD(t, cfgPath, []string{"group", "add", "work", "repo1", "repo2"})
	require.NoError(t, err)

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	assert.Equal(t, []string{"work"}, cfg.Repos["repo1"].Groups)
	assert.Equal(t, []string{"work"}, cfg.Repos["repo2"].Groups)
	assert.ElementsMatch(t, []string{"repo1", "repo2"}, cfg.Groups["work"].Repos)
}

func TestGroupAddUnknownRepo(t *testing.T) {
	cfgPath := setupTestConfig(t, config.Config{
		Repos: map[string]config.Repo{},
	})

	err := runHRD(t, cfgPath, []string{"group", "add", "work", "nonexistent"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown repo")
}

func TestGroupAddResolvesDirectoryArg(t *testing.T) {
	repoDir := t.TempDir()
	cfgPath := setupTestConfig(t, config.Config{
		Repos: map[string]config.Repo{
			"repo1": {Path: repoDir},
		},
	})

	err := runHRD(t, cfgPath, []string{"group", "add", "work", repoDir})
	require.NoError(t, err)

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	assert.Equal(t, []string{"work"}, cfg.Repos["repo1"].Groups)
}

func TestGroupAddResolvesDotArg(t *testing.T) {
	repoDir := t.TempDir()
	cfgPath := setupTestConfig(t, config.Config{
		Repos: map[string]config.Repo{
			"repo1": {Path: repoDir},
		},
	})

	t.Chdir(repoDir)

	err := runHRD(t, cfgPath, []string{"group", "add", "work", "."})
	require.NoError(t, err)

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	assert.Equal(t, []string{"work"}, cfg.Repos["repo1"].Groups)
}

func TestGroupRm(t *testing.T) {
	cfgPath := setupTestConfig(t, config.Config{
		Repos: map[string]config.Repo{
			"repo1": {Path: "/tmp/repo1", Groups: []string{"work", "oss"}},
			"repo2": {Path: "/tmp/repo2", Groups: []string{"work"}},
		},
	})

	err := runHRD(t, cfgPath, []string{"group", "rm", "work", "repo1"})
	require.NoError(t, err)

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	assert.Equal(t, []string{"oss"}, cfg.Repos["repo1"].Groups)
	assert.NotContains(t, cfg.Groups["work"].Repos, "repo1")

	err = runHRD(t, cfgPath, []string{"group", "rm", "nonexistent", "repo1"})
	require.ErrorIs(t, err, errNotInGroup)

	err = runHRD(t, cfgPath, []string{"group", "rm", "work", "repo1", "repo2"})
	require.ErrorIs(t, err, errNotInGroup)

	cfg, err = config.Load(cfgPath)
	require.NoError(t, err)
	assert.Empty(t, cfg.Repos["repo2"].Groups, "actual members are still removed")
}

func TestGroupRmInheritedGroup(t *testing.T) {
	backend.ResetDetectCache()

	root := t.TempDir()
	app := filepath.Join(root, "app")
	require.NoError(t, os.MkdirAll(filepath.Join(app, ".git"), 0o750))

	cfgPath := setupTestConfig(t, config.Config{
		Repos: map[string]config.Repo{"app": {Path: app}},
		Roots: map[string]config.Root{"src": {Path: root, Groups: []string{"work"}}},
	})

	err := runHRD(t, cfgPath, []string{"group", "rm", "work", "app"})
	require.ErrorIs(t, err, errInheritedGroup)
}

// TestGroupRmMultipleRepos verifies the group-first argument order allows
// removing several repos from one group in a single invocation.
func TestGroupRmMultipleRepos(t *testing.T) {
	cfgPath := setupTestConfig(t, config.Config{
		Repos: map[string]config.Repo{
			"repo1": {Path: "/tmp/repo1", Groups: []string{"work"}},
			"repo2": {Path: "/tmp/repo2", Groups: []string{"work"}},
		},
	})

	err := runHRD(t, cfgPath, []string{"group", "rm", "work", "repo1", "repo2"})
	require.NoError(t, err)

	cfg, err := config.Load(cfgPath)
	require.NoError(t, err)
	assert.Empty(t, cfg.Repos["repo1"].Groups)
	assert.Empty(t, cfg.Repos["repo2"].Groups)
}

func TestGroupRmUnknownRepo(t *testing.T) {
	cfgPath := setupTestConfig(t, config.Config{
		Repos: map[string]config.Repo{},
	})

	err := runHRD(t, cfgPath, []string{"group", "rm", "work", "nonexistent"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown repo")
}

// TestGroupRmValidatesGroupName is a symmetry regression test: "group rm"
// now validates the group name the same way "group add" does (the old
// "repo ungroup" skipped this).
func TestGroupRmValidatesGroupName(t *testing.T) {
	cfgPath := setupTestConfig(t, config.Config{
		Repos: map[string]config.Repo{"repo1": {Path: "/tmp/repo1"}},
	})

	err := runHRD(t, cfgPath, []string{"group", "rm", "@@none", "repo1"})
	require.Error(t, err)
}

func TestGroupAddMaterializesRootDiscoveredRepo(t *testing.T) {
	tests := []struct {
		name     string
		arg      func(root string) string
		wantName string
		wantPath string
	}{
		{"by name", func(string) string { return "app" }, "app", "oss/app"},
		{"by fallback name", func(string) string { return "r-app" }, "r-app", "work/app"},
		{
			"by path",
			func(root string) string { return filepath.Join(root, "work", "app") },
			"r-app",
			"work/app",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root := discovertest.Tree(t)
			cfgPath := setupTestConfig(t, config.Config{
				Roots: map[string]config.Root{"r": {Path: root, Depth: 3}},
			})

			err := runHRD(t, cfgPath, []string{"group", "add", "work", tt.arg(root)})
			require.NoError(t, err)

			cfg, err := config.Load(cfgPath)
			require.NoError(t, err)
			require.Len(t, cfg.Repos, 1)
			require.Contains(t, cfg.Repos, tt.wantName)
			assert.Equal(t, filepath.Join(root, tt.wantPath), cfg.Repos[tt.wantName].Path)
			assert.Equal(t, []string{"work"}, cfg.Repos[tt.wantName].Groups)
			assert.Contains(t, cfg.Roots, "r")
		})
	}
}

func TestGroupRmDoesNotMaterializeRootDiscoveredRepo(t *testing.T) {
	root := discovertest.Tree(t)
	cfgPath := setupTestConfig(t, config.Config{
		Roots: map[string]config.Root{"r": {Path: root, Depth: 3}},
	})

	err := runHRD(t, cfgPath, []string{"group", "rm", "work", "app"})
	require.ErrorIs(t, err, errUnknownRepo)
}
