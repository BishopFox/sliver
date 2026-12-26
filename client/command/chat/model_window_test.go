package chat

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/charmbracelet/x/ansi"
)

func submitLocal(t *testing.T, m *Model, input string) tea.Cmd {
	t.Helper()
	m.input.SetValue(input)
	m.saveDraft()
	cmd := m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.sending {
		t.Fatalf("%q attempted a server action", input)
	}
	return cmd
}

func TestChatNumberingIsIndependentOfPositionAndGeneration(t *testing.T) {
	m, _ := modelFixture()
	bob := m.openWindow(target{Name: "bob"}, nil)
	chris := m.openWindow(target{Name: "chris"}, nil)
	m.selectTarget(chris.target)
	m.input.SetValue("kept")
	m.closeWindow(bob.target.key())
	if chris.number != 3 || m.currentWindow() != chris || m.input.Value() != "kept" {
		t.Fatal("closing a lower number moved focus, draft or shortcut")
	}
	m.handleKey(tea.KeyPressMsg{Code: '2', Mod: tea.ModAlt})
	if m.currentWindow() != chris {
		t.Fatal("shortcut for a gap selected the window at its old index")
	}
	reopened := m.openWindow(bob.target, nil)
	if reopened.number != 2 || reopened.id == bob.id || m.currentWindow() != chris {
		t.Fatal("reused number confused a new window with the original")
	}
}

func TestChatRenumberExchangesShortcutsAndUpdatesLabels(t *testing.T) {
	m, room := modelFixture()
	bob := m.openWindow(target{Name: "bob"}, nil)
	chris := m.openWindow(target{Name: "chris"}, nil)
	m.selectTarget(chris.target)
	submitLocal(t, m, "/win number 9")
	submitLocal(t, m, "/window renumber 1")
	if room.number != 9 || chris.number != 1 || m.currentWindow() != chris {
		t.Fatal("occupied numbers should exchange without a focus change")
	}
	m.handleKey(tea.KeyPressMsg{Code: '9', Mod: tea.ModAlt})
	if m.currentWindow() != room || !strings.Contains(m.activityLine(), "[Win:9]") {
		t.Fatal("Alt+9 or status bar used the index instead of the number")
	}
	m.handleKey(tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl})
	room.unread, room.highlighted = 4, true
	if m.currentWindow() != m.windows[0] || !strings.Contains(m.activityLine(), "[Act:9!]") {
		t.Fatal("cycling or activity label ignored sparse numbers")
	}
	submitLocal(t, m, "/window number 4")
	submitLocal(t, m, "/split 9")
	for _, arg := range []string{"0", "-1", "bad", "999999999999999999999"} {
		submitLocal(t, m, "/window number "+arg)
	}
	view := ansi.Strip(m.View().Content)
	if room.number != 9 || m.windows[0].number != 0 || !strings.Contains(view, "[*2:9]") {
		t.Fatalf("invalid number or split label changed window identity: %s", view)
	}
	submitLocal(t, m, "/window prev")
	if m.currentWindow() != bob {
		t.Fatal("previous did not follow numeric order")
	}
}

