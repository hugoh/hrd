package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"

	"github.com/hugoh/hrd/internal/discover"
)

const defaultRootDepth = 1

var errRootNameConflict = errors.New("name already taken")

// LoadResolved loads the config at path and merges in repos discovered
// under its configured Roots. The returned errs are non-fatal issues from
// resolving roots (unreadable directories, unresolvable name conflicts);
// err is the fatal error from Load itself, if any.
func LoadResolved(path string) (Config, []error, error) {
	cfg, err := Load(path)
	if err != nil {
		return cfg, nil, err
	}

	return cfg, cfg.ResolveRoots(), nil
}

// ResolveRoots walks each configured Root and merges freshly discovered
// repos into c.Repos in-memory. Static repos always win name collisions;
// among discovered repos, the fallback name is "<rootname>-<base>". Never
// mutates the file on disk — call after Load, before repos reach any
// consumer. Non-fatal issues (unreadable directories, unresolvable name
// conflicts) are returned as errs rather than aborting the resolve.
func (c *Config) ResolveRoots() []error {
	var errs []error

	rootNames := make([]string, 0, len(c.Roots))
	for name := range c.Roots {
		rootNames = append(rootNames, name)
	}

	slices.Sort(rootNames)

	tracked := c.reposByPath()

	for _, rootName := range rootNames {
		root := c.Roots[rootName]

		depth := root.Depth
		if depth <= 0 {
			depth = defaultRootDepth
		}

		paths, warnings, err := discover.Repos(root.Path, depth)
		if err != nil {
			errs = append(errs, fmt.Errorf("root %q: %w", rootName, err))

			continue
		}

		for _, w := range warnings {
			errs = append(errs, fmt.Errorf("root %q: %s: %w", rootName, w.Path, w.Err))
		}

		for _, path := range paths {
			canonical := CanonicalPath(path)
			if name, ok := tracked[canonical]; ok {
				c.mergeGroups(name, root.Groups)

				continue
			}

			name, ok := c.discoveredRepoName(rootName, path)
			if !ok {
				errs = append(errs, fmt.Errorf(
					"root %q: skipping %s: %w %q", rootName, path, errRootNameConflict, name,
				))

				continue
			}

			c.Repos[name] = Repo{Path: path, Groups: slices.Clone(root.Groups)}
			tracked[canonical] = name
		}
	}

	c.rebuildGroupsCache()

	return errs
}

// Resolved returns a copy of c with the repos discovered under its Roots
// merged in, leaving c as it can be saved. Like ResolveRoots, it returns
// non-fatal issues separately.
func (c *Config) Resolved() (Config, []error) {
	out := *c
	out.Repos = make(map[string]Repo, len(c.Repos))

	for name, repo := range c.Repos {
		repo.Groups = slices.Clone(repo.Groups)
		out.Repos[name] = repo
	}

	errs := out.ResolveRoots()

	return out, errs
}

// discoveredRepoName picks a config name for a repo discovered under root:
// the directory base name, falling back to "<rootName>-<base>" on
// collision. Returns false when both are taken.
func (c *Config) discoveredRepoName(rootName, path string) (string, bool) {
	base := filepath.Base(path)
	if _, exists := c.Repos[base]; !exists {
		return base, true
	}

	alt := rootName + "-" + base
	if _, exists := c.Repos[alt]; !exists {
		return alt, true
	}

	return alt, false
}

// reposByPath maps the canonical path of each repo to its name. For a path
// tracked more than once, that is the first name in order.
func (c *Config) reposByPath() map[string]string {
	byPath := make(map[string]string, len(c.Repos))

	for _, name := range c.allRepos() {
		path := CanonicalPath(c.Repos[name].Path)
		if _, ok := byPath[path]; !ok {
			byPath[path] = name
		}
	}

	return byPath
}

// mergeGroups adds the groups that repo name isn't in yet.
func (c *Config) mergeGroups(name string, groups []string) {
	repo := c.Repos[name]

	for _, g := range groups {
		if !slices.Contains(repo.Groups, g) {
			repo.Groups = append(repo.Groups, g)
		}
	}

	c.Repos[name] = repo
}

// CanonicalPath returns p with symlinks resolved, or just cleaned if it
// doesn't exist, so that two paths to one directory compare equal.
func CanonicalPath(p string) string {
	if resolved, err := filepath.EvalSymlinks(p); err == nil {
		return resolved
	}

	return filepath.Clean(p)
}
