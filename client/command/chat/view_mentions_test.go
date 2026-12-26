package chat

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/charmbracelet/x/ansi"
)

func testMentionPalette() mentionPalette {
	return mentionPalette{self: "alice", names: map[string]bool{
		"alice": true, "bob": true, "Bob": true, "build.bot": true, "operator-2": true, "測試": true,
	}}
}

// The surrounding frame restores its base style after each token, so only the
// opening attributes and text are shared with standalone token rendering.
func mentionStylePrefix(name string, self bool) string {
	style := ircMention
	if self {
		style = ircMentionSelf
	}
	token := "@" + name
	rendered := style.Render(token)
	return rendered[:strings.Index(rendered, token)+len(token)]
}

func requireMentionStyle(t *testing.T, rendered, name string, self bool) {
	t.Helper()
	prefix := mentionStylePrefix(name, self)
	if prefix == "@"+name || !strings.Contains(rendered, prefix) {
		t.Fatalf("missing styled mention @%s in %q", name, rendered)
	}
}

func TestChatMentionBodyUsesCanonicalIdentityChips(t *testing.T) {
	body := "@alice, ask (@bob); [@Bob] and '@build.bot.' for @operator-2!\n@測試?"
	want := ircMentionSelf.Render("@alice") + ", ask (" + ircMention.Render("@bob") + "); [" +
		ircMention.Render("@Bob") + "] and '" + ircMention.Render("@build.bot") + ".' for " +
		ircMention.Render("@operator-2") + "!\n" + ircMention.Render("@測試") + "?"
	got := renderMentionBody(body, testMentionPalette())
	if got != want {
		t.Fatalf("mention styles crossed token boundaries:\n got %q\nwant %q", got, want)
	}
	if ansi.Strip(got) != body {
		t.Fatalf("mention styling changed visible text: %q", ansi.Strip(got))
	}
	if ircMention.Render("@alice") == ircMentionSelf.Render("@alice") {
		t.Fatal("self mentions must be visually distinct from other identities")
	}
}

func TestChatMentionBodyKeepsNonMentionsPlain(t *testing.T) {
	for _, body := range []string{
		"alice bob", "@unknown", "@ALICE", "@alice2", "@alice_bot", "@alice-other", "@alice.example",
		"alice@example.com", "email@alice", "\\@alice", "@@alice", "@alice@bob", "https://host/@alice",
		"https://@alice", "file/@alice", "@alice/endpoint", "https://alice@bob.example", "@build", "@測試者",
	} {
		t.Run(body, func(t *testing.T) {
			if got := renderMentionBody(body, testMentionPalette()); got != body {
				t.Fatalf("non-mention was highlighted: %q", got)
			}
		})
	}
}

func TestChatMentionBodyResolvesExactNamesBeforePunctuation(t *testing.T) {
	palette := testMentionPalette()
	palette.names["alice."] = true
	want := ircMention.Render("@alice.") + " " + ircMentionSelf.Render("@alice") + "!"
	if got := renderMentionBody("@alice. @alice!", palette); got != want {
		t.Fatalf("exact identity lost to punctuation trimming: got %q, want %q", got, want)
	}
}

func TestChatMentionBodySanitizesBeforeStyling(t *testing.T) {
	body := "\x1b[2J@alice\x1b]52;c;clipboard-secret\a\r\u202E,\n\t@bob\xff"
	got := renderMentionBody(body, testMentionPalette())
	want := ircMentionSelf.Render("@alice") + ",\n    " + ircMention.Render("@bob") + "\uFFFD"
	if got != want {
		t.Fatalf("mention styling did not preserve safe text: got %q, want %q", got, want)
	}
	if plain := renderMentionBody(body, mentionPalette{}); plain != safeText(body, true) {
		t.Fatalf("empty palette bypassed terminal sanitization: %q", plain)
	}
}

func TestChatMentionEventKindsRetainIRCPrefixes(t *testing.T) {
	for _, tt := range []struct {
		name   string
		kind   clientpb.ChatMessageKind
		direct bool
		prefix string
	}{
		{name: "channel", prefix: "<bob> "},
		{name: "direct", direct: true, prefix: "*bob* "},
		{name: "channel action", kind: clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_ACTION, prefix: "* bob "},
		{name: "direct action", direct: true, kind: clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_ACTION, prefix: "* bob "},
		{name: "channel notice", kind: clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_NOTICE, prefix: "-bob- "},
		{name: "direct notice", direct: true, kind: clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_NOTICE, prefix: "-bob- "},
	} {
		t.Run(tt.name, func(t *testing.T) {
			event := modelEvent(1, "hello @alice and @bob.")
			event.MessageKind = tt.kind
			if tt.direct {
				event.ChannelID, event.TargetName = "", "alice"
			}
			got := renderEventWithMentions(event, testMentionPalette())
			if ansi.Strip(got) != tt.prefix+event.Body {
				t.Fatalf("IRC message prefix changed: %q", ansi.Strip(got))
			}
			requireMentionStyle(t, got, "alice", true)
			requireMentionStyle(t, got, "bob", false)
		})
	}
}

