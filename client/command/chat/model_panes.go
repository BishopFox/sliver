package chat

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
)

const minPaneRows = 3

// Panes are views onto ordinary IRC windows. Drafts and scroll positions stay
// with each window when it is hidden, focused, or moved into another pane.
func (m *Model) syncSelectedPane() {
	if len(m.panes) < 2 {
		return
	}
	key := m.currentWindow().target.key()
	if i := slices.Index(m.panes, key); i >= 0 {
		m.focusedPane = i
		return
	}
	m.panes[m.focusedPane] = key
}

// Remove the view before hiding or deleting its window. Select a replacement
// while the old window still owns the input and viewport.
func (m *Model) removePane(w *window) {
	if len(m.panes) == 0 {
		if w == m.currentWindow() {
			m.selectWindow(0)
		}
		return
	}
	i := slices.Index(m.panes, w.target.key())
	if i < 0 {
		return
	}
	if w == m.currentWindow() {
		next := i + 1
		if next == len(m.panes) {
			next = i - 1
		}
		m.selectWindow(m.windowIndex(m.panes[next]))
	}
	m.panes = slices.Delete(m.panes, i, i+1)
	if m.paneWeights != nil {
		m.paneWeights = slices.Delete(m.paneWeights, i, i+1)
		if sumWeights(m.paneWeights) == 0 {
			m.paneWeights = nil
		}
	}
	if len(m.panes) == 1 {
		m.unsplit()
		return
	}
	m.syncSelectedPane()
	m.resize()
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
	index, err := m.splitWindowIndex(strings.TrimSpace(args))
	if err != nil {
		m.appendLocal(m.currentWindow(), err.Error())
		return nil
	}
	if index == m.active {
		m.appendLocal(m.currentWindow(), "That window is already focused. Use /split with another window.")
		return nil
	}
	m.showPane(index)
	return m.syncWindows()
}

func (m *Model) showPane(index int) {
	key := m.windows[index].target.key()
	if index != m.active && !slices.Contains(m.panes, key) {
		if len(m.panes) == 0 {
			m.panes = []string{m.currentWindow().target.key()}
		}
		if m.paneWeights != nil {
			// Give a new split an average share, preserving existing ratios.
			m.paneWeights = append(m.paneWeights, max(1, sumWeights(m.paneWeights)/len(m.panes)))
		}
		m.panes = append(m.panes, key)
	}
	m.selectWindow(index)
}

