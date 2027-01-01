package manageview

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/yachiko/fossor/internal/git"
	"github.com/yachiko/fossor/internal/ui/common"
)

func (m *Model) Update(msg tea.Msg) tea.Cmd {
	cmd := m.update(msg)
	return tea.Batch(cmd, m.statusTimer())
}

func (m *Model) update(msg tea.Msg) tea.Cmd {
	switch m.mode {
	case modeConfirm:
		return m.updateConfirm(msg)
	case modeInput:
		return m.updateInput(msg)
	case modeCommit:
		return m.updateCommit(msg)
	default:
		return m.updateNormal(msg)
	}
}

// HandleInternalMsg processes internal messages. Returns true if handled.
func (m *Model) HandleInternalMsg(msg tea.Msg) (bool, tea.Cmd) {
	handled, cmd := m.handleInternalMsg(msg)
	return handled, tea.Batch(cmd, m.statusTimer())
}

func (m *Model) handleInternalMsg(msg tea.Msg) (bool, tea.Cmd) {
	switch msg := msg.(type) {
	case statusExpiredMsg:
		if msg.session == m.sessionID && msg.seq == m.statusSeq {
			m.clearMessage()
		}
		return true, nil
	case remoteOperationReadyMsg:
		if msg.session != m.sessionID {
			msg.release()
			return true, nil
		}
		return true, tea.ExecProcess(msg.cmd, func(err error) tea.Msg {
			msg.release()
			return execFinishedMsg{action: msg.action, err: err, session: msg.session}
		})
	case execFinishedMsg:
		if msg.session != m.sessionID {
			if msg.path != "" && msg.path == m.Repo.Path {
				// The repository was reopened while the action was running.
				return true, m.refreshAfterAction()
			}
			return true, nil
		}
		m.running = ""
		m.showResult(msg.action, msg.summary, msg.err)
		if msg.err != nil {
			if msg.action == "pull" || msg.action == "fetch" {
				m.remoteErrorAfterRefresh = true
			}
		} else {
			if msg.action == "pull" || msg.action == "fetch" {
				m.verifyAfterRefresh = true
			}
		}
		return true, m.refreshAfterAction()
	case locksFoundMsg:
		if m.matchesRequest(msg.session, msg.path, msg.request, m.locksRequest) && !errors.Is(msg.err, context.Canceled) {
			m.handleLocksFound(msg)
		}
		return true, nil
	case locksRemovedMsg:
		if msg.session != m.sessionID || msg.path != m.Repo.Path {
			return true, nil
		}
		return true, m.handleLocksRemoved(msg)
	case stashInfoMsg:
		if !m.matchesRequest(msg.session, msg.path, msg.request, m.stashRequest) {
			return true, nil
		}
		if errors.Is(msg.err, context.Canceled) {
			return true, nil // the view is closing; nothing failed
		}
		m.stashErr = msg.err
		m.setStashes(msg.stashes)
		m.stashDiffLoaded = false
		m.stashDiffErr = nil
		m.stashDiffView.SetContent("")
		if m.activeTab == TabStash && len(m.stashEntries) > 0 {
			return true, m.loadStashDiff(m.stashCursor)
		}
		return true, nil
	case repoRefreshedMsg:
		if !m.matchesRequest(msg.session, msg.path, msg.request, m.repoRequest) {
			return true, nil
		}
		if errors.Is(msg.err, context.Canceled) {
			return true, nil // the view is closing; nothing failed
		}
		if msg.err != nil {
			m.reportLoadError("refresh", msg.err)
			return true, nil
		}
		m.dropLoadError("refresh")
		reload := m.UpdateRepo(msg.repo)
		if msg.verified || msg.remoteError {
			m.verified = msg.verified
		}
		return true, tea.Batch(reload, func() tea.Msg {
			return common.RepoUpdatedMsg{Repo: msg.repo, Verified: msg.verified, RemoteError: msg.remoteError, Source: common.RepoUpdateUserAction}
		})
	case changesLoadedMsg:
		if !m.matchesRequest(msg.session, msg.path, msg.request, m.changesRequest) {
			return true, nil
		}
		if errors.Is(msg.err, context.Canceled) {
			return true, nil // the view is closing; nothing failed
		}
		m.changesErr = msg.err
		if msg.err != nil {
			m.changes = nil
			m.diffLoaded = false
			m.diffErr = nil
			m.diffView.SetContent("")
			return true, nil
		}
		m.changes = msg.changes
		if m.fileCursor >= len(m.changes) {
			m.fileCursor = max(0, len(m.changes)-1)
		}
		if c, ok := m.selectedChange(); ok {
			return true, m.loadDiff(c)
		}
		m.diffLoaded = false
		m.diffView.SetContent("")
		return true, nil
	case diffLoadedMsg:
		if !m.matchesRequest(msg.session, m.Repo.Path, msg.request, m.diffRequest) || msg.path != m.selectedFilePath() {
			return true, nil
		}
		if errors.Is(msg.err, context.Canceled) {
			return true, nil // the view is closing; nothing failed
		}
		m.diffErr = msg.err
		if msg.err != nil {
			m.diffLoaded = false
			m.diffView.SetContent("")
			return true, nil
		}
		m.diffLoaded = true
		showDiff(&m.diffView, msg.content)
		return true, nil
	case commitsLoadedMsg:
		if !m.matchesRequest(msg.session, msg.path, msg.request, m.commitsRequest) {
			return true, nil
		}
		if errors.Is(msg.err, context.Canceled) {
			return true, nil // the view is closing; nothing failed
		}
		m.commitsErr = msg.err
		if msg.err != nil {
			m.commitsLoaded = false
			m.commitsView.SetContent("")
			return true, nil
		}
		m.commits = msg.commits
		m.commitsLoaded = true
		m.commitsView.SetContent(renderCommits(msg.commits))
		m.commitsView.GotoTop()
		return true, nil
	case remoteLoadedMsg:
		if !m.matchesRequest(msg.session, msg.path, msg.request, m.remoteRequest) {
			return true, nil
		}
		if errors.Is(msg.err, context.Canceled) {
			return true, nil // the view is closing; nothing failed
		}
		if msg.err != nil {
			m.reportLoadError("remote", msg.err)
			return true, nil
		}
		m.dropLoadError("remote")
		m.remote = msg.remote
		return true, nil
	case stashDiffLoadedMsg:
		selected, ok := m.selectedStash()
		if !m.matchesRequest(msg.session, msg.path, msg.request, m.stashDiffRequest) || !ok || msg.commit != selected.Commit {
			return true, nil
		}
		if errors.Is(msg.err, context.Canceled) {
			return true, nil // the view is closing; nothing failed
		}
		m.stashDiffErr = msg.err
		if msg.err != nil {
			m.stashDiffLoaded = false
			m.stashDiffView.SetContent("")
			return true, nil
		}
		m.stashDiffLoaded = true
		showDiff(&m.stashDiffView, msg.content)
		return true, nil
	case branchesLoadedMsg:
		if !m.matchesRequest(msg.session, msg.path, msg.request, m.branchesRequest) {
			return true, nil
		}
		if errors.Is(msg.err, context.Canceled) {
			return true, nil // the view is closing; nothing failed
		}
		m.branchesErr = msg.err
		if msg.err != nil {
			m.branchesLoaded = false
			m.branches = nil
			return true, nil
		}
		m.setBranches(msg.branches)
		m.branchesLoaded = true
		return true, nil
	case stagedDiffLoadedMsg:
		if !m.matchesRequest(msg.session, msg.path, msg.request, m.stagedDiffRequest) {
			return true, nil
		}
		if errors.Is(msg.err, context.Canceled) {
			return true, nil // the view is closing; nothing failed
		}
		if msg.err != nil {
			m.reportLoadError("staged diff", msg.err)
			return true, nil
		}
		m.dropLoadError("staged diff")
		showDiff(&m.commitDiffView, msg.content)
		return true, nil
	}
	return false, nil
}

