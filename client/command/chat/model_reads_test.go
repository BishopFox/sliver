package chat

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type readRPCStub struct {
	rpcpb.SliverRPCClient
	request  *clientpb.ChatMarkReadReq
	state    *clientpb.ChatReadState
	err      error
	deadline bool
}

func (s *readRPCStub) ChatMarkRead(ctx context.Context, req *clientpb.ChatMarkReadReq, _ ...grpc.CallOption) (*clientpb.ChatReadState, error) {
	s.request = req
	_, s.deadline = ctx.Deadline()
	return s.state, s.err
}

func readFixture() (*Model, *window) {
	m, w := modelFixture()
	m.applyReadState(w, &clientpb.ChatReadState{ChannelID: "room", LastReadID: 8, LastEventID: 10, UnreadCount: 2})
	m.mergeEvents(w, []*clientpb.ChatEvent{modelEvent(9, "hello"), modelEvent(10, "@alice hello")}, false, false)
	m.refreshViewport()
	return m, w
}

func TestChatReadStateMergesLiveCountsWithoutDuplicates(t *testing.T) {
	m, w := readFixture()
	if w.unread != 2 || !w.highlighted {
		t.Fatalf("restored unread state: count=%d highlight=%v", w.unread, w.highlighted)
	}
	m.trackUnread(w, modelEvent(11, "new"))
	m.trackUnread(w, modelEvent(11, "duplicate"))
	if w.unread != 3 {
		t.Fatalf("live count = %d", w.unread)
	}
	m.applyReadState(w, &clientpb.ChatReadState{ChannelID: "room", LastReadID: 8, LastEventID: 11, UnreadCount: 3})
	if w.unread != 3 || len(w.unreadLive) != 0 {
		t.Fatal("snapshot double-counted live events")
	}
	m.applyReadState(w, &clientpb.ChatReadState{ChannelID: "room", LastReadID: 11, LastEventID: 11})
	m.applyReadState(w, &clientpb.ChatReadState{ChannelID: "room", LastReadID: 8, LastEventID: 11, UnreadCount: 3})
	if w.unread != 0 || w.highlighted || w.lastReadID != 11 {
		t.Fatal("stale state undid a remote read acknowledgment")
	}
}

func TestChatReadFocusAndSearchDoNotAcknowledgeHiddenHistory(t *testing.T) {
	tests := []struct {
		name  string
		block func(*Model, *window)
	}{
		{"blurred", func(m *Model, _ *window) { m.Update(tea.BlurMsg{}) }},
		{"offline", func(m *Model, _ *window) { m.online = false }},
		{"small", func(m *Model, _ *window) { m.height = 4 }},
		{"history-gap", func(_ *Model, w *window) { w.needsSync = true }},
		{"loading", func(_ *Model, w *window) { w.loading = true }},
		{"search", func(_ *Model, w *window) { w.searchViewing = true }},
		{"scrolled", func(_ *Model, w *window) { w.follow = false }},
		{"evicted-tail", func(_ *Model, w *window) { w.tailMissing = true }},
		{"already-pending", func(_ *Model, w *window) { w.readInFlight = true }},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			m, w := readFixture()
			test.block(m, w)
			if cmd := m.markCurrentRead(); cmd != nil {
				t.Fatal("hidden or unconfirmed history was acknowledged")
			}
			if w.unread != 2 {
				t.Fatal("unread count cleared without acknowledgment")
			}
		})
	}
}

func TestChatReadAcknowledgmentUsesConfirmedCursor(t *testing.T) {
	m, w := readFixture()
	rpc := &readRPCStub{state: &clientpb.ChatReadState{ChannelID: "room", LastReadID: 10, LastEventID: 10}}
	m.backend = &backend{rpc: rpc, timeout: time.Second}
	cmd := m.markCurrentRead()
	if cmd == nil || !w.readInFlight || w.unread != 2 {
		t.Fatal("acknowledgment did not retain pending count")
	}
	if m.markCurrentRead() != nil {
		t.Fatal("duplicate in-flight read request")
	}
	m.Update(cmd())
	if !rpc.deadline || rpc.request.ThroughID != 10 || rpc.request.ChannelID != "room" {
		t.Fatal("wrong confirmed read request")
	}
	if w.unread != 0 || w.readInFlight || w.lastReadID != 10 {
		t.Fatal("read acknowledgment was not applied")
	}
	if !w.readDividerSet || w.readDividerID != 9 {
		t.Fatal("read acknowledgment moved the session's unread divider")
	}
	m.selectWindow(0)
	m.selectWindow(1)
	if w.readDividerSet {
		t.Fatal("read divider was not reset on reentry")
	}
}

