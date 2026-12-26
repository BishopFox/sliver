package chat

import (
	"context"
	"math"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/server/db/models"
	"google.golang.org/grpc/codes"
)

func (f *chatFixture) search(t *testing.T, actor string, req *clientpb.ChatSearchReq) *clientpb.ChatSearchResults {
	t.Helper()
	results, err := f.service.Search(context.Background(), actor, req)
	if err != nil {
		t.Fatal(err)
	}
	return results
}

func assertSearchIDs(t *testing.T, result *clientpb.ChatSearchResults, ids ...uint64) {
	t.Helper()
	var actual []uint64
	for _, event := range result.Events {
		actual = append(actual, event.ID)
	}
	if !reflect.DeepEqual(actual, ids) {
		t.Fatalf("search IDs %v; want %v", actual, ids)
	}
}

func TestSearchScopesCurrentMembershipAndOwnDirectMessages(t *testing.T) {
	f := newChatFixture(t)
	ctx := context.Background()
	joined := f.create(t, &clientpb.ChatCreateChannelReq{Name: "#joined"})
	f.join(t, "bob", joined.ID)
	allowed := f.send(t, "alice", joined.ID, "", "needle channel", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE)
	private := f.create(t, &clientpb.ChatCreateChannelReq{Name: "#hidden", Private: true})
	f.send(t, "alice", private.ID, "", "needle hidden", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE)
	public := f.create(t, &clientpb.ChatCreateChannelReq{Name: "#public"})
	f.send(t, "alice", public.ID, "", "needle public", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE)
	direct := f.send(t, "alice", "", "bob", "needle direct", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_NOTICE)
	f.send(t, "carol", "", "alice", "needle other direct", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE)
	if err := f.service.Invite(ctx, "alice", &clientpb.ChatMemberActionReq{ChannelID: private.ID, OperatorName: "bob"}); err != nil {
		t.Fatal(err)
	}
	assertSearchIDs(t, f.search(t, "bob", &clientpb.ChatSearchReq{Query: "needle"}), allowed.ID, direct.ID)
	assertSearchIDs(t, f.search(t, "bob", &clientpb.ChatSearchReq{ChannelID: joined.ID, Query: "needle"}), allowed.ID)
	for _, id := range []string{private.ID, public.ID} {
		_, err := f.service.Search(ctx, "bob", &clientpb.ChatSearchReq{ChannelID: id, Query: "needle"})
		requireCode(t, err, codes.PermissionDenied)
	}
	if err := f.service.Kick(ctx, "alice", &clientpb.ChatMemberActionReq{ChannelID: joined.ID, OperatorName: "bob"}); err != nil {
		t.Fatal(err)
	}
	assertSearchIDs(t, f.search(t, "bob", &clientpb.ChatSearchReq{Query: "needle"}), direct.ID)
	assertSearchIDs(t, f.search(t, "carol", &clientpb.ChatSearchReq{OperatorName: "bob", Query: "needle"}))
}

func TestSearchRetainsRevokedPeerAndExactAuthorIdentity(t *testing.T) {
	f := newChatFixture(t)
	lower := f.send(t, "bob", "", "alice", "case sensitive author", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE)
	upper := f.send(t, "Bob", "", "alice", "case sensitive author", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE)
	assertSearchIDs(t, f.search(t, "alice", &clientpb.ChatSearchReq{ActorName: "bob"}), lower.ID)
	assertSearchIDs(t, f.search(t, "alice", &clientpb.ChatSearchReq{ActorName: "Bob"}), upper.ID)
	if err := f.db.Where("name = ?", "bob").Delete(&models.Operator{}).Error; err != nil {
		t.Fatal(err)
	}
	assertSearchIDs(t, f.search(t, "alice", &clientpb.ChatSearchReq{OperatorName: "bob"}), lower.ID)
	_, err := f.service.Search(context.Background(), "bob", &clientpb.ChatSearchReq{})
	requireCode(t, err, codes.NotFound)
}

