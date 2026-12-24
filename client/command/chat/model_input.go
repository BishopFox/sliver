package chat

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
)

var commandNames = []string{
	"/away", "/ban", "/bans", "/clear", "/close", "/create", "/deop", "/devoice", "/exit", "/help", "/history",
	"/invite", "/join", "/kick", "/lastlog", "/list", "/me", "/mode", "/msg", "/names", "/notice", "/op", "/owner", "/part",
	"/query", "/quit", "/search", "/split", "/topic", "/unban", "/unsplit", "/voice", "/who", "/whois", "/window",
}

func (m *Model) handleKey(key tea.KeyPressMsg) tea.Cmd {
	name := key.String()
	if name != "tab" && name != "shift+tab" {
		m.resetCompletion()
	}
	switch name {
	case "ctrl+c":
		return tea.Quit
	case "ctrl+d":
		if m.input.Value() == "" {
			return tea.Quit
		}
	case "enter":
		return m.submit()
	case "f1":
		m.showHelp("")
		return nil
	case "tab":
		m.complete(1)
		return nil
	case "shift+tab":
		m.complete(-1)
		return nil
	case "up":
		m.inputRecall(-1)
		return nil
	case "down":
		m.inputRecall(1)
		return nil
	}
	return m.handleWindowKey(key)
}

