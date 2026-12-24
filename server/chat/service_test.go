package chat

import (
	"bytes"
	"context"
	"errors"
	stdlog "log"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/server/db/models"
	"github.com/glebarez/sqlite"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type chatFixture struct {
	service    *Service
	db         *gorm.DB
	path       string
	deliveries []Delivery
}

func newChatFixture(t *testing.T) *chatFixture {
	t.Helper()
	fixture := &chatFixture{path: filepath.Join(t.TempDir(), "chat.db")}
	var err error
	fixture.db, err = gorm.Open(sqlite.Open(fixture.path), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.db.AutoMigrate(&models.Operator{}, &models.ChatChannel{}, &models.ChatMember{}, &models.ChatInvitation{}, &models.ChatBan{}, &models.ChatEvent{}, &models.ChatPresence{}, &models.ChatReadState{}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"alice", "bob", "carol", "Bob", "builder", "alice"} {
		operator := models.Operator{Name: name, Token: models.GenerateOperatorToken(), PermissionAll: name != "builder", PermissionBuilder: name == "builder"}
		if err := fixture.db.Create(&operator).Error; err != nil {
			t.Fatal(err)
		}
	}
	fixture.service = New(func() *gorm.DB { return fixture.db }, func(delivery Delivery) { fixture.deliveries = append(fixture.deliveries, delivery) })
	t.Cleanup(func() { sqlDB, _ := fixture.db.DB(); _ = sqlDB.Close() })
	return fixture
}

func (f *chatFixture) create(t *testing.T, req *clientpb.ChatCreateChannelReq) *clientpb.ChatChannel {
	t.Helper()
	channel, err := f.service.CreateChannel(context.Background(), "alice", req)
	if err != nil {
		t.Fatal(err)
	}
	return channel
}

func (f *chatFixture) join(t *testing.T, name, id string) *clientpb.ChatChannel {
	t.Helper()
	channel, err := f.service.JoinChannel(context.Background(), name, &clientpb.ChatJoinChannelReq{ChannelID: id})
	if err != nil {
		t.Fatal(err)
	}
	return channel
}

func requireCode(t *testing.T, err error, code codes.Code) {
	t.Helper()
	if status.Code(err) != code {
		t.Fatalf("code=%s want=%s err=%v", status.Code(err), code, err)
	}
}

func TestPrivateChannelInvitesHistoryAndRemoval(t *testing.T) {
	f := newChatFixture(t)
	ctx := context.Background()
	channel := f.create(t, &clientpb.ChatCreateChannelReq{Name: "#Ops", Private: true, InviteOnly: true})
	if channel.Name != "#ops" || len(channel.Members) != 1 || channel.Members[0].Role != clientpb.ChatRole_CHAT_ROLE_OWNER {
		t.Fatalf("bad channel: %+v", channel)
	}
	_, err := f.service.CreateChannel(ctx, "bob", &clientpb.ChatCreateChannelReq{Name: "#OPS"})
	requireCode(t, err, codes.AlreadyExists)
	message, err := f.service.SendMessage(ctx, "alice", &clientpb.ChatSendMessageReq{ChannelID: channel.ID, Body: "before joining"})
	if err != nil {
		t.Fatal(err)
	}
	assertPrivateChannelHidden(ctx, t, f, channel.ID)
	inviteAndJoinPrivateChannel(ctx, t, f, channel.ID)
	assertEarlierChannelHistory(ctx, t, f, channel.ID, message)
	assertRemovedChannelAccess(ctx, t, f, channel.ID, message)
}

func assertPrivateChannelHidden(ctx context.Context, t *testing.T, f *chatFixture, channelID string) {
	t.Helper()
	list, err := f.service.ListChannels(ctx, "bob", &clientpb.ChatListChannelsReq{})
	if err != nil || len(list.Channels) != 0 {
		t.Fatalf("private channel disclosed: %+v %v", list, err)
	}
	_, err = f.service.GetChannel(ctx, "bob", &clientpb.ChatChannelReq{ChannelID: channelID})
	requireCode(t, err, codes.NotFound)
	_, err = f.service.GetHistory(ctx, "bob", &clientpb.ChatHistoryReq{ChannelID: channelID})
	requireCode(t, err, codes.PermissionDenied)
	_, err = f.service.JoinChannel(ctx, "bob", &clientpb.ChatJoinChannelReq{ChannelID: channelID})
	requireCode(t, err, codes.PermissionDenied)
}

func inviteAndJoinPrivateChannel(ctx context.Context, t *testing.T, f *chatFixture, channelID string) {
	t.Helper()
	if err := f.service.Invite(ctx, "alice", &clientpb.ChatMemberActionReq{ChannelID: channelID, OperatorName: "bob"}); err != nil {
		t.Fatal(err)
	}
	list, err := f.service.ListChannels(ctx, "bob", &clientpb.ChatListChannelsReq{})
	if err != nil || len(list.Channels) != 1 || len(list.Channels[0].Members) != 0 {
		t.Fatalf("invite not discoverable safely: %+v %v", list, err)
	}
	metadata, err := f.service.GetChannel(ctx, "bob", &clientpb.ChatChannelReq{ChannelID: channelID})
	if err != nil || len(metadata.Members) != 0 {
		t.Fatalf("invite disclosed membership: %+v %v", metadata, err)
	}
	f.join(t, "bob", channelID)
}

func assertEarlierChannelHistory(ctx context.Context, t *testing.T, f *chatFixture, channelID string, message *clientpb.ChatEvent) {
	t.Helper()
	history, err := f.service.GetHistory(ctx, "bob", &clientpb.ChatHistoryReq{ChannelID: channelID})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, event := range history.Events {
		if event.ID == message.ID {
			found = true
		}
	}
	if !found {
		t.Fatal("new member cannot read earlier history")
	}
	if !f.service.CanReceive(ctx, "bob", message) {
		t.Fatal("member cannot receive message")
	}
}

func assertRemovedChannelAccess(ctx context.Context, t *testing.T, f *chatFixture, channelID string, message *clientpb.ChatEvent) {
	t.Helper()
	if err := f.service.Kick(ctx, "alice", &clientpb.ChatMemberActionReq{ChannelID: channelID, OperatorName: "bob", Reason: "removed"}); err != nil {
		t.Fatal(err)
	}
	if f.service.CanReceive(ctx, "bob", message) {
		t.Fatal("removed member received a queued private message")
	}
	removal := f.deliveries[len(f.deliveries)-1]
	if !f.service.CanReceive(ctx, "bob", removal.Event) || !reflect.DeepEqual(removal.Recipients, []string{"alice", "bob"}) {
		t.Fatalf("removal notification lost: %+v", removal)
	}
	_, err := f.service.GetHistory(ctx, "bob", &clientpb.ChatHistoryReq{ChannelID: channelID})
	requireCode(t, err, codes.PermissionDenied)
	if err := f.service.Invite(ctx, "alice", &clientpb.ChatMemberActionReq{ChannelID: channelID, OperatorName: "bob"}); err != nil {
		t.Fatal(err)
	}
	queuedInvite := f.deliveries[len(f.deliveries)-1].Event
	if err := f.service.Ban(ctx, "alice", &clientpb.ChatMemberActionReq{ChannelID: channelID, OperatorName: "bob"}); err != nil {
		t.Fatal(err)
	}
	if f.service.CanReceive(ctx, "bob", queuedInvite) {
		t.Fatal("banned operator received a canceled queued invitation")
	}
	_, err = f.service.JoinChannel(ctx, "bob", &clientpb.ChatJoinChannelReq{ChannelID: channelID})
	requireCode(t, err, codes.PermissionDenied)
	if err := f.service.Unban(ctx, "alice", &clientpb.ChatMemberActionReq{ChannelID: channelID, OperatorName: "bob"}); err != nil {
		t.Fatal(err)
	}
	_, err = f.service.JoinChannel(ctx, "bob", &clientpb.ChatJoinChannelReq{ChannelID: channelID})
	requireCode(t, err, codes.PermissionDenied)
}

func TestModerationOwnershipAndMemberLimit(t *testing.T) {
	f := newChatFixture(t)
	ctx := context.Background()
	channel := f.create(t, &clientpb.ChatCreateChannelReq{Name: "#moderated", Moderated: true, TopicRestricted: true, MemberLimit: 3})
	f.join(t, "bob", channel.ID)
	f.join(t, "carol", channel.ID)
	_, err := f.service.JoinChannel(ctx, "Bob", &clientpb.ChatJoinChannelReq{ChannelID: channel.ID})
	requireCode(t, err, codes.ResourceExhausted)
	_, err = f.service.SendMessage(ctx, "bob", &clientpb.ChatSendMessageReq{ChannelID: channel.ID, Body: "denied"})
	requireCode(t, err, codes.PermissionDenied)
	topic := "changed"
	_, err = f.service.UpdateChannel(ctx, "bob", &clientpb.ChatUpdateChannelReq{ChannelID: channel.ID, Topic: &topic})
	requireCode(t, err, codes.PermissionDenied)
	if err := f.service.SetMemberRole(ctx, "alice", &clientpb.ChatMemberActionReq{ChannelID: channel.ID, OperatorName: "bob", Role: clientpb.ChatRole_CHAT_ROLE_VOICE}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.SendMessage(ctx, "bob", &clientpb.ChatSendMessageReq{ChannelID: channel.ID, Body: "action", Kind: clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_ACTION}); err != nil {
		t.Fatal(err)
	}
	err = f.service.Kick(ctx, "bob", &clientpb.ChatMemberActionReq{ChannelID: channel.ID, OperatorName: "carol"})
	requireCode(t, err, codes.PermissionDenied)
	if err := f.service.SetMemberRole(ctx, "alice", &clientpb.ChatMemberActionReq{ChannelID: channel.ID, OperatorName: "bob", Role: clientpb.ChatRole_CHAT_ROLE_OPERATOR}); err != nil {
		t.Fatal(err)
	}
	err = f.service.Ban(ctx, "bob", &clientpb.ChatMemberActionReq{ChannelID: channel.ID, OperatorName: "alice"})
	requireCode(t, err, codes.PermissionDenied)
	err = f.service.SetMemberRole(ctx, "bob", &clientpb.ChatMemberActionReq{ChannelID: channel.ID, OperatorName: "carol", Role: clientpb.ChatRole_CHAT_ROLE_OPERATOR})
	requireCode(t, err, codes.PermissionDenied)
	if err := f.service.Ban(ctx, "bob", &clientpb.ChatMemberActionReq{ChannelID: channel.ID, OperatorName: "carol", Reason: "reason"}); err != nil {
		t.Fatal(err)
	}
	bans, err := f.service.ListBans(ctx, "bob", &clientpb.ChatChannelReq{ChannelID: channel.ID})
	if err != nil || len(bans.Bans) != 1 || bans.Bans[0].OperatorName != "carol" {
		t.Fatalf("bad bans %+v %v", bans, err)
	}
	_, err = f.service.ListBans(ctx, "carol", &clientpb.ChatChannelReq{ChannelID: channel.ID})
	requireCode(t, err, codes.PermissionDenied)
	err = f.service.PartChannel(ctx, "alice", &clientpb.ChatPartChannelReq{ChannelID: channel.ID})
	requireCode(t, err, codes.FailedPrecondition)
	if err := f.service.SetMemberRole(ctx, "alice", &clientpb.ChatMemberActionReq{ChannelID: channel.ID, OperatorName: "bob", Role: clientpb.ChatRole_CHAT_ROLE_OWNER}); err != nil {
		t.Fatal(err)
	}
	if err := f.service.PartChannel(ctx, "alice", &clientpb.ChatPartChannelReq{ChannelID: channel.ID}); err != nil {
		t.Fatal(err)
	}
	current, err := f.service.GetChannel(ctx, "bob", &clientpb.ChatChannelReq{ChannelID: channel.ID})
	if err != nil || len(current.Members) != 1 || current.Members[0].Role != clientpb.ChatRole_CHAT_ROLE_OWNER {
		t.Fatalf("ownership transfer failed: %+v %v", current, err)
	}
}

func TestDMIsolationPaginationAndRevokedPeerHistory(t *testing.T) {
	f := newChatFixture(t)
	ctx := context.Background()
	messages := createDMHistory(ctx, t, f)
	assertDMHistoryPagination(ctx, t, f, messages)
	assertDMIsolationAndDiscovery(ctx, t, f, messages[0])
	assertRevokedPeerHistory(ctx, t, f)
}

func createDMHistory(ctx context.Context, t *testing.T, f *chatFixture) []*clientpb.ChatEvent {
	t.Helper()
	var messages []*clientpb.ChatEvent
	for _, body := range []string{"one", "two", "three", "four"} {
		event, err := f.service.SendMessage(ctx, "alice", &clientpb.ChatSendMessageReq{OperatorName: "bob", Body: body, Kind: clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_NOTICE})
		if err != nil {
			t.Fatal(err)
		}
		messages = append(messages, event)
		if !reflect.DeepEqual(f.deliveries[len(f.deliveries)-1].Recipients, []string{"alice", "bob"}) {
			t.Fatal("DM recipient leak")
		}
	}
	if _, err := f.service.SendMessage(ctx, "bob", &clientpb.ChatSendMessageReq{OperatorName: "carol", Body: "unrelated private content"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.SendMessage(ctx, "alice", &clientpb.ChatSendMessageReq{OperatorName: "Bob", Body: "case sensitive identity"}); err != nil {
		t.Fatal(err)
	}
	return messages
}

func assertDMHistoryPagination(ctx context.Context, t *testing.T, f *chatFixture, messages []*clientpb.ChatEvent) {
	t.Helper()
	latest, err := f.service.GetHistory(ctx, "bob", &clientpb.ChatHistoryReq{OperatorName: "alice", Limit: 2})
	if err != nil || !latest.HasMore || len(latest.Events) != 2 || latest.Events[0].ID != messages[2].ID || latest.Events[1].ID != messages[3].ID {
		t.Fatalf("latest page: %+v %v", latest, err)
	}
	before, err := f.service.GetHistory(ctx, "alice", &clientpb.ChatHistoryReq{OperatorName: "bob", BeforeID: latest.Events[0].ID, Limit: 2})
	if err != nil || before.HasMore || len(before.Events) != 2 || before.Events[0].ID != messages[0].ID {
		t.Fatalf("before page: %+v %v", before, err)
	}
	after, err := f.service.GetHistory(ctx, "alice", &clientpb.ChatHistoryReq{OperatorName: "bob", AfterID: messages[0].ID, Limit: 2})
	if err != nil || !after.HasMore || len(after.Events) != 2 || after.Events[0].ID != messages[1].ID {
		t.Fatalf("after page: %+v %v", after, err)
	}
}

func assertDMIsolationAndDiscovery(ctx context.Context, t *testing.T, f *chatFixture, message *clientpb.ChatEvent) {
	t.Helper()
	unrelated, err := f.service.GetHistory(ctx, "carol", &clientpb.ChatHistoryReq{OperatorName: "alice"})
	if err != nil || len(unrelated.Events) != 0 {
		t.Fatalf("DM history isolation failed: %+v %v", unrelated, err)
	}
	if f.service.CanReceive(ctx, "carol", message) || f.service.CanReceive(ctx, "Bob", message) {
		t.Fatal("DM live event isolation failed")
	}
	conversations, err := f.service.ListDMs(ctx, "alice", &clientpb.ChatListDMsReq{Limit: 1})
	if err != nil || len(conversations.Conversations) != 1 || conversations.Conversations[0].OperatorName != "Bob" || conversations.NextName != "Bob" {
		t.Fatalf("DM page: %+v %v", conversations, err)
	}
	next, err := f.service.ListDMs(ctx, "alice", &clientpb.ChatListDMsReq{Limit: 1, AfterName: conversations.NextName})
	if err != nil || len(next.Conversations) != 1 || next.Conversations[0].OperatorName != "bob" || next.NextName != "" {
		t.Fatalf("DM next page: %+v %v", next, err)
	}
}

func assertRevokedPeerHistory(ctx context.Context, t *testing.T, f *chatFixture) {
	t.Helper()
	if err := f.db.Where("name = ?", "bob").Delete(&models.Operator{}).Error; err != nil {
		t.Fatal(err)
	}
	retained, err := f.service.GetHistory(ctx, "alice", &clientpb.ChatHistoryReq{OperatorName: "bob"})
	if err != nil || len(retained.Events) != 4 {
		t.Fatalf("revocation lost history: %+v %v", retained, err)
	}
	_, err = f.service.SendMessage(ctx, "alice", &clientpb.ChatSendMessageReq{OperatorName: "bob", Body: "new"})
	requireCode(t, err, codes.NotFound)
}

func TestTransactionFailureDoesNotPublishOrChangeChannel(t *testing.T) {
	f := newChatFixture(t)
	ctx := context.Background()
	channel := f.create(t, &clientpb.ChatCreateChannelReq{Name: "#atomic", Topic: "original"})
	before := len(f.deliveries)
	if err := f.db.Callback().Create().Before("gorm:create").Register("chat_test_fail_event", func(tx *gorm.DB) {
		if tx.Statement.Table == "chat_events" {
			_ = tx.AddError(errors.New("sensitive DB failure"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := f.db.Callback().Create().Remove("chat_test_fail_event"); err != nil {
			t.Errorf("remove injected event failure: %v", err)
		}
	})
	topic := "secret new topic"
	_, err := f.service.UpdateChannel(ctx, "alice", &clientpb.ChatUpdateChannelReq{ChannelID: channel.ID, Topic: &topic})
	requireCode(t, err, codes.Internal)
	if strings.Contains(err.Error(), "sensitive") || len(f.deliveries) != before {
		t.Fatalf("failure leaked or published: %v", err)
	}
	stored, err := f.service.GetChannel(ctx, "alice", &clientpb.ChatChannelReq{ChannelID: channel.ID})
	if err != nil || stored.Topic != "original" || stored.LastEventID != channel.LastEventID {
		t.Fatalf("failed transaction persisted: %+v %v", stored, err)
	}
	_, err = f.service.CreateChannel(ctx, "bob", &clientpb.ChatCreateChannelReq{Name: "#rollback"})
	requireCode(t, err, codes.Internal)
	var count int64
	if err := f.db.Model(&models.ChatChannel{}).Where("name = ?", "#rollback").Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("orphan channel: %d %v", count, err)
	}
}

func TestPersistentMembershipAndAwayAcrossDatabaseReopen(t *testing.T) {
	f := newChatFixture(t)
	ctx := context.Background()
	channel := f.create(t, &clientpb.ChatCreateChannelReq{Name: "#persistent"})
	f.join(t, "bob", channel.ID)
	if _, err := f.service.SendMessage(ctx, "bob", &clientpb.ChatSendMessageReq{ChannelID: channel.ID, Body: "persisted"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.SetAway(ctx, "bob", &clientpb.ChatSetAwayReq{Message: "lunch"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.deliveries[len(f.deliveries)-1].Recipients, []string{"Bob", "alice", "bob", "carol", LocalServerName}) {
		t.Fatalf("presence recipients include duplicate or service account: %+v", f.deliveries[len(f.deliveries)-1])
	}
	sqlDB, _ := f.db.DB()
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	f.db, err = gorm.Open(sqlite.Open(f.path), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	restarted := New(func() *gorm.DB { return f.db }, nil)
	current, err := restarted.GetChannel(ctx, "bob", &clientpb.ChatChannelReq{ChannelID: channel.ID})
	if err != nil || len(current.Members) != 2 {
		t.Fatalf("membership lost: %+v %v", current, err)
	}
	history, err := restarted.GetHistory(ctx, "bob", &clientpb.ChatHistoryReq{ChannelID: channel.ID})
	if err != nil || len(history.Events) != 3 || history.Events[2].Body != "persisted" {
		t.Fatalf("history lost: %+v %v", history, err)
	}
	presence, err := restarted.GetPresence(ctx, "alice", &clientpb.ChatPresenceReq{OperatorName: "bob"})
	if err != nil || presence.AwayMessage != "lunch" {
		t.Fatalf("away lost: %+v %v", presence, err)
	}
	cleared, err := restarted.SetAway(ctx, "bob", &clientpb.ChatSetAwayReq{})
	if err != nil || cleared.AwayMessage != "" {
		t.Fatalf("away not cleared: %+v %v", cleared, err)
	}
}

func TestChatInputValidationAndCaseSensitiveNames(t *testing.T) {
	f := newChatFixture(t)
	ctx := context.Background()
	channel := f.create(t, &clientpb.ChatCreateChannelReq{Name: "#validation"})
	f.create(t, &clientpb.ChatCreateChannelReq{Name: "#_incident"})
	for _, name := range []string{"", "#", "missing-prefix", "#has space", "#" + strings.Repeat("x", 64)} {
		_, err := f.service.CreateChannel(ctx, "alice", &clientpb.ChatCreateChannelReq{Name: name})
		requireCode(t, err, codes.InvalidArgument)
	}
	for _, req := range []*clientpb.ChatSendMessageReq{
		nil,
		{Body: "no target"},
		{ChannelID: channel.ID, OperatorName: "bob", Body: "both targets"},
		{ChannelID: channel.ID, Body: strings.Repeat("x", MaxMessageBytes+1)},
		{ChannelID: channel.ID, Body: "\x1b[31mcontrol"},
		{ChannelID: channel.ID, Body: string([]byte{0xff})},
		{ChannelID: channel.ID, Body: "   "},
		{ChannelID: channel.ID, Body: "unknown kind", Kind: clientpb.ChatMessageKind(999)},
	} {
		_, err := f.service.SendMessage(ctx, "alice", req)
		requireCode(t, err, codes.InvalidArgument)
	}
	_, err := f.service.SendMessage(ctx, "alice", &clientpb.ChatSendMessageReq{OperatorName: "ALICE", Body: "case"})
	requireCode(t, err, codes.NotFound)
	_, err = f.service.SendMessage(ctx, "alice", &clientpb.ChatSendMessageReq{OperatorName: "builder", Body: "service"})
	requireCode(t, err, codes.NotFound)
	_, err = f.service.CreateChannel(ctx, "builder", &clientpb.ChatCreateChannelReq{Name: "#builder"})
	requireCode(t, err, codes.NotFound)
	_, err = f.service.GetHistory(ctx, "alice", &clientpb.ChatHistoryReq{ChannelID: channel.ID, BeforeID: math.MaxUint64})
	requireCode(t, err, codes.InvalidArgument)
	_, err = f.service.GetHistory(ctx, "alice", &clientpb.ChatHistoryReq{ChannelID: channel.ID, AfterID: 1, BeforeID: 2})
	requireCode(t, err, codes.InvalidArgument)
	_, err = f.service.ListChannels(ctx, "alice", &clientpb.ChatListChannelsReq{Limit: 201})
	requireCode(t, err, codes.InvalidArgument)
	f.join(t, "bob", channel.ID)
	current := f.join(t, "Bob", channel.ID)
	if len(current.Members) != 3 {
		t.Fatalf("case-sensitive memberships conflated: %+v", current)
	}
}

func TestConcurrentMessageCommitsHaveOrderedUniqueIDs(t *testing.T) {
	f := newChatFixture(t)
	ctx := context.Background()
	channel := f.create(t, &clientpb.ChatCreateChannelReq{Name: "#concurrent"})
	var wg sync.WaitGroup
	failures := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := f.service.SendMessage(ctx, "alice", &clientpb.ChatSendMessageReq{ChannelID: channel.ID, Body: "concurrent"})
			failures <- err
		}()
	}
	wg.Wait()
	close(failures)
	for err := range failures {
		if err != nil {
			t.Fatal(err)
		}
	}
	history, err := f.service.GetHistory(ctx, "alice", &clientpb.ChatHistoryReq{ChannelID: channel.ID})
	if err != nil || len(history.Events) != 17 || len(f.deliveries) != 17 {
		t.Fatalf("concurrent history: %+v %v", history, err)
	}
	for i := 1; i < len(history.Events); i++ {
		if history.Events[i].ID <= history.Events[i-1].ID || f.deliveries[i].Event.ID != history.Events[i].ID {
			t.Fatal("commit/publication order mismatch")
		}
	}
}

func TestOwnershipCannotTransferToRevokedMember(t *testing.T) {
	f := newChatFixture(t)
	ctx := context.Background()
	channel := f.create(t, &clientpb.ChatCreateChannelReq{Name: "#owner"})
	f.join(t, "bob", channel.ID)
	if err := f.db.Where("name = ?", "bob").Delete(&models.Operator{}).Error; err != nil {
		t.Fatal(err)
	}
	err := f.service.SetMemberRole(ctx, "alice", &clientpb.ChatMemberActionReq{ChannelID: channel.ID, OperatorName: "bob", Role: clientpb.ChatRole_CHAT_ROLE_OWNER})
	requireCode(t, err, codes.NotFound)
	current, err := f.service.GetChannel(ctx, "alice", &clientpb.ChatChannelReq{ChannelID: channel.ID})
	if err != nil {
		t.Fatal(err)
	}
	if current.Members[0].OperatorName != "alice" || current.Members[0].Role != clientpb.ChatRole_CHAT_ROLE_OWNER {
		t.Fatalf("ownership changed on failed transfer: %+v", current)
	}
}

func TestChatQueriesDoNotLogMessageContents(t *testing.T) {
	f := newChatFixture(t)
	var output bytes.Buffer
	f.db = f.db.Session(&gorm.Session{Logger: logger.New(stdlog.New(&output, "", 0), logger.Config{LogLevel: logger.Info})})
	ctx := context.Background()
	channel := f.create(t, &clientpb.ChatCreateChannelReq{Name: "#quiet", Topic: "secret topic"})
	if _, err := f.service.SendMessage(ctx, "alice", &clientpb.ChatSendMessageReq{ChannelID: channel.ID, Body: "secret message"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.SetAway(ctx, "alice", &clientpb.ChatSetAwayReq{Message: "secret whereabouts"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.GetHistory(ctx, "alice", &clientpb.ChatHistoryReq{ChannelID: channel.ID}); err != nil {
		t.Fatal(err)
	}
	if output.Len() != 0 {
		t.Fatalf("chat SQL reached the configured server logger: %s", output.String())
	}
}

func TestVirtualServerSupportsOwnershipMessagesAndPresence(t *testing.T) {
	f := newChatFixture(t)
	ctx := context.Background()
	channel, err := f.service.CreateChannel(ctx, LocalServerName, &clientpb.ChatCreateChannelReq{Name: "#server-room"})
	if err != nil {
		t.Fatal(err)
	}
	if len(channel.Members) != 1 || channel.Members[0].OperatorName != LocalServerName || channel.Members[0].Role != clientpb.ChatRole_CHAT_ROLE_OWNER {
		t.Fatalf("server did not become channel owner: %+v", channel)
	}
	f.join(t, "alice", channel.ID)
	if err := f.service.SetMemberRole(ctx, LocalServerName, &clientpb.ChatMemberActionReq{ChannelID: channel.ID, OperatorName: "alice", Role: clientpb.ChatRole_CHAT_ROLE_OWNER}); err != nil {
		t.Fatal(err)
	}
	if err := f.service.SetMemberRole(ctx, "alice", &clientpb.ChatMemberActionReq{ChannelID: channel.ID, OperatorName: LocalServerName, Role: clientpb.ChatRole_CHAT_ROLE_OWNER}); err != nil {
		t.Fatalf("could not transfer ownership to virtual server: %v", err)
	}
	assertVirtualServerMessages(ctx, t, f)
	assertVirtualServerPresence(ctx, t, f)
}

func assertVirtualServerMessages(ctx context.Context, t *testing.T, f *chatFixture) {
	t.Helper()
	if _, err := f.service.SendMessage(ctx, "alice", &clientpb.ChatSendMessageReq{OperatorName: LocalServerName, Body: "hello server"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.SendMessage(ctx, LocalServerName, &clientpb.ChatSendMessageReq{OperatorName: "alice", Body: "hello operator"}); err != nil {
		t.Fatal(err)
	}
	history, err := f.service.GetHistory(ctx, LocalServerName, &clientpb.ChatHistoryReq{OperatorName: "alice"})
	if err != nil || len(history.GetEvents()) != 2 || history.Events[0].TargetName != LocalServerName || history.Events[1].ActorName != LocalServerName {
		t.Fatalf("server DM history: %+v, %v", history, err)
	}
}

func assertVirtualServerPresence(ctx context.Context, t *testing.T, f *chatFixture) {
	t.Helper()
	if _, err := f.service.SetAway(ctx, LocalServerName, &clientpb.ChatSetAwayReq{Message: "back soon"}); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.deliveries[len(f.deliveries)-1].Recipients, []string{"Bob", "alice", "bob", "carol", LocalServerName}) {
		t.Fatalf("virtual server missing from presence audience: %v", f.deliveries[len(f.deliveries)-1].Recipients)
	}
	restarted := New(func() *gorm.DB { return f.db }, nil)
	presence, err := restarted.GetPresence(ctx, "alice", &clientpb.ChatPresenceReq{OperatorName: LocalServerName})
	if err != nil || presence.OperatorName != LocalServerName || presence.AwayMessage != "back soon" {
		t.Fatalf("server presence was not persisted: %+v, %v", presence, err)
	}
	var tokens int64
	if err := f.db.Model(&models.Operator{}).Where("name = ?", LocalServerName).Count(&tokens).Error; err != nil || tokens != 0 {
		t.Fatalf("virtual server created an operator credential row: %d, %v", tokens, err)
	}
}