// refreshAfterAction reloads everything an action may have changed, and drops
// the results of loads that started before it ended.
func (m *Model) refreshAfterAction() tea.Cmd {
	if m.notice == locksFoundNotice {
		m.notice = "" // it may have been the lock of that action
	}
	cmds := []tea.Cmd{m.refreshRepo(), m.refreshStash(), m.loadChanges()}
	m.commitsRequest++
	m.branchesRequest++
	m.diffRequest++
	m.stashDiffRequest++
	m.commitsLoaded, m.branchesLoaded = false, false
	m.stashDiffLoaded, m.diffLoaded = false, false
	m.diffView.SetContent("")
	m.stashDiffView.SetContent("")
	if m.activeTab == TabHistory {
		cmds = append(cmds, m.loadCommits())
	}
	if m.activeTab == TabBranches {
		cmds = append(cmds, m.loadBranches())
	}
	return tea.Batch(cmds...)
}

func (m *Model) matchesRequest(session uint64, path string, request, current uint64) bool {
	return session == m.sessionID && path == m.Repo.Path && request == current
}

func (m *Model) updateNormal(msg tea.Msg) tea.Cmd {
	// An open branch-name input owns the keyboard: route to it before the global
	// keys and the verified guard, or they would swallow what the user types.
	if m.branchInputMode {
		return m.updateBranchInput(msg)
	}

	kmsg, ok := msg.(tea.KeyMsg)
	if !ok {
		return nil
	}

	key := kmsg.String()

	// Global keys
	switch key {
	case "q":
		return func() tea.Msg { return common.QuitMsg{} }
	case "esc":
		return func() tea.Msg { return common.SwitchToMainMsg{} }
	case "ctrl+r":
		return m.reloadActive()
	case "tab":
		return m.switchTab((m.activeTab + 1) % NumTabs)
	case "shift+tab":
		return m.switchTab((m.activeTab - 1 + NumTabs) % NumTabs)
	}

	// Tab number keys (only when no action conflict on non-Status tabs)
	if m.activeTab != TabStatus {
		switch key {
		case "1":
			return m.switchTab(TabStatus)
		case "2":
			return m.switchTab(TabHistory)
		case "3":
			return m.switchTab(TabStash)
		case "4":
			return m.switchTab(TabBranches)
		}
	}

	if m.running != "" && m.activeTab != TabHistory && !isNavigationKey(key) {
		return nil
	}

	// Per-tab key handling
	if !m.verified && m.activeTab != TabStatus {
		return nil
	}
	switch m.activeTab {
	case TabStatus:
		return m.updateStatus(kmsg)
	case TabHistory:
		return m.updateHistory(kmsg)
	case TabStash:
		return m.updateStash(kmsg)
	case TabBranches:
		return m.updateBranches(kmsg)
	}
	return nil
}

