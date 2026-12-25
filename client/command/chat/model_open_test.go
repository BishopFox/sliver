package chat

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func initialChatSnapshot() *snapshot {
	channel := &clientpb.ChatChannel{ID: "default-room", Name: "#default", LastEventID: 10, Members: []*clientpb.ChatMember{{OperatorName: "alice"}, {OperatorName: "server", Role: clientpb.ChatRole_CHAT_ROLE_OWNER}}, ReadState: &clientpb.ChatReadState{ChannelID: "default-room", LastReadID: 8, LastEventID: 10, UnreadCount: 2}}
	return &snapshot{Self: &clientpb.ChatPresence{OperatorName: "alice"}, Channels: []*clientpb.ChatChannel{channel}, DefaultChannelID: channel.ID}
}

func newOpeningModel() *Model {
	return NewModel(context.Background(), nil, nil, "test-server", "", time.Second)
}

func TestChatModelOpeningSelectsDefaultAndPreservesDraftAndReads(t *testing.T) {
	m := newOpeningModel()
	m.input.SetValue("draft while connecting")
	value := initialChatSnapshot()
	m.applySnapshot(snapshotMsg{snapshot: value})
	w := m.currentWindow()
	if w.target.ChannelID != value.DefaultChannelID || m.sending {
		t.Fatal("opening did not focus restored default membership")
	}
	if m.windows[0].draft != "draft while connecting" || m.input.Value() != "" {
		t.Fatal("opening lost or moved a pending status draft")
	}
	if w.lastReadID != 8 || w.unread != 2 {
		t.Fatal("opening reset durable read state")
	}
	m.selectWindow(0)
	m.applySnapshot(snapshotMsg{version: m.stateVersion, snapshot: value})
	if m.active != 0 || m.input.Value() != "draft while connecting" {
		t.Fatal("periodic refresh stole focus or changed draft")
	}
}

func TestChatModelOpeningExplicitChannelTakesPrecedence(t *testing.T) {
	m := newOpeningModel()
	m.initialTarget = "#ops"
	m.applySnapshot(snapshotMsg{snapshot: initialChatSnapshot()})
	if m.active != 0 || !m.sending || m.initialTarget != "" {
		t.Fatal("default stole explicit channel launch")
	}
	if m.findWindow("c:default-room") == nil {
		t.Fatal("explicit launch discarded default membership")
	}
}

func TestChatModelOpeningDoesNotRestoreAbsentDefaultMembership(t *testing.T) {
	for _, joined := range []bool{false, true} {
		m := newOpeningModel()
		value := initialChatSnapshot()
		if joined {
			m.pendingEvents = []*clientpb.ChatEvent{{ID: 11, ChannelID: "default-room", TargetName: "alice", Type: clientpb.ChatEventType_CHAT_EVENT_TYPE_KICK}}
		} else {
			value.Channels[0].Members = nil
		}
		m.applySnapshot(snapshotMsg{snapshot: value})
		if m.active != 0 || m.findWindow("c:default-room") != nil {
			t.Fatal("opening resurrected inaccessible default membership")
		}
	}
}

func TestChatModelOpeningWithoutDefaultShowsNoticeOnce(t *testing.T) {
	m := newOpeningModel()
	value := &snapshot{Self: &clientpb.ChatPresence{OperatorName: "alice"}, OpenNotice: "Automatic enrollment was skipped."}
	m.applySnapshot(snapshotMsg{snapshot: value})
	m.applySnapshot(snapshotMsg{snapshot: value})
	if m.active != 0 || strings.Count(renderTranscript(m.windows[0], 100), value.OpenNotice) != 1 {
		t.Fatal("opening notice missing or repeated by refresh")
	}
}

func TestChatModelOpeningRetriesStartupButNotPeriodicRefresh(t *testing.T) {
	rpc := openingStub()
	m := NewModel(context.Background(), rpc, nil, "test-server", "", time.Second)
	rpc.err = status.Error(codes.Unavailable, "disconnected")
	failed, ok := m.requestSnapshot()().(snapshotMsg)
	if !ok || failed.err == nil {
		t.Fatal("opening did not surface failure")
	}
	m.applySnapshot(failed)
	if m.initialized {
		t.Fatal("failed opening initialized model")
	}
	rpc.err = nil
	retried, ok := m.requestSnapshot()().(snapshotMsg)
	if !ok || retried.err != nil {
		t.Fatalf("opening did not retry: %v", retried.err)
	}
	m.applySnapshot(retried)
	rpc.calls = nil
	refreshed, ok := m.requestSnapshot()().(snapshotMsg)
	if !ok || refreshed.err != nil || strings.Contains(strings.Join(rpc.calls, ","), "open") {
		t.Fatalf("refresh repeated enrollment: %v %v", rpc.calls, refreshed.err)
	}
}

func TestChatModelOpeningRejectsStaleSnapshotBeforeFocus(t *testing.T) {
	m := newOpeningModel()
	m.stateVersion = 1
	m.applySnapshot(snapshotMsg{version: 0, snapshot: initialChatSnapshot()})
	if m.initialized || m.active != 0 || m.findWindow("c:default-room") != nil {
		t.Fatal("stale opening changed membership or focus")
	}
}
