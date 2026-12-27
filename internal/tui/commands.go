package tui

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/google/shlex"
	"github.com/hugoh/hrd/internal/backend"
	"github.com/hugoh/hrd/internal/config"
	"github.com/hugoh/hrd/internal/runner"
)

var errEmptyCommand = errors.New("empty command")

// Cmd closures returned below must not touch the model: Bubble Tea runs
// them on their own goroutines, concurrently with Update and View. They
// only read from a captured channel and return messages; all model
// mutation happens in Update handlers.

func waitForStatus(ch <-chan runner.StatusResult, gen int) tea.Cmd {
	return func() tea.Msg {
		res, ok := <-ch
		if !ok {
			return statusDoneMsg{gen: gen}
		}

		return statusUpdateMsg{gen: gen, result: res}
	}
}

func loadStatusesCmd(m *model) tea.Cmd {
	return loadStatusesForCmd(m, m.scopedRepos(false))
}

// loadStatusesForCmd refreshes status for exactly the named repos, merging
// results into m.statuses without disturbing cached statuses for repos left
// out. Callers pass m.filteredRepos() for a full refresh, or a subset (e.g.
// the repos a command just ran on) for a scoped one. It replaces any load in
// progress, so the repos that one hasn't got to yet are loaded as well.
func loadStatusesForCmd(m *model, names []string) tea.Cmd {
	if m.statusCancel != nil {
		m.statusCancel()
		m.statusCancel = nil
	}

	m.statusGen++
	gen := m.statusGen

	names = m.withPending(names)

	if len(names) == 0 {
		return func() tea.Msg { return statusDoneMsg{gen: gen} }
	}

	m.pending = make(map[string]bool, len(names))
	for _, name := range names {
		m.pending[name] = true
	}

	m.statusTotal = len(names)
	m.statusAnyErr = false

	ctx, cancel := context.WithCancel(m.ctx)
	m.statusCancel = cancel

	m.statusCh = runner.GatherStatus(
		ctx,
		m.cfg.Repos,
		names,
		m.cfg.Settings.Concurrency,
	)

	return tea.Batch(waitForStatus(m.statusCh, gen), m.spinnerTicks())
}

// withPending returns names followed by the other repos still waiting for
// their status.
func (m *model) withPending(names []string) []string {
	out := slices.Clone(names)

	for _, name := range slices.Sorted(maps.Keys(m.pending)) {
		if _, ok := m.cfg.Repos[name]; ok && !slices.Contains(names, name) {
			out = append(out, name)
		}
	}

	return out
}

func streamNextStatusCmd(m *model) tea.Cmd {
	if m.statusCh == nil {
		return nil
	}

	return waitForStatus(m.statusCh, m.statusGen)
}

func startExec(
	ctx context.Context,
	repos map[string]config.Repo,
	selected []string,
	prefix, cmdStr string,
	concurrency int,
) (<-chan runner.Result, error) {
	if prefix == "" {
		op, extra, err := splitSubcmd(cmdStr)
		if err != nil {
			return nil, err
		}

		return runner.VCSSubcmd(ctx, repos, selected, op, extra, concurrency), nil
	}

	if _, err := backend.ByName(prefix); err == nil {
		args, shErr := shlex.Split(cmdStr)
		if shErr != nil {
			return nil, fmt.Errorf("parse command: %w", shErr)
		}

		res, dispatchErr := runner.Dispatch(ctx, repos, selected, prefix, args, concurrency)
		if dispatchErr != nil {
			return nil, fmt.Errorf("dispatch: %w", dispatchErr)
		}

		return res, nil
	}

	return runner.Shell(ctx, repos, selected, cmdStr, concurrency), nil
}

// execRun is one command and the repos it runs in.
type execRun struct {
	names       []string
	prefix, cmd string
}

// execPlan is what a command bar entry amounts to: usually a single run, but
// one per backend for an alias with per-backend variants.
type execPlan struct {
	runs    []execRun
	skipped []string // repos whose backend the command isn't for
}