// isNavigationKey reports whether key only moves within a tab.
func isNavigationKey(key string) bool {
	switch key {
	case "up", "down", "pgup", "pgdown":
		return true
	}
	return false
}

func (m *Model) switchTab(tab int) tea.Cmd {
	m.activeTab = tab
	m.resultTab = TabStatus
	switch tab {
	case TabHistory:
		if !m.commitsLoaded {
			return m.loadCommits()
		}
	case TabStash:
		if len(m.stashEntries) > 0 && !m.stashDiffLoaded {
			return m.loadStashDiff(m.stashCursor)
		}
	case TabBranches:
		if !m.branchesLoaded {
			return m.loadBranches()
		}
	}
	return nil
}

func (m *Model) reloadActive() tea.Cmd {
	switch m.activeTab {
	case TabStatus:
		return tea.Batch(m.loadChanges(), m.loadRemote())
	case TabHistory:
		return m.loadCommits()
	case TabStash:
		return m.refreshStash()
	case TabBranches:
		return m.loadBranches()
	}
	return nil
}

// Status tab: action keys + file navigation
func (m *Model) updateStatus(msg tea.KeyMsg) tea.Cmd {
	key := msg.String()
	if !m.verified && key != "p" && key != "f" && key != lockKey {
		return nil
	}

	switch key {
	case "up":
		return m.moveFileCursor(-1)
	case "down":
		return m.moveFileCursor(1)
	case "pgup", "pgdown":
		var cmd tea.Cmd
		m.diffView, cmd = m.diffView.Update(msg)
		return cmd
	case "x":
		// Discard selected: back to HEAD (tracked, non-submodule files only)
		if c, ok := m.selectedChange(); ok && c.Staged != '?' && !c.IsSubmodule {
			return m.askDiscard(c)
		}
		return nil
	case "X":
		// Delete selected: rm <path> (untracked, non-submodule files only)
		if c, ok := m.selectedChange(); ok && (c.Staged == '?' || c.Unstaged == '?') && !c.IsSubmodule {
			return m.askConfirm(confirmation{verb: "Delete untracked", target: c.DestinationPath, accept: func(m *Model) tea.Cmd {
				cmd := gitPathCmd(m.Repo.Path, []string{"clean", "-d", "-f"}, c.DestinationPath)
				return m.start("delete "+c.DestinationPath, deleteFileRun, cmd)
			}})
		}
		return nil
	}

	if key == lockKey {
		return m.findLocks()
	}

	// Inline commit mode
	if key == "c" && m.Repo.Changes > 0 {
		m.mode = modeCommit
		m.commitInput.Reset()
		m.commitInput.SetWidth(max(m.width-8, 1))
		m.commitInput.Focus()
		return m.loadStagedDiff()
	}

	// Action dispatch
	idx, ok := m.keyMap[key]
	if !ok {
		return nil
	}
	action := m.actions[idx]
	if !m.verified && action.Name != "pull" && action.Name != "fetch" {
		return nil
	}
	if !action.Enabled(m.Repo) || action.BuildCmd == nil {
		return nil
	}

	if action.Dangerous {
		return m.askConfirm(confirmation{
			verb: "Execute", target: action.Name,
			accept: func(m *Model) tea.Cmd {
				if action.NeedsInput {
					return m.openActionInput(idx)
				}
				return m.executeAction(action, "")
			},
		})
	}

	if action.UsesSelected {
		change, ok := m.selectedChange()
		if !ok || change.DestinationPath == "" {
			return nil
		}
		return m.executeSelectedAction(action, change)
	}

	if action.NeedsInput {
		return m.openActionInput(idx)
	}

	return m.executeAction(action, "")
}