func TestChatMentionPaletteKnowsConversationIdentities(t *testing.T) {
	m, w := modelFixture()
	m.operators = []*clientpb.Operator{nil, {Name: "roster"}, {Name: "bad name"}}
	w.channel.Members = append(w.channel.Members, nil, &clientpb.ChatMember{OperatorName: "member"})
	w.lines = []line{{event: &clientpb.ChatEvent{ActorName: "author", TargetName: "recipient"}}}
	palette := m.mentionPalette(w)
	for _, name := range []string{"alice", "bob", "roster", "member", "author", "recipient"} {
		t.Run(name, func(t *testing.T) {
			requireMentionStyle(t, renderMentionBody("@"+name, palette), name, name == m.self)
		})
	}
	if palette.names["bad name"] || palette.names[""] {
		t.Fatal("invalid or empty identities entered the mention palette")
	}
	dm := m.openWindow(target{Name: "offline-peer"}, nil)
	requireMentionStyle(t, m.renderTranscript(&window{target: dm.target, lines: []line{
		{event: modelEvent(2, "@offline-peer")},
	}}, 100), "offline-peer", false)
}

func TestChatMentionViewStylesActiveAndPassivePanes(t *testing.T) {
	m := classicViewModel()
	room := m.currentWindow()
	room.lines = []line{{event: modelEvent(1, "channel @alice and @bob")}}
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m.splitCommand("charlie")
	dm := m.currentWindow()
	event := modelEvent(2, "private @alice and @charlie")
	event.ChannelID, event.ActorName, event.TargetName = "", "charlie", "alice"
	dm.lines = []line{{event: event}}
	m.refreshViewport()
	rows := strings.Split(m.View().Content, "\n")
	channelPane, directPane := strings.Join(rows[:10], "\n"), strings.Join(rows[11:21], "\n")
	requireMentionStyle(t, channelPane, "alice", true)
	requireMentionStyle(t, channelPane, "bob", false)
	requireMentionStyle(t, directPane, "alice", true)
	requireMentionStyle(t, directPane, "charlie", false)
	m.focusPane(-1)
	rows = strings.Split(m.View().Content, "\n")
	requireMentionStyle(t, strings.Join(rows[:10], "\n"), "bob", false)
	requireMentionStyle(t, strings.Join(rows[11:21], "\n"), "charlie", false)
}

func TestChatMentionSearchStylesOnlyMessageBodies(t *testing.T) {
	m, w := modelFixture()
	w.channel.Name = "#ops @alice"
	w.lines = []line{{text: "local @alice"}}
	event := modelEvent(3, "found @alice and @archived")
	event.ActorName = "archived"
	result := modelSearchResult(event)
	result.Label = "@alice"
	m.applySearchResult(w, result, m.stateVersion)
	// Keep an older page visible after a later page replaces the search cache.
	m.applySearchResult(w, modelSearchResult(modelEvent(4, "next page")), m.stateVersion)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 24})
	rendered := m.View().Content
	requireMentionStyle(t, rendered, "archived", false)
	if count := strings.Count(rendered, mentionStylePrefix("alice", true)); count != 1 {
		t.Fatalf("search metadata or local text was highlighted, or body styling was lost: %d", count)
	}
	if len(windowIDs(w)) != 0 || w.cursor != 10 || !w.searchViewing {
		t.Fatal("styled search rows changed event history, cursor, or lastlog state")
	}
	if got, want := ansi.Strip(m.renderTranscript(w, 140)), ansi.Strip(renderTranscript(w, 140)); got != want {
		t.Fatalf("search styling changed rendered text:\n got %q\nwant %q", got, want)
	}
}

func TestChatMentionWrappingPreservesPlainTranscript(t *testing.T) {
	w := &window{readDividerSet: true, readDividerID: 1, lines: []line{
		{event: modelEvent(1, strings.Repeat("確認 😀 @測試, @alice! ", 4)+"after")},
	}}
	for _, width := range []int{12, 19, 35, 80} {
		t.Run(fmt.Sprint(width), func(t *testing.T) {
			got := renderTranscriptWithMentions(w, width, testMentionPalette())
			want := renderTranscript(w, width)
			if ansi.Strip(got) != ansi.Strip(want) {
				t.Fatalf("mention styling changed wrapping or visible text:\n got %q\nwant %q", ansi.Strip(got), ansi.Strip(want))
			}
			for _, row := range strings.Split(got, "\n") {
				if ansi.StringWidth(row) > width {
					t.Fatalf("highlighted row exceeds width %d: %q", width, row)
				}
			}
		})
	}
}