func TestChatReadFailureBackoffAndWindowGeneration(t *testing.T) {
	m, w := readFixture()
	w.readInFlight = true
	m.applyReadAck(readAckMsg{key: w.target.key(), id: w.id, err: status.Error(codes.DeadlineExceeded, "offline")})
	m.online = true
	if w.unread != 2 || w.readInFlight || m.markCurrentRead() != nil {
		t.Fatal("failed ack lost count or retried immediately")
	}
	oldID := w.id
	m.closeWindow(w.target.key())
	w = m.openWindow(target{ChannelID: "room", Name: "#ops"}, nil)
	m.applyReadAck(readAckMsg{key: w.target.key(), id: oldID, state: &clientpb.ChatReadState{ChannelID: "room", LastReadID: 10, LastEventID: 10}})
	if w.readKnown {
		t.Fatal("old acknowledgment affected replacement window")
	}
}

func TestChatReadPrivateEventsDoNotBecomeTranscriptRows(t *testing.T) {
	m, w := readFixture()
	event := &clientpb.ChatEvent{Type: clientpb.ChatEventType_CHAT_EVENT_TYPE_READ_STATE, ActorName: "bob", ChannelID: "room", ReadState: &clientpb.ChatReadState{ChannelID: "room", LastReadID: 10, LastEventID: 10}}
	m.receiveEvent(event)
	if w.unread != 2 {
		t.Fatal("another operator changed private read state")
	}
	event.ActorName = "alice"
	m.receiveEvent(event)
	if w.unread != 0 || len(w.lines) != 2 || w.cursor != 10 {
		t.Fatal("private state was rendered as chat history")
	}
	m.closeWindow(w.target.key())
	m.receiveEvent(event)
	if m.findWindow(w.target.key()) != nil {
		t.Fatal("private state reopened a closed window")
	}
}

func TestChatReadStateRejectsWrongTargetAndInvalidCursor(t *testing.T) {
	m, w := readFixture()
	for _, state := range []*clientpb.ChatReadState{
		{ChannelID: "other", LastReadID: 10, LastEventID: 10},
		{ChannelID: "room", OperatorName: "bob", LastReadID: 10, LastEventID: 10},
		{ChannelID: "room", LastReadID: 11, LastEventID: 10},
		{ChannelID: "room", LastReadID: 9, LastEventID: 9},
	} {
		m.applyReadState(w, state)
	}
	if w.lastReadID != 8 || w.unread != 2 {
		t.Fatal("invalid or stale state was accepted")
	}
}

func TestChatReadDividerAndLegacyMentions(t *testing.T) {
	m, w := readFixture()
	text := renderTranscript(w, 100)
	if strings.Count(text, "unread messages") != 1 {
		t.Fatal("missing or duplicate divider")
	}
	for _, body := range []string{"user@alice", "\\@alice", "@alice2", "@Alice"} {
		if mentions(body, "alice") {
			t.Fatalf("false highlight: %q", body)
		}
	}
	if !mentions("alice: hello", "alice") || !mentions("hi @alice!", "alice") {
		t.Fatal("lost IRC nick or explicit mention")
	}
	m.selectWindow(0)
	if w.unread != 2 {
		t.Fatal("window switch cleared durable unread state")
	}
}

func TestChatReadBackendValidatesAndCopiesResponse(t *testing.T) {
	rpc := &readRPCStub{state: &clientpb.ChatReadState{OperatorName: "Bob", LastReadID: 5, LastEventID: 7, UnreadCount: 1}}
	b := &backend{rpc: rpc, timeout: time.Second}
	state, err := b.MarkRead(context.Background(), target{Name: "Bob"}, 5)
	if err != nil || rpc.request.OperatorName != "Bob" || !rpc.deadline {
		t.Fatalf("mark read: %v", err)
	}
	state.UnreadCount = 9
	if rpc.state.UnreadCount != 1 {
		t.Fatal("backend returned aliased response")
	}
	rpc.state.LastReadID = 4
	if _, err = b.MarkRead(context.Background(), target{Name: "Bob"}, 5); err == nil {
		t.Fatal("accepted regressed acknowledgment")
	}
}
