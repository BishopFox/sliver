package chat

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/charmbracelet/x/ansi"
)

func classicViewModel() *Model {
	m := NewModel(context.Background(), nil, nil, "ops.example:31337", "", time.Second)
	m.self, m.online, m.now = "alice", true, time.Date(2026, 12, 24, 21, 37, 0, 0, time.UTC)
	channel := &clientpb.ChatChannel{ID: "channel", Name: "#operations", Moderated: true, TopicRestricted: true, Members: []*clientpb.ChatMember{
		{OperatorName: "alice", Role: clientpb.ChatRole_CHAT_ROLE_OWNER}, {OperatorName: "bob", Role: clientpb.ChatRole_CHAT_ROLE_VOICE},
	}}
	w := &window{id: 2, target: target{ChannelID: channel.ID, Name: channel.Name}, channel: channel, initialized: true, follow: true}
	w.lines = []line{
		{event: &clientpb.ChatEvent{ID: 1, CreatedAt: m.now.UnixMilli(), ActorName: "bob", ChannelID: channel.ID, Body: "Ready when you are."}},
		{event: &clientpb.ChatEvent{ID: 2, CreatedAt: m.now.UnixMilli(), ActorName: "alice", ChannelID: channel.ID, Body: "Deployment complete", MessageKind: clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_ACTION}},
		{text: "Topic: operator coordination", at: m.now},
	}
	m.windows = append(m.windows, w, &window{id: 3, target: target{Name: "charlie"}, unread: 2, highlighted: true})
	m.active = 1
	return m
}

func TestClassicChatFrameFitsTerminal(t *testing.T) {
	for _, size := range [][2]int{{120, 36}, {80, 24}, {40, 12}, {26, 6}, {16, 5}, {1, 1}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m := classicViewModel()
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			view := m.View()
			if !view.AltScreen {
				t.Fatal("chat must own an alternate screen")
			}
			if !view.ReportFocus {
				t.Fatal("chat must track terminal focus for read acknowledgements")
			}
			rows := strings.Split(ansi.Strip(view.Content), "\n")
			if len(rows) != size[1] {
				t.Fatalf("frame height %d, want %d", len(rows), size[1])
			}
			for i, row := range rows {
				if ansi.StringWidth(row) != size[0] {
					t.Fatalf("row %d width %d, want %d: %q", i, ansi.StringWidth(row), size[0], row)
				}
			}
			if view.Cursor != nil && (view.Cursor.X >= size[0] || view.Cursor.Y >= size[1]) {
				t.Fatal("cursor outside viewport")
			}
		})
	}
}

func TestClassicChatSplitLayoutKeepsStatusUnderEachTranscript(t *testing.T) {
	m := classicViewModel()
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m.splitCommand("charlie")
	dm := m.currentWindow()
	dm.lines = []line{{text: "private pane transcript", at: m.now}}
	m.refreshViewport()
	rows := strings.Split(ansi.Strip(m.View().Content), "\n")
	if !strings.Contains(strings.Join(rows[:10], "\n"), "<bob> Ready when you are.") || !strings.Contains(rows[10], "[#operations(+mt)]") {
		t.Fatal("channel pane lost its transcript or lower status bar")
	}
	if !strings.Contains(strings.Join(rows[11:21], "\n"), "private pane transcript") || !strings.Contains(rows[21], "[*2:2]") || !strings.Contains(rows[21], "[charlie]") {
		t.Fatal("focused private pane lost its transcript or lower status bar")
	}
	if !strings.Contains(rows[22], "[Win:2]") || !strings.HasPrefix(rows[23], "[alice(charlie)] ") {
		t.Fatal("split layout must retain one shared activity bar and focused input")
	}
}

