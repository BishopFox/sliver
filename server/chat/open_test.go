package chat

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/server/db/models"
	"github.com/glebarez/sqlite"
	"google.golang.org/grpc/codes"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func (f *chatFixture) open(t *testing.T, actor string) *clientpb.ChatOpenState {
	t.Helper()
	state, err := f.service.Open(context.Background(), actor)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func TestOpenCreatesPublicDefaultOwnedByServer(t *testing.T) {
	f := newChatFixture(t)
	state := f.open(t, "alice")
	channel := state.DefaultChannel
	if channel == nil || channel.Name != DefaultChannelName || channel.Private || channel.InviteOnly || channel.Moderated || !channel.TopicRestricted {
		t.Fatalf("default channel = %v", channel)
	}
	want := map[string]clientpb.ChatRole{"alice": clientpb.ChatRole_CHAT_ROLE_MEMBER, LocalServerName: clientpb.ChatRole_CHAT_ROLE_OWNER}
	roles := map[string]clientpb.ChatRole{}
	for _, member := range channel.Members {
		roles[member.OperatorName] = member.Role
	}
	if !reflect.DeepEqual(roles, want) || channel.ReadState == nil || state.Notice != "" {
		t.Fatalf("default membership or state = %v", state)
	}
	assertDefaultCreationEvents(t, f)
	if repeated := f.open(t, "alice"); repeated.DefaultChannel.ID != channel.ID || len(f.deliveries) != 2 {
		t.Fatal("repeat launch duplicated default or its events")
	}
	if server := f.open(t, LocalServerName); server.DefaultChannel.ID != channel.ID || len(f.deliveries) != 2 {
		t.Fatal("local server launch duplicated its owner membership")
	}
}

func assertDefaultCreationEvents(t *testing.T, f *chatFixture) {
	t.Helper()
	if len(f.deliveries) != 2 {
		t.Fatalf("default events = %d", len(f.deliveries))
	}
	created, joined := f.deliveries[0], f.deliveries[1]
	if created.Event.Type != clientpb.ChatEventType_CHAT_EVENT_TYPE_CHANNEL_CREATED || created.Event.ActorName != LocalServerName || !reflect.DeepEqual(created.Recipients, []string{LocalServerName}) {
		t.Fatalf("creation delivery = %+v", created)
	}
	if joined.Event.Type != clientpb.ChatEventType_CHAT_EVENT_TYPE_JOIN || joined.Event.ActorName != "alice" || joined.Event.TargetName != "alice" || !reflect.DeepEqual(joined.Recipients, []string{"alice", LocalServerName}) {
		t.Fatalf("join delivery = %+v", joined)
	}
	if f.service.CanReceive(context.Background(), "bob", joined.Event) {
		t.Fatal("unjoined operator can receive default history")
	}
}

func TestOpenEnrollmentPersistsAcrossPartAndDatabaseReopen(t *testing.T) {
	f := newChatFixture(t)
	ctx := context.Background()
	if _, err := f.service.SetAway(ctx, "alice", &clientpb.ChatSetAwayReq{Message: "before launch"}); err != nil {
		t.Fatal(err)
	}
	channel := f.open(t, "alice").DefaultChannel
	if err := f.service.PartChannel(ctx, "alice", &clientpb.ChatPartChannelReq{ChannelID: channel.ID}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.SetAway(ctx, "alice", &clientpb.ChatSetAwayReq{Message: "after launch"}); err != nil {
		t.Fatal(err)
	}
	conn, err := f.db.DB()
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	f.db, err = gorm.Open(sqlite.Open(f.path), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		t.Fatal(err)
	}
	f.service = New(func() *gorm.DB { return f.db }, nil)
	state := f.open(t, "alice")
	if state.DefaultChannel != nil || state.Notice != "" {
		t.Fatalf("return after part = %v", state)
	}
	var presence models.ChatPresence
	if err := exact(f.db, "operator_name", "alice").First(&presence).Error; err != nil || !presence.ChatInitialized || presence.AwayMessage != "after launch" {
		t.Fatalf("persisted enrollment/away = %v, %v", presence, err)
	}
	f.join(t, "alice", channel.ID)
	if state := f.open(t, "alice"); state.DefaultChannel == nil {
		t.Fatal("manual rejoin was not restored")
	}
}

func TestOpenNeverRejoinsAfterModeration(t *testing.T) {
	for _, ban := range []bool{false, true} {
		t.Run(map[bool]string{false: "kick", true: "ban"}[ban], func(t *testing.T) {
			f := newChatFixture(t)
			channel := f.open(t, "alice").DefaultChannel
			req := &clientpb.ChatMemberActionReq{ChannelID: channel.ID, OperatorName: "alice"}
			if err := f.service.remove(context.Background(), LocalServerName, req, ban); err != nil {
				t.Fatal(err)
			}
			before := len(f.deliveries)
			if state := f.open(t, "alice"); state.DefaultChannel != nil || len(f.deliveries) != before {
				t.Fatal("launch undid moderation")
			}
			if ban {
				if err := f.service.Unban(context.Background(), LocalServerName, req); err != nil {
					t.Fatal(err)
				}
				if state := f.open(t, "alice"); state.DefaultChannel != nil {
					t.Fatal("unban caused automatic re-enrollment")
				}
			}
		})
	}
}

func TestOpenRespectsExistingDefaultAdmissionAndOwnership(t *testing.T) {
	cases := []struct {
		name string
		req  *clientpb.ChatCreateChannelReq
	}{
		{"hidden", &clientpb.ChatCreateChannelReq{Name: DefaultChannelName, Private: true}},
		{"invite-only", &clientpb.ChatCreateChannelReq{Name: DefaultChannelName, InviteOnly: true}},
		{"full", &clientpb.ChatCreateChannelReq{Name: DefaultChannelName, MemberLimit: 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newChatFixture(t)
			channel := f.create(t, tc.req)
			before := len(f.deliveries)
			state := f.open(t, "bob")
			if state.DefaultChannel != nil || state.Notice == "" || len(f.deliveries) != before {
				t.Fatalf("restricted enrollment = %v", state)
			}
			assertExistingDefaultUnchanged(t, f, channel)
			if err := f.db.Model(&models.ChatChannel{}).Where("id = ?", channel.ID).Select("private", "invite_only", "member_limit").Updates(&models.ChatChannel{}).Error; err != nil {
				t.Fatal(err)
			}
			if state := f.open(t, "bob"); state.DefaultChannel != nil || state.Notice != "" {
				t.Fatal("a failed first enrollment was automatically retried")
			}
			f.join(t, "bob", channel.ID)
		})
	}
}

func assertExistingDefaultUnchanged(t *testing.T, f *chatFixture, before *clientpb.ChatChannel) {
	t.Helper()
	after, err := f.service.GetChannel(context.Background(), "alice", &clientpb.ChatChannelReq{ChannelID: before.ID})
	if err != nil || after.Private != before.Private || after.InviteOnly != before.InviteOnly || after.MemberLimit != before.MemberLimit {
		t.Fatalf("existing default settings changed: %v, %v", after, err)
	}
	if len(after.Members) != 1 || after.Members[0].OperatorName != "alice" || after.Members[0].Role != clientpb.ChatRole_CHAT_ROLE_OWNER {
		t.Fatalf("existing default ownership changed: %v", after.Members)
	}
}

func TestOpenUsesExistingInvitationsAndBans(t *testing.T) {
	f := newChatFixture(t)
	ctx := context.Background()
	channel := f.create(t, &clientpb.ChatCreateChannelReq{Name: DefaultChannelName, Private: true, InviteOnly: true})
	if err := f.service.Invite(ctx, "alice", &clientpb.ChatMemberActionReq{ChannelID: channel.ID, OperatorName: "bob"}); err != nil {
		t.Fatal(err)
	}
	if state := f.open(t, "bob"); state.DefaultChannel == nil || state.DefaultChannel.ID != channel.ID {
		t.Fatal("valid invitation was ignored")
	}
	invited, err := invitation(f.db, channel.ID, "bob")
	if err != nil || invited {
		t.Fatal("automatic join did not consume invitation")
	}
	if err := f.service.Ban(ctx, "alice", &clientpb.ChatMemberActionReq{ChannelID: channel.ID, OperatorName: "carol"}); err != nil {
		t.Fatal(err)
	}
	if state := f.open(t, "carol"); state.DefaultChannel != nil || state.Notice == "" {
		t.Fatal("first launch bypassed a preexisting ban")
	}
}

func TestOpenConcurrentInstancesAndExactIdentities(t *testing.T) {
	f := newChatFixture(t)
	names := []string{"alice", "bob", "carol", "Bob", LocalServerName, "alice", "bob", "Bob", LocalServerName}
	var wg sync.WaitGroup
	results := make(chan *clientpb.ChatOpenState, len(names))
	errors := make(chan error, len(names))
	for _, name := range names {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			service := New(func() *gorm.DB { return f.db }, nil)
			state, err := service.Open(context.Background(), name)
			results <- state
			errors <- err
		}(name)
	}
	wg.Wait()
	close(results)
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatal(err)
		}
	}
	id := ""
	for result := range results {
		if result == nil || result.DefaultChannel == nil {
			t.Fatal("concurrent opening lost enrollment")
		}
		if id != "" && id != result.DefaultChannel.ID {
			t.Fatal("concurrent opening created multiple default channels")
		}
		id = result.DefaultChannel.ID
	}
	assertDefaultRowCounts(t, f, 1, 5, 5, 5)
}

