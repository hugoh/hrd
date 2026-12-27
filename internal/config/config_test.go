package config

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/hugoh/hrd/internal/backend"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDefaultConfig(t *testing.T) {
	cfg := defaultConfig()
	assert.Equal(t, defaultConcurrency, cfg.Settings.Concurrency)
	assert.NotNil(t, cfg.Repos)
	assert.NotNil(t, cfg.Groups)
}

func TestDefaultPath(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")

	path := DefaultPath()
	assert.Contains(t, path, "hrd")
	assert.Contains(t, path, "config.toml")

	t.Setenv("XDG_CONFIG_HOME", "/custom/config")

	customPath := DefaultPath()
	assert.Equal(t, "/custom/config/hrd/config.toml", customPath)
}

func TestDefaultPathAlreadySet(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/xdg/custom")

	path := DefaultPath()
	assert.Equal(t, "/xdg/custom/hrd/config.toml", path)
}

func TestLoad_NoFile(t *testing.T) {
	cfg, err := Load("/nonexistent/path/config.toml")
	require.NoError(t, err)
	assert.Equal(t, defaultConcurrency, cfg.Settings.Concurrency)
	assert.NotNil(t, cfg.Repos)
	assert.NotNil(t, cfg.Groups)
}

func TestLoad_ValidFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")

	content := `[repos."myproject"]
path = "/home/user/myproject"
groups = ["work"]

[settings]
concurrency = 4
`
	err := os.WriteFile(path, []byte(content), 0o644)
	require.NoError(t, err)

	cfg, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, 4, cfg.Settings.Concurrency)
	assert.Contains(t, cfg.Repos, "myproject")
	assert.Equal(t, "/home/user/myproject", cfg.Repos["myproject"].Path)
	assert.Contains(t, cfg.Groups, "work")
	assert.Equal(t, []string{"myproject"}, cfg.Groups["work"].Repos)
}

func TestLoad_InvalidToml(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")

	err := os.WriteFile(path, []byte("invalid toml {{"), 0o644)
	require.NoError(t, err)

	_, err = Load(path)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "decoding config")
}

func TestLoad_NilMaps(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")

	err := os.WriteFile(path, []byte("[settings]\nconcurrency = 2\n"), 0o644)
	require.NoError(t, err)

	cfg, err := Load(path)
	require.NoError(t, err)
	assert.NotNil(t, cfg.Repos)
	assert.NotNil(t, cfg.Groups)
}

func TestLoad_ZeroConcurrency(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")

	err := os.WriteFile(path, []byte("[settings]\nconcurrency = 0\n"), 0o644)
	require.NoError(t, err)

	cfg, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, defaultConcurrency, cfg.Settings.Concurrency)
}

func TestSaveAndLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")

	cfg := Config{
		Repos: map[string]Repo{
			"myproject": {Path: "/home/user/myproject", Groups: []string{"work"}},
		},
		Settings: Settings{
			Concurrency: 16,
		},
	}

	err := Save(path, cfg)
	require.NoError(t, err)

	_, err = os.Stat(path)
	require.NoError(t, err)

	loaded, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, cfg.Repos, loaded.Repos)
	assert.Equal(t, 16, loaded.Settings.Concurrency)
	assert.Contains(t, loaded.Groups, "work")
	assert.Equal(t, []string{"myproject"}, loaded.Groups["work"].Repos)
}

func TestResolveScope_NoNamesNoContext(t *testing.T) {
	cfg := &Config{
		Repos: map[string]Repo{
			"zeta":  {Path: "/z"},
			"alpha": {Path: "/a"},
			"beta":  {Path: "/b"},
		},
	}
	cfg.rebuildGroupsCache()

	names, err := cfg.ResolveScope(nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"alpha", "beta", "zeta"}, names)
}

