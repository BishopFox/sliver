package chat

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func modelFixture() (*Model, *window) {
	m := NewModel(context.Background(), nil, nil, "test-server", "", time.Second)
	m.self = "alice"
	m.initialized = true
	m.online = true
	channel := &clientpb.ChatChannel{ID: "room", Name: "#ops", LastEventID: 10, Members: []*clientpb.ChatMember{{OperatorName: "alice", Role: clientpb.ChatRole_CHAT_ROLE_OWNER}, {OperatorName: "bob"}}}
	m.channels = []*clientpb.ChatChannel{channel}
	w := m.openWindow(target{ChannelID: channel.ID, Name: channel.Name}, channel)
	w.initialized = true
	w.cursor = 10
	w.serverLast = 10
	w.needsSync = false
	m.selectWindow(1)
	return m, w
}

func modelEvent(id uint64, body string) *clientpb.ChatEvent {
	return &clientpb.ChatEvent{ID: id, ChannelID: "room", ActorName: "bob", Body: body, CreatedAt: int64(id) * 1000, Type: clientpb.ChatEventType_CHAT_EVENT_TYPE_MESSAGE}
}

func windowIDs(w *window) []uint64 {
	var result []uint64
	for _, entry := range w.lines {
		if entry.event != nil {
			result = append(result, entry.event.ID)
		}
	}
	return result
}

func TestChatModelLiveEventsDoNotSkipDroppedHistory(t *testing.T) {
	m, w := modelFixture()
	m.receiveEvent(modelEvent(12, "live later event"))
	if w.cursor != 10 {
		t.Fatalf("live event advanced confirmed cursor to %d", w.cursor)
	}
	m.applyHistory(historyMsg{key: w.target.key(), id: w.id, after: 10, page: &clientpb.ChatHistory{Events: []*clientpb.ChatEvent{modelEvent(11, "missed event"), modelEvent(12, "live later event")}}})
	if w.cursor != 12 || !reflect.DeepEqual(windowIDs(w), []uint64{11, 12}) {
		t.Fatalf("history gap/overlap: cursor=%d IDs=%v", w.cursor, windowIDs(w))
	}
	m.receiveEvent(modelEvent(11, "late duplicate"))
	if !reflect.DeepEqual(windowIDs(w), []uint64{11, 12}) {
		t.Fatal("late live delivery duplicated confirmed history")
	}
}

func TestChatModelForwardAndBackwardHistoryCursors(t *testing.T) {
	m, w := modelFixture()
	m.applyHistory(historyMsg{key: w.target.key(), id: w.id, after: 10, page: &clientpb.ChatHistory{Events: []*clientpb.ChatEvent{modelEvent(11, "first page")}, HasMore: true}})
	if w.cursor != 11 || !w.loading {
		t.Fatal("forward continuation was not requested")
	}
	m.applyHistory(historyMsg{key: w.target.key(), id: w.id, after: 11, page: &clientpb.ChatHistory{Events: []*clientpb.ChatEvent{modelEvent(12, "second page")}}})
	m.applyHistory(historyMsg{key: w.target.key(), id: w.id, before: 11, page: &clientpb.ChatHistory{Events: []*clientpb.ChatEvent{modelEvent(1, "old"), modelEvent(2, "older")}, HasMore: false}})
	if w.cursor != 12 || w.oldest != 1 || w.hasOlder {
		t.Fatalf("backward page regressed cursor: %+v", w)
	}
	if !reflect.DeepEqual(windowIDs(w), []uint64{1, 2, 11, 12}) {
		t.Fatalf("bad merged ordering: %v", windowIDs(w))
	}
}

func TestChatModelRejectsNonAdvancingHistory(t *testing.T) {
	for _, page := range []*clientpb.ChatHistory{
		{HasMore: true},
		{Events: []*clientpb.ChatEvent{modelEvent(10, "same cursor")}},
		{Events: []*clientpb.ChatEvent{modelEvent(12, "out of order"), modelEvent(11, "out of order")}},
	} {
		m, w := modelFixture()
		m.applyHistory(historyMsg{key: w.target.key(), id: w.id, after: 10, page: page})
		if w.cursor != 10 || w.loading || m.lastError == "" {
			t.Fatalf("malformed history not stopped: %+v", w)
		}
	}
}

