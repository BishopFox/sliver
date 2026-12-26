package chat

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
)

func (m *Model) windowIndex(key string) int {
	return slices.IndexFunc(m.windows, func(w *window) bool { return w.target.key() == key })
}

func (m *Model) numberIndex(number int) int {
	return slices.IndexFunc(m.windows, func(w *window) bool { return w.number == number })
}

func (m *Model) existingWindow(ref string) int {
	if number, err := strconv.Atoi(ref); err == nil {
		return m.numberIndex(number)
	}
	switch strings.ToLower(ref) {
	case "status", "activity", "mentions":
		return m.windowIndex(strings.ToLower(ref))
	}
	if strings.HasPrefix(ref, "#") {
		ref = strings.ToLower(ref)
	}
	return slices.IndexFunc(m.windows, func(w *window) bool {
		return !w.target.local() && w.target.Name == ref
	})
}

// Opening a view can create a feed. Looking up a window to hide or configure
// must not open one. A query with a reserved name is accessible by number.
func (m *Model) resolveWindow(ref string) int {
	switch strings.ToLower(ref) {
	case "activity", "mentions":
		return m.openFeed(strings.ToLower(ref))
	}
	return m.existingWindow(ref)
}

func (m *Model) cycleWindow(delta int) {
	n := len(m.windows)
	for i := 1; i < n; i++ {
		index := (m.active + delta*i + n) % n
		if !m.windows[index].hidden {
			m.selectWindow(index)
			return
		}
	}
}

func (m *Model) numberWindow(arg string) {
	w := m.currentWindow()
	number, err := strconv.Atoi(arg)
	if err != nil || number <= 0 || w.number == 0 {
		m.appendLocal(w, "Use /window number <positive number>. Window 0 is reserved for status.")
		return
	}
	if other := m.numberIndex(number); other >= 0 {
		m.windows[other].number = w.number
	}
	w.number = number
	slices.SortFunc(m.windows, func(a, b *window) int { return cmp.Compare(a.number, b.number) })
	m.active = m.windowIndex(w.target.key())
}

func (m *Model) hideWindow(w *window) {
	if w == m.windows[0] && w == m.currentWindow() && len(m.panes) == 0 {
		m.cycleWindow(1)
		if m.currentWindow() == w {
			m.appendLocal(w, "Cannot hide the last window.")
			return
		}
	}
	m.removePane(w)
	w.hidden = true
}

func (m *Model) closeCurrent() {
	w := m.currentWindow()
	switch {
	case w == m.windows[0]:
		m.appendLocal(w, "The status window cannot be closed.")
	case w.target.ChannelID != "":
		m.hideWindow(w)
	default:
		if !w.target.local() {
			m.closedDMs[w.target.key()] = true
		}
		m.closeWindow(w.target.key())
	}
}

func (m *Model) windowCommand(args string) tea.Cmd {
	word, arg := splitChatWord(strings.TrimSpace(args))
	verb := strings.ToLower(word)
	switch verb {
	case "grow", "shrink", "size", "balance":
		m.resizePane(verb, arg)
		return nil
	case "move":
		m.movePane(arg)
		return nil
	case "number", "renumber":
		m.numberWindow(arg)
		return nil
	case "level", "route":
		m.routeCommand(arg)
		return nil
	case "split":
		return m.splitCommand(arg)
	case "hide", "show", "swap":
		return m.paneCommand(verb, arg)
	}
	if arg != "" {
		m.appendLocal(m.currentWindow(), "Unexpected window arguments. Use /help window.")
		return nil
	}
	return m.selectNamedWindow(word)
}

func (m *Model) selectNamedWindow(word string) tea.Cmd {
	switch strings.ToLower(word) {
	case "", "list":
		m.listWindows()
		return nil
	case "next":
		m.cycleWindow(1)
	case "prev", "previous":
		m.cycleWindow(-1)
	case "close":
		m.closeCurrent()
	case "nextpane":
		return m.focusPane(1)
	case "prevpane":
		return m.focusPane(-1)
	case "unsplit":
		m.unsplit()
		return nil
	default:
		index := m.resolveWindow(word)
		if index < 0 {
			m.appendLocal(m.currentWindow(), "No such window. Use /window to list windows.")
			return nil
		}
		m.selectWindow(index)
	}
	return m.syncWindows()
}

func (m *Model) paneCommand(verb, ref string) tea.Cmd {
	index := m.active
	switch {
	case ref != "" && verb == "hide":
		index = m.existingWindow(ref)
	case ref != "":
		index = m.resolveWindow(ref)
	case verb == "show":
		index = slices.IndexFunc(m.windows, func(w *window) bool { return w.hidden })
	case verb == "swap":
		if len(m.panes) < 2 {
			m.appendLocal(m.currentWindow(), "Use /window swap <window> or split first.")
			return nil
		}
		index = m.windowIndex(m.panes[(m.focusedPane+1)%len(m.panes)])
	}
	if index < 0 {
		m.appendLocal(m.currentWindow(), "No matching window. Use /window to list windows.")
		return nil
	}
	switch verb {
	case "hide":
		m.hideWindow(m.windows[index])
		return nil
	case "show":
		m.showPane(index)
	case "swap":
		m.swapPane(index)
	}
	return m.syncWindows()
}

func (m *Model) listWindows() {
	panes := m.visiblePanes()
	heights := m.paneHeights(len(panes))
	for i, w := range m.windows {
		marker, state := " ", "background"
		if i == m.active {
			marker = "*"
		}
		if p := slices.Index(panes, w.target.key()); p >= 0 {
			state = fmt.Sprintf("pane %d (%d rows)", p+1, heights[p])
		} else if w.hidden {
			state = "hidden"
		} else if p := slices.Index(m.panes, w.target.key()); p >= 0 {
			state = fmt.Sprintf("pane %d (collapsed)", p+1)
		}
		if w.levels != 0 {
			state += "  level " + w.levels.String()
		}
		m.appendLocal(m.currentWindow(), fmt.Sprintf("%s %d  %-16s  unread %d  %s", marker, w.number, w.target.label(), w.unread, state))
	}
}

func (m *Model) windowCompletions(fragment string) []string {
	prefix := strings.ToLower(strings.TrimSpace(m.completionPrefix))
	var words []string
	switch prefix {
	case "/window", "/win":
		words = strings.Fields("list next prev close number hide show split unsplit nextpane prevpane grow shrink size balance move swap level route")
	case "/window show", "/window hide", "/window swap", "/win show", "/win hide", "/win swap", "/show", "/hide":
	case "/window level", "/window route", "/win level", "/win route":
		words = []string{"all", "none"}
		for _, level := range levelNames {
			words = append(words, level.name)
		}
		return matchingWords(words, fragment)
	default:
		return nil
	}
	words = append(words, "activity", "mentions")
	for _, w := range m.windows {
		words = append(words, w.target.label(), strconv.Itoa(w.number))
	}
	return matchingWords(words, fragment)
}

func matchingWords(words []string, fragment string) []string {
	matches := []string{}
	for _, word := range words {
		if strings.HasPrefix(word, fragment) {
			matches = append(matches, word+" ")
		}
	}
	return matches
}