func TestResolveScope_SingleNameIsGroup(t *testing.T) {
	cfg := &Config{
		Repos: map[string]Repo{
			"r1": {Path: "/1", Groups: []string{"work"}},
			"r2": {Path: "/2"},
		},
	}
	cfg.rebuildGroupsCache()

	names, err := cfg.ResolveScope([]string{"work"})
	require.NoError(t, err)
	assert.Equal(t, []string{"r1"}, names)
}

func TestResolveScope_ExplicitRepos(t *testing.T) {
	cfg := &Config{
		Repos: map[string]Repo{
			"r1": {Path: "/1"},
			"r2": {Path: "/2"},
			"r3": {Path: "/3"},
		},
	}
	cfg.rebuildGroupsCache()

	names, err := cfg.ResolveScope([]string{"r1", "r3"})
	require.NoError(t, err)
	assert.Equal(t, []string{"r1", "r3"}, names)
}

func TestResolveScope_MixedRepoAndGroup(t *testing.T) {
	cfg := &Config{
		Repos: map[string]Repo{
			"r1": {Path: "/1", Groups: []string{"work"}},
			"r2": {Path: "/2", Groups: []string{"work"}},
			"r3": {Path: "/3"},
		},
	}
	cfg.rebuildGroupsCache()

	names, err := cfg.ResolveScope([]string{"r3", "@work"})
	require.NoError(t, err)
	assert.Equal(t, []string{"r3", "r1", "r2"}, names)
}

func TestResolveScope_DeduplicatesNames(t *testing.T) {
	cfg := &Config{
		Repos: map[string]Repo{
			"r1": {Path: "/1", Groups: []string{"work"}},
			"r2": {Path: "/2", Groups: []string{"work"}},
		},
	}
	cfg.rebuildGroupsCache()

	names, err := cfg.ResolveScope([]string{"r1", "r1", "work"})
	require.NoError(t, err)
	assert.Equal(t, []string{"r1", "r2"}, names)
}

func TestResolveScope_AtPrefixedRepoNameIsStripped(t *testing.T) {
	cfg := &Config{
		Repos: map[string]Repo{"r1": {Path: "/1"}},
	}
	cfg.rebuildGroupsCache()

	names, err := cfg.ResolveScope([]string{"@r1"})
	require.NoError(t, err)
	assert.Equal(t, []string{"r1"}, names)
}