func TestChatModelRemovalRejectsReorderedMembershipAndStaleRequests(t *testing.T) {
	m, w := modelFixture()
	id, key := w.id, w.target.key()
	m.receiveEvent(&clientpb.ChatEvent{ID: 20, ChannelID: "room", TargetName: "alice", Type: clientpb.ChatEventType_CHAT_EVENT_TYPE_BAN})
	m.receiveEvent(&clientpb.ChatEvent{ID: 15, ChannelID: "room", TargetName: "alice", Type: clientpb.ChatEventType_CHAT_EVENT_TYPE_JOIN})
	m.receiveEvent(modelEvent(19, "queued before ban"))
	m.applyHistory(historyMsg{key: key, id: id, after: 10, page: &clientpb.ChatHistory{Events: []*clientpb.ChatEvent{modelEvent(18, "stale history")}}})
	m.actionID = 1
	m.sending = true
	m.applyAction(actionMsg{id: 1, key: key, windowID: id, version: 0, result: &actionResult{Channel: w.channel, Open: &w.target, Refresh: true}})
	if m.findWindow(key) != nil {
		t.Fatal("old join, history, or mutation resurrected revoked membership")
	}
	channel := &clientpb.ChatChannel{ID: "room", Name: "#ops", LastEventID: 30, Members: []*clientpb.ChatMember{{OperatorName: "alice"}}}
	m.applySnapshot(snapshotMsg{version: m.stateVersion, snapshot: &snapshot{Self: &clientpb.ChatPresence{OperatorName: "alice"}, Channels: []*clientpb.ChatChannel{channel}}})
	if m.findWindow(key) == nil {
		t.Fatal("fresh authoritative rejoin was not restored")
	}
	m.receiveEvent(&clientpb.ChatEvent{ID: 25, ChannelID: "room", TargetName: "alice", Type: clientpb.ChatEventType_CHAT_EVENT_TYPE_PART})
	if m.findWindow(key) == nil {
		t.Fatal("old part overrode newer snapshot membership")
	}
}

func TestChatModelSnapshotRestoresMembershipAndPurgesMissedRemoval(t *testing.T) {
	m, w := modelFixture()
	m.applySnapshot(snapshotMsg{snapshot: &snapshot{Self: &clientpb.ChatPresence{OperatorName: "alice"}, Channels: []*clientpb.ChatChannel{{ID: "room", Name: "#ops", LastEventID: 20}}, DMs: []*clientpb.ChatDM{{OperatorName: "bob", LastEventID: 30}}}})
	if m.findWindow(w.target.key()) != nil {
		t.Fatal("missed removal retained private window")
	}
	if m.findWindow("d:bob") == nil {
		t.Fatal("offline direct conversation not restored")
	}
	oldVersion := m.stateVersion
	m.stateVersion++
	m.applySnapshot(snapshotMsg{version: oldVersion, snapshot: &snapshot{Self: &clientpb.ChatPresence{OperatorName: "alice"}, Channels: []*clientpb.ChatChannel{w.channel}}})
	if m.findWindow(w.target.key()) != nil {
		t.Fatal("stale snapshot revived a removed channel")
	}
}

func TestChatModelInitialTargetSelectsJoinedWindow(t *testing.T) {
	for _, initial := range []string{"", "#ops"} {
		m := NewModel(context.Background(), nil, nil, "test-server", initial, time.Second)
		channel := &clientpb.ChatChannel{ID: "room", Name: "#ops", LastEventID: 10, Members: []*clientpb.ChatMember{{OperatorName: "alice"}}}
		m.applySnapshot(snapshotMsg{snapshot: &snapshot{Self: &clientpb.ChatPresence{OperatorName: "alice"}, Channels: []*clientpb.ChatChannel{channel}}})
		if initial == "" {
			if m.sending || m.active != 0 {
				t.Fatal("plain launch submitted a join or selected a channel")
			}
			continue
		}
		if !m.sending || m.initialTarget != "" {
			t.Fatal("initial target did not schedule its join once")
		}
		target := target{ChannelID: channel.ID, Name: channel.Name}
		m.applyAction(actionMsg{id: m.actionID, key: "status", windowID: m.windows[0].id, version: m.stateVersion, input: "/join #ops", result: &actionResult{Channel: channel, Open: &target}})
		if m.active != 1 || m.currentWindow().target.key() != target.key() {
			t.Fatal("initial join did not select its channel window")
		}
	}
}

