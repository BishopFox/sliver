package rpc

import (
	"context"
	"testing"

	consts "github.com/bishopfox/sliver/client/constants"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/server/chat"
	"github.com/bishopfox/sliver/server/core"
	"github.com/bishopfox/sliver/server/db"
	"github.com/bishopfox/sliver/server/db/models"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func chatTestOperator(t *testing.T, prefix string) (*models.Operator, context.Context) {
	t.Helper()
	operator := &models.Operator{
		Name:  prefix + models.NewUUID().String(),
		Token: models.GenerateOperatorToken(), PermissionAll: true,
	}
	if err := db.Session().Create(operator).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Session().Delete(operator) })
	return operator, chat.WithOperator(contextWithCommonName(operator.Name), operator)
}

func cleanupChatChannel(t *testing.T, id string) {
	t.Helper()
	t.Cleanup(func() {
		db.Session().Where("channel_id = ?", id).Delete(&models.ChatEvent{})
		db.Session().Where("channel_id = ?", id).Delete(&models.ChatInvitation{})
		db.Session().Where("channel_id = ?", id).Delete(&models.ChatBan{})
		db.Session().Where("channel_id = ?", id).Delete(&models.ChatMember{})
		db.Session().Where("id = ?", id).Delete(&models.ChatChannel{})
	})
}