func assertDefaultRowCounts(t *testing.T, f *chatFixture, channels, members, events, presence int64) {
	t.Helper()
	counts := []struct {
		table string
		want  int64
	}{{"chat_channels", channels}, {"chat_members", members}, {"chat_events", events}, {"chat_presences", presence}}
	for _, tc := range counts {
		var count int64
		if err := f.db.Table(tc.table).Count(&count).Error; err != nil || count != tc.want {
			t.Fatalf("%s rows = %d, want %d: %v", tc.table, count, tc.want, err)
		}
	}
}

func TestOpenRollsBackAllEnrollmentBeforePublication(t *testing.T) {
	f := newChatFixture(t)
	if err := f.db.Callback().Query().Before("gorm:query").Register("fail_open_read_state", func(tx *gorm.DB) {
		if tx.Statement.Table == "chat_read_states" {
			_ = tx.AddError(errors.New("read state unavailable"))
		}
	}); err != nil {
		t.Fatal(err)
	}
	result, err := f.service.Open(context.Background(), "alice")
	requireCode(t, err, codes.Internal)
	if result != nil || len(f.deliveries) != 0 {
		t.Fatal("failed enrollment returned state or published events")
	}
	assertDefaultRowCounts(t, f, 0, 0, 0, 0)
	if err := f.db.Callback().Query().Remove("fail_open_read_state"); err != nil {
		t.Fatal(err)
	}
	if state := f.open(t, "alice"); state.DefaultChannel == nil {
		t.Fatal("rolled-back opening could not retry")
	}
}