func TestChatModelFailedAndConcurrentSendsPreserveDraft(t *testing.T) {
	m, w := modelFixture()
	m.input.SetValue("hello")
	m.saveDraft()
	m.execute("hello")
	if cmd := m.execute("hello"); cmd != nil || m.actionID != 1 {
		t.Fatal("overlapping send was retried")
	}
	m.applyAction(actionMsg{id: 1, key: w.target.key(), windowID: w.id, input: "hello", err: status.Error(codes.Unavailable, "offline")})
	if m.input.Value() != "hello" || w.draft != "hello" || m.sending {
		t.Fatal("failed send lost unsent draft")
	}
	m.execute("hello")
	m.input.SetValue("edited while sending")
	m.saveDraft()
	m.applyAction(actionMsg{id: 2, key: w.target.key(), windowID: w.id, input: "hello", result: &actionResult{Event: &clientpb.ChatEvent{ID: 11, ChannelID: "room", ActorName: "alice", Body: "hello"}}})
	if m.input.Value() != "edited while sending" {
		t.Fatal("acknowledgement overwrote newer edits")
	}
}

func TestChatModelWindowSwitchDoesNotLoseDraftOrStealFocus(t *testing.T) {
	m, w := modelFixture()
	m.input.SetValue("/msg bob hello")
	m.saveDraft()
	m.execute(m.input.Value())
	m.selectWindow(0)
	m.input.SetValue("another draft")
	m.saveDraft()
	dm := target{Name: "bob"}
	m.applyAction(actionMsg{id: 1, key: w.target.key(), windowID: w.id, input: "/msg bob hello", result: &actionResult{Open: &dm, Event: &clientpb.ChatEvent{ID: 11, ActorName: "alice", TargetName: "bob", Body: "hello"}}})
	if m.active != 0 || m.input.Value() != "another draft" {
		t.Fatal("pending private message stole focus or replaced draft")
	}
	if w.draft != "" {
		t.Fatal("acknowledged original draft not cleared")
	}
	m.selectTarget(dm)
	m.input.SetValue("private draft")
	m.saveDraft()
	m.selectWindow(0)
	m.selectTarget(dm)
	if m.input.Value() != "private draft" {
		t.Fatal("per-window draft was not restored")
	}
}

func TestChatModelCompletionRecallAndPasteAreInert(t *testing.T) {
	m, w := modelFixture()
	m.operators = []*clientpb.Operator{{Name: "bob"}, {Name: "Bob"}}
	m.input.SetValue("/jo")
	m.input.CursorEnd()
	m.complete(1)
	if m.input.Value() != "/join " {
		t.Fatalf("command completion: %q", m.input.Value())
	}
	m.resetCompletion()
	m.input.SetValue("bo")
	m.input.CursorEnd()
	m.complete(1)
	if m.input.Value() != "bob: " {
		t.Fatalf("case-sensitive nick completion: %q", m.input.Value())
	}
	m.resetCompletion()
	m.input.SetValue("")
	m.Update(tea.PasteMsg{Content: "hello\n/ban bob\r/quit\x1b"})
	if m.sending || !strings.Contains(m.input.Value(), "/ban bob") || strings.ContainsAny(m.input.Value(), "\r\n\x1b") {
		t.Fatal("paste executed or retained terminal controls")
	}
	m.inputHistory = []string{"first", "second"}
	m.historyPosition = 2
	m.input.SetValue("draft")
	m.inputRecall(-1)
	m.inputRecall(-1)
	m.inputRecall(1)
	m.inputRecall(1)
	if m.input.Value() != "draft" {
		t.Fatal("history navigation lost draft")
	}
	// Identical drafts in another window must survive a local command.
	m.windows[0].draft = "/help"
	m.input.SetValue("/help")
	w.draft = "/help"
	m.submit()
	if m.windows[0].draft != "/help" {
		t.Fatal("local command cleared another window's identical draft")
	}
}

