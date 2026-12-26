package chat

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type backendRPCStub struct {
	rpcpb.SliverRPCClient
	calls        []string
	lastSend     *clientpb.ChatSendMessageReq
	lastCreate   *clientpb.ChatCreateChannelReq
	lastUpdate   *clientpb.ChatUpdateChannelReq
	lastMember   *clientpb.ChatMemberActionReq
	lastPart     *clientpb.ChatPartChannelReq
	lastHistory  *clientpb.ChatHistoryReq
	lastAway     *clientpb.ChatSetAwayReq
	lastPresence *clientpb.ChatPresenceReq
	sendError    error
	channelError error
	channelPage  func(*clientpb.ChatListChannelsReq) (*clientpb.ChatChannels, error)
	dmPage       func(*clientpb.ChatListDMsReq) (*clientpb.ChatDMs, error)
	presence     func(context.Context, *clientpb.ChatPresenceReq) (*clientpb.ChatPresence, error)
	channel      *clientpb.ChatChannel
}

func backendStub() *backendRPCStub {
	return &backendRPCStub{channel: &clientpb.ChatChannel{ID: "room-id", Name: "#ops", Topic: "topic", Members: []*clientpb.ChatMember{{OperatorName: "alice", Role: clientpb.ChatRole_CHAT_ROLE_OWNER}, {OperatorName: "Bob", Role: clientpb.ChatRole_CHAT_ROLE_VOICE}}}}
}

