package transport

import (
	"context"
	"testing"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	"github.com/bishopfox/sliver/server/certs"
	"github.com/bishopfox/sliver/server/core"
	"github.com/bishopfox/sliver/server/db"
	"github.com/bishopfox/sliver/server/db/models"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

func TestChatMTLSPrivateReadSyncAndSearch(t *testing.T) {
	certs.SetupCAs()
	listener := bufconn.Listen(2 * 1024 * 1024)
	server, err := StartMtlsClientServer(listener)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Stop(); _ = listener.Close() })
	alice, bob := newChatTestAccount(t, true), newChatTestAccount(t, true)
	aliceClient, aliceCtx := chatTestClient(t, listener, alice)
	bobClient, bobCtx := chatTestClient(t, listener, bob)
	bobOtherClient, bobOtherCtx := chatTestClient(t, listener, bob)
	t.Cleanup(func() {
		db.Session().Where("actor_name = ?", alice.name).Delete(&models.ChatEvent{})
		db.Session().Where("operator_name = ?", bob.name).Delete(&models.ChatReadState{})
	})
	message, err := aliceClient.ChatSendMessage(aliceCtx, &clientpb.ChatSendMessageReq{OperatorName: bob.name, Body: "literal 100%_read"})
	if err != nil {
		t.Fatal(err)
	}
	aliceEvents := chatTestEvents(aliceCtx, t, aliceClient)
	bobEvents := chatTestEvents(bobCtx, t, bobClient)
	bobOtherEvents := chatTestEvents(bobOtherCtx, t, bobOtherClient)
	chatTestWaitReady(t, aliceEvents, bobEvents, bobOtherEvents)
	state, err := bobClient.ChatMarkRead(bobCtx, &clientpb.ChatMarkReadReq{OperatorName: alice.name, ThroughID: message.ID})
	if err != nil || state.GetLastReadID() != message.ID || state.GetUnreadCount() != 0 {
		t.Fatalf("read acknowledgement: %v, %v", state, err)
	}
	marker := "chat-read-synced-" + models.NewUUID().String()
	core.EventBroker.Publish(core.Event{EventType: marker})
	assertMTLSReadEvents(t, marker, message.ID, alice.name, bob.name, aliceEvents, bobEvents, bobOtherEvents)
	assertMTLSReadSearch(bobOtherCtx, t, bobOtherClient, alice.name, message.ID)
	assertMTLSReadIsolation(t, listener, message.ID, alice.name)
}

func assertMTLSReadEvents(t *testing.T, marker string, messageID uint64, peer, actor string, sender, reader, otherReader *chatTestEventStream) {
	t.Helper()
	if events := chatTestCollectUntil(t, sender, marker); len(events) != 0 {
		t.Fatalf("read receipt leaked to message sender: %v", events)
	}
	for _, stream := range []*chatTestEventStream{reader, otherReader} {
		events := chatTestCollectUntil(t, stream, marker)
		if len(events) != 1 {
			t.Fatalf("expected one private read update: %v", events)
		}
		event := events[0]
		if event.Type != clientpb.ChatEventType_CHAT_EVENT_TYPE_READ_STATE || event.ID != 0 || event.ActorName != actor || event.TargetName != peer {
			t.Fatalf("read update identity: %v", event)
		}
		if event.GetReadState().GetLastReadID() != messageID {
			t.Fatalf("second client did not receive private read state: %v", event)
		}
	}
}

func assertMTLSReadSearch(ctx context.Context, t *testing.T, client rpcpb.SliverRPCClient, peer string, messageID uint64) {
	t.Helper()
	history, err := client.ChatGetHistory(ctx, &clientpb.ChatHistoryReq{OperatorName: peer})
	if err != nil || history.GetReadState().GetLastReadID() != messageID || len(history.GetEvents()) != 1 {
		t.Fatalf("persistent read state/history: %v, %v", history, err)
	}
	results, err := client.ChatSearch(ctx, &clientpb.ChatSearchReq{OperatorName: peer, Query: "100%_", ActorName: peer})
	if err != nil || len(results.GetEvents()) != 1 || results.Events[0].ID != messageID {
		t.Fatalf("authorized literal history search: %v, %v", results, err)
	}
}

func assertMTLSReadIsolation(t *testing.T, listener *bufconn.Listener, messageID uint64, peer string) {
	t.Helper()
	account := newChatTestAccount(t, true)
	client, ctx := chatTestClient(t, listener, account)
	results, err := client.ChatSearch(ctx, &clientpb.ChatSearchReq{Query: "100%_"})
	if err != nil || len(results.GetEvents()) != 0 {
		t.Fatalf("search leaked another conversation: %v, %v", results, err)
	}
	_, err = client.ChatMarkRead(ctx, &clientpb.ChatMarkReadReq{OperatorName: peer, ThroughID: messageID})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("foreign direct cursor accepted: %v", err)
	}
}
