package transport

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	"github.com/bishopfox/sliver/server/certs"
	"github.com/bishopfox/sliver/server/core"
	"github.com/bishopfox/sliver/server/db"
	"github.com/bishopfox/sliver/server/db/models"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

func localChatTestClient(t *testing.T) (rpcpb.SliverRPCClient, context.Context) {
	t.Helper()
	server, listener, err := LocalListener()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Stop(); _ = listener.Close() })
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	conn := chatTestConnect(ctx, t,
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	return rpcpb.NewSliverRPCClient(conn), ctx
}

func chatTestMTLSListener(t *testing.T) *bufconn.Listener {
	t.Helper()
	certs.SetupCAs()
	listener := bufconn.Listen(2 * 1024 * 1024)
	server, err := StartMtlsClientServer(listener)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Stop(); _ = listener.Close() })
	return listener
}

func TestLocalServerChatSharesChannelsAndDirectMessagesWithOperators(t *testing.T) {
	listener := chatTestMTLSListener(t)
	account, outsider := newChatTestAccount(t, true), newChatTestAccount(t, true)
	operator, operatorCtx := chatTestClient(t, listener, account)
	other, otherCtx := chatTestClient(t, listener, outsider)
	local, localCtx := localChatTestClient(t)
	// Even metadata naming another operator cannot select the local actor.
	localCtx = metadata.AppendToOutgoingContext(localCtx, "operator", account.name)
	chatTestAssertServerIdentity(localCtx, t, local)
	channel, err := local.ChatCreateChannel(localCtx, &clientpb.ChatCreateChannelReq{
		Name: "#local-" + models.NewUUID().String(), Private: true, InviteOnly: true,
	})
	if err != nil {
		t.Fatalf("server creates channel: %v", err)
	}
	if _, err := local.ChatInvite(localCtx, &clientpb.ChatMemberActionReq{ChannelID: channel.ID, OperatorName: account.name}); err != nil {
		t.Fatal(err)
	}
	if _, err := operator.ChatJoinChannel(operatorCtx, &clientpb.ChatJoinChannelReq{ChannelID: channel.ID}); err != nil {
		t.Fatal(err)
	}
	localEvents := chatTestEvents(localCtx, t, local)
	operatorEvents := chatTestEvents(operatorCtx, t, operator)
	otherEvents := chatTestEvents(otherCtx, t, other)
	chatTestWaitReady(t, localEvents, operatorEvents, otherEvents)
	chatTestAssertServerPresence(operatorCtx, t, operator)
	var sent []*clientpb.ChatEvent
	for _, request := range []struct {
		client rpcpb.SliverRPCClient
		ctx    context.Context
		actor  string
		input  *clientpb.ChatSendMessageReq
	}{
		{local, localCtx, "server", &clientpb.ChatSendMessageReq{ChannelID: channel.ID, Body: "from the server console"}},
		{operator, operatorCtx, account.name, &clientpb.ChatSendMessageReq{ChannelID: channel.ID, Body: "from the remote operator"}},
		{local, localCtx, "server", &clientpb.ChatSendMessageReq{OperatorName: account.name, Body: "server direct message"}},
		{operator, operatorCtx, account.name, &clientpb.ChatSendMessageReq{OperatorName: "server", Body: "operator direct reply"}},
	} {
		event, err := request.client.ChatSendMessage(request.ctx, request.input)
		if err != nil || event.GetActorName() != request.actor || event.GetBody() != request.input.Body {
			t.Fatalf("send as %s: %v, %v", request.actor, event, err)
		}
		sent = append(sent, event)
	}
	marker := "local-chat-delivered-" + models.NewUUID().String()
	core.EventBroker.Publish(core.Event{EventType: marker})
	chatTestAssertDelivery(t, marker,
		map[string]*chatTestEventStream{"local": localEvents, "operator": operatorEvents, "outsider": otherEvents}, sent,
	)
	chatTestAssertHistory(t, sent, []chatTestHistoryRequest{
		{local, localCtx, &clientpb.ChatHistoryReq{ChannelID: channel.ID, AfterID: sent[0].ID - 1}, 0},
		{operator, operatorCtx, &clientpb.ChatHistoryReq{ChannelID: channel.ID, AfterID: sent[0].ID - 1}, 0},
		{local, localCtx, &clientpb.ChatHistoryReq{OperatorName: account.name}, 2},
		{operator, operatorCtx, &clientpb.ChatHistoryReq{OperatorName: "server"}, 2},
	})
}