func TestChatRPCIdentityAndQueuedEventPrivacy(t *testing.T) {
	alice, aliceCtx := chatTestOperator(t, "chat-alice-")
	bob, bobCtx := chatTestOperator(t, "chat-bob-")
	_, outsiderCtx := chatTestOperator(t, "chat-outsider-")
	server := &Server{}
	channel, err := server.ChatCreateChannel(aliceCtx, &clientpb.ChatCreateChannelReq{
		Name: "#" + models.NewUUID().String(), Private: true, InviteOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	cleanupChatChannel(t, channel.ID)
	if _, err := server.ChatInvite(aliceCtx, &clientpb.ChatMemberActionReq{ChannelID: channel.ID, OperatorName: bob.Name}); err != nil {
		t.Fatal(err)
	}
	if _, err := server.ChatJoinChannel(bobCtx, &clientpb.ChatJoinChannelReq{ChannelID: channel.ID}); err != nil {
		t.Fatal(err)
	}
	message, err := server.ChatSendMessage(aliceCtx, &clientpb.ChatSendMessageReq{ChannelID: channel.ID, Body: "private message"})
	if err != nil {
		t.Fatal(err)
	}
	event := core.Event{EventType: consts.ChatEvent, Chat: message, ChatRecipients: []string{alice.Name, bob.Name}}
	if !chatEventVisible(aliceCtx, event) || !chatEventVisible(bobCtx, event) {
		t.Fatal("members cannot receive committed message")
	}
	if chatEventVisible(outsiderCtx, event) || chatEventVisible(context.Background(), event) {
		t.Fatal("private chat reached an unauthorized caller")
	}
	noAudience := event
	noAudience.ChatRecipients = nil
	if chatEventVisible(aliceCtx, noAudience) {
		t.Fatal("chat without an explicit audience was broadcast")
	}
	if _, err := server.ChatPartChannel(bobCtx, &clientpb.ChatPartChannelReq{ChannelID: channel.ID}); err != nil {
		t.Fatal(err)
	}
	if chatEventVisible(bobCtx, event) {
		t.Fatal("queued message reached a departed member")
	}
	if _, err := server.ChatGetHistory(bobCtx, &clientpb.ChatHistoryReq{ChannelID: channel.ID}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("departed history access: %v", err)
	}
	// A valid token for one account cannot be paired with another certificate.
	mismatch := chat.WithOperator(contextWithCommonName(bob.Name), alice)
	if _, err := server.ChatSendMessage(mismatch, &clientpb.ChatSendMessageReq{ChannelID: channel.ID, Body: "spoof"}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("mismatched identity: %v", err)
	}
	assertRevokedChatAccount(aliceCtx, t, server, alice, channel.ID, event)
}

func assertRevokedChatAccount(ctx context.Context, t *testing.T, server *Server, actor *models.Operator, channelID string, event core.Event) {
	t.Helper()
	// Removing the token record invalidates an already-created context too.
	if err := db.Session().Delete(actor).Error; err != nil {
		t.Fatal(err)
	}
	if chatEventVisible(ctx, event) {
		t.Fatal("deleted account received a queued message")
	}
	if _, err := server.ChatGetChannel(ctx, &clientpb.ChatChannelReq{ChannelID: channelID}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("deleted account access: %v", err)
	}
}

func TestChatRPCDirectMessageAudience(t *testing.T) {
	alice, aliceCtx := chatTestOperator(t, "chat-dm-alice-")
	bob, bobCtx := chatTestOperator(t, "chat-dm-bob-")
	carol, carolCtx := chatTestOperator(t, "chat-dm-carol-")
	t.Cleanup(func() { db.Session().Where("actor_name = ?", alice.Name).Delete(&models.ChatEvent{}) })
	server := &Server{}
	message, err := server.ChatSendMessage(aliceCtx, &clientpb.ChatSendMessageReq{OperatorName: bob.Name, Body: "DM"})
	if err != nil {
		t.Fatal(err)
	}
	event := core.Event{EventType: consts.ChatEvent, Chat: message, ChatRecipients: []string{alice.Name, bob.Name, carol.Name}}
	if !chatEventVisible(aliceCtx, event) || !chatEventVisible(bobCtx, event) {
		t.Fatal("DM participants cannot receive their message")
	}
	if chatEventVisible(carolCtx, event) {
		t.Fatal("DM content escaped participant authorization")
	}
	// A peer name selects the caller's own conversation with that peer.
	history, err := server.ChatGetHistory(carolCtx, &clientpb.ChatHistoryReq{OperatorName: bob.Name})
	if err != nil {
		t.Fatal(err)
	}
	if len(history.Events) != 0 {
		t.Fatal("third party read another operator's DM")
	}
	if err := db.Session().Model(bob).Update("permission_all", false).Error; err != nil {
		t.Fatal(err)
	}
	if chatEventVisible(bobCtx, event) {
		t.Fatal("restricted account received queued DM")
	}
}

func TestChatRPCLocalServerIdentityAndPrivateMembership(t *testing.T) {
	server := &Server{}
	localCtx := chat.WithLocalServer(context.Background())
	presence, err := server.ChatGetPresence(localCtx, &clientpb.ChatPresenceReq{})
	if err != nil || presence.OperatorName != chat.LocalServerName {
		t.Fatalf("trusted server could not enter chat: %+v, %v", presence, err)
	}
	_, aliceCtx := chatTestOperator(t, "chat-server-alice-")
	channel, err := server.ChatCreateChannel(aliceCtx, &clientpb.ChatCreateChannelReq{
		Name: "#" + models.NewUUID().String(), Private: true, InviteOnly: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	cleanupChatChannel(t, channel.ID)
	if _, err := server.ChatGetHistory(localCtx, &clientpb.ChatHistoryReq{ChannelID: channel.ID}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("local server bypassed private channel membership: %v", err)
	}
	if _, err := server.ChatInvite(aliceCtx, &clientpb.ChatMemberActionReq{ChannelID: channel.ID, OperatorName: chat.LocalServerName}); err != nil {
		t.Fatal(err)
	}
	if _, err := server.ChatJoinChannel(localCtx, &clientpb.ChatJoinChannelReq{ChannelID: channel.ID}); err != nil {
		t.Fatal(err)
	}
	message, err := server.ChatSendMessage(localCtx, &clientpb.ChatSendMessageReq{ChannelID: channel.ID, Body: "local server message"})
	if err != nil || message.ActorName != chat.LocalServerName {
		t.Fatalf("local server message identity: %+v, %v", message, err)
	}
	event := core.Event{EventType: consts.ChatEvent, Chat: message, ChatRecipients: []string{chat.LocalServerName}}
	if !chatEventVisible(localCtx, event) {
		t.Fatal("local server did not receive its channel event")
	}
	if _, err := server.ChatPartChannel(localCtx, &clientpb.ChatPartChannelReq{ChannelID: channel.ID}); err != nil {
		t.Fatal(err)
	}
	if chatEventVisible(localCtx, event) {
		t.Fatal("local server received queued private event after leaving")
	}
}

func TestChatRPCReservesServerNameAgainstRemoteAccounts(t *testing.T) {
	operator := &models.Operator{Name: chat.LocalServerName, Token: models.GenerateOperatorToken(), PermissionAll: true}
	if err := db.Session().Create(operator).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Session().Delete(operator) })
	ctx := chat.WithOperator(contextWithCommonName(operator.Name), operator)
	if _, err := (&Server{}).ChatGetPresence(ctx, &clientpb.ChatPresenceReq{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("remote server account impersonated local identity: %v", err)
	}
	if _, err := (&Server{}).ChatGetPresence(context.Background(), &clientpb.ChatPresenceReq{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("unmarked local context authenticated as server: %v", err)
	}
}