// History tab: viewport scrolling
func (m *Model) updateHistory(msg tea.KeyMsg) tea.Cmd {
	var cmd tea.Cmd
	m.commitsView, cmd = m.commitsView.Update(msg)
	return cmd
}

// Stash tab: entry navigation + diff scrolling + pop/drop
func (m *Model) updateStash(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "up":
		return m.moveStashCursor(-1)
	case "down":
		return m.moveStashCursor(1)
	case "pgup", "pgdown":
		var cmd tea.Cmd
		m.stashDiffView, cmd = m.stashDiffView.Update(msg)
		return cmd
	case "p":
		if entry, ok := m.selectedStash(); ok {
			return m.changeStash("stash pop", entry.Commit, m.Git.PopStash)
		}
	case "d":
		if entry, ok := m.selectedStash(); ok {
			return m.askConfirm(confirmation{
				verb: "Drop", target: stashLabel(entry), stash: entry.Commit,
				accept: func(m *Model) tea.Cmd {
					return m.changeStash("stash drop", entry.Commit, m.Git.DropStash)
				},
			})
		}
	}
	return nil
}

// Branches tab: navigation + actions
func (m *Model) updateBranches(msg tea.KeyMsg) tea.Cmd {
	switch msg.String() {
	case "up":
		m.moveBranchCursor(-1)
		return nil
	case "down":
		m.moveBranchCursor(1)
		return nil
	case "enter", "s":
		// Switch to selected branch
		if len(m.branches) > 0 && !m.branches[m.branchCursor].IsCurrent {
			name := m.branches[m.branchCursor].Name
			cmd := gitRefCmd(m.Repo.Path, []string{"switch"}, name)
			return m.start("switch "+name, switchBranchRun, cmd)
		}
	case "n":
		// Create new branch
		m.branchInputMode = true
		m.branchInputAction = "create"
		m.branchInput.Placeholder = "New branch name..."
		m.branchInput.SetValue("")
		m.branchInput.Focus()
		return m.branchInput.Cursor.BlinkCmd()
	case "r":
		// Rename selected branch
		if len(m.branches) > 0 {
			m.branchInputMode = true
			m.branchInputAction = "rename"
			m.branchInputTarget = m.branches[m.branchCursor].Name
			m.branchInput.Placeholder = "New name for " + git.Sanitize(m.branchInputTarget) + "..."
			m.branchInput.SetValue("")
			m.branchInput.Focus()
			return m.branchInput.Cursor.BlinkCmd()
		}
	case "d":
		// Delete branch (safe — fails on unmerged)
		if len(m.branches) > 0 && !m.branches[m.branchCursor].IsCurrent {
			name := m.branches[m.branchCursor].Name
			cmd := gitRefCmd(m.Repo.Path, []string{"branch", "-d"}, name)
			return m.start("delete "+name, editBranchRun, cmd)
		}
	case "D":
		// Force delete branch
		if len(m.branches) > 0 && !m.branches[m.branchCursor].IsCurrent {
			name := m.branches[m.branchCursor].Name
			return m.askConfirm(confirmation{verb: "Force-delete branch", target: name, accept: func(m *Model) tea.Cmd {
				if m.branchGone(name, "force delete") {
					return nil
				}
				cmd := gitRefCmd(m.Repo.Path, []string{"branch", "-D"}, name)
				return m.start("force delete "+name, editBranchRun, cmd)
			}})
		}
	}
	return nil
}