func TestChatHideChannelPreservesMembershipSyncAndUnread(t *testing.T) {
	m, room := readFixture()
	if cmd := submitLocal(t, m, "/close"); cmd != nil {
		t.Fatal("closing a channel scheduled a server command")
	}
	if !room.hidden || m.currentWindow() != m.windows[0] || m.findWindow("c:room") != room || m.revoked["c:room"] {
		t.Fatal("channel was removed rather than hidden")
	}
	m.receiveEvent(modelEvent(11, "hi @alice"))
	m.applyHistory(historyMsg{key: "c:room", id: room.id, after: 10, page: &clientpb.ChatHistory{Events: []*clientpb.ChatEvent{modelEvent(11, "hi @alice")}}})
	m.applySnapshot(snapshotMsg{snapshot: &snapshot{Self: &clientpb.ChatPresence{OperatorName: "alice"}, Channels: m.channels}})
	submitLocal(t, m, "/window next")
	m.handleKey(tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
	submitLocal(t, m, "/split")
	if m.currentWindow() == room || len(m.panes) != 0 || m.markCurrentRead() != nil {
		t.Fatal("refresh, incoming output or implicit navigation exposed a hidden window")
	}
	submitLocal(t, m, "/window list")
	frame := ansi.Strip(m.View().Content)
	for _, text := range []string{"#ops", "unread 3  hidden", "[Act:1!]"} {
		if !strings.Contains(frame, text) {
			t.Fatalf("missing %q from hidden window list: %s", text, frame)
		}
	}
}

func TestChatShowRestoresHiddenChannelInSplitOrInPlace(t *testing.T) {
	m, room := readFixture()
	submitLocal(t, m, "/hide")
	submitLocal(t, m, "/show #ops")
	if m.currentWindow() != room || room.hidden || !m.joined(room.channel) || room.cursor != 10 || room.unread != 2 || len(m.panes) != 2 {
		t.Fatal("show did not restore the joined channel in a new pane")
	}
	submitLocal(t, m, "/window hide 1")
	if len(m.panes) != 0 || m.active != 0 || !room.hidden {
		t.Fatal("hide left an empty pane")
	}
	m.handleKey(tea.KeyPressMsg{Code: '1', Mod: tea.ModAlt})
	if room.hidden || m.currentWindow() != room || len(m.panes) != 0 {
		t.Fatal("explicit selection should reveal in place")
	}
}

func TestChatHidePassivePaneRestoresDraftAndScroll(t *testing.T) {
	m, room := modelFixture()
	fillPane(room, "room", 100)
	m.resize()
	m.input.SetValue("unfinished")
	m.viewport.PageUp()
	m.saveScroll()
	scroll := room.scroll
	m.splitCommand("bob")
	bob := m.currentWindow()
	submitLocal(t, m, "/hide #ops")
	if !room.hidden || m.currentWindow() != bob || len(m.panes) != 0 {
		t.Fatal("hiding a passive split stole focus")
	}
	submitLocal(t, m, "/window show")
	if m.currentWindow() != room || m.input.Value() != "unfinished" || room.follow || room.scroll != scroll {
		t.Fatalf("show changed draft or scroll: %q, %d (want %d)", m.input.Value(), room.scroll, scroll)
	}
	m.windowCommand("hide bob")
	m.windowCommand("swap bob")
	if m.currentWindow() != bob || bob.hidden || len(m.panes) != 0 {
		t.Fatal("swap did not replace the focused window with the hidden one")
	}
	submitLocal(t, m, "/close")
	if m.findWindow("d:bob") != nil || !m.closedDMs["d:bob"] {
		t.Fatal("closing a private query should still remove it")
	}
}

func checkChatHeights(t *testing.T, m *Model, want ...int) {
	t.Helper()
	panes := m.visiblePanes()
	if heights := m.paneHeights(len(panes)); !slices.Equal(heights, want) {
		t.Fatalf("heights = %v, want %v", heights, want)
	}
	rows := strings.Split(ansi.Strip(m.View().Content), "\n")
	if len(rows) != m.height {
		t.Fatalf("frame is %d rows, want %d", len(rows), m.height)
	}
	row := 0
	for i, height := range want {
		row += height
		w := m.findWindow(panes[i])
		if w == m.currentWindow() && m.viewport.Height() != height {
			t.Fatalf("focused viewport height %d, want %d", m.viewport.Height(), height)
		}
		if !strings.Contains(rows[row], "["+w.target.label()+"]") {
			t.Fatalf("missing %s status at row %d: %q", w.target.label(), row, rows[row])
		}
		row++
	}
	if row != m.height-2 {
		t.Fatal("pane heights did not reserve activity and input rows")
	}
}

func TestChatPaneCommandsResizeBalanceAndRestore(t *testing.T) {
	m, _ := modelFixture()
	m.resizeTerminal(100, 24)
	submitLocal(t, m, "/split bob")
	checkChatHeights(t, m, 10, 10)
	submitLocal(t, m, "/window grow 3")
	checkChatHeights(t, m, 7, 13)
	submitLocal(t, m, "/win shrink")
	checkChatHeights(t, m, 8, 12)
	submitLocal(t, m, "/window size 3")
	checkChatHeights(t, m, 17, 3)
	for _, cmd := range []string{"grow -1", "shrink", "size 2", "size 18", "size", "size 0", "grow 999999999999999999999"} {
		submitLocal(t, m, "/window "+cmd)
		checkChatHeights(t, m, 17, 3)
	}
	m.resizeTerminal(100, 10)
	checkChatHeights(t, m, 3, 3)
	m.resizeTerminal(100, 9)
	submitLocal(t, m, "/window grow")
	checkChatHeights(t, m, 6)
	m.resizeTerminal(100, 24)
	checkChatHeights(t, m, 17, 3)
	submitLocal(t, m, "/window balance")
	checkChatHeights(t, m, 10, 10)
}

func TestChatMoveAndSwapRetainSlotAndWindowState(t *testing.T) {
	m, room := modelFixture()
	m.resizeTerminal(100, 35)
	m.splitCommand("bob")
	m.splitCommand("charlie")
	charlie := m.currentWindow()
	m.input.SetValue("charlie draft")
	room.draft = "room draft"
	m.windowCommand("size 6")
	checkChatHeights(t, m, 10, 14, 6)
	m.windowCommand("move -2")
	checkChatHeights(t, m, 6, 10, 14)
	if m.focusedPane != 0 || m.currentWindow() != charlie || m.input.Value() != "charlie draft" {
		t.Fatal("move changed window or draft")
	}
	m.windowCommand("swap 1")
	checkChatHeights(t, m, 6, 10, 14)
	if !slices.Equal(m.panes, []string{"c:room", "d:charlie", "d:bob"}) || m.currentWindow() != room || m.input.Value() != "room draft" || charlie.draft != "charlie draft" {
		t.Fatalf("swap lost focus, draft or order: %v", m.panes)
	}
	m.windowCommand("move up")
	checkChatHeights(t, m, 10, 14, 6)
	m.windowCommand("size 24")
	checkChatHeights(t, m, 3, 3, 24)
	m.windowCommand("hide bob")
	checkChatHeights(t, m, 3, 28)
	m.closeWindow(room.target.key())
	checkChatHeights(t, m, 32)
	if m.currentWindow() != charlie || len(m.paneWeights) != 0 {
		t.Fatal("closing the focused pane did not restore a single view")
	}
}

func TestChatWindowHelpAndCompletion(t *testing.T) {
	m, _ := modelFixture()
	for input, want := range map[string]string{
		"/window gro":      "/window grow ",
		"/window show #op": "/window show #ops ",
		"/win level ment":  "/win level mentions ",
	} {
		m.input.SetValue(input)
		m.input.CursorEnd()
		m.resetCompletion()
		m.complete(1)
		if got := m.input.Value(); got != want {
			t.Fatalf("completion for %q: %q", input, got)
		}
	}
	submitLocal(t, m, "/help window")
	text := ansi.Strip(m.View().Content)
	for _, command := range []string{"hide", "grow", "move", "swap", "level", "number"} {
		if !strings.Contains(text, fmt.Sprintf("/window %s", command)) {
			t.Fatalf("missing /window %s help", command)
		}
	}
}

func TestChatInvalidWindowOperationsDoNotCreateOrRevealViews(t *testing.T) {
	m, room := modelFixture()
	for _, input := range []string{"/window hide activity", "/window route public mentions", "/show unknown", "/split 999999999999999999999", "/window move down"} {
		submitLocal(t, m, input)
		if len(m.windows) != 2 || m.currentWindow() != room || len(m.panes) != 0 {
			t.Fatalf("%q changed window state", input)
		}
	}
	submitLocal(t, m, "/hide")
	submitLocal(t, m, "/hide")
	if m.currentWindow() != m.windows[0] || m.currentWindow().hidden || !room.hidden {
		t.Fatal("hiding the last visible window revealed a hidden channel")
	}
}