func TestChatModelClearStillAllowsHistoryAndSuppressesLateEcho(t *testing.T) {
	m, w := modelFixture()
	w.cursor = 12
	w.hasOlder = false
	m.mergeEvents(w, []*clientpb.ChatEvent{modelEvent(11, "one"), modelEvent(12, "two")}, false, false)
	m.input.SetValue("/clear")
	m.submit()
	m.receiveEvent(modelEvent(11, "late"))
	if len(windowIDs(w)) != 0 {
		t.Fatal("late event refilled cleared scrollback")
	}
	m.appendLocal(w, "another local notice")
	if cmd := m.olderHistory(); cmd == nil {
		t.Fatal("clear lost pagination bookmark")
	}
	if w.cursor != 12 {
		t.Fatal("clear regressed synchronization cursor")
	}
}

func TestChatModelOlderBufferCanReturnToLiveTail(t *testing.T) {
	m, w := modelFixture()
	w.cursor = 4000
	w.serverLast = 4000
	w.follow = false
	var older []*clientpb.ChatEvent
	for id := uint64(1); id <= maxWindowLines+1; id++ {
		older = append(older, modelEvent(id, "history"))
	}
	m.mergeEvents(w, older, true, false)
	if !w.tailMissing || len(w.lines) != maxWindowLines {
		t.Fatal("older paging did not mark evicted live tail")
	}
	if cmd := m.jumpToLive(); cmd == nil || !w.loading {
		t.Fatal("jump to live did not request a latest page")
	}
	m.applyHistory(historyMsg{key: w.target.key(), id: w.id, reload: true, page: &clientpb.ChatHistory{Events: []*clientpb.ChatEvent{modelEvent(3999, "latest"), modelEvent(4000, "newest")}, HasMore: true}})
	if w.tailMissing || !w.follow || !reflect.DeepEqual(windowIDs(w), []uint64{3999, 4000}) || w.cursor != 4000 {
		t.Fatalf("live tail not restored: IDs=%v cursor=%d", windowIDs(w), w.cursor)
	}
}

func TestChatModelGrowthRestoresOlderPaginationAndScrollAnchor(t *testing.T) {
	m, w := modelFixture()
	m.width = 60
	m.height = 10
	var events []*clientpb.ChatEvent
	for id := uint64(1); id <= maxWindowLines; id++ {
		events = append(events, modelEvent(id, "text"))
	}
	m.mergeEvents(w, events, false, false)
	w.follow = false
	w.scroll = 25
	before := captureAnchor(w, m.width)
	m.mergeEvents(w, []*clientpb.ChatEvent{modelEvent(maxWindowLines+1, "new")}, false, true)
	after := captureAnchor(w, m.width)
	if !w.hasOlder {
		t.Fatal("evicted stored messages cannot be retrieved again")
	}
	if before.eventID != after.eventID {
		t.Fatalf("buffer growth moved scroll anchor %d -> %d", before.eventID, after.eventID)
	}
}

func TestChatModelReadOnlyMetadataDoesNotJoinPublicChannel(t *testing.T) {
	m, _ := modelFixture()
	m.actionID = 1
	m.sending = true
	channel := &clientpb.ChatChannel{ID: "unjoined", Name: "#public", Topic: "public metadata"}
	m.applyAction(actionMsg{id: 1, key: "status", windowID: m.windows[0].id, result: &actionResult{Channel: channel, Lines: []string{"topic"}}})
	if m.findWindow("c:unjoined") != nil {
		t.Fatal("read-only metadata created unauthorized history window")
	}
}

func TestChatModelHistoryFailureClosesOnlyRevokedChannel(t *testing.T) {
	m, w := modelFixture()
	m.openWindow(target{Name: "bob"}, nil)
	m.applyHistory(historyMsg{key: w.target.key(), id: w.id, err: status.Error(codes.PermissionDenied, "removed")})
	if m.findWindow(w.target.key()) != nil || m.findWindow("d:bob") == nil {
		t.Fatal("revocation did not isolate the affected channel")
	}
}

func TestChatModelTinyResizeAndListenerCancellation(t *testing.T) {
	m, _ := modelFixture()
	m.Update(tea.WindowSizeMsg{Width: 0, Height: 0})
	if m.width != 1 || m.height != 1 || m.input.Width() < 1 || m.viewport.Height() < 1 {
		t.Fatal("invalid narrow terminal dimensions")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := waitEvent(ctx, make(chan *clientpb.Event))(); got != nil {
		t.Fatalf("canceled listener returned %v", got)
	}
}
