package chat

import (
	"slices"
	"strings"
	"testing"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/charmbracelet/x/ansi"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func checkOutputIDs(t *testing.T, w *window, want ...uint64) {
	t.Helper()
	if got := windowIDs(w); !slices.Equal(got, want) {
		t.Fatalf("%s event IDs = %v, want %v", w.target.key(), got, want)
	}
}

func TestChatFeedsSeedAndReconcileWithoutReadingSources(t *testing.T) {
	m, room := readFixture()
	submitLocal(t, m, "/activity")
	activity := m.currentWindow()
	submitLocal(t, m, "/split mentions")
	mentions := m.currentWindow()
	checkOutputIDs(t, activity, 9, 10)
	checkOutputIDs(t, mentions, 10)
	m.receiveEvent(modelEvent(13, "live @alice"))
	m.receiveEvent(modelEvent(13, "duplicate"))
	own := modelEvent(11, "alice")
	own.ActorName = m.self
	m.applyHistory(historyMsg{key: "c:room", id: room.id, after: 10, page: &clientpb.ChatHistory{
		Events: []*clientpb.ChatEvent{own, modelEvent(12, "not alice@example.org"), modelEvent(13, "live @alice")},
	}})
	m.receiveEvent(&clientpb.ChatEvent{ID: 14, ActorName: "bob", TargetName: m.self, Body: "private"})
	checkOutputIDs(t, activity, 9, 10, 12, 13, 14)
	checkOutputIDs(t, mentions, 10, 13, 14)
	if m.markCurrentRead() != nil || room.lastReadID != 8 || room.unread != 4 || room.cursor != 13 {
		t.Fatal("a feed advanced or cleared the source's read state")
	}
	view := ansi.Strip(m.View().Content)
	for _, text := range []string{"[#ops] <bob> live @alice", "[query:bob] *bob* private", "[mentions] [read-only]"} {
		if !strings.Contains(view, text) {
			t.Fatalf("missing %q from feeds: %s", text, view)
		}
	}
	m.applyHistory(historyMsg{key: "c:room", id: room.id, before: 9, page: &clientpb.ChatHistory{Events: []*clientpb.ChatEvent{modelEvent(2, "old @alice")}}})
	checkOutputIDs(t, mentions, 10, 13, 14)
	submitLocal(t, m, "/clear")
	m.receiveEvent(modelEvent(13, "late duplicate @alice"))
	checkOutputIDs(t, mentions)
	checkOutputIDs(t, activity, 9, 10, 12, 13, 14)
	checkOutputIDs(t, room, 2, 9, 10, 11, 12, 13)
}

func TestChatFeedIsLocalAndDoesNotAliasPrivateQuery(t *testing.T) {
	m, _ := modelFixture()
	if cmd := submitLocal(t, m, "/mentions"); cmd != nil {
		t.Fatal("feed requested remote history")
	}
	feed := m.currentWindow()
	for _, input := range []string{"hello", "//literal", "/me waves"} {
		if cmd := submitLocal(t, m, input); cmd != nil || m.input.Value() != input {
			t.Fatal("a read-only view sent or consumed a draft")
		}
	}
	if m.loadHistory(feed, 0, 0) != nil || readStateMatches(feed.target, &clientpb.ChatReadState{}) {
		t.Fatal("local feed participated in remote history or read state")
	}
	submitLocal(t, m, "/query mentions")
	dm := m.currentWindow()
	if dm == feed || dm.target.key() != "d:mentions" {
		t.Fatal("private query resolved to a feed")
	}
	submitLocal(t, m, "/window mentions")
	submitLocal(t, m, "/close")
	if m.findWindow("mentions") != nil || m.findWindow("d:mentions") != dm {
		t.Fatal("closing a feed closed a private query")
	}
}

func TestChatWindowRoutingFiltersAndKeepsOriginalHistory(t *testing.T) {
	m, room := modelFixture()
	submitLocal(t, m, "/window level mentions,notices")
	submitLocal(t, m, "/window route actions,events 0")
	bob := m.openWindow(target{Name: "bob"}, nil)
	bob.initialized, bob.needsSync = true, false
	dm := func(id uint64, text string, kind clientpb.ChatMessageKind) *clientpb.ChatEvent {
		return &clientpb.ChatEvent{ID: id, ActorName: "bob", TargetName: "alice", Body: text, MessageKind: kind}
	}
	m.receiveEvent(dm(11, "plain", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE))
	m.receiveEvent(dm(12, "hey @alice", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_NOTICE))
	m.receiveEvent(dm(13, "waves", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_ACTION))
	m.receiveEvent(&clientpb.ChatEvent{ID: 14, Type: clientpb.ChatEventType_CHAT_EVENT_TYPE_TOPIC, ChannelID: "room", ActorName: "bob", Body: "new topic"})
	checkOutputIDs(t, bob, 11, 12, 13)
	checkOutputIDs(t, room, 12, 14)
	checkOutputIDs(t, m.windows[0], 13, 14)
	if room.cursor != 10 || room.oldest != 14 || room.unread != 0 || m.windows[0].oldest != 0 {
		t.Fatal("display-only copies polluted history, paging or read state")
	}
	submitLocal(t, m, "/window level +msgs,-mentions")
	submitLocal(t, m, "/window level -msgs,invalid")
	if room.levels != levelNotices|levelMsgs {
		t.Fatalf("invalid change partially overwrote levels: %s", room.levels)
	}
	m.receiveEvent(dm(15, "ordinary DM", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE))
	submitLocal(t, m, "/window level none")
	m.receiveEvent(dm(16, "not copied", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_NOTICE))
	checkOutputIDs(t, room, 12, 14, 15)
	checkOutputIDs(t, bob, 11, 12, 13, 15, 16)
	m.closeWindow("d:bob")
	checkOutputIDs(t, room, 14)
	checkOutputIDs(t, m.windows[0], 14)
}