// updateBranchInput handles everything while a branch name is being typed.
func (m *Model) updateBranchInput(msg tea.Msg) tea.Cmd {
	msg = singleLinePaste(msg)
	kmsg, ok := msg.(tea.KeyMsg)
	if !ok {
		var cmd tea.Cmd
		m.branchInput, cmd = m.branchInput.Update(msg) // cursor blink
		return cmd
	}

	m.branchInputNote = ""
	switch kmsg.String() {
	case "esc":
		m.branchInputMode = false
		m.branchInput.Blur()
		return nil
	case "enter":
		name := strings.TrimSpace(m.branchInput.Value())
		rename := m.branchInputAction == "rename"
		switch {
		case name == "":
			m.branchInputNote = "type a branch name first"
			return nil
		case rename && name == m.branchInputTarget:
			m.branchInputNote = "the branch is already called " + name
			return nil
		}
		m.branchInputMode = false
		m.branchInput.Blur()

		if !rename {
			cmd := gitRefCmd(m.Repo.Path, []string{"branch"}, name)
			return m.start("create branch "+name, editBranchRun, cmd)
		}
		old := m.branchInputTarget
		if m.branchGone(old, "rename") {
			return nil
		}
		// `--` separator: both old and new names are user-typed.
		cmd := git.Command(m.Repo.Path, "branch", "-m", "--", old, name)
		return m.start("rename "+old+" → "+name, editBranchRun, cmd)
	}
	var c tea.Cmd
	m.branchInput, c = m.branchInput.Update(msg)
	return c
}

func pasteMsg(text string) tea.Msg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(text), Paste: true}
}

