package chat

import (
	"context"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

type searchRPCStub struct {
	rpcpb.SliverRPCClient
	request  *clientpb.ChatSearchReq
	page     *clientpb.ChatSearchResults
	err      error
	deadline bool
}

func (s *searchRPCStub) ChatSearch(ctx context.Context, req *clientpb.ChatSearchReq, _ ...grpc.CallOption) (*clientpb.ChatSearchResults, error) {
	s.request = proto.Clone(req).(*clientpb.ChatSearchReq)
	_, s.deadline = ctx.Deadline()
	return s.page, s.err
}

func TestParseSearchCommand(t *testing.T) {
	channels := []*clientpb.ChatChannel{{ID: "room-id", Name: "#ops"}}
	channel := target{ChannelID: "room-id", Name: "#ops"}
	cases := []struct {
		name, verb, arguments string
		current               target
		want                  *clientpb.ChatSearchReq
		label                 string
	}{
		{name: "lastlog current channel", verb: "lastlog", current: channel, label: "#ops", want: &clientpb.ChatSearchReq{ChannelID: "room-id", Limit: 50}},
		{name: "current exact DM", verb: "search", arguments: "deployment", current: target{Name: "Bob"}, label: "Bob", want: &clientpb.ChatSearchReq{OperatorName: "Bob", Query: "deployment", Limit: 50}},
		{name: "all from status", verb: "search", arguments: "--all 'Deployment  Complete'", label: "all conversations", want: &clientpb.ChatSearchReq{Query: "Deployment  Complete", Limit: 50}},
		{name: "channel filter", verb: "search", arguments: "--in '#OPS' alert --limit 200 --from Bob", label: "#ops", want: &clientpb.ChatSearchReq{ChannelID: "room-id", ActorName: "Bob", Query: "alert", Limit: 200}},
		{name: "quoted identities", verb: "search", arguments: "--in 'Bob Smith' --from 'Alice Smith' 'hello Bob'", label: "Bob Smith", want: &clientpb.ChatSearchReq{OperatorName: "Bob Smith", ActorName: "Alice Smith", Query: "hello Bob", Limit: 50}},
		{name: "literal at identity", verb: "search", arguments: "--in @Bob --from @Alice hello", label: "@Bob", want: &clientpb.ChatSearchReq{OperatorName: "@Bob", ActorName: "@Alice", Query: "hello", Limit: 50}},
		{name: "option terminator", verb: "search", arguments: "--all -- --from Bob --more", label: "all conversations", want: &clientpb.ChatSearchReq{Query: "--from Bob --more", Limit: 50}},
		{name: "no expansions", verb: "lastlog", arguments: "'$(date) `whoami` % _ *'", current: channel, label: "#ops", want: &clientpb.ChatSearchReq{ChannelID: "room-id", Query: "$(date) `whoami` % _ *", Limit: 50}},
		{name: "date filters", verb: "search", arguments: "--all --after 2026-12-01 --before 2026-12-02T03:04:05.006+02:00", label: "all conversations", want: &clientpb.ChatSearchReq{Limit: 50, AfterTime: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC).UnixMilli(), BeforeTime: time.Date(2026, 12, 2, 1, 4, 5, 6000000, time.UTC).UnixMilli()}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, label, err := parseSearchCommand(backendCommand{verb: tc.verb, arguments: tc.arguments, current: tc.current, channels: channels})
			if err != nil {
				t.Fatal(err)
			}
			if !proto.Equal(got, tc.want) || label != tc.label {
				t.Fatalf("got %v, label %q; want %v, label %q", got, label, tc.want, tc.label)
			}
		})
	}
}