func TestResolveScope_UnknownRepo(t *testing.T) {
	cfg := &Config{
		Repos: map[string]Repo{"r1": {Path: "/1"}},
	}
	cfg.rebuildGroupsCache()

	_, err := cfg.ResolveScope([]string{"r1", "nonexistent"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unknown repo")
}

func TestRepoNameForPath(t *testing.T) {
	dir := t.TempDir()
	cfg := &Config{Repos: map[string]Repo{"mine": {Path: dir}}}

	name, ok := cfg.RepoNameForPath(dir)
	require.True(t, ok)
	assert.Equal(t, "mine", name)

	_, ok = cfg.RepoNameForPath(filepath.Join(dir, "nope"))
	assert.False(t, ok)
}

func TestUngroupedRepos(t *testing.T) {
	cfg := &Config{
		Repos: map[string]Repo{
			"grouped":   {Path: "/g", Groups: []string{"work"}},
			"ungrouped": {Path: "/u"},
			"also":      {Path: "/a"},
		},
	}
	cfg.rebuildGroupsCache()

	assert.Equal(t, []string{"also", "ungrouped"}, cfg.UngroupedRepos())
}

func TestUngroupedRepos_NoneUngrouped(t *testing.T) {
	cfg := &Config{
		Repos: map[string]Repo{
			"r1": {Path: "/1", Groups: []string{"work"}},
		},
	}
	cfg.rebuildGroupsCache()

	assert.Empty(t, cfg.UngroupedRepos())
}

// groupedAndUngroupedConfig returns a Config with one repo in the "work"
// group and one ungrouped, for tests exercising reserved-group resolution.
func groupedAndUngroupedConfig() *Config {
	cfg := &Config{
		Repos: map[string]Repo{
			"grouped":   {Path: "/g", Groups: []string{"work"}},
			"ungrouped": {Path: "/u"},
		},
	}
	cfg.rebuildGroupsCache()

	return cfg
}

func TestGroupRepos_ReservedNone(t *testing.T) {
	repos, ok := groupedAndUngroupedConfig().GroupRepos(ReservedNone)
	require.True(t, ok)
	assert.Equal(t, []string{"ungrouped"}, repos)
}

func TestGroupRepos_ReservedAttention(t *testing.T) {
	repos, ok := groupedAndUngroupedConfig().GroupRepos(ReservedAttention)
	require.True(t, ok)
	assert.ElementsMatch(t, []string{"grouped", "ungrouped"}, repos)
}

func TestGroupRepos_RealGroup(t *testing.T) {
	cfg := &Config{
		Repos: map[string]Repo{
			"r1": {Path: "/1", Groups: []string{"work"}},
		},
	}
	cfg.rebuildGroupsCache()

	repos, ok := cfg.GroupRepos("work")
	require.True(t, ok)
	assert.Equal(t, []string{"r1"}, repos)
}

func TestGroupRepos_Unknown(t *testing.T) {
	cfg := &Config{Repos: map[string]Repo{}}
	cfg.rebuildGroupsCache()

	_, ok := cfg.GroupRepos("nonexistent")
	assert.False(t, ok)
}

func TestResolveScope_ReservedNone(t *testing.T) {
	cfg := &Config{
		Repos: map[string]Repo{
			"grouped":   {Path: "/g", Groups: []string{"work"}},
			"ungrouped": {Path: "/u"},
		},
	}
	cfg.rebuildGroupsCache()

	names, err := cfg.ResolveScope([]string{ReservedNone})
	require.NoError(t, err)
	assert.Equal(t, []string{"ungrouped"}, names)
}

func TestIsReservedGroupName(t *testing.T) {
	assert.True(t, IsReservedGroupName("@@none"))
	assert.True(t, IsReservedGroupName("@@anything"))
	assert.False(t, IsReservedGroupName("@work"))
	assert.False(t, IsReservedGroupName("work"))
}

// TestIsKnownReservedGroup guards scope-validation code (cmd.scopeName)
// against drift from ReservedGroups: "@@"-shaped but undefined tokens must
// be rejected, while every defined reserved group must be accepted.
func TestIsKnownReservedGroup(t *testing.T) {
	assert.True(t, IsKnownReservedGroup(ReservedNone))
	assert.True(t, IsKnownReservedGroup(ReservedAttention))
	assert.False(t, IsKnownReservedGroup("@@bogus"))
	assert.False(t, IsKnownReservedGroup("work"))
}

// TestReservedGroups guards the CLI/TUI "@@ keyword -> meaning" registry
// against drift: every reserved pseudo-group must be listed here exactly
// once, with a non-empty description.
func TestReservedGroups(t *testing.T) {
	names := make([]string, 0, len(ReservedGroups))
	live := make(map[string]bool, len(ReservedGroups))

	for _, rg := range ReservedGroups {
		names = append(names, rg.Name)
		live[rg.Name] = rg.Live
		assert.True(t, IsReservedGroupName(rg.Name))
		assert.NotEmpty(t, rg.Desc)
	}

	assert.ElementsMatch(t, []string{ReservedNone, ReservedAttention}, names)
	assert.False(t, live[ReservedNone], "ReservedNone should be a free, static lookup")
	assert.True(t, live[ReservedAttention], "ReservedAttention requires live status")
}

func TestValidGroupName(t *testing.T) {
	require.NoError(t, ValidGroupName("work"))
	require.Error(t, ValidGroupName("@work"))
	require.Error(t, ValidGroupName("@@none"))
	require.Error(t, ValidGroupName("@@foo"))
	require.Error(t, ValidGroupName("public,spoon"))
}

func TestAddRepo(t *testing.T) {
	cfg := &Config{Repos: map[string]Repo{}}
	cfg.AddRepo("myproject", Repo{Path: "/p"})
	assert.Contains(t, cfg.Repos, "myproject")
	assert.Equal(t, "/p", cfg.Repos["myproject"].Path)
}

func TestAddRoot(t *testing.T) {
	cfg := &Config{Roots: map[string]Root{}}
	cfg.AddRoot("myroots", Root{Path: "/r", Depth: 2, Groups: []string{"work"}})
	assert.Contains(t, cfg.Roots, "myroots")
	assert.Equal(t, "/r", cfg.Roots["myroots"].Path)
	assert.Equal(t, 2, cfg.Roots["myroots"].Depth)
	assert.Equal(t, []string{"work"}, cfg.Roots["myroots"].Groups)
}

func TestRemoveRoot(t *testing.T) {
	cfg := &Config{
		Roots: map[string]Root{
			"r1": {Path: "/1"},
			"r2": {Path: "/2"},
		},
	}

	cfg.RemoveRoot("r1")
	assert.NotContains(t, cfg.Roots, "r1")
	assert.Contains(t, cfg.Roots, "r2")
}

func TestRemoveRepo(t *testing.T) {
	cfg := &Config{
		Repos: map[string]Repo{
			"r1": {Path: "/1", Groups: []string{"work", "all"}},
			"r2": {Path: "/2", Groups: []string{"work", "all"}},
		},
	}
	cfg.rebuildGroupsCache()

	cfg.RemoveRepo("r1")
	assert.NotContains(t, cfg.Repos, "r1")
	assert.Contains(t, cfg.Repos, "r2")
	assert.Equal(t, []string{"r2"}, cfg.Groups["work"].Repos)
	assert.Equal(t, []string{"r2"}, cfg.Groups["all"].Repos)
}

func TestAddRepoToGroupNew(t *testing.T) {
	cfg := &Config{
		Repos: map[string]Repo{
			"r1": {Path: "/1"},
			"r2": {Path: "/2", Groups: []string{"work"}},
		},
	}
	cfg.rebuildGroupsCache()

	cfg.AddRepoToGroup("r1", "work")

	assert.Equal(t, []string{"work"}, cfg.Repos["r1"].Groups)
	require.Contains(t, cfg.Groups, "work")
	assert.Equal(t, []string{"r1", "r2"}, cfg.Groups["work"].Repos)
}

func TestAddRepoToGroupExisting(t *testing.T) {
	cfg := &Config{
		Repos: map[string]Repo{
			"r1": {Groups: []string{"work"}},
		},
	}
	cfg.rebuildGroupsCache()

	cfg.AddRepoToGroup("r1", "work")

	assert.Equal(t, []string{"work"}, cfg.Repos["r1"].Groups)
	assert.Len(t, cfg.Groups["work"].Repos, 1)
}

func TestAddRepoToGroupNewGroup(t *testing.T) {
	cfg := &Config{
		Repos: map[string]Repo{"r1": {}},
	}
	cfg.rebuildGroupsCache()

	cfg.AddRepoToGroup("r1", "newgroup")

	assert.Equal(t, []string{"newgroup"}, cfg.Repos["r1"].Groups)
	require.Contains(t, cfg.Groups, "newgroup")
	assert.Equal(t, []string{"r1"}, cfg.Groups["newgroup"].Repos)
}

func TestRemoveRepoFromGroup(t *testing.T) {
	cfg := &Config{
		Repos: map[string]Repo{
			"r1": {Groups: []string{"work", "oss"}},
			"r2": {Groups: []string{"work"}},
		},
	}
	cfg.rebuildGroupsCache()

	cfg.RemoveRepoFromGroup("r1", "work")

	assert.Equal(t, []string{"oss"}, cfg.Repos["r1"].Groups)
	assert.Equal(t, []string{"r2"}, cfg.Groups["work"].Repos)
	require.Contains(t, cfg.Groups, "oss")
	assert.Equal(t, []string{"r1"}, cfg.Groups["oss"].Repos)
}

func TestRemoveRepoFromGroupRemovesEmptyGroup(t *testing.T) {
	cfg := &Config{
		Repos: map[string]Repo{
			"r1": {Groups: []string{"sole"}},
		},
	}
	cfg.rebuildGroupsCache()

	cfg.RemoveRepoFromGroup("r1", "sole")

	assert.Empty(t, cfg.Repos["r1"].Groups)
	assert.NotContains(t, cfg.Groups, "sole")
}

func TestRemoveRepoFromGroupNotExists(t *testing.T) {
	cfg := &Config{
		Repos: map[string]Repo{"r1": {Groups: []string{"work"}}},
	}
	cfg.rebuildGroupsCache()

	cfg.RemoveRepoFromGroup("r1", "nonexistent")

	assert.Equal(t, []string{"work"}, cfg.Repos["r1"].Groups)
	assert.Contains(t, cfg.Groups, "work")
}

func TestStripGroupPrefix(t *testing.T) {
	assert.Equal(t, "work", stripGroupPrefix("work"))
	assert.Equal(t, "work", stripGroupPrefix("@work"))
	assert.Empty(t, stripGroupPrefix(""))
	assert.Equal(t, "@work", stripGroupPrefix("@@work"))
}

func TestLoadFileReadError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nonexistent", "config.toml")

	cfg, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, defaultConcurrency, cfg.Settings.Concurrency)
}

