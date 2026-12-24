package chat

import (
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
)

// Panes are views onto ordinary IRC windows. Drafts and scroll positions stay
// with each window when it is hidden, focused, or moved into another pane.
func (m *Model) syncSelectedPane() {
	if len(m.panes) < 2 {
		return
	}
	key := m.currentWindow().target.key()
	for i, pane := range m.panes {
		if pane == key {
			m.focusedPane = i
			return
		}
	}
	m.focusedPane = max(0, min(m.focusedPane, len(m.panes)-1))
	m.panes[m.focusedPane] = key
}

// repairPanes runs after a window is closed, including a channel revocation.
func (m *Model) repairPanes() {
	if len(m.panes) == 0 {
		return
	}
	panes := make([]string, 0, len(m.panes))
	seen := make(map[string]bool)
	for _, key := range m.panes {
		if m.findWindow(key) != nil && !seen[key] {
			panes = append(panes, key)
			seen[key] = true
		}
	}
	m.panes = panes
	if len(panes) != 0 {
		m.focusedPane = max(0, min(m.focusedPane, len(panes)-1))
		for i, key := range panes {
			if key == m.currentWindow().target.key() {
				m.focusedPane = i
			}
		}
		m.active = m.windowIndex(panes[m.focusedPane])
	}
	if len(panes) < 2 {
		m.panes = nil
		m.focusedPane = 0
	}
}

func (m *Model) windowIndex(key string) int {
	for i, w := range m.windows {
		if w.target.key() == key {
			return i
		}
	}
	return -1
}

func (m *Model) focusPane(delta int) tea.Cmd {
	if len(m.panes) < 2 {
		return nil
	}
	index := (m.focusedPane + delta + len(m.panes)) % len(m.panes)
	m.selectWindow(m.windowIndex(m.panes[index]))
	return m.syncWindows()
}

func (m *Model) splitCommand(args string) tea.Cmd {
	index, err := m.splitWindowIndex(args)
	if err != nil {
		m.appendLocal(m.currentWindow(), err.Error())
		return nil
	}
	key := m.windows[index].target.key()
	if key == m.currentWindow().target.key() {
		m.appendLocal(m.currentWindow(), "That window is already focused. Use /split with another window.")
		return nil
	}
	for _, pane := range m.panes {
		if pane == key {
			m.selectWindow(index)
			return m.syncWindows()
		}
	}
	if len(m.panes) == 0 {
		m.panes = []string{m.currentWindow().target.key()}
	}
	m.panes = append(m.panes, key)
	m.selectWindow(index)
	return m.syncWindows()
}

func (m *Model) splitWindowIndex(args string) (int, error) {
	args = strings.TrimSpace(args)
	if args == "" {
		return m.nextHiddenWindow()
	}
	if index, err := strconv.Atoi(args); err == nil {
		if index >= 0 && index < len(m.windows) {
			return index, nil
		}
		return 0, fmt.Errorf("no such window; use /window to list windows")
	}
	for i, w := range m.windows {
		if w.target.Name == args || (args == "status" && w.target.key() == "status") {
			return i, nil
		}
	}
	if strings.HasPrefix(args, "#") {
		return 0, fmt.Errorf("join %s before opening it in a split pane", args)
	}
	if strings.ContainsAny(args, " \t\r\n") {
		return 0, fmt.Errorf("usage: /split [window-number|#channel|operator]")
	}
	t := target{Name: args}
	delete(m.closedDMs, t.key())
	m.openWindow(t, nil)
	return m.windowIndex(t.key()), nil
}

func (m *Model) nextHiddenWindow() (int, error) {
	visible := map[string]bool{m.currentWindow().target.key(): true}
	for _, key := range m.panes {
		visible[key] = true
	}
	for offset := 1; offset < len(m.windows); offset++ {
		index := (m.active + offset) % len(m.windows)
		if !visible[m.windows[index].target.key()] {
			return index, nil
		}
	}
	return 0, fmt.Errorf("no hidden windows; use /split #channel or /split operator to select another conversation")
}

func (m *Model) unsplit() {
	m.saveScroll()
	m.panes = nil
	m.focusedPane = 0
	m.resize()
}

func (m *Model) visiblePanes() []string {
	// Preserve the configured layout while a small terminal shows only focus.
	// Each split needs three transcript rows and its own status line.
	if len(m.panes) < 2 || m.height < 2+4*len(m.panes) {
		return []string{m.currentWindow().target.key()}
	}
	return m.panes
}

func (m *Model) paneTranscriptHeight(index, count int) int {
	available := max(1, m.height-2-count)
	height := available / count
	if index < available%count {
		height++
	}
	return max(1, height)
}

func (m *Model) activeTranscriptHeight() int {
	panes := m.visiblePanes()
	for i, key := range panes {
		if key == m.currentWindow().target.key() {
			return m.paneTranscriptHeight(i, len(panes))
		}
	}
	return max(1, m.height-3)
}

func (m *Model) resizeTerminal(width, height int) {
	anchors := make([]transcriptAnchor, len(m.windows))
	for i, w := range m.windows {
		anchors[i] = captureAnchor(w, m.width)
	}
	m.width, m.height = max(1, width), max(1, height)
	for i, w := range m.windows {
		restoreAnchor(w, anchors[i], m.width)
	}
	m.resize()
}