func (m *Model) splitWindowIndex(args string) (int, error) {
	if args == "" {
		for offset := 1; offset < len(m.windows); offset++ {
			index := (m.active + offset) % len(m.windows)
			w := m.windows[index]
			if !w.hidden && !slices.Contains(m.panes, w.target.key()) {
				return index, nil
			}
		}
		return 0, fmt.Errorf("no other windows available, use /split #channel or /split operator")
	}
	if index := m.resolveWindow(args); index >= 0 {
		return index, nil
	}
	if _, err := strconv.Atoi(args); err == nil || errors.Is(err, strconv.ErrRange) {
		return 0, fmt.Errorf("no such window, use /window to list windows")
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

// A swap keeps the focused slot and its size. A move takes the focused pane,
// including its size, to a different position in the stack.
func (m *Model) swapPane(index int) {
	if i := slices.Index(m.panes, m.windows[index].target.key()); i >= 0 {
		m.panes[i], m.panes[m.focusedPane] = m.panes[m.focusedPane], m.panes[i]
	}
	m.selectWindow(index)
}

func (m *Model) movePane(arg string) {
	switch strings.ToLower(arg) {
	case "up":
		arg = "-1"
	case "down":
		arg = "1"
	}
	delta, err := strconv.Atoi(arg)
	n := len(m.panes)
	if err != nil || delta == 0 || n < 2 {
		m.appendLocal(m.currentWindow(), "Use /window move <signed offset|up|down> in a split.")
		return
	}
	from := m.focusedPane
	to := (from + delta%n + n) % n
	key := m.panes[from]
	m.panes = slices.Insert(slices.Delete(m.panes, from, from+1), to, key)
	if m.paneWeights != nil {
		weight := m.paneWeights[from]
		m.paneWeights = slices.Insert(slices.Delete(m.paneWeights, from, from+1), to, weight)
	}
	m.focusedPane = to
	m.resize()
}

func (m *Model) unsplit() {
	m.saveScroll()
	m.panes = nil
	m.paneWeights = nil
	m.focusedPane = 0
	m.resize()
}

func (m *Model) visiblePanes() []string {
	// Preserve the configured layout while a small terminal shows only focus.
	if len(m.panes) < 2 || m.height < 2+(minPaneRows+1)*len(m.panes) {
		return []string{m.currentWindow().target.key()}
	}
	return m.panes
}

func sumWeights(weights []int) int {
	total := 0
	for _, weight := range weights {
		total += weight
	}
	return total
}

// Each pane reserves one status line and three transcript rows. Divide only
// the remaining rows proportionally. Cumulative rounding keeps the frame exact
// and resizing back to the original terminal restores the requested heights.
func (m *Model) paneHeights(count int) []int {
	if count == 1 {
		return []int{max(1, m.height-3)}
	}
	available := m.height - 2 - count
	heights := make([]int, count)
	total := sumWeights(m.paneWeights)
	if total == 0 {
		for i := range heights {
			heights[i] = available / count
			if i < available%count {
				heights[i]++
			}
		}
		return heights
	}
	extra := available - count*minPaneRows
	weight, used := 0, 0
	for i, part := range m.paneWeights {
		weight += part
		end := (extra*weight + total/2) / total
		heights[i] = minPaneRows + end - used
		used = end
	}
	return heights
}

func (m *Model) resizePane(verb, arg string) {
	n := len(m.visiblePanes())
	if n < 2 {
		m.appendLocal(m.currentWindow(), "Resizing needs at least two visible panes.")
		return
	}
	if verb == "balance" && arg == "" {
		m.paneWeights = nil
		m.resize()
		return
	}
	heights := m.paneHeights(n)
	i := m.focusedPane
	limit := m.height - 2 - n - (n-1)*minPaneRows
	want, err := requestedHeight(verb, arg, heights[i], limit)
	if err != nil {
		m.appendLocal(m.currentWindow(), err.Error())
		return
	}
	if want == heights[i] {
		return
	}
	// Take space from the neighbor below, then other panes as necessary.
	// At the bottom, start with the neighbor above.
	delta := want - heights[i]
	step := 1
	if i == n-1 {
		step = -1
	}
	for j := (i + step + n) % n; j != i && delta != 0; j = (j + step + n) % n {
		change := min(delta, heights[j]-minPaneRows)
		heights[j] -= change
		delta -= change
	}
	heights[i] = want
	for j := range heights {
		heights[j] -= minPaneRows
	}
	m.paneWeights = heights
	m.resize()
}

func requestedHeight(verb, arg string, current, limit int) (int, error) {
	if arg == "" && (verb == "grow" || verb == "shrink") {
		arg = "1"
	}
	amount, err := strconv.Atoi(arg)
	if err != nil || amount <= 0 || amount > limit || verb == "balance" {
		return 0, fmt.Errorf("use /window grow|shrink [rows], /window size %d..%d or /window balance", minPaneRows, limit)
	}
	want := amount
	switch verb {
	case "grow":
		want = current + amount
	case "shrink":
		want = current - amount
	}
	if want < minPaneRows || want > limit {
		return 0, fmt.Errorf("pane size must be between %d and %d rows", minPaneRows, limit)
	}
	return want, nil
}

func (m *Model) activeTranscriptHeight() int {
	n := len(m.visiblePanes())
	if n == 1 {
		return max(1, m.height-3)
	}
	return m.paneHeights(n)[m.focusedPane]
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
