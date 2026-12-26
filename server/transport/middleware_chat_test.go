package transport

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	"github.com/bishopfox/sliver/server/chat"
	"google.golang.org/protobuf/proto"
)

func TestChatPayloadAndAuditPrivacy(t *testing.T) {
	unary, stream := serverConfig.Logs.GRPCUnaryPayloads, serverConfig.Logs.GRPCStreamPayloads
	serverConfig.Logs.GRPCUnaryPayloads, serverConfig.Logs.GRPCStreamPayloads = true, true
	t.Cleanup(func() {
		serverConfig.Logs.GRPCUnaryPayloads, serverConfig.Logs.GRPCStreamPayloads = unary, stream
	})
	for _, tc := range []struct {
		method string
		req    proto.Message
	}{
		{"ChatSendMessage", &clientpb.ChatSendMessageReq{OperatorName: "private-recipient", Body: "secret-message"}},
		{"ChatCreateChannel", &clientpb.ChatCreateChannelReq{Name: "#secret-channel", Topic: "secret-topic"}},
		{"ChatUpdateChannel", &clientpb.ChatUpdateChannelReq{ChannelID: "private-channel"}},
		{"ChatInvite", &clientpb.ChatMemberActionReq{ChannelID: "private-channel", OperatorName: "private-invitee", Reason: "secret-reason"}},
		{"ChatGetHistory", &clientpb.ChatHistoryReq{OperatorName: "private-recipient"}},
	} {
		t.Run(tc.method, func(t *testing.T) {
			method := "/rpcpb.SliverRPC/" + tc.method
			if deciderUnary(context.Background(), method, tc.req) {
				t.Fatal("private chat RPC payload logging enabled")
			}
			original := proto.Clone(tc.req)
			sanitized := sanitizeAuditRequest(method, tc.req)
			if _, ok := sanitized.(*commonpb.Empty); !ok {
				t.Fatalf("chat audit request not redacted: %T", sanitized)
			}
			encoded, err := json.Marshal(sanitized)
			if err != nil || strings.Contains(string(encoded), "secret") || strings.Contains(string(encoded), "private") {
				t.Fatalf("chat audit contains private content: %s, %v", encoded, err)
			}
			if !proto.Equal(tc.req, original) {
				t.Fatal("audit sanitization mutated the handler request")
			}
		})
	}
	if deciderStream(context.Background(), rpcpb.SliverRPC_Events_FullMethodName, nil) {
		t.Fatal("Events stream payload logging exposes private chat events")
	}
}

func TestLocalServerAuthenticationInstallsTrustedChatIdentity(t *testing.T) {
	ctx, err := serverAuthFunc(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if name, err := chat.OperatorName(ctx); err != nil || name != chat.LocalServerName || !chat.IsLocalServer(ctx) {
		t.Fatalf("local console chat identity missing: %q, %v", name, err)
	}
	if ctx.Value(Transport) != "local" || ctx.Value(Operator) != chat.LocalServerName {
		t.Fatal("local middleware identity differs from chat identity")
	}
}
