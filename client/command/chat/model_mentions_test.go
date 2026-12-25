package chat

import (
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/charmbracelet/x/ansi"
)

func TestChatMentionCompletionUsesExactIdentityAndPrioritizesMembers(t *testing.T) {
	m, room := modelFixture()
	room.channel.Members = []*clientpb.ChatMember{{OperatorName: "Moloch"}, {OperatorName: "moss"}, nil}
	m.operators = []*clientpb.Operator{{Name: "moana"}, {Name: "Moloch"}, {Name: "moloch"}, {Name: "moss"}, nil}
	m.input.SetValue("@MO")
	m.input.CursorEnd()
	m.complete(1)
	want := []string{"@Moloch ", "@moss ", "@moana ", "@moloch "}
	if !reflect.DeepEqual(m.completionChoices, want) {
		t.Fatalf("wrong candidate identity, order, or duplication: %q", m.completionChoices)
	}
	for _, name := range want {
		if m.input.Value() != name || strings.Contains(m.input.Value(), ":") {
			t.Fatalf("mention must retain @ and canonical case, got %q want %q", m.input.Value(), name)
		}
		m.complete(1)
	}
	m.complete(-1)
	if m.input.Value() != want[len(want)-1] {
		t.Fatal("Shift+Tab did not cycle backwards")
	}
}

func TestChatMentionCompletionPreservesSurroundingText(t *testing.T) {
	for _, test := range []struct {
		input  string
		cursor int
		want   string
	}{
		{"hello @BO", 9, "hello @bob "},
		{"@al and @BO", 11, "@al and @bob "},
		{"hello @BO  thanks", 9, "hello @bob  thanks"},
		{"hello @BO, thanks", 9, "hello @bob, thanks"},
		{"@boz thanks", 3, "@bob thanks"},
		{"確認 @BO", 6, "確認 @bob "},
	} {
		t.Run(test.input, func(t *testing.T) {
			m, _ := modelFixture()
			m.input.SetValue(test.input)
			m.input.SetCursor(test.cursor)
			m.complete(1)
			if m.input.Value() != test.want {
				t.Fatalf("completion %q, want %q", m.input.Value(), test.want)
			}
		})
	}
}

func TestChatMentionCompletionRejectsNonmentionsAndUnsafeNames(t *testing.T) {
	for _, input := range []string{"email@bo", `\@bo`, "@@bo", "https://example/@bo", "word@bo", "@not-found"} {
		t.Run(input, func(t *testing.T) {
			m, _ := modelFixture()
			m.input.SetValue(input)
			m.input.CursorEnd()
			m.complete(1)
			if m.input.Value() != input || len(m.completionChoices) != 0 || m.mentionHint() != "" {
				t.Fatalf("nonmention was completed: %q", m.input.Value())
			}
		})
	}
	m, room := modelFixture()
	room.channel.Members = nil
	m.operators = []*clientpb.Operator{{Name: "bo\x1b[2J"}, {Name: "bo name"}, {Name: "bo@example"}, {Name: "bob"}}
	if got := m.mentionCandidates("@bo"); !reflect.DeepEqual(got, []string{"@bob "}) {
		t.Fatalf("invalid identities became executable input candidates: %q", got)
	}
}

func TestChatMentionHintOccupiesActivityRowWithoutMovingInput(t *testing.T) {
	m, _ := modelFixture()
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	m.input.SetValue("hello @bo")
	m.input.CursorEnd()
	view := m.View()
	rows := strings.Split(ansi.Strip(view.Content), "\n")
	if len(rows) != 24 || !strings.Contains(rows[22], "[@] @bob [Tab/Shift+Tab]") || !strings.Contains(rows[23], "hello @bo") {
		t.Fatalf("mention suggestion changed classic bottom layout: %s", ansi.Strip(view.Content))
	}
	if view.Cursor == nil || view.Cursor.Y != 23 {
		t.Fatal("mention suggestion moved the input cursor")
	}
	m.complete(1)
	if !strings.Contains(m.mentionHint(), ">@bob<") {
		t.Fatal("selected candidate is not indicated")
	}
	m.handleKey(tea.KeyPressMsg{Code: 'x', Text: "x"})
	if m.mentionHint() != "" {
		t.Fatal("stale suggestions remained after leaving the mention token")
	}
}