func TestOpenRequiresEligibleIdentity(t *testing.T) {
	f := newChatFixture(t)
	for _, name := range []string{"", "missing", "builder"} {
		_, err := f.service.Open(context.Background(), name)
		requireCode(t, err, codes.NotFound)
	}
	assertDefaultRowCounts(t, f, 0, 0, 0, 0)
}

func TestOpenMigratesExistingAwayState(t *testing.T) {
	f := newChatFixture(t)
	if err := f.db.Migrator().DropColumn(&models.ChatPresence{}, "ChatInitialized"); err != nil {
		t.Fatal(err)
	}
	if err := f.db.Exec("INSERT INTO chat_presences (operator_name, away_message) VALUES (?, ?)", "alice", "legacy away").Error; err != nil {
		t.Fatal(err)
	}
	if err := f.db.AutoMigrate(&models.ChatPresence{}); err != nil {
		t.Fatal(err)
	}
	var migrated models.ChatPresence
	if err := exact(f.db, "operator_name", "alice").First(&migrated).Error; err != nil || migrated.ChatInitialized || migrated.AwayMessage != "legacy away" {
		t.Fatalf("migration changed initial enrollment or away state: %v, %v", migrated, err)
	}
	if state := f.open(t, "alice"); state.DefaultChannel == nil {
		t.Fatal("migrated identity did not enroll")
	}
	presence, err := f.service.GetPresence(context.Background(), "alice", &clientpb.ChatPresenceReq{})
	if err != nil || presence.AwayMessage != "legacy away" {
		t.Fatalf("legacy away state changed: %v, %v", presence, err)
	}
}