func TestLocalServerChatObeysChannelMembershipAndModeration(t *testing.T) {
	listener := chatTestMTLSListener(t)
	account := newChatTestAccount(t, true)
	operator, operatorCtx := chatTestClient(t, listener, account)
	local, localCtx := localChatTestClient(t)
	localEvents := chatTestEvents(localCtx, t, local)
	chatTestWaitReady(t, localEvents)
	channel, err := operator.ChatCreateChannel(operatorCtx, &clientpb.ChatCreateChannelReq{
		Name: "#restricted-" + models.NewUUID().String(), Private: true, InviteOnly: true, Moderated: true, TopicRestricted: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := operator.ChatSendMessage(operatorCtx, &clientpb.ChatSendMessageReq{ChannelID: channel.ID, Body: "members only"}); err != nil {
		t.Fatal(err)
	}
	chatTestAssertUnjoinedServer(localCtx, t, local, localEvents, channel.ID)
	if _, err := operator.ChatInvite(operatorCtx, &clientpb.ChatMemberActionReq{ChannelID: channel.ID, OperatorName: "server"}); err != nil {
		t.Fatalf("invite virtual server identity: %v", err)
	}
	if _, err := local.ChatJoinChannel(localCtx, &clientpb.ChatJoinChannelReq{ChannelID: channel.ID}); err != nil {
		t.Fatalf("server joins with invitation: %v", err)
	}
	if _, err := local.ChatSendMessage(localCtx, &clientpb.ChatSendMessageReq{ChannelID: channel.ID, Body: "not voiced"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("server bypassed moderation: %v", err)
	}
	topic := "unauthorized topic"
	if _, err := local.ChatUpdateChannel(localCtx, &clientpb.ChatUpdateChannelReq{ChannelID: channel.ID, Topic: &topic}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("server bypassed restricted topic: %v", err)
	}
	if _, err := operator.ChatSetMemberRole(operatorCtx, &clientpb.ChatMemberActionReq{ChannelID: channel.ID, OperatorName: "server", Role: clientpb.ChatRole_CHAT_ROLE_VOICE}); err != nil {
		t.Fatal(err)
	}
	if _, err := local.ChatSendMessage(localCtx, &clientpb.ChatSendMessageReq{ChannelID: channel.ID, Body: "voiced server"}); err != nil {
		t.Fatalf("voiced server cannot send: %v", err)
	}
	if _, err := operator.ChatBan(operatorCtx, &clientpb.ChatMemberActionReq{ChannelID: channel.ID, OperatorName: "server"}); err != nil {
		t.Fatal(err)
	}
	if _, err := local.ChatGetHistory(localCtx, &clientpb.ChatHistoryReq{ChannelID: channel.ID}); status.Code(err) != codes.PermissionDenied && status.Code(err) != codes.NotFound {
		t.Fatalf("banned server retained private history access: %v", err)
	}
}

func TestRemoteOperatorCannotClaimReservedServerChatIdentity(t *testing.T) {
	listener := chatTestMTLSListener(t)
	reserved := newNamedChatTestAccount(t, "server", true)
	remote, remoteCtx := chatTestClient(t, listener, reserved)
	if _, err := remote.ChatGetPresence(remoteCtx, &clientpb.ChatPresenceReq{}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("remote server certificate acquired local identity: %v", err)
	}
	if _, err := remote.ChatCreateChannel(remoteCtx, &clientpb.ChatCreateChannelReq{Name: "#forged-" + models.NewUUID().String()}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("remote server certificate mutated chat: %v", err)
	}
	remoteEvents := chatTestEvents(remoteCtx, t, remote)
	chatTestWaitReady(t, remoteEvents)
	account := newChatTestAccount(t, true)
	operator, operatorCtx := chatTestClient(t, listener, account)
	spoofCtx := metadata.AppendToOutgoingContext(operatorCtx, "operator", "server", "transport", "local", "x-sliver-local-server", "true")
	self, err := operator.ChatGetPresence(spoofCtx, &clientpb.ChatPresenceReq{})
	if err != nil || self.GetOperatorName() != account.name {
		t.Fatalf("metadata replaced operator identity: %v, %v", self, err)
	}
	unauthenticated := metadata.NewOutgoingContext(operatorCtx, metadata.Pairs("operator", "server", "transport", "local", "x-sliver-local-server", "true"))
	if _, err := operator.ChatGetPresence(unauthenticated, &clientpb.ChatPresenceReq{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("metadata substituted for local transport authentication: %v", err)
	}
	// A remote reserved-name event stream cannot impersonate local presence.
	deadline := time.Now().Add(2 * time.Second)
	for {
		presence, err := operator.ChatGetPresence(operatorCtx, &clientpb.ChatPresenceReq{OperatorName: "server"})
		if err != nil {
			t.Fatal(err)
		}
		if !presence.Online {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("remote reserved-name event stream made local server appear online")
		}
		time.Sleep(10 * time.Millisecond)
	}
	local, localCtx := localChatTestClient(t)
	secret, err := local.ChatSendMessage(localCtx, &clientpb.ChatSendMessageReq{OperatorName: account.name, Body: "reserved identity private message"})
	if err != nil {
		t.Fatal(err)
	}
	marker := "reserved-server-hidden-" + models.NewUUID().String()
	core.EventBroker.Publish(core.Event{EventType: marker})
	if events := chatTestCollectUntil(t, remoteEvents, marker); len(events) != 0 {
		t.Fatalf("reserved remote account received local server chat: %v", events)
	}
	if _, err := remote.ChatGetHistory(remoteCtx, &clientpb.ChatHistoryReq{OperatorName: account.name, AfterID: secret.ID - 1}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("reserved remote account read local server history: %v", err)
	}
}

func chatTestAssertServerIdentity(localCtx context.Context, t *testing.T, local rpcpb.SliverRPCClient) {
	t.Helper()
	self, err := local.ChatGetPresence(localCtx, &clientpb.ChatPresenceReq{})
	if err != nil || self.GetOperatorName() != "server" {
		t.Fatalf("local identity: %v, %v", self, err)
	}
	var serverAccounts int64
	if err := db.Session().Model(&models.Operator{}).Where("name = ?", "server").Count(&serverAccounts).Error; err != nil {
		t.Fatal(err)
	}
	if serverAccounts != 0 {
		t.Fatal("local chat required or created a server operator account")
	}
}

func chatTestAssertServerPresence(operatorCtx context.Context, t *testing.T, operator rpcpb.SliverRPCClient) {
	t.Helper()
	presence, err := operator.ChatGetPresence(operatorCtx, &clientpb.ChatPresenceReq{OperatorName: "server"})
	if err != nil || !presence.GetOnline() {
		t.Fatalf("local event stream did not make server online: %v, %v", presence, err)
	}
	operators, err := operator.GetOperators(operatorCtx, &commonpb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	serverEntries := 0
	for _, entry := range operators.Operators {
		if entry.Name == "server" && entry.Online {
			serverEntries++
		}
	}
	if serverEntries != 1 {
		t.Fatalf("operator discovery returned %d online server entries", serverEntries)
	}
}

type chatTestHistoryRequest struct {
	client rpcpb.SliverRPCClient
	ctx    context.Context
	input  *clientpb.ChatHistoryReq
	first  int
}

func chatTestAssertHistory(t *testing.T, sent []*clientpb.ChatEvent, requests []chatTestHistoryRequest) {
	t.Helper()
	for _, request := range requests {
		history, err := request.client.ChatGetHistory(request.ctx, request.input)
		if err != nil || len(history.GetEvents()) != 2 || history.Events[0].ID != sent[request.first].ID || history.Events[1].ID != sent[request.first+1].ID {
			t.Fatalf("server/operator persisted history mismatch: %v, %v", history, err)
		}
	}
}

func chatTestAssertUnjoinedServer(localCtx context.Context, t *testing.T, local rpcpb.SliverRPCClient, localEvents *chatTestEventStream, channelID string) {
	t.Helper()
	marker := "local-chat-hidden-" + models.NewUUID().String()
	core.EventBroker.Publish(core.Event{EventType: marker})
	if events := chatTestCollectUntil(t, localEvents, marker); len(events) != 0 {
		t.Fatalf("unjoined server received private channel events: %v", events)
	}
	if _, err := local.ChatGetHistory(localCtx, &clientpb.ChatHistoryReq{ChannelID: channelID}); status.Code(err) != codes.PermissionDenied && status.Code(err) != codes.NotFound {
		t.Fatalf("unjoined server read private history: %v", err)
	}
	if _, err := local.ChatJoinChannel(localCtx, &clientpb.ChatJoinChannelReq{ChannelID: channelID}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("server bypassed invitation requirement: %v", err)
	}
}