func TestChatRoutedOutputPurgedWhenHiddenMembershipEnds(t *testing.T) {
	for name, remove := range map[string]func(*Model, *window){
		"kick": func(m *Model, _ *window) {
			m.receiveEvent(&clientpb.ChatEvent{ID: 20, ChannelID: "room", TargetName: "alice", Type: clientpb.ChatEventType_CHAT_EVENT_TYPE_KICK})
		},
		"snapshot": func(m *Model, _ *window) {
			m.applySnapshot(snapshotMsg{snapshot: &snapshot{Self: &clientpb.ChatPresence{OperatorName: "alice"}}})
		},
		"history denied": func(m *Model, room *window) {
			m.applyHistory(historyMsg{key: "c:room", id: room.id, err: status.Error(codes.PermissionDenied, "revoked")})
		},
		"part": func(m *Model, _ *window) {
			m.applyAction(actionMsg{key: "status", windowID: m.windows[0].id, result: &actionResult{CloseKey: "c:room"}})
		},
	} {
		t.Run(name, func(t *testing.T) {
			m, room := modelFixture()
			submitLocal(t, m, "/hide")
			submitLocal(t, m, "/window level all")
			submitLocal(t, m, "/split activity")
			feed := m.currentWindow()
			m.receiveEvent(modelEvent(11, "private channel text"))
			m.receiveEvent(&clientpb.ChatEvent{ID: 12, ActorName: "bob", TargetName: "alice", Body: "unrelated DM"})
			if !strings.Contains(m.View().Content, "private channel text") {
				t.Fatal("hidden message missing from output")
			}
			remove(m, room)
			m.receiveEvent(modelEvent(11, "private channel text"))
			if m.findWindow("c:room") != nil || strings.Contains(m.View().Content, "private channel text") {
				t.Fatal("revoked output retained in a rendered pane")
			}
			checkOutputIDs(t, feed, 12)
			checkOutputIDs(t, m.windows[0], 12)
		})
	}
}

func TestChatRoutingDoesNotChangeDurableReadDivider(t *testing.T) {
	m, room := readFixture()
	submitLocal(t, m, "/window level all")
	m.receiveEvent(&clientpb.ChatEvent{ID: 42, ActorName: "bob", TargetName: "alice", Body: "@alice"})
	if room.unread != 2 || room.oldest != 9 || room.readDividerID != 9 || room.lastHighlightID != 10 {
		t.Fatal("copy created an unread, highlight or divider in the destination")
	}
	if m.markCurrentRead() == nil || room.cursor != 10 {
		t.Fatal("copy changed the cursor or readiness of the destination")
	}
}

func TestChatBusyRouteCannotStrandConversationHistory(t *testing.T) {
	m, room := readFixture()
	room.levels = levelMsgs
	dm := m.openWindow(target{Name: "bob"}, nil)
	dm.initialized, dm.needsSync = true, false
	m.selectTarget(dm.target)
	events := make([]*clientpb.ChatEvent, maxWindowLines)
	for i := range events {
		events[i] = &clientpb.ChatEvent{ID: uint64(11 + i), ActorName: "bob", TargetName: "alice", Body: "DM"}
	}
	m.mergeEvents(dm, events, false, true)
	m.selectTarget(room.target)
	if len(room.lines) != maxWindowLines || room.oldest != 0 || room.clearedBefore != 11 || m.olderHistory() == nil {
		t.Fatal("routing evicted the last usable channel history bookmark")
	}
	m.applyHistory(historyMsg{key: "c:room", id: room.id, before: 11, page: &clientpb.ChatHistory{
		Events: []*clientpb.ChatEvent{modelEvent(9, "first"), modelEvent(10, "second")},
	}})
	if room.oldest != 9 || room.cursor != 10 || room.tailMissing || room.lines[0].source != "" {
		t.Fatal("evicting routed copies changed the channel history cursor or live tail")
	}
}

func TestChatFeedTracksInitialSyncAndScrolledBackLiveOutput(t *testing.T) {
	m, room := modelFixture()
	submitLocal(t, m, "/mentions")
	feed := m.currentWindow()
	room.initialized = false
	m.applyHistory(historyMsg{key: "c:room", id: room.id, page: &clientpb.ChatHistory{
		Events: []*clientpb.ChatEvent{modelEvent(10, "hi @alice")},
	}})
	checkOutputIDs(t, feed, 10)
	room.tailMissing = true
	m.receiveEvent(modelEvent(11, "hello alice"))
	m.receiveEvent(modelEvent(11, "duplicate alice"))
	checkOutputIDs(t, feed, 10, 11)
	checkOutputIDs(t, room, 10)
}