func TestChatMentionCompletionAndPasteNeverExecuteCommands(t *testing.T) {
	m, _ := modelFixture()
	m.input.SetValue("@bo")
	m.input.CursorEnd()
	m.complete(1)
	m.Update(tea.PasteMsg{Content: "\n/quit\r/ban alice\x1b"})
	if m.sending || strings.ContainsAny(m.input.Value(), "\r\n\x1b") || !strings.Contains(m.input.Value(), "/ban alice") {
		t.Fatalf("paste submitted or retained terminal controls: %q", m.input.Value())
	}
	if len(m.completionChoices) != 0 {
		t.Fatal("paste did not clear the completion cycle")
	}
	// Enter submits the original partial mention rather than accepting a hint.
	m.input.SetValue("hello @bo")
	m.input.CursorEnd()
	m.handleKey(tea.KeyPressMsg{Code: tea.KeyEnter})
	if len(m.inputHistory) != 1 || m.inputHistory[0] != "hello @bo" {
		t.Fatalf("Enter unexpectedly accepted a suggestion: %q", m.inputHistory)
	}
}

func TestChatExplicitMentionMatchesOnlyTheCompleteCanonicalIdentity(t *testing.T) {
	for _, test := range []struct {
		text string
		name string
		want bool
	}{
		{"@bob ready?", "bob", true},
		{"hello @bob!", "bob", true},
		{"hello (@bob), thanks", "bob", true},
		{"hello @bob.", "bob", true},
		{"hello @bob and @Alice", "Alice", true},
		{"hello @operator-one_two", "operator-one_two", true},
		{"hello @operator.one", "operator.one", true},
		{"hello @Bob", "bob", false},
		{"hello @bobby", "bob", false},
		{"hello @bob-two", "bob", false},
		{"hello @bob.one", "bob", false},
		{"email@bob", "bob", false},
		{"@bob@example.test", "bob", false},
		{`hello \@bob`, "bob", false},
		{"@@bob", "bob", false},
		{"https://host/@bob", "bob", false},
		{"@bob/endpoint", "bob", false},
		{`@bob\path`, "bob", false},
		{"bob", "bob", false},
		{"@", "", false},
	} {
		t.Run(test.text+"/"+test.name, func(t *testing.T) {
			if got := explicitMention(test.text, test.name); got != test.want {
				t.Fatalf("explicitMention(%q,%q)=%v, want %v", test.text, test.name, got, test.want)
			}
		})
	}
}

func TestChatMentionActivityMatchesDisplayedText(t *testing.T) {
	for _, body := range []string{"@al\u200bice", "\x1b[31m@alice\x1b[0m", "\u202E@alice"} {
		if !mentions(body, "alice") {
			t.Fatalf("displayed @alice did not highlight activity: %q", body)
		}
	}
	for _, body := range []string{"\\@al\u200bice", "email@al\u200bice", "@al\u200bice/endpoint"} {
		if mentions(body, "alice") {
			t.Fatalf("displayed non-mention highlighted activity: %q", body)
		}
	}
}

func TestChatMentionActivityResolvesExactIdentitiesBeforePunctuation(t *testing.T) {
	m, w := modelFixture()
	m.operators = []*clientpb.Operator{{Name: "alice."}}
	if m.mentions(w, "@alice.") {
		t.Fatal("another operator's exact name triggered self activity")
	}
	if !m.mentions(w, "@alice!") {
		t.Fatal("exact self mention did not trigger activity")
	}
	m.operators = nil
	if !m.mentions(w, "@alice.") {
		t.Fatal("sentence punctuation suppressed the self mention")
	}
}
