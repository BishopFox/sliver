package transport

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"net"
	"testing"
	"time"

	consts "github.com/bishopfox/sliver/client/constants"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	"github.com/bishopfox/sliver/server/certs"
	"github.com/bishopfox/sliver/server/core"
	"github.com/bishopfox/sliver/server/db"
	"github.com/bishopfox/sliver/server/db/models"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
)

type chatTestAccount struct {
	name  string
	token string
	cert  tls.Certificate
}

func newChatTestAccount(t *testing.T, permissionAll bool) chatTestAccount {
	t.Helper()
	return newNamedChatTestAccount(t, "chat-"+models.NewUUID().String(), permissionAll)
}

func newNamedChatTestAccount(t *testing.T, name string, permissionAll bool) chatTestAccount {
	t.Helper()
	account := chatTestAccount{name: name, token: models.GenerateOperatorToken()}
	digest := sha256.Sum256([]byte(account.token))
	operator := &models.Operator{Name: account.name, Token: hex.EncodeToString(digest[:]), PermissionAll: permissionAll, PermissionBuilder: !permissionAll}
	if err := db.Session().Create(operator).Error; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Session().Where("id = ?", operator.ID).Delete(&models.Operator{}).Error; err != nil {
			t.Errorf("remove chat test operator: %v", err)
		}
		ClearTokenCache()
		if err := certs.OperatorClientRemoveCertificate(account.name); err != nil {
			t.Errorf("remove chat test certificate: %v", err)
		}
	})
	certPEM, keyPEM, err := certs.OperatorClientGenerateCertificate(account.name)
	if err != nil {
		t.Fatal(err)
	}
	account.cert, err = tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return account
}