func TestSaveMkdirError(t *testing.T) {
	err := Save(filepath.Join(fileAsDir(t), "sub", "config.toml"), Config{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "creating config dir")
}

func TestSaveWriteError(t *testing.T) {
	dir := t.TempDir()
	chmodErr := os.Chmod(dir, 0o500) // #nosec G302 -- dir needs the execute bit to stay traversable
	require.NoError(t, chmodErr)

	t.Cleanup(func() {
		_ = os.Chmod(dir, 0o700) // #nosec G302 -- restoring the test dir's normal mode
	})

	err := Save(filepath.Join(dir, "config.toml"), Config{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "writing config")
}

func TestRebuildsGroupsCache(t *testing.T) {
	cfg := &Config{
		Repos: map[string]Repo{
			"r1": {Groups: []string{"work", "oss"}},
			"r2": {Groups: []string{"work"}},
			"r3": {},
		},
	}

	cfg.rebuildGroupsCache()

	require.Contains(t, cfg.Groups, "work")
	assert.Equal(t, []string{"r1", "r2"}, cfg.Groups["work"].Repos)
	require.Contains(t, cfg.Groups, "oss")
	assert.Equal(t, []string{"r1"}, cfg.Groups["oss"].Repos)
	assert.NotContains(t, cfg.Groups, "r3")
}

func TestLoad_DerivesGroupsFromRepos(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")

	content := `[repos.a]
path = "/a"
groups = ["work"]

[repos.b]
path = "/b"
groups = ["work", "personal"]

[repos.c]
path = "/c"
`
	err := os.WriteFile(path, []byte(content), 0o644)
	require.NoError(t, err)

	cfg, err := Load(path)
	require.NoError(t, err)

	require.Contains(t, cfg.Groups, "work")
	assert.Equal(t, []string{"a", "b"}, cfg.Groups["work"].Repos)
	require.Contains(t, cfg.Groups, "personal")
	assert.Equal(t, []string{"b"}, cfg.Groups["personal"].Repos)
	assert.NotContains(t, cfg.Groups, "c")
}

type fakeConfigBackend struct{}

func (*fakeConfigBackend) Name() string  { return "fake" }
func (*fakeConfigBackend) Priority() int { return 10 }
func (*fakeConfigBackend) Detect(path string) (bool, error) {
	_, err := os.Stat(filepath.Join(path, ".fake"))

	return err == nil, nil
}

func (*fakeConfigBackend) Status(_ context.Context, _ string) (backend.RepoStatus, error) {
	return backend.RepoStatus{}, nil
}

func (*fakeConfigBackend) SubcommandArgs(_ string) []string { return nil }
func (*fakeConfigBackend) Subcommands(_ context.Context) ([]string, error) {
	return nil, nil
}

func (*fakeConfigBackend) Run(
	_ context.Context,
	_ string,
	_ []string,
	_ bool,
) (backend.RunResult, error) {
	return backend.RunResult{}, nil
}

func TestActiveBackend(t *testing.T) {
	require.NoError(t, backend.Register(&fakeConfigBackend{}))
	t.Cleanup(backend.ResetDetectCache)

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, ".fake"), []byte(""), 0o644))

	r := Repo{Path: dir}
	assert.Equal(t, "fake", r.ActiveBackend())
}