// singleLinePaste reduces a paste to its first line, for inputs that have only
// one. Other messages are returned as they are.
func singleLinePaste(msg tea.Msg) tea.Msg {
	if text, ok := pastedText(msg); ok {
		return pasteMsg(firstLine(text))
	}
	return msg
}

// pastedText returns the text of a paste. One made by the terminal is a single
// key message. The answer to ctrl+v, which reads the clipboard, is a private
// string type of textinput, so it can only be recognised by its kind.
func pastedText(msg tea.Msg) (string, bool) {
	if kmsg, ok := msg.(tea.KeyMsg); ok {
		return string(kmsg.Runes), kmsg.Paste
	}
	if v := reflect.ValueOf(msg); v.Kind() == reflect.String {
		return v.String(), true
	}
	return "", false
}

// firstLine returns the first line of s that is not empty. textinput would join
// the lines with spaces. It does drop all other control characters.
func firstLine(s string) string {
	s = strings.TrimLeft(s, "\r\n")
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	return s
}

// setBranches replaces the list. The selection stays on its branch when the
// order changed: branches are sorted by date, so any commit can move them.
func (m *Model) setBranches(branches []git.BranchInfo) {
	if m.branchCursor < len(m.branches) {
		selected := m.branches[m.branchCursor].Name
		if i := branchIndex(branches, selected); i >= 0 {
			m.branchCursor = i
		}
	}
	m.branches = branches
	m.branchCursor = max(0, min(m.branchCursor, len(branches)-1))
}

func branchIndex(branches []git.BranchInfo, name string) int {
	return slices.IndexFunc(branches, func(b git.BranchInfo) bool { return b.Name == name })
}

// branchGone reports whether the branch an input or prompt was opened for has
// disappeared since, and says so. Without a list, Git has to find out.
func (m *Model) branchGone(name, action string) bool {
	if m.branchesErr != nil || branchIndex(m.branches, name) >= 0 {
		return false
	}
	m.notify("branch " + name + " no longer exists: " + action + " cancelled")
	return true
}

func (m *Model) moveBranchCursor(delta int) {
	if len(m.branches) == 0 {
		return
	}
	m.branchCursor += delta
	if m.branchCursor < 0 {
		m.branchCursor = 0
	}
	if m.branchCursor >= len(m.branches) {
		m.branchCursor = len(m.branches) - 1
	}
}

func (m *Model) moveFileCursor(delta int) tea.Cmd {
	if len(m.changes) == 0 {
		return nil
	}
	prev := m.fileCursor
	m.fileCursor += delta
	if m.fileCursor < 0 {
		m.fileCursor = 0
	}
	if m.fileCursor >= len(m.changes) {
		m.fileCursor = len(m.changes) - 1
	}
	if m.fileCursor != prev {
		if c, ok := m.selectedChange(); ok {
			m.diffLoaded = false
			m.diffErr = nil
			m.diffView.SetContent("")
			return m.loadDiff(c)
		}
	}
	return nil
}

func (m *Model) moveStashCursor(delta int) tea.Cmd {
	if len(m.stashEntries) == 0 {
		return nil
	}
	prev := m.stashCursor
	m.stashCursor += delta
	if m.stashCursor < 0 {
		m.stashCursor = 0
	}
	if m.stashCursor >= len(m.stashEntries) {
		m.stashCursor = len(m.stashEntries) - 1
	}
	if m.stashCursor != prev {
		m.stashDiffLoaded = false
		m.stashDiffErr = nil
		m.stashDiffView.SetContent("")
		return m.loadStashDiff(m.stashCursor)
	}
	return nil
}

