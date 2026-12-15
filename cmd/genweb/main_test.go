package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestWritePages(t *testing.T) {
	t.Parallel()

	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}

	root := &cobra.Command{Use: "hrd", Short: "root"}
	add := &cobra.Command{
		Use:   "add <dir>",
		Short: "add <repos>",
		Long:  "Adds <dir>, see `<name>`.",
		Run:   func(*cobra.Command, []string) {},
	}
	add.Flags().String("config", home+"/.config/x", "path")
	root.AddCommand(add)

	dir := t.TempDir()
	if err := writePages(dir, []byte("# hrd\n\nSee [dev](AGENTS.md).\n"), root); err != nil {
		t.Fatal(err)
	}

	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}

		return string(data)
	}

	guide, commands := read("index.md"), read("commands.md")

	for page, wants := range map[string][]string{
		guide: {"hide:\n  - navigation", "[dev](https://github.com/hugoh/hrd/blob/main/AGENTS.md)"},
		commands: {
			"# Commands\n", "\n## hrd\n", "\n## hrd add\n", "[hrd add](#hrd-add)", "[hrd](#hrd)",
			"add &lt;repos>", "Adds &lt;dir>, see `<name>`.", "hrd add <dir>", "**Options**", "~/.config/x",
		},
	} {
		for _, want := range wants {
			if !strings.Contains(page, want) {
				t.Errorf("missing %q in:\n%s", want, page)
			}
		}
	}

	for _, unwanted := range []string{home, "Auto generated", "### ", "## help"} {
		if strings.Contains(commands, unwanted) {
			t.Errorf("unexpected %q in:\n%s", unwanted, commands)
		}
	}
}
