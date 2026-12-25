package chat

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func fillPane(w *window, prefix string, count int) {
	w.lines = nil
	for i := 0; i < count; i++ {
		w.lines = append(w.lines, line{text: fmt.Sprintf("%s-%03d", prefix, i)})
	}
	w.initialized = true
	w.needsSync = false
}

func TestChatSplitPanesPreserveIndependentDraftsAndScroll(t *testing.T) {
	m, room := modelFixture()
	m.width, m.height = 100, 40
	fillPane(room, "room", 100)
	m.resize()
	m.input.SetValue("room draft")
	m.saveDraft()
	dm := m.openWindow(target{Name: "bob"}, nil)
	fillPane(dm, "private", 100)
	dm.draft = "private draft"
	m.splitCommand("bob")
	if len(m.panes) != 2 || m.focusedPane != 1 || m.currentWindow() != dm || m.input.Value() != "private draft" {
		t.Fatalf("split did not focus/restore the private window: panes=%v focus=%d input=%q", m.panes, m.focusedPane, m.input.Value())
	}
	m.viewport.PageUp()
	m.saveScroll()
	dmScroll := dm.scroll
	m.focusPane(-1)
	if m.currentWindow() != room || m.input.Value() != "room draft" {
		t.Fatal("pane focus did not restore channel draft")
	}
	m.viewport.PageUp()
	m.saveScroll()
	roomScroll := room.scroll
	m.input.SetValue("edited room draft")
	m.saveDraft()
	m.windowCommand("nextpane")
	if m.currentWindow() != dm || m.viewport.YOffset() != dmScroll || m.input.Value() != "private draft" {
		t.Fatal("channel scroll or draft leaked into the private pane")
	}
	m.windowCommand("prevpane")
	if m.currentWindow() != room || m.viewport.YOffset() != roomScroll || m.input.Value() != "edited room draft" {
		t.Fatal("private scroll or draft leaked into the channel pane")
	}
}

func TestChatWindowSelectionAndSplittingNeverDuplicatePanes(t *testing.T) {
	m, room := modelFixture()
	m.splitCommand("bob")
	m.selectWindow(0)
	want := []string{room.target.key(), "status"}
	if !reflect.DeepEqual(m.panes, want) || m.focusedPane != 1 {
		t.Fatalf("new window should replace focused pane: %v", m.panes)
	}
	m.selectTarget(room.target)
	if !reflect.DeepEqual(m.panes, want) || m.focusedPane != 0 {
		t.Fatalf("visible window should focus its existing pane: %v", m.panes)
	}
	m.splitCommand("status")
	if !reflect.DeepEqual(m.panes, want) || m.focusedPane != 1 {
		t.Fatalf("split duplicated visible window: %v", m.panes)
	}
	m.unsplit()
	if len(m.panes) != 0 || m.currentWindow().target.key() != "status" || len(m.windows) != 3 {
		t.Fatal("unsplit must keep focus and preserve all conversation windows")
	}
}

func TestChatClosingSplitWindowsRepairsFocusAndCollapses(t *testing.T) {
	m, room := modelFixture()
	m.splitCommand("bob")
	m.splitCommand("charlie")
	m.closeWindow("d:bob")
	if !reflect.DeepEqual(m.panes, []string{room.target.key(), "d:charlie"}) || m.currentWindow().target.Name != "charlie" || m.focusedPane != 1 {
		t.Fatalf("inactive close damaged split focus: panes=%v active=%s", m.panes, m.currentWindow().target.Name)
	}
	m.closeWindow("d:charlie")
	if len(m.panes) != 0 || m.currentWindow() != room {
		t.Fatal("closing focused pane must retain the other pane as a single view")
	}
	m.splitCommand("bob")
	m.closeWindow(room.target.key())
	if len(m.panes) != 0 || m.currentWindow().target.Name != "bob" {
		t.Fatal("channel removal must repair split panes")
	}
}

func TestChatSplitCommandsResolveWindowsAndRejectMissingChannels(t *testing.T) {
	m, room := modelFixture()
	m.splitCommand("#missing")
	if len(m.panes) != 0 || len(m.windows) != 2 {
		t.Fatal("splitting an unjoined channel created a conversation")
	}
	m.splitCommand("-1")
	if len(m.panes) != 0 {
		t.Fatal("invalid numbered window changed the pane layout")
	}
	m.splitCommand("")
	if !reflect.DeepEqual(m.panes, []string{room.target.key(), "status"}) || m.active != 0 {
		t.Fatalf("default split should choose next hidden window: %v", m.panes)
	}
	m.splitCommand("1")
	if m.currentWindow() != room || len(m.panes) != 2 {
		t.Fatal("numbered split should focus the existing pane")
	}
	m.splitCommand("")
	if len(m.panes) != 2 {
		t.Fatal("splitting without hidden windows duplicated a pane")
	}
}

