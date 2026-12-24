package chat

import (
	"context"
	"errors"
	"math"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"google.golang.org/protobuf/proto"
)

func readStateMatches(t target, state *clientpb.ChatReadState) bool {
	if state == nil || t.key() == "status" || state.LastReadID > state.LastEventID || state.LastEventID > math.MaxInt64 {
		return false
	}
	if t.ChannelID != "" {
		return state.ChannelID == t.ChannelID && state.OperatorName == ""
	}
	return state.ChannelID == "" && state.OperatorName == t.Name
}

func (b *backend) MarkRead(ctx context.Context, t target, through uint64) (*clientpb.ChatReadState, error) {
	if err := b.available(); err != nil {
		return nil, err
	}
	if t.key() == "status" || through > math.MaxInt64 {
		return nil, errors.New("invalid chat read position")
	}
	req := &clientpb.ChatMarkReadReq{ChannelID: t.ChannelID, ThroughID: through}
	if t.ChannelID == "" {
		req.OperatorName = t.Name
	}
	state, err := backendCall(ctx, b, func(ctx context.Context) (*clientpb.ChatReadState, error) {
		return b.rpc.ChatMarkRead(ctx, req)
	})
	if err != nil {
		return nil, err
	}
	if !readStateMatches(t, state) || state.LastReadID < through {
		return nil, errors.New("server returned an invalid chat read position")
	}
	return proto.Clone(state).(*clientpb.ChatReadState), nil
}
