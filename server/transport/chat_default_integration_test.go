package transport

import (
	"context"
	"testing"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	"github.com/bishopfox/sliver/server/core"
	"github.com/bishopfox/sliver/server/db"
	"github.com/bishopfox/sliver/server/db/models"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

func TestChatMTLSDefaultEnrollmentAndReconnect(t *testing.T) {
	listener := chatTestMTLSListener(t)
	alice, bob := newChatTestAccount(t, true), newChatTestAccount(t, true)
	aliceClient, aliceCtx := chatTestClient(t, listener, alice)
	bobClient, bobCtx := chatTestClient(t, listener, bob)
	cleanupDefaultChatTest(t, alice.name, bob.name)

	opened, err := aliceClient.ChatOpen(aliceCtx, &commonpb.Empty{})
	if err != nil || opened.GetDefaultChannel().GetName() != "#default" {
		t.Fatalf("first chat open: %v, %v", opened, err)
	}
	channelID := opened.DefaultChannel.ID
	assertDefaultRoles(t, opened.DefaultChannel, alice.name)
	aliceEvents := chatTestEvents(aliceCtx, t, aliceClient)
	chatTestWaitReady(t, aliceEvents)
	joined, err := bobClient.ChatOpen(bobCtx, &commonpb.Empty{})
	if err != nil || joined.GetDefaultChannel().GetID() != channelID {
		t.Fatalf("second operator opened another default: %v, %v", joined, err)
	}
	marker := "chat-default-joined-" + models.NewUUID().String()
	core.EventBroker.Publish(core.Event{EventType: marker})
	events := chatTestCollectUntil(t, aliceEvents, marker)
	if len(events) != 1 || events[0].Type != clientpb.ChatEventType_CHAT_EVENT_TYPE_JOIN || events[0].ActorName != bob.name {
		t.Fatalf("automatic join did not use the event stream: %v", events)
	}
	if _, err := bobClient.ChatPartChannel(bobCtx, &clientpb.ChatPartChannelReq{ChannelID: channelID}); err != nil {
		t.Fatalf("ordinary default member cannot leave: %v", err)
	}
	reconnected, reconnectCtx := chatTestClient(t, listener, bob)
	opened, err = reconnected.ChatOpen(reconnectCtx, &commonpb.Empty{})
	if err != nil || opened.GetDefaultChannel() != nil {
		t.Fatalf("reconnect undid explicit part: %v, %v", opened, err)
	}
	if _, err := reconnected.ChatGetHistory(reconnectCtx, &clientpb.ChatHistoryReq{ChannelID: channelID}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("parted operator retained channel access: %v", err)
	}
	assertDefaultOpenIdentity(t, listener, alice, bob)
}

func assertDefaultRoles(t *testing.T, channel *clientpb.ChatChannel, actor string) {
	t.Helper()
	roles := map[string]clientpb.ChatRole{}
	for _, member := range channel.Members {
		roles[member.OperatorName] = member.Role
	}
	role, joined := roles[actor]
	if roles["server"] != clientpb.ChatRole_CHAT_ROLE_OWNER || !joined || role != clientpb.ChatRole_CHAT_ROLE_MEMBER {
		t.Fatalf("default ownership: %v", roles)
	}
	if channel.Private || channel.InviteOnly || channel.Moderated || channel.ReadState == nil {
		t.Fatalf("default settings/read state: %v", channel)
	}
}

func assertDefaultOpenIdentity(t *testing.T, listener *bufconn.Listener, certificate, token chatTestAccount) {
	t.Helper()
	client, ctx := chatTestClient(t, listener, certificate)
	mismatch := metadata.NewOutgoingContext(ctx, metadata.Pairs("authorization", "Bearer "+token.token))
	if _, err := client.ChatOpen(mismatch, &commonpb.Empty{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("certificate/token mismatch opened chat: %v", err)
	}
	builder := newChatTestAccount(t, false)
	restricted, restrictedCtx := chatTestClient(t, listener, builder)
	if _, err := restricted.ChatOpen(restrictedCtx, &commonpb.Empty{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("restricted account opened chat: %v", err)
	}
}

func cleanupDefaultChatTest(t *testing.T, names ...string) {
	t.Helper()
	var existing int64
	if err := db.Session().Model(&models.ChatChannel{}).Where("name = ?", "#default").Count(&existing).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, name := range names {
			db.Session().Where("operator_name = ?", name).Delete(&models.ChatPresence{})
			db.Session().Where("operator_name = ?", name).Delete(&models.ChatMember{})
		}
		if existing != 0 {
			return
		}
		var channel models.ChatChannel
		if err := db.Session().Where("name = ?", "#default").First(&channel).Error; err != nil {
			return
		}
		db.Session().Where("channel_id = ?", channel.ID).Delete(&models.ChatEvent{})
		db.Session().Where("channel_id = ?", channel.ID).Delete(&models.ChatMember{})
		db.Session().Where("id = ?", channel.ID).Delete(&models.ChatChannel{})
	})
}

func TestLocalChatOpensDefaultWithTrustedServerIdentity(t *testing.T) {
	cleanupDefaultChatTest(t)
	local, ctx := localChatTestClient(t)
	var old models.ChatPresence
	existed := db.Session().Where("operator_name = ?", "server").First(&old).Error == nil
	t.Cleanup(func() {
		if existed {
			db.Session().Save(&old)
		} else {
			db.Session().Where("operator_name = ?", "server").Delete(&models.ChatPresence{})
		}
	})
	opened, err := local.ChatOpen(ctx, &commonpb.Empty{})
	if err != nil || opened.GetDefaultChannel().GetName() != "#default" {
		t.Fatalf("local default chat: %v, %v", opened, err)
	}
	assertLocalDefaultOwner(ctx, t, local, opened.DefaultChannel)
}

func assertLocalDefaultOwner(ctx context.Context, t *testing.T, client rpcpb.SliverRPCClient, channel *clientpb.ChatChannel) {
	t.Helper()
	for _, member := range channel.Members {
		if member.OperatorName == "server" && member.Role == clientpb.ChatRole_CHAT_ROLE_OWNER {
			if _, err := client.ChatSendMessage(ctx, &clientpb.ChatSendMessageReq{ChannelID: channel.ID, Body: "default channel from local server"}); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatal("local server does not own the automatically created default")
}