func (s *backendRPCStub) ChatSendMessage(_ context.Context, req *clientpb.ChatSendMessageReq, _ ...grpc.CallOption) (*clientpb.ChatEvent, error) {
	s.calls = append(s.calls, "send")
	s.lastSend = proto.Clone(req).(*clientpb.ChatSendMessageReq)
	if s.sendError != nil {
		return nil, s.sendError
	}
	return &clientpb.ChatEvent{ID: 17, ActorName: "alice", TargetName: req.OperatorName, ChannelID: req.ChannelID, Body: req.Body, MessageKind: req.Kind}, nil
}
func (s *backendRPCStub) ChatCreateChannel(_ context.Context, req *clientpb.ChatCreateChannelReq, _ ...grpc.CallOption) (*clientpb.ChatChannel, error) {
	s.calls = append(s.calls, "create")
	s.lastCreate = proto.Clone(req).(*clientpb.ChatCreateChannelReq)
	return &clientpb.ChatChannel{ID: "created-id", Name: req.Name, Private: req.Private, InviteOnly: req.InviteOnly}, nil
}
func (s *backendRPCStub) ChatJoinChannel(_ context.Context, _ *clientpb.ChatJoinChannelReq, _ ...grpc.CallOption) (*clientpb.ChatChannel, error) {
	s.calls = append(s.calls, "join")
	return s.channel, nil
}
func (s *backendRPCStub) ChatPartChannel(_ context.Context, req *clientpb.ChatPartChannelReq, _ ...grpc.CallOption) (*commonpb.Empty, error) {
	s.calls = append(s.calls, "part")
	s.lastPart = proto.Clone(req).(*clientpb.ChatPartChannelReq)
	return &commonpb.Empty{}, nil
}
func (s *backendRPCStub) ChatUpdateChannel(_ context.Context, req *clientpb.ChatUpdateChannelReq, _ ...grpc.CallOption) (*clientpb.ChatChannel, error) {
	s.calls = append(s.calls, "update")
	s.lastUpdate = proto.Clone(req).(*clientpb.ChatUpdateChannelReq)
	return s.channel, nil
}
func (s *backendRPCStub) ChatGetChannel(_ context.Context, req *clientpb.ChatChannelReq, _ ...grpc.CallOption) (*clientpb.ChatChannel, error) {
	s.calls = append(s.calls, "detail")
	if s.channelError != nil {
		return nil, s.channelError
	}
	channel := proto.Clone(s.channel).(*clientpb.ChatChannel)
	channel.ID = req.ChannelID
	return channel, nil
}
func (s *backendRPCStub) ChatListChannels(_ context.Context, req *clientpb.ChatListChannelsReq, _ ...grpc.CallOption) (*clientpb.ChatChannels, error) {
	s.calls = append(s.calls, "channels")
	if s.channelPage != nil {
		return s.channelPage(req)
	}
	return &clientpb.ChatChannels{Channels: []*clientpb.ChatChannel{s.channel}}, nil
}
func (s *backendRPCStub) ChatListDMs(_ context.Context, req *clientpb.ChatListDMsReq, _ ...grpc.CallOption) (*clientpb.ChatDMs, error) {
	s.calls = append(s.calls, "dms")
	if s.dmPage != nil {
		return s.dmPage(req)
	}
	return &clientpb.ChatDMs{}, nil
}
func (s *backendRPCStub) ChatGetHistory(_ context.Context, req *clientpb.ChatHistoryReq, _ ...grpc.CallOption) (*clientpb.ChatHistory, error) {
	s.calls = append(s.calls, "history")
	s.lastHistory = proto.Clone(req).(*clientpb.ChatHistoryReq)
	return &clientpb.ChatHistory{}, nil
}
func (s *backendRPCStub) ChatGetPresence(ctx context.Context, req *clientpb.ChatPresenceReq, _ ...grpc.CallOption) (*clientpb.ChatPresence, error) {
	s.calls = append(s.calls, "presence")
	s.lastPresence = proto.Clone(req).(*clientpb.ChatPresenceReq)
	if s.presence != nil {
		return s.presence(ctx, req)
	}
	name := req.OperatorName
	if name == "" {
		name = "alice"
	}
	return &clientpb.ChatPresence{OperatorName: name, Online: true}, nil
}
func (s *backendRPCStub) ChatSetAway(_ context.Context, req *clientpb.ChatSetAwayReq, _ ...grpc.CallOption) (*clientpb.ChatPresence, error) {
	s.calls = append(s.calls, "away")
	s.lastAway = proto.Clone(req).(*clientpb.ChatSetAwayReq)
	return &clientpb.ChatPresence{OperatorName: "alice", AwayMessage: req.Message}, nil
}
func (s *backendRPCStub) GetOperators(_ context.Context, _ *commonpb.Empty, _ ...grpc.CallOption) (*clientpb.Operators, error) {
	s.calls = append(s.calls, "operators")
	return &clientpb.Operators{Operators: []*clientpb.Operator{{Name: "alice", Online: true}, {Name: "Bob"}}}, nil
}
func (s *backendRPCStub) member(verb string, req *clientpb.ChatMemberActionReq) (*commonpb.Empty, error) {
	s.calls = append(s.calls, verb)
	s.lastMember = proto.Clone(req).(*clientpb.ChatMemberActionReq)
	return &commonpb.Empty{}, nil
}
func (s *backendRPCStub) ChatInvite(_ context.Context, req *clientpb.ChatMemberActionReq, _ ...grpc.CallOption) (*commonpb.Empty, error) {
	return s.member("invite", req)
}
func (s *backendRPCStub) ChatKick(_ context.Context, req *clientpb.ChatMemberActionReq, _ ...grpc.CallOption) (*commonpb.Empty, error) {
	return s.member("kick", req)
}
func (s *backendRPCStub) ChatBan(_ context.Context, req *clientpb.ChatMemberActionReq, _ ...grpc.CallOption) (*commonpb.Empty, error) {
	return s.member("ban", req)
}
func (s *backendRPCStub) ChatUnban(_ context.Context, req *clientpb.ChatMemberActionReq, _ ...grpc.CallOption) (*commonpb.Empty, error) {
	return s.member("unban", req)
}
func (s *backendRPCStub) ChatSetMemberRole(_ context.Context, req *clientpb.ChatMemberActionReq, _ ...grpc.CallOption) (*commonpb.Empty, error) {
	return s.member("role", req)
}
func (s *backendRPCStub) ChatListBans(_ context.Context, _ *clientpb.ChatChannelReq, _ ...grpc.CallOption) (*clientpb.ChatBans, error) {
	s.calls = append(s.calls, "bans")
	return &clientpb.ChatBans{Bans: []*clientpb.ChatBan{{OperatorName: "bob", ActorName: "alice", Reason: "test"}}}, nil
}

