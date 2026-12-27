package tui

import (
	"context"
	"maps"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/hugoh/hrd/internal/backend"
	"github.com/hugoh/hrd/internal/cmdspec"
	"github.com/hugoh/hrd/internal/config"
)

func (m *model) handleInputKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd

	if m.suggestionsActive() {
		switch msg.String() {
		case "up", "down": //nolint:goconst
			m.input, cmd = m.input.Update(msg)

			return m, cmd
		}
	}

	switch msg.String() {
	case "up":
		m.updateHistoryFilter()
		m.historyPrev()

		return m, nil
	case "down":
		m.updateHistoryFilter()
		m.historyNext()

		return m, nil
	}

	m.input, cmd = m.input.Update(msg)
	loadCmd := m.updateCompletions()

	switch msg.String() {
	case keyEnter:
		return m.handleInputEnter()
	case keyEsc:
		m.commandOpen = false

		return m, nil
	}

	return m, tea.Batch(cmd, loadCmd)
}

func (m *model) handleInputEnter() (tea.Model, tea.Cmd) {
	cmdStr := strings.TrimSpace(m.input.Value())
	if cmdStr == "" {
		return m, nil
	}

	if m.executing {
		return m, nil
	}

	selected := m.selectedNames()
	if len(selected) == 0 {
		m.modal = modalAlert
		m.commandOpen = false

		return m, nil
	}

	plan := execPlan{runs: []execRun{
		{names: selected, prefix: prefixLabels[m.cmdPrefix], cmd: cmdStr},
	}}

	if m.cmdPrefix == prefixNone {
		plan = m.planUnifiedCmd(selected, cmdStr)
	}

	if len(plan.runs) == 0 {
		m.modal = modalAlert
		m.alertMsg = cmdStr + ": not a command for the selected repos' backend"

		return m, nil
	}

	m.commandOpen = false
	m.screen = screenOutput
	m.output.SetContent("running...")

	m.execSideEffect = true

	// What was typed is kept when it stands for several commands, so that
	// running it again picks each repo's own.
	prefix, cmd := parseUnifiedCmd(cmdStr)
	if plan.single() {
		prefix, cmd = plan.runs[0].prefix, plan.runs[0].cmd
	}

	m.pushHistory(prefix, cmd)

	return m, execPlanCmd(m, plan, strings.TrimSpace(prefix+" "+cmd))
}

// planUnifiedCmd expands an alias in cmdStr for each selected repo's own
// backend and groups the repos by the resulting command. Repos whose backend
// the alias doesn't cover are skipped, and so are those not managed by the
// backend the command names: git run in a jj repo would act on whichever git
// repo happens to contain it.
func (m *model) planUnifiedCmd(selected []string, cmdStr string) execPlan {
	var plan execPlan

	aliases := m.aliases()
	runOf := make(map[string]int)

	for _, name := range selected {
		expanded, ok := cmdspec.ExpandAliasForBackend(
			aliases, cmdStr, m.cfg.Repos[name].ActiveBackend(),
		)
		if !ok {
			plan.skipped = append(plan.skipped, name)

			continue
		}

		prefix, cmd := parseUnifiedCmd(expanded)
		if isBackend(prefix) && !backend.Claims(prefix, m.cfg.Repos[name].Path) {
			plan.skipped = append(plan.skipped, name)

			continue
		}

		i, seen := runOf[expanded]
		if !seen {
			i = len(plan.runs)
			runOf[expanded] = i

			plan.runs = append(plan.runs, execRun{prefix: prefix, cmd: cmd})
		}

		plan.runs[i].names = append(plan.runs[i].names, name)
	}

	return plan
}

// aliases returns the aliases in effect, without those that would shadow a
// built-in command; the CLI ignores them too, with a warning.
func (m *model) aliases() map[string]config.AliasSpec {
	aliases := m.cfg.EffectiveAliases()

	maps.DeleteFunc(aliases, func(name string, _ config.AliasSpec) bool {
		return m.opts.Builtins[name]
	})

	return aliases
}