func (m *Model) handleWindowKey(key tea.KeyPressMsg) tea.Cmd {
	name := key.String()
	if name == "alt+up" {
		return m.focusPane(-1)
	}
	if name == "alt+down" {
		return m.focusPane(1)
	}
	if handled, cmd := m.scrollKey(name); handled {
		return cmd
	}
	switch name {
	case "ctrl+n", "alt+right":
		m.selectWindow((m.active + 1) % len(m.windows))
		return m.syncWindows()
	case "ctrl+p", "alt+left":
		m.selectWindow((m.active + len(m.windows) - 1) % len(m.windows))
		return m.syncWindows()
	case "ctrl+l":
		m.refreshViewport()
		return tea.ClearScreen
	}
	if index, ok := numberedWindowKey(name); ok {
		m.selectWindow(index)
		return m.syncWindows()
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(key)
	m.saveDraft()
	m.historyPosition = len(m.inputHistory)
	return cmd
}

func (m *Model) scrollKey(name string) (bool, tea.Cmd) {
	switch name {
	case "pgup":
		m.viewport.PageUp()
		m.saveScroll()
		if m.viewport.AtTop() {
			return true, m.olderHistory()
		}
	case "pgdown":
		m.viewport.PageDown()
		m.saveScroll()
		if m.viewport.AtBottom() && m.currentWindow().tailMissing {
			return true, m.jumpToLive()
		}
	case "ctrl+home":
		m.viewport.GotoTop()
		m.saveScroll()
		return true, m.olderHistory()
	case "ctrl+end":
		return true, m.jumpToLive()
	default:
		return false, nil
	}
	return true, nil
}

func numberedWindowKey(name string) (int, bool) {
	if strings.HasPrefix(name, "alt+") && len(name) == 5 && name[4] >= '0' && name[4] <= '9' {
		return int(name[4] - '0'), true
	}
	return 0, false
}

func (m *Model) submit() tea.Cmd {
	input := m.input.Value()
	origin := m.currentWindow()
	if strings.TrimSpace(input) == "" {
		return nil
	}
	if m.sending {
		m.appendLocal(m.currentWindow(), "A command is still pending; wait for its result before sending again.")
		m.refreshViewport()
		return nil
	}
	m.recordInput(input)
	verb, args, _ := strings.Cut(strings.TrimSpace(input), " ")
	verb, args = strings.ToLower(verb), strings.TrimSpace(args)
	if verb == "/quit" || verb == "/exit" {
		return tea.Quit
	}
	if cmd, local := m.localCommand(verb, args); local {
		m.finishLocalInput(origin, input)
		return cmd
	}
	if !m.initialized {
		m.appendLocal(m.currentWindow(), "Waiting for the server's chat identity. Your draft has been kept.")
		m.refreshViewport()
		return nil
	}
	m.saveDraft()
	return m.execute(input)
}

func (m *Model) recordInput(input string) {
	if len(m.inputHistory) == 0 || m.inputHistory[len(m.inputHistory)-1] != input {
		m.inputHistory = append(m.inputHistory, input)
		if len(m.inputHistory) > maxInputHistory {
			m.inputHistory = m.inputHistory[len(m.inputHistory)-maxInputHistory:]
		}
	}
	m.historyPosition = len(m.inputHistory)
	m.historyDraft = ""
}

func (m *Model) localCommand(verb, args string) (tea.Cmd, bool) {
	switch verb {
	case "/help":
		m.showHelp(args)
	case "/clear":
		m.clearCurrent()
	case "/query":
		return m.queryWindow(args), true
	case "/window", "/win":
		return m.windowCommand(args), true
	case "/close":
		m.closeCurrent()
	case "/history":
		return m.historyCommand(), true
	case "/split":
		return m.splitCommand(args), true
	case "/unsplit":
		m.unsplit()
	default:
		return nil, false
	}
	return nil, true
}

func (m *Model) finishLocalInput(origin *window, input string) {
	// A window switch already saved the old input; remove the command from
	// that window's draft, without clearing another window's saved draft.
	if origin.draft == input {
		origin.draft = ""
	}
	if m.currentWindow() == origin && m.input.Value() == input {
		m.input.SetValue("")
	}
	m.saveDraft()
	m.refreshViewport()
}

func (m *Model) clearCurrent() {
	w := m.currentWindow()
	w.lines = nil
	w.searchViewing = false
	if !w.readKnown {
		w.unread = 0
		w.highlighted = false
	}
	w.follow = true
	w.scroll = 0
	// Retain the confirmed cursor; polling must not refill cleared lines.
	m.appendLocal(w, "Local scrollback cleared. Server history is unchanged; /history loads earlier messages.")
	w.oldest = w.cursor + 1
	w.clearedBefore = w.cursor + 1
	w.hasOlder = w.cursor > 0
	w.tailMissing = false
}

func (m *Model) queryWindow(name string) tea.Cmd {
	if name == "" || strings.ContainsAny(name, " \t\r\n") || strings.HasPrefix(name, "#") {
		m.appendLocal(m.currentWindow(), "Usage: /query operator")
		return nil
	}
	t := target{Name: name}
	delete(m.closedDMs, t.key())
	m.openWindow(t, nil)
	m.selectTarget(t)
	return m.syncWindows()
}

func (m *Model) historyCommand() tea.Cmd {
	w := m.currentWindow()
	switch {
	case w.target.key() == "status":
		m.appendLocal(w, "Select a channel or private window first.")
	case w.loading:
		m.appendLocal(w, "History is already loading.")
	case !w.hasOlder:
		m.appendLocal(w, "Beginning of stored history reached.")
	default:
		w.follow = false
		return m.olderHistory()
	}
	return nil
}

func (m *Model) closeCurrent() {
	w := m.currentWindow()
	if w.target.key() == "status" {
		m.appendLocal(w, "The status window cannot be closed.")
		return
	}
	if w.target.ChannelID != "" {
		m.appendLocal(w, "Use /part to leave this channel. Membership persists when you /quit.")
		return
	}
	m.closedDMs[w.target.key()] = true
	m.closeWindow(w.target.key())
}

func (m *Model) windowCommand(args string) tea.Cmd {
	switch strings.ToLower(args) {
	case "", "list":
		m.listWindows()
	case "next":
		m.selectWindow((m.active + 1) % len(m.windows))
	case "prev", "previous":
		m.selectWindow((m.active + len(m.windows) - 1) % len(m.windows))
	case "close":
		m.closeCurrent()
	case "nextpane":
		return m.focusPane(1)
	case "prevpane":
		return m.focusPane(-1)
	default:
		m.selectNamedWindow(args)
	}
	return m.syncWindows()
}

func (m *Model) listWindows() {
	for i, w := range m.windows {
		label := w.target.Name
		if label == "" {
			label = "status"
		}
		marker := " "
		if i == m.active {
			marker = "*"
		}
		m.appendLocal(m.currentWindow(), fmt.Sprintf("%s %d  %-20s  unread %d", marker, i, label, w.unread))
	}
}

func (m *Model) selectNamedWindow(args string) {
	if index, err := strconv.Atoi(args); err == nil {
		if index < 0 || index >= len(m.windows) {
			m.appendLocal(m.currentWindow(), "No such window.")
		} else {
			m.selectWindow(index)
		}
		return
	}
	for i, w := range m.windows {
		if w.target.Name == args || (args == "status" && w.target.key() == "status") {
			m.selectWindow(i)
			return
		}
	}
	m.appendLocal(m.currentWindow(), "No such window. Use /window to list windows.")
}

func (m *Model) inputRecall(delta int) {
	if len(m.inputHistory) == 0 {
		return
	}
	if m.historyPosition == len(m.inputHistory) {
		m.historyDraft = m.input.Value()
	}
	m.historyPosition = max(0, min(len(m.inputHistory), m.historyPosition+delta))
	value := m.historyDraft
	if m.historyPosition < len(m.inputHistory) {
		value = m.inputHistory[m.historyPosition]
	}
	m.input.SetValue(value)
	m.input.CursorEnd()
	m.saveDraft()
}

func (m *Model) resetCompletion() {
	m.completionChoices = nil
	m.completionPrefix = ""
	m.completionSuffix = ""
	m.completionIndex = 0
}

func (m *Model) complete(direction int) {
	if len(m.completionChoices) > 0 {
		m.completionIndex = (m.completionIndex + direction + len(m.completionChoices)) % len(m.completionChoices)
	} else {
		m.startCompletion()
		if len(m.completionChoices) == 0 {
			return
		}
		if direction < 0 {
			m.completionIndex = len(m.completionChoices) - 1
		}
	}
	choice := m.completionChoices[m.completionIndex]
	m.input.SetValue(m.completionPrefix + choice + m.completionSuffix)
	m.input.SetCursor(len([]rune(m.completionPrefix + choice)))
	m.saveDraft()
}

func (m *Model) startCompletion() {
	prefix, fragment, suffix := inputFragment(m.input.Value(), m.input.Position())
	m.completionPrefix, m.completionSuffix = prefix, suffix
	if strings.HasPrefix(fragment, "@") {
		m.startMentionCompletion(fragment)
		return
	}
	candidates := m.completionCandidates(fragment, prefix == "")
	sort.Strings(candidates)
	for _, candidate := range candidates {
		if len(m.completionChoices) == 0 || candidate != m.completionChoices[len(m.completionChoices)-1] {
			m.completionChoices = append(m.completionChoices, candidate)
		}
	}
}

func (m *Model) completionCandidates(fragment string, firstWord bool) []string {
	candidates := []string{}
	if firstWord && strings.HasPrefix(fragment, "/") {
		for _, name := range commandNames {
			if strings.HasPrefix(name, strings.ToLower(fragment)) {
				candidates = append(candidates, name+" ")
			}
		}
		return candidates
	}
	for _, channel := range m.channels {
		if channel != nil && strings.HasPrefix(channel.Name, strings.ToLower(fragment)) {
			candidates = append(candidates, channel.Name+" ")
		}
	}
	return append(candidates, m.nameCompletions(fragment, firstWord)...)
}

func (m *Model) nameCompletions(fragment string, firstWord bool) []string {
	ending := " "
	if firstWord {
		ending = ": "
	}
	candidates := []string{}
	for _, operator := range m.operators {
		if operator != nil && strings.HasPrefix(operator.Name, fragment) {
			candidates = append(candidates, operator.Name+ending)
		}
	}
	for _, member := range m.currentWindow().channel.GetMembers() {
		if member != nil && strings.HasPrefix(member.OperatorName, fragment) {
			candidates = append(candidates, member.OperatorName+ending)
		}
	}
	return candidates
}

func (m *Model) showHelp(filter string) {
	filter = strings.TrimPrefix(strings.ToLower(strings.TrimSpace(filter)), "/")
	lines := []string{
		"SLIVER CHAT -- IRC-style commands, current server only",
		"/join #channel                  join or create a public channel",
		"/create #channel private        create an invite-only private channel",
		"/part [#channel] [reason]       leave a channel (owner must transfer first)",
		"/query nick                     open a private conversation",
		"/msg nick text                  send a private message",
		"/notice target text             send a notice; /me text sends an action",
		"/topic [#channel] [text]         read/set topic; /topic : clears it",
		"/list                           list visible channels",
		"/names [#channel]               list members; ~ owner, @ operator, + voice",
		"/who                            list operators; /whois nick shows presence",
		"/away [message]                 set away text; no text clears it",
		"/invite nick [#channel]         invite an operator",
		"/kick [#channel] nick [reason]  remove a member",
		"/ban [#channel] nick [reason]   ban and remove a member",
		"/unban [#channel] nick          remove a ban; /bans lists bans",
		"/op /deop /voice /devoice nick  change channel roles",
		"/owner nick [#channel]          transfer channel ownership",
		"/mode [#channel] +/-ipmt        invite-only/private/moderated/topic-lock",
		"/mode +l number | -l            change/reset member limit",
		"/mode +/-o nick | +/-v nick | +/-b nick | +q nick",
		"/window [list|next|prev|n|name]  list or switch windows; /close closes a DM",
		"/split [n|#channel|operator]    stack another window; Alt+Up/Down focuses panes",
		"/unsplit                        keep the focused pane; other windows remain open",
		"/window nextpane|prevpane       focus the next/previous split pane",
		"/history                        load older history (also PgUp at top)",
		"/lastlog text                   search stored history in the current window",
		"/search text                    search stored history in the current window",
		"/search --all text              search all accessible server history",
		"/lastlog --more | /search --more load the next page of search results",
		"/clear                          clear local scrollback only",
		"/quit                           exit chat; memberships persist",
		"Tab completes commands/nicks/channels; @name mentions an operator.",
		"Tab/Shift+Tab cycles @ suggestions. Up/Down recalls input.",
		"Alt+1..9 selects windows, Alt+0 status, Ctrl+N/P cycles windows.",
		"PgUp/PgDown scroll. Ctrl+Home/End jumps. Ctrl+C exits. // sends literal /.",
	}
	matched := false
	for _, text := range lines {
		if filter == "" || strings.Contains(strings.ToLower(text), "/"+filter) {
			m.appendLocal(m.currentWindow(), text)
			matched = true
		}
	}
	if !matched {
		m.appendLocal(m.currentWindow(), "No help for "+filter+". Type /help to list commands.")
	}
	m.currentWindow().follow = true
	m.refreshViewport()
}