func TestActiveBackend_NoMatch(t *testing.T) {
	r := Repo{Path: t.TempDir()}
	assert.Empty(t, r.ActiveBackend())
}

func TestResolveScope_AttentionIsFilterMarker(t *testing.T) {
	cfg := &Config{
		Repos: map[string]Repo{
			"r1": {Path: "/1", Groups: []string{"work"}},
			"r2": {Path: "/2"},
		},
	}
	cfg.rebuildGroupsCache()

	for _, tt := range []struct {
		name string
		in   []string
		want []string
	}{
		{"alone means all repos", []string{ReservedAttention}, []string{"r1", "r2"}},
		{"narrows to the other names", []string{ReservedAttention, "work"}, []string{"r1"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := cfg.ResolveScope(tt.in)
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

// fileAsDir returns the path of a regular file, under which no directory can
// be created, whatever the user's permissions.
func fileAsDir(t *testing.T) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "file")
	require.NoError(t, os.WriteFile(path, nil, 0o600))

	return path
}

func TestResolveScope_RepoAndGroupOfSameName(t *testing.T) {
	cfg := Config{Repos: map[string]Repo{
		"api": {}, "web": {Groups: []string{"api"}}, "cli": {Groups: []string{"api"}},
	}}
	cfg.rebuildGroupsCache()

	repo, err := cfg.ResolveScope([]string{"api"})
	require.NoError(t, err)
	assert.Equal(t, []string{"api"}, repo)

	group, err := cfg.ResolveScope([]string{"@api"})
	require.NoError(t, err)
	assert.Equal(t, []string{"cli", "web"}, group)
}

func TestSettings_Timeout(t *testing.T) {
	sleep := func(settings Settings) error {
		ctx := settings.CommandContext(t.Context())
		_, err := backend.RunCommand(ctx, "sleep", "", []string{"0.3"}, false)

		return err //nolint:wrapcheck // asserted on by the caller
	}

	load := func(content string) (Config, error) {
		path := filepath.Join(t.TempDir(), "config.toml")
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))

		return Load(path)
	}

	cfg, err := load("[settings]\ntimeout = '50ms'\n")
	require.NoError(t, err)
	require.ErrorIs(t, sleep(cfg.Settings), context.DeadlineExceeded)

	for _, content := range []string{"", "[settings]\ntimeout = '0'\n"} {
		cfg, err = load(content)
		require.NoError(t, err)
		require.NoError(t, sleep(cfg.Settings))
	}

	for _, value := range []string{"soon", "-1m", "10"} {
		_, err = load("[settings]\ntimeout = '" + value + "'\n")
		require.ErrorIs(t, err, errInvalidTimeout)
	}

	data, err := encode(defaultConfig())
	require.NoError(t, err)
	assert.NotContains(t, string(data), "timeout", "an unset timeout isn't written")
}