func TestParseSearchCommandRejectsInvalidOptions(t *testing.T) {
	cases := []struct{ name, arguments string }{
		{"unknown option", "--all --unknown"},
		{"unclosed quote", "--all 'hello"},
		{"conflicting scope", "--all --in Bob"},
		{"empty scope", "--in ''"},
		{"unknown channel", "--in '#missing'"},
		{"empty sender", "--all --from ''"},
		{"missing option value", "--all --from"},
		{"limit zero", "--all --limit 0"},
		{"limit negative", "--all --limit -1"},
		{"limit too large", "--all --limit 201"},
		{"limit not number", "--all --limit many"},
		{"invalid date", "--all --after 2026-02-30"},
		{"date missing zone", "--all --before 2026-12-01T00:00:00"},
		{"date missing value", "--all --before ''"},
		{"negative date", "--all --after 1969-12-31"},
		{"zero date", "--all --after 1970-01-01"},
		{"reverse dates", "--all --after 2026-12-02 --before 2026-12-01"},
		{"equal dates", "--all --after 2026-12-01 --before 2026-12-01"},
		{"date overflow", "--all --before 9999-12-31T23:59:59-01:00"},
		{"more requires model", "--more"},
		{"more and query", "--more hello"},
		{"long query", "--all '" + strings.Repeat("é", 257) + "'"},
		{"long sender", "--all --from " + strings.Repeat("b", 129)},
		{"control sender", "--all --from 'Bob\tSmith'"},
		{"invalid UTF-8 query", "--all '\xff'"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := parseSearchCommand(backendCommand{verb: "search", arguments: tc.arguments, current: target{Name: "Bob"}})
			if err == nil {
				t.Fatal("expected invalid command to fail")
			}
		})
	}
	if _, _, err := parseSearchCommand(backendCommand{verb: "search", arguments: "text"}); err == nil {
		t.Fatal("status window search must require an explicit scope")
	}
}

