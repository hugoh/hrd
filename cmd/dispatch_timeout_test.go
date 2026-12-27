package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/hugoh/hrd/internal/backend"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCommandsHonorTimeoutSetting(t *testing.T) {
	backend.ResetDetectCache()

	repo := setupFakeGitRepo(t)

	binDir := t.TempDir()
	script := "#!/bin/sh\n[ \"$1\" = config ] || exec sleep 60\n"
	require.NoError(t, os.WriteFile(filepath.Join(binDir, "git"), []byte(script), 0o755))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	require.NoError(t, os.WriteFile(cfgPath, fmt.Appendf(
		nil,
		"[repos.r]\npath = %q\n[settings]\ntimeout = '100ms'\n[aliases]\nsync = 'pull --rebase'\n",
		repo,
	), 0o600))

	for _, args := range [][]string{{"fetch"}, {"git", "--", "gc"}, {"sync"}} {
		out := runAppCapture(t, cfgPath, args)
		assert.Contains(t, out, "deadline exceeded", "%v", args)
	}
}