func TestChatBackendSendKindsAndExactIdentity(t *testing.T) {
	for _, tc := range []struct {
		line, body, peer string
		kind             clientpb.ChatMessageKind
		opened           bool
	}{
		{"ordinary message", "ordinary message", "", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE, false},
		{"//literal command", "/literal command", "", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE, false},
		{"/msg Bob :keep Case and spacing", "keep Case and spacing", "Bob", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE, true},
		{"/notice Bob maintenance", "maintenance", "Bob", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_NOTICE, true},
		{"/me waves", "waves", "", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_ACTION, false},
	} {
		t.Run(tc.line, func(t *testing.T) {
			rpc := backendStub()
			b := &backend{rpc: rpc}
			result, err := b.Execute(context.Background(), tc.line, target{ChannelID: "room-id", Name: "#ops"}, []*clientpb.ChatChannel{rpc.channel})
			if err != nil {
				t.Fatal(err)
			}
			if rpc.lastSend.Body != tc.body || rpc.lastSend.Kind != tc.kind || rpc.lastSend.OperatorName != tc.peer {
				t.Fatalf("wrong send: %+v", rpc.lastSend)
			}
			if (result.Open != nil) != tc.opened || result.Event == nil || result.Event.ID != 17 || result.Event.ActorName != "alice" {
				t.Fatalf("wrong result: %+v", result)
			}
			if len(rpc.calls) != 1 {
				t.Fatalf("unexpected calls: %v", rpc.calls)
			}
		})
	}
}

func TestChatBackendJoinsAndCreatesChannels(t *testing.T) {
	rpc := backendStub()
	b := &backend{rpc: rpc}
	ctx := context.Background()
	room := target{ChannelID: "room-id", Name: "#ops"}
	channels := []*clientpb.ChatChannel{rpc.channel}
	joined, err := b.Execute(ctx, "/join #OPS", target{}, channels)
	if err != nil || joined.Open == nil || joined.Open.ChannelID != "room-id" || rpc.calls[0] != "join" {
		t.Fatalf("join: %+v %v", joined, err)
	}
	created, err := b.Execute(ctx, "/create #SECRET private", room, channels)
	if err != nil || created.Open.Name != "#secret" || !rpc.lastCreate.Private || !rpc.lastCreate.InviteOnly || !rpc.lastCreate.TopicRestricted {
		t.Fatalf("create: %+v %v", created, err)
	}
	_, err = b.Execute(ctx, "/join #new", room, channels)
	if err != nil || rpc.lastCreate.Name != "#new" {
		t.Fatalf("implicit creation: %v", err)
	}
}

func TestChatBackendPartsAndTopics(t *testing.T) {
	rpc := backendStub()
	b := &backend{rpc: rpc}
	ctx := context.Background()
	room := target{ChannelID: "room-id", Name: "#ops"}
	channels := []*clientpb.ChatChannel{rpc.channel}
	_, err := b.Execute(ctx, "/topic :", room, channels)
	if err != nil || rpc.lastUpdate.Topic == nil || *rpc.lastUpdate.Topic != "" {
		t.Fatalf("clear topic: %+v %v", rpc.lastUpdate, err)
	}
	_, err = b.Execute(ctx, "/topic #OPS :a topic with spaces", room, channels)
	if err != nil || rpc.lastUpdate.GetTopic() != "a topic with spaces" {
		t.Fatalf("set topic: %+v %v", rpc.lastUpdate, err)
	}
	parted, err := b.Execute(ctx, "/part #ops :back later", room, channels)
	if err != nil || parted.CloseKey != room.key() || rpc.lastPart.Reason != "back later" {
		t.Fatalf("part: %+v %v", parted, err)
	}
}