func TestSearchUsesLiteralSubstringAndDoesNotChangeReadState(t *testing.T) {
	f := newChatFixture(t)
	percent := f.send(t, "alice", "", "bob", "Progress 100%_done!", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_ACTION)
	f.send(t, "alice", "", "bob", "Progress 1000xdone", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE)
	quote := f.send(t, "alice", "", "bob", "quoted ' OR 1=1 --", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE)
	before := len(f.deliveries)
	for _, query := range []string{"100%_", "%", "_", "!", "PROGRESS 100%_DONE!"} {
		assertSearchIDs(t, f.search(t, "bob", &clientpb.ChatSearchReq{Query: query}), percent.ID)
	}
	assertSearchIDs(t, f.search(t, "bob", &clientpb.ChatSearchReq{Query: "' OR 1=1 --"}), quote.ID)
	if len(f.deliveries) != before {
		t.Fatal("search published a chat event")
	}
	assertReadState(t, f.mark(t, "bob", "", "alice", 0), 0, 3, quote.ID)
}

func TestSearchDatesAndBackwardPagination(t *testing.T) {
	f := newChatFixture(t)
	base := time.Date(2026, time.December, 24, 12, 0, 0, 0, time.UTC)
	var ids []uint64
	for i := 0; i < 5; i++ {
		event := f.send(t, "alice", "", "bob", "match", clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE)
		ids = append(ids, event.ID)
		if err := f.db.Model(&models.ChatEvent{}).Where("id = ?", event.ID).Update("created_at", base.Add(time.Duration(i)*time.Second)).Error; err != nil {
			t.Fatal(err)
		}
	}
	first := f.search(t, "bob", &clientpb.ChatSearchReq{Query: "match", Limit: 2})
	assertSearchIDs(t, first, ids[3], ids[4])
	if !first.HasMore || first.NextBeforeID != ids[3] {
		t.Fatalf("first cursor: %v", first)
	}
	second := f.search(t, "bob", &clientpb.ChatSearchReq{Query: "match", Limit: 2, BeforeID: first.NextBeforeID})
	assertSearchIDs(t, second, ids[1], ids[2])
	if !second.HasMore || second.NextBeforeID != ids[1] {
		t.Fatalf("second cursor: %v", second)
	}
	last := f.search(t, "bob", &clientpb.ChatSearchReq{Query: "match", Limit: 2, BeforeID: second.NextBeforeID})
	assertSearchIDs(t, last, ids[0])
	if last.HasMore || last.NextBeforeID != 0 {
		t.Fatalf("last cursor: %v", last)
	}
	assertSearchIDs(t, f.search(t, "bob", &clientpb.ChatSearchReq{
		AfterTime: base.Add(time.Second).UnixMilli(), BeforeTime: base.Add(3 * time.Second).UnixMilli(),
	}), ids[1], ids[2])
}

func TestSearchRejectsUnboundedAndInvalidRequests(t *testing.T) {
	f := newChatFixture(t)
	cases := []*clientpb.ChatSearchReq{
		nil, {ChannelID: "bad"}, {ChannelID: models.NewUUID().String(), OperatorName: "alice"},
		{Query: strings.Repeat("x", MaxMetadataBytes+1)}, {Query: "\xff"}, {ActorName: strings.Repeat("x", 129)},
		{ActorName: "\n"}, {Limit: MaxPageSize + 1}, {BeforeID: math.MaxUint64},
		{AfterTime: -1}, {BeforeTime: -1}, {AfterTime: maxSearchTime + 1}, {BeforeTime: maxSearchTime + 1},
		{AfterTime: 2, BeforeTime: 1}, {AfterTime: 1, BeforeTime: 1},
	}
	for _, req := range cases {
		_, err := f.service.Search(context.Background(), "alice", req)
		requireCode(t, err, codes.InvalidArgument)
	}
}
