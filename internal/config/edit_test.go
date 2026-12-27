package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const commentedConfig = `# My repos, do not lose this comment.

[settings]
concurrency = 4 # laptop

# The API.
[repos.api]
path = "/src/api"
groups = ["work"] # billable

# Two trailing notes.
# They belong to web.
[repos.web]
path = "/src/web"

[aliases]
sync = "pull --rebase" # both backends
`

// saveEdited writes content, applies edit to the loaded config and saves it,
// returning the resulting file.
func saveEdited(t *testing.T, content string, edit func(*Config)) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))

	cfg, err := Load(path)
	require.NoError(t, err)
	edit(&cfg)
	require.NoError(t, Save(path, cfg))

	reloaded, err := Load(path)
	require.NoError(t, err)
	assert.True(t, sameContents(cfg, reloaded), "saved config should load back unchanged")

	data, err := os.ReadFile(path)
	require.NoError(t, err)

	return string(data)
}

func TestSave_KeepsFileLayout(t *testing.T) { //nolint:funlen // table-driven
	tests := []struct {
		name string
		edit func(*Config)
		want string
	}{
		{
			name: "no change",
			edit: func(*Config) {},
			want: commentedConfig,
		},
		{
			name: "add repo",
			edit: func(c *Config) { c.AddRepo("a.b", Repo{Path: "/src/ab", Groups: []string{"x"}}) },
			want: `# My repos, do not lose this comment.

[settings]
concurrency = 4 # laptop

# The API.
[repos.api]
path = "/src/api"
groups = ["work"] # billable

# Two trailing notes.
# They belong to web.
[repos.web]
path = "/src/web"

[repos.'a.b']
path = '/src/ab'
groups = ['x']

[aliases]
sync = "pull --rebase" # both backends
`,
		},
		{
			name: "remove repo with its comment",
			edit: func(c *Config) { c.RemoveRepo("web") },
			want: `# My repos, do not lose this comment.

[settings]
concurrency = 4 # laptop

# The API.
[repos.api]
path = "/src/api"
groups = ["work"] # billable

[aliases]
sync = "pull --rebase" # both backends
`,
		},
		{
			name: "rename and regroup",
			edit: func(c *Config) {
				repo := c.Repos["api"]
				c.RemoveRepo("api")
				c.AddRepo("backend", repo)
				c.AddRepoToGroup("backend", "oss")
				c.AddRepoToGroup("web", "oss")
			},
			want: `# My repos, do not lose this comment.

[settings]
concurrency = 4 # laptop

# The API.
[repos.backend]
path = "/src/api"
groups = ['work', 'oss'] # billable

# Two trailing notes.
# They belong to web.
[repos.web]
path = "/src/web"
groups = ['oss']

[aliases]
sync = "pull --rebase" # both backends
`,
		},
		{
			name: "first root goes at the end",
			edit: func(c *Config) { c.AddRoot("src", Root{Path: "/src", Depth: 2}) },
			want: commentedConfig + `
[roots.src]
path = '/src'
depth = 2
groups = []
`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, saveEdited(t, commentedConfig, tt.edit))
		})
	}
}

func TestSave_EditsUnusualLayouts(t *testing.T) {
	addAndRegroup := func(c *Config) {
		c.AddRepo("new", Repo{Path: "/new"})
		c.AddRepoToGroup("a", "g")
	}

	for name, content := range map[string]string{
		"empty":            "[repos.a]\npath = '/a'",
		"no final newline": "[repos.a]\npath = '/a'\ngroups = [\n  'x', # why\n]",
		"crlf":             "# note\r\n[repos.a]\r\npath = '/a'\r\n",
		"spaced header":    "[ repos . \"a\" ] # note\npath = '/a'\n",
		"inline tables":    "repos = { a = { path = '/a' } }\n",
		"dotted keys":      "[repos]\na.path = '/a'\n",
		"unknown subtable": "[repos.a]\npath = '/a'\n[repos.a.extra]\nx = 1\n",
	} {
		t.Run(name, func(t *testing.T) {
			saveEdited(t, content, addAndRegroup)
		})
	}
}

func TestSave_FollowsSymlink(t *testing.T) {
	for _, exists := range []bool{true, false} {
		dir := t.TempDir()
		target := filepath.Join(dir, "dotfiles", "hrd.toml")
		link := filepath.Join(dir, "config.toml")

		if exists {
			require.NoError(t, os.MkdirAll(filepath.Dir(target), 0o750))
			require.NoError(t, os.WriteFile(target, []byte("# mine\n"), 0o600))
		}

		require.NoError(t, os.Symlink(filepath.Join("dotfiles", "hrd.toml"), link))

		cfg, err := Load(link)
		require.NoError(t, err)
		cfg.AddRepo("a", Repo{Path: "/a"})
		require.NoError(t, Save(link, cfg))

		info, err := os.Lstat(link)
		require.NoError(t, err)
		assert.NotZero(t, info.Mode()&os.ModeSymlink, "the link should still be one")

		data, err := os.ReadFile(target)
		require.NoError(t, err)
		assert.Contains(t, string(data), "[repos.a]")
	}
}

func TestSave_RemovalKeepsStandaloneComments(t *testing.T) {
	const content = `[repos.a]
path = '/a'
# groups = ['old']

# ===== Work =====

# About b.
[repos.b]
path = '/b'

# Remember to add infra.
`

	assert.Equal(t, `# ===== Work =====

# About b.
[repos.b]
path = '/b'

# Remember to add infra.
`, saveEdited(t, content, func(c *Config) { c.RemoveRepo("a") }))

	assert.Equal(t, `[repos.a]
path = '/a'
# groups = ['old']

# ===== Work =====

# Remember to add infra.
`, saveEdited(t, content, func(c *Config) { c.RemoveRepo("b") }))
}