func TestChatBackendMemberCommands(t *testing.T) {
	for _, tc := range []struct {
		line, call, name, reason string
		role                     clientpb.ChatRole
	}{
		{"/invite Bob #ops", "invite", "Bob", "", 0},
		{"/kick #ops Bob :be civil", "kick", "Bob", "be civil", 0},
		{"/ban Bob flooding", "ban", "Bob", "flooding", 0},
		{"/unban Bob", "unban", "Bob", "", 0},
		{"/op Bob", "role", "Bob", "", clientpb.ChatRole_CHAT_ROLE_OPERATOR},
		{"/voice Bob #ops", "role", "Bob", "", clientpb.ChatRole_CHAT_ROLE_VOICE},
		{"/owner Bob", "role", "Bob", "", clientpb.ChatRole_CHAT_ROLE_OWNER},
		{"/mode +o Bob", "role", "Bob", "", clientpb.ChatRole_CHAT_ROLE_OPERATOR},
		{"/mode -v Bob", "role", "Bob", "", clientpb.ChatRole_CHAT_ROLE_MEMBER},
		{"/mode +b Bob", "ban", "Bob", "", 0},
	} {
		t.Run(tc.line, func(t *testing.T) {
			rpc := backendStub()
			if tc.role == clientpb.ChatRole_CHAT_ROLE_VOICE {
				rpc.channel.Members[1].Role = clientpb.ChatRole_CHAT_ROLE_MEMBER
			}
			b := &backend{rpc: rpc}
			_, err := b.Execute(context.Background(), tc.line, target{ChannelID: "room-id", Name: "#ops"}, []*clientpb.ChatChannel{rpc.channel})
			if err != nil {
				t.Fatal(err)
			}
			calls := []string{tc.call}
			if tc.call == "role" {
				calls = append([]string{"detail"}, calls...)
			}
			if !reflect.DeepEqual(rpc.calls, calls) || rpc.lastMember.OperatorName != tc.name || rpc.lastMember.Reason != tc.reason || rpc.lastMember.Role != tc.role {
				t.Fatalf("wrong member request: %v %+v", rpc.calls, rpc.lastMember)
			}
		})
	}
}

func TestChatBackendAtomicModes(t *testing.T) {
	rpc := backendStub()
	b := &backend{rpc: rpc}
	room := target{ChannelID: "room-id", Name: "#ops"}
	_, err := b.Execute(context.Background(), "/mode +im-t+l 12", room, nil)
	if err != nil || rpc.lastUpdate.InviteOnly == nil || !rpc.lastUpdate.GetInviteOnly() || !rpc.lastUpdate.GetModerated() || rpc.lastUpdate.TopicRestricted == nil || rpc.lastUpdate.GetTopicRestricted() || rpc.lastUpdate.GetMemberLimit() != 12 {
		t.Fatalf("mode patch: %+v %v", rpc.lastUpdate, err)
	}
	for _, line := range []string{"/mode +io Bob", "/mode +ov Bob carol", "/mode +ix", "/mode +l 0", "/mode +l 1001", "/mode -q Bob", "/mode i", "/mode +i unexpected"} {
		rpc.calls = nil
		if _, err := b.Execute(context.Background(), line, room, nil); err == nil {
			t.Fatalf("accepted %q", line)
		}
		if len(rpc.calls) != 0 {
			t.Fatalf("invalid mixed mode mutated server: %q %v", line, rpc.calls)
		}
	}
}

func TestChatBackendQueriesAndAway(t *testing.T) {
	for _, tc := range []struct{ line, call string }{
		{"/list", "channels"}, {"/names", "detail"}, {"/topic", "detail"}, {"/mode", "detail"}, {"/bans", "bans"}, {"/mode +b", "bans"}, {"/who", "operators"}, {"/whois Bob", "presence"}, {"/away lunch", "away"},
	} {
		t.Run(tc.line, func(t *testing.T) {
			rpc := backendStub()
			b := &backend{rpc: rpc}
			result, err := b.Execute(context.Background(), tc.line, target{ChannelID: "room-id", Name: "#ops"}, nil)
			if err != nil || len(result.Lines) == 0 || rpc.calls[0] != tc.call {
				t.Fatalf("query result: %+v %v %v", result, err, rpc.calls)
			}
		})
	}
	rpc := backendStub()
	b := &backend{rpc: rpc}
	_, err := b.Execute(context.Background(), "/away", target{}, nil)
	if err != nil || rpc.lastAway.Message != "" {
		t.Fatalf("clear away: %v", err)
	}
}

