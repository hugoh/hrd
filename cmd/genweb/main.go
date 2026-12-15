// Command genweb writes the Markdown sources of the documentation site under
// site-src/: README.md as the guide, and a command reference from the live
// Cobra command tree, so the site can't drift from the README or --help
// output. zensical.toml renders them (see the pages-build mise task).
package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/hugoh/hrd/backends/git"
	"github.com/hugoh/hrd/backends/jj"
	"github.com/hugoh/hrd/cmd"
	"github.com/hugoh/hrd/internal/genutil"
	"github.com/spf13/cobra"
	"github.com/spf13/cobra/doc"
)

const (
	sourceDir  = "site-src"
	readmePath = "README.md"
	blobURL    = "https://github.com/hugoh/hrd/blob/main/"
	// The tabs already link the two pages, so the navigation sidebar adds nothing.
	frontMatter = "---\nhide:\n  - navigation\n---\n\n"
	dirPerm     = 0o750
	filePerm    = 0o600
)

var (
	// Code, which Markdown already shows literally, or a "<" it would read as HTML.
	codeOrAngleRE = regexp.MustCompile("(?s)```.*?```|`[^`\n]*`|<")
	// Cobra repeats these headings under every command, which would swamp the
	// table of contents.
	subheadingRE = regexp.MustCompile(`(?m)^### (.+)$`)
)

func run() error {
	git.Register()
	jj.Register()

	readme, err := os.ReadFile(readmePath)
	if err != nil {
		return fmt.Errorf("reading %s: %w", readmePath, err)
	}

	if err := os.MkdirAll(sourceDir, dirPerm); err != nil {
		return fmt.Errorf("creating %s: %w", sourceDir, err)
	}

	return writePages(sourceDir, readme, cmd.NewApp())
}

func writePages(dir string, readme []byte, root *cobra.Command) error {
	guide := strings.ReplaceAll(string(readme), "](AGENTS.md)", "]("+blobURL+"AGENTS.md)")

	reference, err := commandReference(root)
	if err != nil {
		return err
	}

	for name, content := range map[string]string{"index.md": guide, "commands.md": reference} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(frontMatter+content), filePerm); err != nil {
			return fmt.Errorf("writing %s: %w", path, err)
		}
	}

	return nil
}

// commandReference documents every command, depth first, on one page.
func commandReference(root *cobra.Command) (string, error) {
	// Cobra looks for this on the parents too, so the root covers the tree.
	root.DisableAutoGenTag = true

	page := bytes.NewBufferString("# Commands\n\n")

	var walk func(c *cobra.Command) error

	walk = func(c *cobra.Command) error {
		if c.Name() == "help" || c.Name() == "completion" {
			return nil
		}

		if err := doc.GenMarkdownCustom(c, page, anchor); err != nil {
			return fmt.Errorf("documenting %s: %w", c.CommandPath(), err)
		}

		for _, sub := range c.Commands() {
			if err := walk(sub); err != nil {
				return err
			}
		}

		return nil
	}

	if err := walk(root); err != nil {
		return "", err
	}

	text := subheadingRE.ReplaceAllString(page.String(), "**$1**")
	text = codeOrAngleRE.ReplaceAllStringFunc(text, func(match string) string {
		if match == "<" {
			return "&lt;"
		}

		return match
	})

	return anonymizeHomeDir(text), nil
}

// anchor turns Cobra's per-command file link, such as "hrd_repo_add.md", into
// that command's heading on the single page.
func anchor(link string) string {
	return "#" + strings.ReplaceAll(strings.TrimSuffix(link, ".md"), "_", "-")
}

// anonymizeHomeDir rewrites a flag default like the -c/--config path, which
// Cobra renders as the absolute path on the machine that ran this generator,
// to use "~" instead.
func anonymizeHomeDir(s string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return s
	}

	return strings.ReplaceAll(s, home, "~")
}

func main() {
	os.Exit(genutil.Main(run))
}
