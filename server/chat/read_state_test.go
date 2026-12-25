package chat

import (
	"context"
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/server/db/models"
	"github.com/glebarez/sqlite"
	"google.golang.org/grpc/codes"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func (f *chatFixture) send(t *testing.T, actor, channel, peer, body string, kind clientpb.ChatMessageKind) *clientpb.ChatEvent {
	t.Helper()
	event, err := f.service.SendMessage(context.Background(), actor, &clientpb.ChatSendMessageReq{
		ChannelID: channel, OperatorName: peer, Body: body, Kind: kind,
	})
	if err != nil {
		t.Fatal(err)
	}
	return event
}

func (f *chatFixture) mark(t *testing.T, actor, channel, peer string, through uint64) *clientpb.ChatReadState {
	t.Helper()
	state, err := f.service.MarkRead(context.Background(), actor, &clientpb.ChatMarkReadReq{
		ChannelID: channel, OperatorName: peer, ThroughID: through,
	})
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func assertReadState(t *testing.T, state *clientpb.ChatReadState, read, unread, latest uint64) {
	t.Helper()
	if state == nil || state.LastReadID != read || state.UnreadCount != unread || state.LastEventID != latest {
		t.Fatalf("read state = %v; want read=%d unread=%d latest=%d", state, read, unread, latest)
	}
}

func TestReadStateCountsOnlyIncomingMessagesAndPersists(t *testing.T) {
	f := newChatFixture(t)
	channel := f.create(t, &clientpb.ChatCreateChannelReq{Name: "#read"})
	f.join(t, "bob", channel.ID)
	first := f.send(t, "alice", channel.ID, "", "first", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE)
	f.send(t, "bob", channel.ID, "", "outgoing", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE)
	f.send(t, "alice", channel.ID, "", "notice", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_NOTICE)
	last := f.send(t, "alice", channel.ID, "", "action", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_ACTION)
	state := f.mark(t, "bob", channel.ID, "", 0)
	assertReadState(t, state, 0, 3, last.ID)
	state = f.mark(t, "bob", channel.ID, "", first.ID)
	assertReadState(t, state, first.ID, 2, last.ID)
	assertReadState(t, f.mark(t, "alice", channel.ID, "", 0), 0, 1, last.ID)
	assertChannelReadResponses(t, f, channel.ID, first.ID, last.ID)
	assertReopenedReadState(t, f, channel.ID, first.ID, last.ID)
}

func assertChannelReadResponses(t *testing.T, f *chatFixture, channel string, read, last uint64) {
	t.Helper()
	ctx := context.Background()
	detail, err := f.service.GetChannel(ctx, "bob", &clientpb.ChatChannelReq{ChannelID: channel})
	if err != nil {
		t.Fatal(err)
	}
	assertReadState(t, detail.ReadState, read, 2, last)
	history, err := f.service.GetHistory(ctx, "bob", &clientpb.ChatHistoryReq{ChannelID: channel, BeforeID: read, Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	assertReadState(t, history.ReadState, read, 2, last)
	metadata, err := f.service.GetChannel(ctx, "carol", &clientpb.ChatChannelReq{ChannelID: channel})
	if err != nil || metadata.ReadState != nil {
		t.Fatalf("nonmember saw read state: %v, %v", metadata, err)
	}
}

func assertReopenedReadState(t *testing.T, f *chatFixture, channel string, read, last uint64) {
	t.Helper()
	sqlDB, err := f.db.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	f.db, err = gorm.Open(sqlite.Open(f.path), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	f.service = New(func() *gorm.DB { return f.db }, nil)
	assertReadState(t, f.mark(t, "bob", channel, "", 0), read, 2, last)
}

func TestReadStateMonotonicPrivateAndEphemeral(t *testing.T) {
	f := newChatFixture(t)
	channel := f.create(t, &clientpb.ChatCreateChannelReq{Name: "#private-read"})
	joined := f.join(t, "bob", channel.ID)
	first := f.send(t, "alice", channel.ID, "", "read", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE)
	last := f.send(t, "alice", channel.ID, "", "unread", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE)
	assertReadState(t, f.mark(t, "bob", channel.ID, "", joined.LastEventID), joined.LastEventID, 2, last.ID)
	before := len(f.deliveries)
	assertReadState(t, f.mark(t, "bob", channel.ID, "", first.ID), first.ID, 1, last.ID)
	delivery := f.deliveries[len(f.deliveries)-1]
	if len(f.deliveries) != before+1 || !reflect.DeepEqual(delivery.Recipients, []string{"bob"}) {
		t.Fatalf("read update has wrong audience: %v", delivery)
	}
	if delivery.Event.ID != 0 || delivery.Event.Type != clientpb.ChatEventType_CHAT_EVENT_TYPE_READ_STATE || delivery.Event.ActorName != "bob" {
		t.Fatalf("read update is not ephemeral: %v", delivery.Event)
	}
	assertReadState(t, f.mark(t, "bob", channel.ID, "", joined.LastEventID), first.ID, 1, last.ID)
	assertReadState(t, f.mark(t, "bob", channel.ID, "", first.ID), first.ID, 1, last.ID)
	assertReadState(t, f.mark(t, "bob", channel.ID, "", 0), first.ID, 1, last.ID)
	if len(f.deliveries) != before+1 {
		t.Fatal("stale acknowledgement published a read update")
	}
	assertReadDeliveryPrivacy(t, f, channel.ID, delivery.Event)
	var count int64
	if err := f.db.Model(&models.ChatEvent{}).Where("type = ?", clientpb.ChatEventType_CHAT_EVENT_TYPE_READ_STATE).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("read updates entered durable history: %d, %v", count, err)
	}
}

func assertReadDeliveryPrivacy(t *testing.T, f *chatFixture, channel string, event *clientpb.ChatEvent) {
	t.Helper()
	ctx := context.Background()
	if !f.service.CanReceive(ctx, "bob", event) || f.service.CanReceive(ctx, "alice", event) || f.service.CanReceive(ctx, "carol", event) {
		t.Fatal("read state audience escaped its actor")
	}
	if err := f.service.Kick(ctx, "alice", &clientpb.ChatMemberActionReq{ChannelID: channel, OperatorName: "bob"}); err != nil {
		t.Fatal(err)
	}
	if f.service.CanReceive(ctx, "bob", event) {
		t.Fatal("removed member received queued read state")
	}
	_, err := f.service.MarkRead(ctx, "bob", &clientpb.ChatMarkReadReq{ChannelID: channel, ThroughID: event.ReadState.LastReadID})
	requireCode(t, err, codes.PermissionDenied)
}

func TestReadStateRejectsForeignAndInvalidCursors(t *testing.T) {
	f := newChatFixture(t)
	channel := f.create(t, &clientpb.ChatCreateChannelReq{Name: "#cursors"})
	f.join(t, "bob", channel.ID)
	other := f.create(t, &clientpb.ChatCreateChannelReq{Name: "#other"})
	message := f.send(t, "alice", "", "bob", "direct", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE)
	foreign := f.send(t, "carol", "", "alice", "unrelated", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE)
	cases := []*clientpb.ChatMarkReadReq{
		nil, {}, {ChannelID: channel.ID, OperatorName: "alice"}, {ChannelID: "bad"},
		{ChannelID: channel.ID, ThroughID: math.MaxUint64}, {ChannelID: channel.ID, ThroughID: foreign.ID + 100},
		{ChannelID: channel.ID, ThroughID: other.LastEventID}, {ChannelID: channel.ID, ThroughID: message.ID},
		{OperatorName: "alice", ThroughID: foreign.ID}, {OperatorName: "carol", ThroughID: message.ID},
	}
	for _, req := range cases {
		_, err := f.service.MarkRead(context.Background(), "bob", req)
		requireCode(t, err, codes.InvalidArgument)
	}
	var count int64
	if err := f.db.Model(&models.ChatReadState{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("invalid acknowledgement mutated read state: %d, %v", count, err)
	}
}

func TestDirectReadStateIsolationAndRevokedPeer(t *testing.T) {
	f := newChatFixture(t)
	ctx := context.Background()
	message := f.send(t, "alice", "", "bob", "direct", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE)
	caseMessage := f.send(t, "alice", "", "Bob", "different identity", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE)
	state := f.mark(t, "bob", "", "alice", message.ID)
	assertReadState(t, state, message.ID, 0, message.ID)
	delivery := f.deliveries[len(f.deliveries)-1]
	if delivery.Event.TargetName != "alice" || f.service.CanReceive(ctx, "alice", delivery.Event) || f.service.CanReceive(ctx, "Bob", delivery.Event) {
		t.Fatal("direct read receipt escaped its reader")
	}
	assertReadState(t, f.mark(t, "Bob", "", "alice", 0), 0, 1, caseMessage.ID)
	assertReadState(t, f.mark(t, "alice", "", "bob", 0), 0, 0, message.ID)
	if err := f.db.Where("name = ?", "alice").Delete(&models.Operator{}).Error; err != nil {
		t.Fatal(err)
	}
	assertRevokedPeerReadState(t, f, message.ID)
}

func assertRevokedPeerReadState(t *testing.T, f *chatFixture, messageID uint64) {
	t.Helper()
	ctx := context.Background()
	dms, err := f.service.ListDMs(ctx, "bob", &clientpb.ChatListDMsReq{})
	if err != nil || len(dms.GetConversations()) != 1 {
		t.Fatalf("retained direct conversations: %v, %v", dms, err)
	}
	assertReadState(t, dms.Conversations[0].ReadState, messageID, 0, messageID)
	history, err := f.service.GetHistory(ctx, "bob", &clientpb.ChatHistoryReq{OperatorName: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	assertReadState(t, history.ReadState, messageID, 0, messageID)
	assertReadState(t, f.mark(t, "bob", "", "alice", messageID), messageID, 0, messageID)
}

func TestReadStateRollsBackWithoutPublishing(t *testing.T) {
	f := newChatFixture(t)
	message := f.send(t, "alice", "", "bob", "direct", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE)
	wrote := false
	if err := f.db.Callback().Create().After("gorm:create").Register("observe_read_marker", func(tx *gorm.DB) {
		if tx.Statement.Table == "chat_read_states" {
			wrote = true
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Callback().Query().Before("gorm:query").Register("fail_read_snapshot", func(tx *gorm.DB) {
		if wrote && tx.Statement.Table == "chat_read_states" {
			_ = tx.AddError(errors.New("read snapshot unavailable"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	before := len(f.deliveries)
	_, err := f.service.MarkRead(context.Background(), "bob", &clientpb.ChatMarkReadReq{OperatorName: "alice", ThroughID: message.ID})
	requireCode(t, err, codes.Internal)
	if !wrote || len(f.deliveries) != before {
		t.Fatal("read marker transaction did not roll back before publication")
	}
	wrote = false
	var count int64
	if err := f.db.Model(&models.ChatReadState{}).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("read marker survived rollback: %d, %v", count, err)
	}
}