func (m *Model) updateCommit(msg tea.Msg) tea.Cmd {
	if text, ok := pastedText(msg); ok {
		// The editor would make two line breaks of CRLF.
		msg = pasteMsg(strings.ReplaceAll(text, "\r\n", "\n"))
	}
	kmsg, ok := msg.(tea.KeyMsg)
	if !ok {
		var cmd tea.Cmd
		m.commitInput, cmd = m.commitInput.Update(msg)
		return cmd
	}

	switch kmsg.String() {
	case "esc":
		m.mode = modeNormal
		m.commitInput.Blur()
		return nil
	case "ctrl+d":
		message := strings.TrimSpace(m.commitInput.Value())
		if message == "" {
			m.notify("commit: empty message")
			return nil
		}
		m.mode = modeNormal
		m.commitInput.Blur()
		cmd := gitCmd(m.Repo.Path, "commit", "-m", message)
		return m.start("commit", inlineCommitRun, cmd)
	case "pgup", "pgdown":
		var cmd tea.Cmd
		m.commitDiffView, cmd = m.commitDiffView.Update(kmsg)
		return cmd
	}

	var cmd tea.Cmd
	m.commitInput, cmd = m.commitInput.Update(msg)
	return cmd
}

// openActionInput prompts for the text input of the action at idx.
func (m *Model) openActionInput(idx int) tea.Cmd {
	m.mode = modeInput
	m.pendingIdx = idx
	m.textInput.Placeholder = m.actions[idx].InputPrompt
	m.textInput.SetValue("")
	m.textInput.Focus()
	return m.textInput.Cursor.BlinkCmd()
}

// updateInput handles everything while the input of an action is open: a branch
// or a commit, so a single line.
func (m *Model) updateInput(msg tea.Msg) tea.Cmd {
	msg = singleLinePaste(msg)
	kmsg, ok := msg.(tea.KeyMsg)
	if !ok {
		var cmd tea.Cmd
		m.textInput, cmd = m.textInput.Update(msg)
		return cmd
	}
	switch kmsg.String() {
	case "esc":
		m.mode = modeNormal
		m.textInput.Blur()
		return nil
	case "enter":
		input := m.textInput.Value()
		action := m.actions[m.pendingIdx]
		m.mode = modeNormal
		m.textInput.Blur()
		if input == "" && action.Key == "k" {
			m.notify(action.Name + ": input required")
			return nil
		}
		return m.executeAction(action, input)
	}
	var cmd tea.Cmd
	m.textInput, cmd = m.textInput.Update(msg)
	return cmd
}

func (m *Model) executeAction(action Action, input string) tea.Cmd {
	cmd := action.BuildCmd(m.Repo, input)
	actionName := action.Name
	if action.Category == CatRemote && m.Coordinator != nil {
		if m.running != "" {
			return nil
		}
		m.running = actionName // also while it waits for its turn
		coordinator := m.Coordinator
		key := m.Repo.CoordinatorKey()
		return func() tea.Msg {
			_, ran, release, err := coordinator.Acquire(m.ctx, key, true)
			if err != nil || !ran {
				return execFinishedMsg{action: actionName, err: err, session: m.sessionID}
			}
			if err := m.ctx.Err(); err != nil {
				release()
				return execFinishedMsg{action: actionName, err: err, session: m.sessionID}
			}
			return remoteOperationReadyMsg{action: actionName, cmd: cmd, release: release, session: m.sessionID}
		}
	}
	return m.start(actionName, action.Run, cmd)
}

func (m *Model) execFinished(action string) func(error) tea.Msg {
	session := m.sessionID
	return func(err error) tea.Msg { return execFinishedMsg{action: action, err: err, session: session} }
}

func (m *Model) executeSelectedAction(action Action, change git.ChangeInfo) tea.Cmd {
	if action.BuildSelectedCmd == nil {
		return m.executeAction(action, change.DestinationPath)
	}
	return m.start(action.Name, action.Run, action.BuildSelectedCmd(m.Repo, change))
}

// parseStashEntries remains available for display-oriented callers and tests.
// Git queries use typed StashInfo values instead.
func parseStashEntries(info string) []string {
	trimmed := strings.TrimSpace(info)
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\n")
}
