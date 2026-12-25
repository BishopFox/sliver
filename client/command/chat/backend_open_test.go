package chat

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type openingRPCStub struct {
	*backendRPCStub
	opening  *clientpb.ChatOpenState
	err      error
	deadline time.Time
}

func (s *openingRPCStub) ChatOpen(ctx context.Context, _ *commonpb.Empty, _ ...grpc.CallOption) (*clientpb.ChatOpenState, error) {
	s.calls = append(s.calls, "open")
	s.deadline, _ = ctx.Deadline()
	return s.opening, s.err
}

func openingStub() *openingRPCStub {
	rpc := &openingRPCStub{backendRPCStub: backendStub()}
	rpc.channel.Name = "#default"
	rpc.opening = &clientpb.ChatOpenState{DefaultChannel: rpc.channel}
	return rpc
}

func TestChatOpenSnapshotRunsBeforeReadOnlyRestoration(t *testing.T) {
	rpc := openingStub()
	b := &backend{rpc: rpc, timeout: time.Second}
	before := time.Now()
	value, err := b.OpenSnapshot(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if value.DefaultChannelID != rpc.channel.ID || value.Self.OperatorName != "alice" || len(value.Channels) != 1 {
		t.Fatalf("incomplete opening snapshot: %+v", value)
	}
	if !reflect.DeepEqual(rpc.calls, []string{"open", "presence", "channels", "detail", "dms", "operators"}) {
		t.Fatalf("opening sequence: %v", rpc.calls)
	}
	if rpc.deadline.Before(before) || rpc.deadline.After(before.Add(2*time.Second)) {
		t.Fatal("opening has no bounded request deadline")
	}
	rpc.calls = nil
	value, err = b.Snapshot(context.Background())
	if err != nil || value.DefaultChannelID != "" || strings.Contains(strings.Join(rpc.calls, ","), "open") {
		t.Fatalf("ordinary snapshot mutated membership: %v %v", rpc.calls, err)
	}
}

func TestChatOpenSnapshotSupportsOlderServers(t *testing.T) {
	rpc := openingStub()
	rpc.err = status.Error(codes.Unimplemented, "old server")
	value, err := (&backend{rpc: rpc}).OpenSnapshot(context.Background())
	if err != nil || value.Self.OperatorName != "alice" || value.DefaultChannelID != "" {
		t.Fatalf("older chat server became unusable: %+v %v", value, err)
	}
}

func TestChatOpenSnapshotRejectsInvalidOpening(t *testing.T) {
	for _, opening := range []*clientpb.ChatOpenState{
		nil,
		{DefaultChannel: &clientpb.ChatChannel{Name: "#default"}},
		{DefaultChannel: &clientpb.ChatChannel{ID: "room", Name: "#other"}},
	} {
		rpc := openingStub()
		rpc.opening = opening
		if _, err := (&backend{rpc: rpc}).OpenSnapshot(context.Background()); err == nil {
			t.Fatalf("accepted invalid opening: %+v", opening)
		}
		if !reflect.DeepEqual(rpc.calls, []string{"open"}) {
			t.Fatal("invalid opening continued startup")
		}
	}
}

func TestChatOpenSnapshotRetainsDeniedEnrollmentNotice(t *testing.T) {
	rpc := openingStub()
	rpc.opening = &clientpb.ChatOpenState{Notice: "Automatic enrollment was skipped."}
	value, err := (&backend{rpc: rpc}).OpenSnapshot(context.Background())
	if err != nil || value.DefaultChannelID != "" || value.OpenNotice != rpc.opening.Notice {
		t.Fatalf("skipped enrollment blocked chat: %+v %v", value, err)
	}
}

func TestChatOpenSnapshotDoesNotRetryTransientFailure(t *testing.T) {
	rpc := openingStub()
	rpc.err = status.Error(codes.Unavailable, "disconnected")
	_, err := (&backend{rpc: rpc}).OpenSnapshot(context.Background())
	if status.Code(err) != codes.Unavailable || !reflect.DeepEqual(rpc.calls, []string{"open"}) {
		t.Fatalf("unexpected retry or error: %v %v", rpc.calls, err)
	}
}
