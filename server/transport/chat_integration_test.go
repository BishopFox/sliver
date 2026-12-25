// Package transport provides authenticated operator RPC listeners.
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
	"google.golang.org/grpc/connectivity"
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
	conn := chatTestConnect(ctx, t,
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }),
		grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
			Certificates: []tls.Certificate{account.cert}, RootCAs: pool,
			ServerName: "multiplayer", MinVersion: tls.VersionTLS13,
		})),
	)
	return rpcpb.NewSliverRPCClient(conn), metadata.NewOutgoingContext(ctx, metadata.Pairs("authorization", "Bearer "+account.token))
}

type chatTestEventStream struct {
	events chan *clientpb.Event
	errors chan error
}

func chatTestEvents(ctx context.Context, t *testing.T, client rpcpb.SliverRPCClient) *chatTestEventStream {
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
	aliceEvents, bobEvents, outsiderEvents := chatTestEvents(aliceCtx, t, aliceClient), chatTestEvents(bobCtx, t, bobClient), chatTestEvents(outsiderCtx, t, outsiderClient)
	chatTestWaitReady(t, aliceEvents, bobEvents, outsiderEvents)
	message, err := aliceClient.ChatSendMessage(aliceCtx, &clientpb.ChatSendMessageReq{ChannelID: channel.ID, Body: "private channel message"})
	if err != nil {
		t.Fatalf("send channel message: %v", err)
	}
	marker := "chat-delivered-" + models.NewUUID().String()
	core.EventBroker.Publish(core.Event{EventType: marker})
	chatTestAssertDelivery(t, marker,
		map[string]*chatTestEventStream{"sender": aliceEvents, "member": bobEvents, "outsider": outsiderEvents},
		[]*clientpb.ChatEvent{{ID: message.ID, ActorName: alice.name, Body: "private channel message"}},
	)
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
	chatTestAssertDelivery(t, marker,
		map[string]*chatTestEventStream{"sender": aliceEvents, "recipient": bobEvents, "outsider": outsiderEvents},
		[]*clientpb.ChatEvent{{ID: direct.ID, ActorName: alice.name, TargetName: bob.name, Body: "private direct message"}},
	)
	chatTestRejectMismatchedIdentity(t, listener, alice, outsider, channel.ID)
}

func chatTestConnect(ctx context.Context, t *testing.T, options ...grpc.DialOption) *grpc.ClientConn {
	t.Helper()
	conn, err := grpc.NewClient("passthrough:///bufnet", options...)
	if err != nil {
		t.Fatalf("create chat connection: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	conn.Connect()
	for state := conn.GetState(); state != connectivity.Ready; state = conn.GetState() {
		if !conn.WaitForStateChange(ctx, state) {
			t.Fatalf("connect chat client: %v (last state %s)", ctx.Err(), state)
		}
	}
	return conn
}

func chatTestAssertDelivery(t *testing.T, marker string, streams map[string]*chatTestEventStream, expected []*clientpb.ChatEvent) {
	t.Helper()
	for label, stream := range streams {
		events := chatTestCollectUntil(t, stream, marker)
		if label == "outsider" {
			if len(events) != 0 {
				t.Fatalf("private chat events leaked to outsider: %v", events)
			}
			continue
		}
		if len(events) != len(expected) {
			t.Fatalf("%s received %d chat events, want %d", label, len(events), len(expected))
		}
		for i, event := range events {
			want := expected[i]
			if event.ID != want.ID || event.ActorName != want.ActorName || event.Body != want.Body || event.TargetName != want.TargetName {
				t.Fatalf("unexpected %s event %d: %v, want %v", label, i, event, want)
			}
		}
	}
}

func chatTestRejectMismatchedIdentity(t *testing.T, listener *bufconn.Listener, alice, outsider chatTestAccount, channelID string) {
	t.Helper()
	// Reusing an already-cached valid token with a different valid certificate
	// must not permit either chat mutation or private history access.
	mismatch := outsider
	mismatch.token = alice.token
	mismatchClient, mismatchCtx := chatTestClient(t, listener, mismatch)
	if _, err := mismatchClient.ChatSendMessage(mismatchCtx, &clientpb.ChatSendMessageReq{ChannelID: channelID, Body: "forged"}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("mismatched token and certificate accepted for chat: %v", err)
	}
	if _, err := mismatchClient.ChatGetHistory(mismatchCtx, &clientpb.ChatHistoryReq{ChannelID: channelID}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("mismatched identity read private history: %v", err)
	}
	builder := newChatTestAccount(t, false)
	builderClient, builderCtx := chatTestClient(t, listener, builder)
	if _, err := builderClient.ChatGetHistory(builderCtx, &clientpb.ChatHistoryReq{ChannelID: channelID}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("builder account accepted for chat: %v", err)
	}
}