func TestSearchCommandsReturnSeparateSearchResults(t *testing.T) {
	for _, command := range []string{"/search", "/lastlog"} {
		t.Run(command, func(t *testing.T) {
			rpc := &searchRPCStub{page: &clientpb.ChatSearchResults{Events: []*clientpb.ChatEvent{{ID: 12, ChannelID: "room-id", ActorName: "Bob", Body: "needle"}}}}
			b := &backend{rpc: rpc}
			result, err := b.Execute(context.Background(), command+" needle", target{ChannelID: "room-id", Name: "#ops"}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if result.Search == nil || result.Search.Label != "#ops" || result.Search.Request.Query != "needle" {
				t.Fatalf("missing search result: %#v", result)
			}
			if result.Event != nil || result.Open != nil || result.Refresh || result.CloseKey != "" {
				t.Fatalf("search changed ordinary conversation state: %#v", result)
			}
			if !rpc.deadline || rpc.request.Limit != 50 {
				t.Fatalf("search omitted deadline/default limit: %#v", rpc)
			}
		})
	}
}

func TestBackendSearchPaginationAndCopies(t *testing.T) {
	rpc := &searchRPCStub{page: &clientpb.ChatSearchResults{Events: []*clientpb.ChatEvent{
		{ID: 9, ActorName: "Bob", TargetName: "alice", Body: "older", CreatedAt: 200},
		{ID: 12, ActorName: "alice", TargetName: "Bob", Body: "newer", CreatedAt: 300},
	}, HasMore: true, NextBeforeID: 9}}
	b := &backend{rpc: rpc}
	req := &clientpb.ChatSearchReq{OperatorName: "Bob", BeforeID: 15, AfterTime: 100, BeforeTime: 400}
	page, err := b.Search(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(page, rpc.page) || rpc.request.BeforeID != 15 || rpc.request.Limit != 50 {
		t.Fatalf("unexpected search result/request: %v / %v", page, rpc.request)
	}
	if req.Limit != 0 || req.BeforeID != 15 {
		t.Fatalf("search mutated caller request: %v", req)
	}
	rpc.page.Events[0].Body = "mutated"
	if page.Events[0].Body != "older" {
		t.Fatal("search result aliases the RPC response")
	}
	req.BeforeID = page.NextBeforeID
	rpc.page = &clientpb.ChatSearchResults{Events: []*clientpb.ChatEvent{{ID: 3, ActorName: "Bob", TargetName: "alice", CreatedAt: 150}}}
	page, err = b.Search(context.Background(), req)
	if err != nil || page.HasMore || page.NextBeforeID != 0 || rpc.request.BeforeID != 9 {
		t.Fatalf("unexpected final page: %v, %v", page, err)
	}
}

func TestBackendSearchRejectsInvalidPages(t *testing.T) {
	message := &clientpb.ChatEvent{ID: 5, ChannelID: "room-id", ActorName: "Bob", CreatedAt: 200}
	cases := []struct {
		name string
		page *clientpb.ChatSearchResults
	}{
		{"nil", nil},
		{"nil event", &clientpb.ChatSearchResults{Events: []*clientpb.ChatEvent{nil}}},
		{"zero ID", &clientpb.ChatSearchResults{Events: []*clientpb.ChatEvent{{ChannelID: "room-id"}}}},
		{"overflow ID", &clientpb.ChatSearchResults{Events: []*clientpb.ChatEvent{{ID: math.MaxUint64}}}},
		{"duplicate ID", &clientpb.ChatSearchResults{Events: []*clientpb.ChatEvent{message, message}}},
		{"descending IDs", &clientpb.ChatSearchResults{Events: []*clientpb.ChatEvent{message, {ID: 4, ChannelID: "room-id", ActorName: "Bob", CreatedAt: 200}}}},
		{"outside page", &clientpb.ChatSearchResults{Events: []*clientpb.ChatEvent{{ID: 10}}}},
		{"wrong channel", &clientpb.ChatSearchResults{Events: []*clientpb.ChatEvent{{ID: 5, ChannelID: "other"}}}},
		{"wrong sender case", &clientpb.ChatSearchResults{Events: []*clientpb.ChatEvent{{ID: 5, ChannelID: "room-id", ActorName: "bob"}}}},
		{"before date", &clientpb.ChatSearchResults{Events: []*clientpb.ChatEvent{{ID: 5, ChannelID: "room-id", ActorName: "Bob", CreatedAt: 99}}}},
		{"at exclusive date", &clientpb.ChatSearchResults{Events: []*clientpb.ChatEvent{{ID: 5, ChannelID: "room-id", ActorName: "Bob", CreatedAt: 300}}}},
		{"non-message", &clientpb.ChatSearchResults{Events: []*clientpb.ChatEvent{{ID: 5, Type: clientpb.ChatEventType_CHAT_EVENT_TYPE_JOIN}}}},
		{"empty more", &clientpb.ChatSearchResults{HasMore: true, NextBeforeID: 5}},
		{"missing cursor", &clientpb.ChatSearchResults{Events: []*clientpb.ChatEvent{message}, HasMore: true}},
		{"wrong cursor", &clientpb.ChatSearchResults{Events: []*clientpb.ChatEvent{message}, HasMore: true, NextBeforeID: 6}},
		{"final cursor", &clientpb.ChatSearchResults{Events: []*clientpb.ChatEvent{message}, NextBeforeID: 5}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rpc := &searchRPCStub{page: tc.page}
			_, err := (&backend{rpc: rpc}).Search(context.Background(), &clientpb.ChatSearchReq{ChannelID: "room-id", ActorName: "Bob", BeforeID: 10, AfterTime: 100, BeforeTime: 300})
			if err == nil {
				t.Fatal("expected invalid page to fail")
			}
		})
	}
	rpc := &searchRPCStub{page: &clientpb.ChatSearchResults{Events: []*clientpb.ChatEvent{message, message}}}
	if _, err := (&backend{rpc: rpc}).Search(context.Background(), &clientpb.ChatSearchReq{Limit: 1}); err == nil {
		t.Fatal("oversized page should fail")
	}
}

func TestBackendSearchRejectsOtherDirectConversation(t *testing.T) {
	for _, event := range []*clientpb.ChatEvent{
		{ID: 1, ActorName: "bob", TargetName: "alice"},
		{ID: 1, ChannelID: "room-id", ActorName: "Bob"},
	} {
		rpc := &searchRPCStub{page: &clientpb.ChatSearchResults{Events: []*clientpb.ChatEvent{event}}}
		if _, err := (&backend{rpc: rpc}).Search(context.Background(), &clientpb.ChatSearchReq{OperatorName: "Bob"}); err == nil {
			t.Fatalf("accepted wrong direct conversation: %v", event)
		}
	}
}

func TestBackendSearchInvalidRequestsAndDeniedErrors(t *testing.T) {
	for _, req := range []*clientpb.ChatSearchReq{
		nil,
		{ChannelID: "room-id", OperatorName: "Bob"},
		{Query: strings.Repeat("x", 513)},
		{ActorName: "Bob\n"},
		{OperatorName: strings.Repeat("x", 129)},
		{BeforeID: math.MaxUint64},
		{Limit: 201},
		{AfterTime: -1},
		{BeforeTime: chatSearchMaxTime + 1},
		{AfterTime: 200, BeforeTime: 100},
	} {
		rpc := &searchRPCStub{page: &clientpb.ChatSearchResults{}}
		if _, err := (&backend{rpc: rpc}).Search(context.Background(), req); err == nil || rpc.request != nil {
			t.Fatalf("invalid request reached server: %v, error %v", req, err)
		}
	}
	rpc := &searchRPCStub{err: status.Error(codes.PermissionDenied, "not a channel member")}
	_, err := (&backend{rpc: rpc}).Search(context.Background(), &clientpb.ChatSearchReq{ChannelID: "room-id"})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("lost server permission error: %v", err)
	}
	var unavailable *backend
	if _, err := unavailable.Search(context.Background(), &clientpb.ChatSearchReq{}); err == nil {
		t.Fatal("nil backend should fail")
	}
}