func (p execPlan) single() bool {
	return len(p.runs) == 1 && len(p.skipped) == 0
}

func (p execPlan) total() int {
	total := len(p.skipped)
	for _, run := range p.runs {
		total += len(run.names)
	}

	return total
}

// startPlan starts the plan's runs one after the other, so that together they
// stay within concurrency, and streams all results through one channel.
func startPlan(
	ctx context.Context,
	repos map[string]config.Repo,
	plan execPlan,
	concurrency int,
) (<-chan runner.Result, error) {
	if plan.single() {
		run := plan.runs[0]

		return startExec(ctx, repos, run.names, run.prefix, run.cmd, concurrency)
	}

	// Buffered for every result, so an abandoned run doesn't block.
	results := make(chan runner.Result, plan.total())

	go func() {
		defer close(results)

		for _, name := range plan.skipped {
			results <- runner.Result{
				RepoName: name,
				RepoPath: repos[name].Path,
				Output:   "skipped: the command isn't for this repo's backend\n",
			}
		}

		for _, run := range plan.runs {
			ch, err := startExec(ctx, repos, run.names, run.prefix, run.cmd, concurrency)
			if err != nil {
				for _, name := range run.names {
					results <- runner.Result{RepoName: name, RepoPath: repos[name].Path, Err: err}
				}

				continue
			}

			for res := range ch {
				results <- res
			}
		}
	}()

	return results, nil
}

// splitSubcmd tokenizes a per-repo VCS command into the subcommand and its
// extra args, so "pull --rebase" runs as the backend's pull plus flags.
func splitSubcmd(cmdStr string) (string, []string, error) {
	tokens, err := shlex.Split(cmdStr)
	if err != nil {
		return "", nil, fmt.Errorf("parse command: %w", err)
	}

	if len(tokens) == 0 {
		return "", nil, errEmptyCommand
	}

	return tokens[0], tokens[1:], nil
}

func waitForResult(ch <-chan runner.Result, gen int) tea.Cmd {
	return func() tea.Msg {
		res, ok := <-ch
		if !ok {
			return execDoneMsg{gen: gen}
		}

		return execResultMsg{gen: gen, result: execResult{name: res.RepoName, result: res}}
	}
}

// execCmd starts execution with the given prefix and command string.
// The prefix determines the runner: "git"/"jj" → runner.Dispatch with args,
// "" → runner.VCSSubcmd (VCS subcommands), anything else → runner.Shell.
//
// VCS shortcuts (s/l/d/f) should pass "" so they always use VCS routing
// regardless of the current command-bar prefix.
func execCmd(m *model, selected []string, prefix, cmdStr string) tea.Cmd {
	plan := execPlan{runs: []execRun{{names: selected, prefix: prefix, cmd: cmdStr}}}

	return execPlanCmd(m, plan, strings.TrimSpace(prefix+" "+cmdStr))
}

// execPlanCmd starts execution of plan, shown under label.
func execPlanCmd(m *model, plan execPlan, label string) tea.Cmd {
	m.execCancelAll()

	m.execGen++
	gen := m.execGen

	ctx, cancel := context.WithCancel(context.Background())
	m.execCancel = cancel
	m.execTotal = plan.total()
	m.execResults = nil
	m.execOutputStr = ""
	m.execResultOffsets = nil
	m.execLabel = label
	m.execStartTime = time.Now()
	m.progress = newProgressBar()

	concurrency := m.cfg.Settings.Concurrency

	resultsCh, err := startPlan(m.cfg.Settings.CommandContext(ctx), m.cfg.Repos, plan, concurrency)
	if err != nil {
		m.executing = false
		m.resultsCh = nil

		return func() tea.Msg { return execResultMsg{gen: gen, err: err} }
	}

	m.executing = true
	m.resultsCh = resultsCh

	return tea.Batch(waitForResult(resultsCh, gen), m.spinnerTicks())
}

func streamNextResult(m *model) tea.Cmd {
	if m.resultsCh == nil {
		return nil
	}

	return waitForResult(m.resultsCh, m.execGen)
}
