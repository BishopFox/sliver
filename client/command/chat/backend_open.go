package chat

import (
	"context"
	"errors"
	"fmt"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// OpenSnapshot enrolls this identity once on the server before restoring chat.
// Retrying startup is safe: ChatOpen never rejoins an identity after it leaves.
// Periodic reconciliation uses Snapshot directly and does not mutate membership.
func (b *backend) OpenSnapshot(ctx context.Context) (*snapshot, error) {
	if err := b.available(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, chatSnapshotTimeout)
	defer cancel()
	opening, err := backendCall(ctx, b, func(ctx context.Context) (*clientpb.ChatOpenState, error) {
		return b.rpc.ChatOpen(ctx, &commonpb.Empty{})
	})
	if status.Code(err) == codes.Unimplemented {
		// Older chat servers remain usable; only automatic enrollment is absent.
		return b.Snapshot(ctx)
	}
	if err != nil {
		return nil, fmt.Errorf("open chat: %w", err)
	}
	if err := validateChatOpening(opening); err != nil {
		return nil, err
	}
	result, err := b.Snapshot(ctx)
	if err != nil {
		return nil, err
	}
	result.DefaultChannelID = opening.GetDefaultChannel().GetID()
	result.OpenNotice = opening.Notice
	return result, nil
}

func validateChatOpening(opening *clientpb.ChatOpenState) error {
	if opening == nil {
		return errors.New("server returned no chat opening state")
	}
	channel := opening.DefaultChannel
	if channel != nil && (channel.ID == "" || channel.Name != "#default") {
		return errors.New("server returned an invalid default chat channel")
	}
	return nil
}