func TestChatBackendRoleTogglesPreserveOtherPrivileges(t *testing.T) {
	for _, tc := range []struct {
		line string
		role clientpb.ChatRole
	}{
		{"/voice Bob", clientpb.ChatRole_CHAT_ROLE_OPERATOR},
		{"/mode +v Bob", clientpb.ChatRole_CHAT_ROLE_OWNER},
		{"/devoice Bob", clientpb.ChatRole_CHAT_ROLE_OPERATOR},
		{"/mode -v Bob", clientpb.ChatRole_CHAT_ROLE_OWNER},
		{"/deop Bob", clientpb.ChatRole_CHAT_ROLE_VOICE},
		{"/mode -o Bob", clientpb.ChatRole_CHAT_ROLE_VOICE},
		{"/deop Bob", clientpb.ChatRole_CHAT_ROLE_OWNER},
		{"/op Bob", clientpb.ChatRole_CHAT_ROLE_OWNER},
		{"/mode +o Bob", clientpb.ChatRole_CHAT_ROLE_OWNER},
	} {
		t.Run(tc.line+"-"+tc.role.String(), func(t *testing.T) {
			rpc := backendStub()
			stale := proto.Clone(rpc.channel).(*clientpb.ChatChannel)
			stale.Members[1].Role = clientpb.ChatRole_CHAT_ROLE_MEMBER
			rpc.channel.Members[1].Role = tc.role
			result, err := (&backend{rpc: rpc}).Execute(context.Background(), tc.line,
				target{ChannelID: "room-id", Name: "#ops"}, []*clientpb.ChatChannel{stale})
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(rpc.calls, []string{"detail"}) || rpc.lastMember != nil {
				t.Fatalf("role toggle changed unrelated privileges: %v %+v", rpc.calls, rpc.lastMember)
			}
			if len(result.Lines) != 1 || !strings.Contains(result.Lines[0], "unchanged") || result.Channel.Members[1].Role != tc.role {
				t.Fatalf("no-op did not retain fresh membership: %+v", result)
			}
		})
	}
}

func TestChatBackendRoleTransitions(t *testing.T) {
	for _, line := range []string{"/voice Bob", "/mode +v Bob", "/deop Bob", "/mode -o Bob"} {
		rpc := backendStub()
		want := clientpb.ChatRole_CHAT_ROLE_VOICE
		rpc.channel.Members[1].Role = clientpb.ChatRole_CHAT_ROLE_MEMBER
		if strings.Contains(line, "deop") || strings.Contains(line, "-o") {
			rpc.channel.Members[1].Role = clientpb.ChatRole_CHAT_ROLE_OPERATOR
			want = clientpb.ChatRole_CHAT_ROLE_MEMBER
		}
		_, err := (&backend{rpc: rpc}).Execute(context.Background(), line, target{ChannelID: "room-id", Name: "#ops"}, nil)
		if err != nil || !reflect.DeepEqual(rpc.calls, []string{"detail", "role"}) || rpc.lastMember.Role != want {
			t.Fatalf("valid role transition failed: %q %v %+v %v", line, rpc.calls, rpc.lastMember, err)
		}
	}
}

func TestChatBackendRolePreflightFailure(t *testing.T) {
	rpc := backendStub()
	rpc.channelError = status.Error(codes.PermissionDenied, "membership unavailable")
	_, err := (&backend{rpc: rpc}).Execute(context.Background(), "/voice Bob", target{ChannelID: "room-id", Name: "#ops"}, nil)
	if status.Code(err) != codes.PermissionDenied || !reflect.DeepEqual(rpc.calls, []string{"detail"}) {
		t.Fatalf("failed preflight still changed role: %v %v", rpc.calls, err)
	}
}

func TestChatBackendSnapshotPagination(t *testing.T) {
	rpc := backendStub()
	rpc.channelPage = func(req *clientpb.ChatListChannelsReq) (*clientpb.ChatChannels, error) {
		if req.Limit != 200 {
			t.Fatal("discovery page limit missing")
		}
		if req.AfterName == "" {
			return &clientpb.ChatChannels{Channels: []*clientpb.ChatChannel{{ID: "first", Name: "#a"}}, NextName: "#a"}, nil
		}
		if req.AfterName != "#a" {
			t.Fatalf("wrong cursor %q", req.AfterName)
		}
		return &clientpb.ChatChannels{Channels: []*clientpb.ChatChannel{{ID: "second", Name: "#b"}}}, nil
	}
	rpc.dmPage = func(req *clientpb.ChatListDMsReq) (*clientpb.ChatDMs, error) {
		if req.AfterName == "" {
			return &clientpb.ChatDMs{Conversations: []*clientpb.ChatDM{{OperatorName: "Bob"}}, NextName: "Bob"}, nil
		}
		return &clientpb.ChatDMs{Conversations: []*clientpb.ChatDM{{OperatorName: "carol"}}}, nil
	}
	b := &backend{rpc: rpc}
	state, err := b.Snapshot(context.Background())
	if err != nil || state.Self.OperatorName != "alice" || len(state.Channels) != 2 || len(state.Channels[0].Members) != 2 || len(state.DMs) != 2 || len(state.Operators) != 2 {
		t.Fatalf("snapshot: %+v %v", state, err)
	}
}