func chatTestClient(t *testing.T, listener *bufconn.Listener, account chatTestAccount) (rpcpb.SliverRPCClient, context.Context) {
	t.Helper()
	ca, _, err := certs.GetCertificateAuthority(certs.OperatorCA)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	t.Cleanup(cancel)
	conn, err := grpc.DialContext(ctx, "bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
		grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
			Certificates: []tls.Certificate{account.cert}, RootCAs: pool,
			ServerName: "multiplayer", MinVersion: tls.VersionTLS13,
		})),
		grpc.WithBlock(),
	)
	if err != nil {
		t.Fatalf("connect operator over mTLS: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return rpcpb.NewSliverRPCClient(conn), metadata.NewOutgoingContext(ctx, metadata.Pairs("authorization", "Bearer "+account.token))
}

type chatTestEventStream struct {
	events chan *clientpb.Event
	errors chan error
}

func chatTestEvents(t *testing.T, client rpcpb.SliverRPCClient, ctx context.Context) *chatTestEventStream {
	t.Helper()
	stream, err := client.Events(ctx, &commonpb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	collector := &chatTestEventStream{events: make(chan *clientpb.Event, 128), errors: make(chan error, 1)}
	go func() {
		for {
			event, err := stream.Recv()
			if err != nil {
				collector.errors <- err
				return
			}
			select {
			case collector.events <- event:
			case <-ctx.Done():
				return
			}
		}
	}()
	return collector
}

func chatTestWaitReady(t *testing.T, streams ...*chatTestEventStream) {
	t.Helper()
	for _, stream := range streams {
		marker := "chat-ready-" + models.NewUUID().String()
		ticker := time.NewTicker(10 * time.Millisecond)
		timeout := time.NewTimer(5 * time.Second)
		ready := false
		for !ready {
			select {
			case <-ticker.C:
				core.EventBroker.Publish(core.Event{EventType: marker})
			case event := <-stream.events:
				ready = event.EventType == marker
			case err := <-stream.errors:
				t.Fatalf("event stream failed before subscription: %v", err)
			case <-timeout.C:
				t.Fatal("event stream did not become ready")
			}
		}
		ticker.Stop()
		timeout.Stop()
	}
}

func chatTestCollectUntil(t *testing.T, stream *chatTestEventStream, marker string) []*clientpb.ChatEvent {
	t.Helper()
	timeout := time.NewTimer(5 * time.Second)
	defer timeout.Stop()
	var events []*clientpb.ChatEvent
	for {
		select {
		case event := <-stream.events:
			if event.EventType == marker {
				return events
			}
			if event.EventType == consts.ChatEvent {
				if event.Chat == nil {
					t.Fatal("chat event is missing its typed payload")
				}
				if len(event.Data) != 0 {
					t.Fatal("chat payload was duplicated into generic event data")
				}
				events = append(events, event.Chat)
			}
		case err := <-stream.errors:
			t.Fatalf("event stream failed: %v", err)
		case <-timeout.C:
			t.Fatal("event stream did not reach marker")
		}
	}
}

func TestChatMTLSIdentityHistoryAndPrivateEventIsolation(t *testing.T) {
	certs.SetupCAs()
	listener := bufconn.Listen(2 * 1024 * 1024)
	server, err := StartMtlsClientServer(listener)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { server.Stop(); _ = listener.Close() })
	alice, bob, outsider := newChatTestAccount(t, true), newChatTestAccount(t, true), newChatTestAccount(t, true)
	aliceClient, aliceCtx := chatTestClient(t, listener, alice)
	bobClient, bobCtx := chatTestClient(t, listener, bob)
	outsiderClient, outsiderCtx := chatTestClient(t, listener, outsider)
	channel, err := aliceClient.ChatCreateChannel(aliceCtx, &clientpb.ChatCreateChannelReq{
		Name: "#chat-" + models.NewUUID().String(), Private: true, InviteOnly: true,
	})
	if err != nil {
		t.Fatalf("create private channel: %v", err)
	}
	if _, err := aliceClient.ChatInvite(aliceCtx, &clientpb.ChatMemberActionReq{ChannelID: channel.ID, OperatorName: bob.name}); err != nil {
		t.Fatalf("invite operator: %v", err)
	}
	if _, err := bobClient.ChatJoinChannel(bobCtx, &clientpb.ChatJoinChannelReq{ChannelID: channel.ID}); err != nil {
		t.Fatalf("join invited channel: %v", err)
	}
	aliceEvents, bobEvents, outsiderEvents := chatTestEvents(t, aliceClient, aliceCtx), chatTestEvents(t, bobClient, bobCtx), chatTestEvents(t, outsiderClient, outsiderCtx)
	chatTestWaitReady(t, aliceEvents, bobEvents, outsiderEvents)
	message, err := aliceClient.ChatSendMessage(aliceCtx, &clientpb.ChatSendMessageReq{ChannelID: channel.ID, Body: "private channel message"})
	if err != nil {
		t.Fatalf("send channel message: %v", err)
	}
	marker := "chat-delivered-" + models.NewUUID().String()
	core.EventBroker.Publish(core.Event{EventType: marker})
	for label, stream := range map[string]*chatTestEventStream{"sender": aliceEvents, "member": bobEvents, "outsider": outsiderEvents} {
		events := chatTestCollectUntil(t, stream, marker)
		if label == "outsider" {
			if len(events) != 0 {
				t.Fatalf("private channel events leaked to outsider: %v", events)
			}
		} else if len(events) != 1 || events[0].ID != message.ID || events[0].ActorName != alice.name || events[0].Body != "private channel message" {
			t.Fatalf("unexpected %s events: %v", label, events)
		}
	}
	history, err := bobClient.ChatGetHistory(bobCtx, &clientpb.ChatHistoryReq{ChannelID: channel.ID, AfterID: message.ID - 1, Limit: 10})
	if err != nil || len(history.GetEvents()) != 1 || history.Events[0].ID != message.ID {
		t.Fatalf("member cannot recover persisted message: %v, %v", history, err)
	}
	if _, err := outsiderClient.ChatGetHistory(outsiderCtx, &clientpb.ChatHistoryReq{ChannelID: channel.ID}); status.Code(err) != codes.NotFound && status.Code(err) != codes.PermissionDenied {
		t.Fatalf("outsider history access was not denied: %v", err)
	}
	direct, err := aliceClient.ChatSendMessage(aliceCtx, &clientpb.ChatSendMessageReq{OperatorName: bob.name, Body: "private direct message"})
	if err != nil {
		t.Fatal(err)
	}
	marker = "chat-direct-" + models.NewUUID().String()
	core.EventBroker.Publish(core.Event{EventType: marker})
	for label, stream := range map[string]*chatTestEventStream{"sender": aliceEvents, "recipient": bobEvents, "outsider": outsiderEvents} {
		events := chatTestCollectUntil(t, stream, marker)
		if label == "outsider" {
			if len(events) != 0 {
				t.Fatalf("direct message leaked to outsider: %v", events)
			}
		} else if len(events) != 1 || events[0].ID != direct.ID || events[0].ActorName != alice.name || events[0].TargetName != bob.name {
			t.Fatalf("unexpected %s direct events: %v", label, events)
		}
	}
	// Reusing an already-cached valid token with a different valid certificate
	// must not permit either chat mutation or private history access.
	mismatch := outsider
	mismatch.token = alice.token
	mismatchClient, mismatchCtx := chatTestClient(t, listener, mismatch)
	if _, err := mismatchClient.ChatSendMessage(mismatchCtx, &clientpb.ChatSendMessageReq{ChannelID: channel.ID, Body: "forged"}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("mismatched token and certificate accepted for chat: %v", err)
	}
	if _, err := mismatchClient.ChatGetHistory(mismatchCtx, &clientpb.ChatHistoryReq{ChannelID: channel.ID}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("mismatched identity read private history: %v", err)
	}
	builder := newChatTestAccount(t, false)
	builderClient, builderCtx := chatTestClient(t, listener, builder)
	if _, err := builderClient.ChatGetHistory(builderCtx, &clientpb.ChatHistoryReq{ChannelID: channel.ID}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("builder account accepted for chat: %v", err)
	}
}