func isBackend(prefix string) bool {
	return slices.Contains(backend.Names(), prefix)
}

func (m *model) suggestionsActive() bool {
	return m.input.ShowSuggestions && len(m.input.MatchedSuggestions()) > 0
}

// updateCompletions refreshes the suggestion list for the current input.
// The returned Cmd (possibly nil) asynchronously loads a backend's
// subcommand list the first time it is needed.
func (m *model) updateCompletions() tea.Cmd {
	input := m.input.Value()
	m.input.ShowSuggestions = false

	if input == "" {
		return nil
	}

	if strings.HasPrefix(input, "!") {
		return nil
	}

	if cmd, handled := m.updateVCSCompletions(input); handled {
		return cmd
	}

	if m.cmdPrefix == prefixNone && len(vcsSubcommands) > 0 {
		m.input.ShowSuggestions = true
		m.input.SetSuggestions(m.unifiedSuggestions())
	}

	return nil
}

// unifiedSuggestions returns the VCS subcommands plus the user's config
// aliases for the unified command bar.
func (m *model) unifiedSuggestions() []string {
	suggestions := slices.Clone(vcsSubcommands)
	for name := range m.aliases() {
		suggestions = append(suggestions, name)
	}

	slices.Sort(suggestions[len(vcsSubcommands):])

	return suggestions
}

func (m *model) updateVCSCompletions(input string) (tea.Cmd, bool) {
	for _, name := range backend.Names() {
		if cmd, ok := m.matchVCSCompletions(input, name); ok {
			return cmd, true
		}
	}

	return nil, false
}

func (m *model) matchVCSCompletions(input, name string) (tea.Cmd, bool) {
	prefix := name + " "

	if !strings.HasPrefix(input, prefix) && !strings.HasPrefix(prefix, input) {
		return nil, false
	}

	if strings.HasPrefix(prefix, input) && prefix != input {
		m.input.ShowSuggestions = true
		m.input.SetSuggestions([]string{name})

		return nil, true
	}

	cmd := m.ensureVCSCompletions(name)

	if len(m.vcsCompletions[name]) > 0 {
		m.input.ShowSuggestions = true
		m.input.SetSuggestions(m.vcsCompletions[name])
	}

	return cmd, true
}

// ensureVCSCompletions kicks off an async load of the backend's
// subcommand list the first time it is needed. Shelling out (git help,
// jj util completion) must not run on the Update goroutine — it would
// freeze the UI on the first matching keystroke. Returns nil when the
// list is already loaded or loading.
func (m *model) ensureVCSCompletions(name string) tea.Cmd {
	if m.vcsCompletions == nil {
		m.vcsCompletions = make(map[string][]string)
	}

	if _, ok := m.vcsCompletions[name]; ok {
		return nil
	}

	// Mark as loading so further keystrokes don't spawn more loads.
	m.vcsCompletions[name] = []string{}

	b, err := backend.ByName(name)
	if err != nil {
		return nil
	}

	return func() tea.Msg {
		cmds, err := b.Subcommands(context.Background())
		if err != nil {
			cmds = nil
		}

		prefixed := make([]string, len(cmds))
		for i, c := range cmds {
			prefixed[i] = name + " " + c
		}

		return vcsCompletionsMsg{name: name, cmds: prefixed}
	}
}

func (m *model) handleCmdBarOpen() (tea.Model, tea.Cmd) {
	openCommandBar(m)

	return m, nil
}

func openCommandBar(m *model) {
	m.cmdPrefix = prefixNone
	m.commandOpen = true
	m.input.SetValue("")
	m.input.Placeholder = cmdPlaceholder
	m.input.ShowSuggestions = false
	m.input.Focus()
	m.input.SetWidth(m.inputWidth())
	m.historyReset()
}