func TestChatBackendHistoryTargets(t *testing.T) {
	rpc := backendStub()
	b := &backend{rpc: rpc}
	_, err := b.History(context.Background(), target{Name: "Bob"}, 12, 0)
	if err != nil || rpc.lastHistory.OperatorName != "Bob" || rpc.lastHistory.ChannelID != "" || rpc.lastHistory.AfterID != 12 || rpc.lastHistory.Limit != 200 {
		t.Fatalf("DM history: %+v %v", rpc.lastHistory, err)
	}
	_, err = b.History(context.Background(), target{ChannelID: "room-id", Name: "#ops"}, 0, 12)
	if err != nil || rpc.lastHistory.ChannelID != "room-id" || rpc.lastHistory.OperatorName != "" || rpc.lastHistory.BeforeID != 12 {
		t.Fatalf("channel history: %+v %v", rpc.lastHistory, err)
	}
}

func TestChatBackendRejectsNonadvancingDiscoveryAndCancels(t *testing.T) {
	for _, dm := range []bool{false, true} {
		rpc := backendStub()
		page := 0
		if dm {
			rpc.dmPage = func(*clientpb.ChatListDMsReq) (*clientpb.ChatDMs, error) {
				page++
				return &clientpb.ChatDMs{Conversations: []*clientpb.ChatDM{{OperatorName: "bob"}}, NextName: "bob"}, nil
			}
		} else {
			rpc.channelPage = func(*clientpb.ChatListChannelsReq) (*clientpb.ChatChannels, error) {
				page++
				return &clientpb.ChatChannels{Channels: []*clientpb.ChatChannel{{ID: strings.Repeat("x", page), Name: "#ops"}}, NextName: "#ops"}, nil
			}
		}
		_, err := (&backend{rpc: rpc}).Snapshot(context.Background())
		if err == nil || !strings.Contains(err.Error(), "nonadvancing") || page != 2 {
			t.Fatalf("pagination accepted: %d %v", page, err)
		}
	}
	rpc := backendStub()
	hadDeadline := false
	rpc.presence = func(ctx context.Context, _ *clientpb.ChatPresenceReq) (*clientpb.ChatPresence, error) {
		_, hadDeadline = ctx.Deadline()
		<-ctx.Done()
		return nil, ctx.Err()
	}
	started := time.Now()
	_, err := (&backend{rpc: rpc, timeout: 10 * time.Millisecond}).Snapshot(context.Background())
	if !errors.Is(err, context.DeadlineExceeded) || !hadDeadline || time.Since(started) > time.Second {
		t.Fatalf("timeout failed: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = (&backend{rpc: rpc}).Snapshot(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation failed: %v", err)
	}
}

func TestChatBackendNeverRetriesAmbiguousSendAndRejectsInvalidInput(t *testing.T) {
	rpc := backendStub()
	rpc.sendError = status.Error(codes.Unavailable, "connection lost")
	b := &backend{rpc: rpc}
	current := target{Name: "Bob"}
	result, err := b.Execute(context.Background(), "message", current, nil)
	if status.Code(err) != codes.Unavailable || result != nil || !reflect.DeepEqual(rpc.calls, []string{"send"}) {
		t.Fatalf("send retried or acknowledged: %+v %v %v", result, err, rpc.calls)
	}
	for _, line := range []string{"/exec whoami", "/notice Bob", "/join", "/create #ops invalid", "/invite", "/msg", "/mode +l", "\x1b[2J", strings.Repeat("x", 4097)} {
		rpc.calls = nil
		if _, err := b.Execute(context.Background(), line, current, nil); err == nil {
			t.Fatalf("accepted input %q", line)
		}
		if len(rpc.calls) != 0 {
			t.Fatalf("invalid input reached RPC: %v", rpc.calls)
		}
	}
}