func TestChatPassivePaneRenderingDoesNotReadOrMoveTheWindow(t *testing.T) {
	m, room := modelFixture()
	m.width, m.height = 100, 24
	fillPane(room, "room", 60)
	m.resize()
	m.splitCommand("bob")
	room.readKnown, room.unread, room.highlighted = true, 7, true
	room.follow, room.scroll = false, 3
	room.draft = "unsubmitted channel text"
	view := ansi.Strip(m.View().Content)
	if !strings.Contains(view, "room-003") || !strings.Contains(view, "[Act:1!]") {
		t.Fatalf("passive pane or its unread activity was not rendered: %s", view)
	}
	if room.unread != 7 || !room.highlighted || room.follow || room.scroll != 3 || room.draft != "unsubmitted channel text" {
		t.Fatal("rendering a passive pane changed its read, scroll, or draft state")
	}
}

func TestChatSplitFrameResizesAndRestoresCollapsedLayout(t *testing.T) {
	m, room := modelFixture()
	fillPane(room, "room", 30)
	m.splitCommand("bob")
	fillPane(m.currentWindow(), "private", 30)
	m.input.SetValue("draft")
	m.saveDraft()
	for _, size := range [][2]int{{100, 25}, {80, 24}, {40, 10}, {40, 9}, {26, 6}, {16, 5}, {1, 1}, {100, 25}} {
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		view := m.View()
		rows := strings.Split(ansi.Strip(view.Content), "\n")
		if len(rows) != size[1] {
			t.Fatalf("%v frame height %d", size, len(rows))
		}
		for i, row := range rows {
			if ansi.StringWidth(row) != size[0] {
				t.Fatalf("%v row %d width %d", size, i, ansi.StringWidth(row))
			}
		}
		if view.Cursor != nil && (view.Cursor.X >= size[0] || view.Cursor.Y != size[1]-1) {
			t.Fatalf("%v cursor moved out of the input row", size)
		}
		if len(m.panes) != 2 || m.currentWindow().target.Name != "bob" || m.input.Value() != "draft" {
			t.Fatal("resize destroyed configured panes, focus, or draft")
		}
		if size[0] >= 26 && size[1] >= 10 && (!strings.Contains(view.Content, "room-") || !strings.Contains(view.Content, "private-")) {
			t.Fatalf("%v did not restore both transcript panes", size)
		}
	}
}

func TestChatPaneKeyboardFocusUsesAltArrows(t *testing.T) {
	m, room := modelFixture()
	m.splitCommand("bob")
	m.handleKey(tea.KeyPressMsg{Code: tea.KeyUp, Mod: tea.ModAlt})
	if m.currentWindow() != room {
		t.Fatal("Alt+Up did not focus the previous pane")
	}
	m.handleKey(tea.KeyPressMsg{Code: tea.KeyDown, Mod: tea.ModAlt})
	if m.currentWindow().target.Name != "bob" {
		t.Fatal("Alt+Down did not focus the next pane")
	}
}

func TestChatPassivePaneKeepsTranscriptAnchorAcrossTerminalResizes(t *testing.T) {
	m, room := modelFixture()
	m.width, m.height = 100, 24
	for i := 1; i <= 40; i++ {
		room.lines = append(room.lines, line{event: modelEvent(uint64(i), fmt.Sprintf("message %d %s", i, strings.Repeat("wrapped text ", 10)))})
	}
	room.follow, room.scroll = false, 10
	m.resize()
	m.splitCommand("bob")
	want := captureAnchor(room, m.width)
	if !want.valid {
		t.Fatal("fixture must start at a scrolled transcript event")
	}
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 24})
	got := captureAnchor(room, m.width)
	if got.eventID != want.eventID || got.offset != want.offset || room.follow {
		t.Fatalf("passive pane moved on terminal resize: got %+v, want %+v", got, want)
	}
	m.updateTerminalSize(terminalSizeMsg{width: 80, height: 30})
	got = captureAnchor(room, m.width)
	if got.eventID != want.eventID || got.offset != want.offset || room.follow {
		t.Fatalf("passive pane moved on polled terminal resize: got %+v, want %+v", got, want)
	}
}