func TestChatUnreadDividerPrecedesOnlyTheFirstUnreadMessage(t *testing.T) {
	w := &window{readDividerSet: true, readDividerID: 2, lines: []line{
		{event: modelEvent(1, "already read")},
		{event: modelEvent(2, "first unread")},
		{event: modelEvent(3, "second unread")},
	}}
	rows := strings.Split(ansi.Strip(renderTranscript(w, 80)), "\n")
	if len(rows) != 4 || !strings.Contains(rows[0], "already read") || strings.TrimSpace(rows[1]) != "--- unread messages ---" || !strings.Contains(rows[2], "first unread") {
		t.Fatalf("wrong unread boundary placement: %q", rows)
	}
	if got := transcriptLineRows(w, w.lines[1], 80); got != 2 {
		t.Fatalf("scroll anchor did not account for unread divider: %d", got)
	}
	w.readDividerSet = false
	if strings.Contains(renderTranscript(w, 80), "unread messages") {
		t.Fatal("divider remained after its boundary was cleared")
	}
}

func TestClassicChatLayoutUsesTranscriptAndBottomStatus(t *testing.T) {
	m := classicViewModel()
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	text := ansi.Strip(m.View().Content)
	rows := strings.Split(text, "\n")
	for _, want := range []string{"<bob> Ready when you are.", "* alice Deployment complete", "*** Topic: operator coordination"} {
		if !strings.Contains(strings.Join(rows[:21], "\n"), want) {
			t.Fatalf("missing transcript item %q", want)
		}
	}
	if !strings.Contains(rows[21], "[~alice]") || !strings.Contains(rows[21], "[#operations(+mt)]") {
		t.Fatalf("missing IRC status: %s", rows[21])
	}
	if !strings.Contains(rows[22], "[Win:1]") || !strings.Contains(rows[22], "[Act:2!]") {
		t.Fatalf("missing window activity: %s", rows[22])
	}
	if !strings.HasPrefix(rows[23], "[alice(#operations)] ") {
		t.Fatalf("missing IRC input prompt: %s", rows[23])
	}
	for _, unwanted := range []string{"╭", "╰", "│"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("unexpected panel decoration %q", unwanted)
		}
	}
}

func TestChatRenderingNeutralizesTerminalControls(t *testing.T) {
	raw := "hello\x1b[2J\x1b]52;c;clipboard-secret\a\r\u202Eworld\nnext\tline"
	clean := safeText(raw, true)
	if clean != "helloworld\nnext    line" {
		t.Fatalf("unsafe rendered text %q", clean)
	}
	if strings.Contains(safeText(raw, false), "\n") {
		t.Fatal("header allowed remote newlines")
	}
	m := classicViewModel()
	w := m.currentWindow()
	w.lines = append(w.lines, line{event: &clientpb.ChatEvent{ActorName: raw, Body: raw, ChannelID: "channel", CreatedAt: m.now.UnixMilli()}})
	text := renderTranscript(w, 80)
	if strings.Contains(text, "clipboard-secret") || strings.Contains(text, "\x1b[2J") || strings.ContainsRune(text, '\u202E') {
		t.Fatalf("remote terminal control survived: %q", text)
	}
	for _, row := range strings.Split(text, "\n") {
		if ansi.StringWidth(row) > 80 {
			t.Fatalf("wrapped row exceeds viewport: %q", row)
		}
	}
}

func TestChatTranscriptWrapsUnicodeWithoutDroppingText(t *testing.T) {
	body := strings.Repeat("確認 😀 ", 12)
	w := &window{lines: []line{{event: &clientpb.ChatEvent{ActorName: "bob", ChannelID: "channel", Body: body, CreatedAt: time.Now().UnixMilli()}}}}
	rendered := ansi.Strip(renderTranscript(w, 35))
	if strings.Count(rendered, "確認") != 12 || strings.Count(rendered, "😀") != 12 {
		t.Fatalf("unicode text lost: %s", rendered)
	}
	for _, row := range strings.Split(rendered, "\n") {
		if ansi.StringWidth(row) > 35 {
			t.Fatalf("wide glyph exceeded viewport: %q", row)
		}
	}
}

func TestChatTranscriptPreservesFullOperatorIdentity(t *testing.T) {
	name := "operator-with-a-long-certificate-name-distinct-suffix"
	event := &clientpb.ChatEvent{ActorName: name, ChannelID: "channel", Body: "hello"}
	if got := ansi.Strip(renderEvent(event)); !strings.HasPrefix(got, "<"+name+"> ") {
		t.Fatalf("transcript abbreviated the authenticated operator name: %q", got)
	}
}
