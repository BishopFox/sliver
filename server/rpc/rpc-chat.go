package rpc

import (
	"context"

	consts "github.com/bishopfox/sliver/client/constants"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/server/chat"
	"github.com/bishopfox/sliver/server/core"
	"github.com/bishopfox/sliver/server/db"
	"github.com/bishopfox/sliver/server/db/models"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var operatorChat = chat.New(db.Session, publishChatEvent)

func publishChatEvent(delivery chat.Delivery) {
	core.EventBroker.Publish(core.Event{
		EventType:      consts.ChatEvent,
		Chat:           delivery.Event,
		ChatRecipients: append([]string(nil), delivery.Recipients...),
	})
}

// chatActor accepts the trusted local console or binds a token account to its
// verified certificate. Remote accounts are rechecked so cached tokens cannot
// outlive account removal or restriction.
func chatActor(ctx context.Context) (string, error) {
	name, err := chat.OperatorName(ctx)
	if err != nil {
		return "", err
	}
	if chat.IsLocalServer(ctx) {
		return name, nil
	}
	id, err := chat.OperatorID(ctx)
	if err != nil {
		return "", err
	}
	var operator models.Operator
	if err := db.Session().WithContext(ctx).Where("id = ?", id).First(&operator).Error; err != nil {
		return "", status.Error(codes.Unauthenticated, "chat requires an active operator account")
	}
	if operator.Name != name || !operator.PermissionAll {
		return "", status.Error(codes.PermissionDenied, "chat requires operator access")
	}
	return name, nil
}

// chatEventVisible requires both the audience at commit time and current
// authorization. A queued message must not reach a member who has since left.
func chatEventVisible(ctx context.Context, event core.Event) bool {
	if event.Chat == nil || event.EventType != consts.ChatEvent {
		return false
	}
	name, err := chatActor(ctx)
	if err != nil {
		return false
	}
	for _, recipient := range event.ChatRecipients {
		if recipient == name {
			return operatorChat.CanReceive(ctx, name, event.Chat)
		}
	}
	return false
}

// ChatCreateChannel creates a channel owned by the authenticated chat actor.
func (rpc *Server) ChatCreateChannel(ctx context.Context, req *clientpb.ChatCreateChannelReq) (*clientpb.ChatChannel, error) {
	actor, err := chatActor(ctx)
	if err != nil {
		return nil, err
	}
	return operatorChat.CreateChannel(ctx, actor, req)
}

// ChatListChannels lists channels visible to the authenticated chat actor.
func (rpc *Server) ChatListChannels(ctx context.Context, req *clientpb.ChatListChannelsReq) (*clientpb.ChatChannels, error) {
	actor, err := chatActor(ctx)
	if err != nil {
		return nil, err
	}
	return operatorChat.ListChannels(ctx, actor, req)
}

// ChatGetChannel returns channel metadata permitted by current membership.
func (rpc *Server) ChatGetChannel(ctx context.Context, req *clientpb.ChatChannelReq) (*clientpb.ChatChannel, error) {
	actor, err := chatActor(ctx)
	if err != nil {
		return nil, err
	}
	return operatorChat.GetChannel(ctx, actor, req)
}

// ChatUpdateChannel updates channel settings within the actor's privileges.
func (rpc *Server) ChatUpdateChannel(ctx context.Context, req *clientpb.ChatUpdateChannelReq) (*clientpb.ChatChannel, error) {
	actor, err := chatActor(ctx)
	if err != nil {
		return nil, err
	}
	return operatorChat.UpdateChannel(ctx, actor, req)
}

// ChatJoinChannel joins the actor to a channel under its admission rules.
func (rpc *Server) ChatJoinChannel(ctx context.Context, req *clientpb.ChatJoinChannelReq) (*clientpb.ChatChannel, error) {
	actor, err := chatActor(ctx)
	if err != nil {
		return nil, err
	}
	return operatorChat.JoinChannel(ctx, actor, req)
}

// ChatPartChannel removes the actor's durable channel membership.
func (rpc *Server) ChatPartChannel(ctx context.Context, req *clientpb.ChatPartChannelReq) (*commonpb.Empty, error) {
	actor, err := chatActor(ctx)
	if err != nil {
		return nil, err
	}
	if err := operatorChat.PartChannel(ctx, actor, req); err != nil {
		return nil, err
	}
	return &commonpb.Empty{}, nil
}

// ChatSetMemberRole changes channel roles under the actor's moderation privileges.
func (rpc *Server) ChatSetMemberRole(ctx context.Context, req *clientpb.ChatMemberActionReq) (*commonpb.Empty, error) {
	actor, err := chatActor(ctx)
	if err != nil {
		return nil, err
	}
	if err := operatorChat.SetMemberRole(ctx, actor, req); err != nil {
		return nil, err
	}
	return &commonpb.Empty{}, nil
}

// ChatInvite invites an eligible operator to a channel.
func (rpc *Server) ChatInvite(ctx context.Context, req *clientpb.ChatMemberActionReq) (*commonpb.Empty, error) {
	actor, err := chatActor(ctx)
	if err != nil {
		return nil, err
	}
	if err := operatorChat.Invite(ctx, actor, req); err != nil {
		return nil, err
	}
	return &commonpb.Empty{}, nil
}

// ChatKick removes a subordinate member from a channel.
func (rpc *Server) ChatKick(ctx context.Context, req *clientpb.ChatMemberActionReq) (*commonpb.Empty, error) {
	actor, err := chatActor(ctx)
	if err != nil {
		return nil, err
	}
	if err := operatorChat.Kick(ctx, actor, req); err != nil {
		return nil, err
	}
	return &commonpb.Empty{}, nil
}

// ChatBan bans an operator and removes their membership and invitation.
func (rpc *Server) ChatBan(ctx context.Context, req *clientpb.ChatMemberActionReq) (*commonpb.Empty, error) {
	actor, err := chatActor(ctx)
	if err != nil {
		return nil, err
	}
	if err := operatorChat.Ban(ctx, actor, req); err != nil {
		return nil, err
	}
	return &commonpb.Empty{}, nil
}

// ChatUnban removes a channel ban.
func (rpc *Server) ChatUnban(ctx context.Context, req *clientpb.ChatMemberActionReq) (*commonpb.Empty, error) {
	actor, err := chatActor(ctx)
	if err != nil {
		return nil, err
	}
	if err := operatorChat.Unban(ctx, actor, req); err != nil {
		return nil, err
	}
	return &commonpb.Empty{}, nil
}

// ChatListBans lists bans for an authorized channel moderator.
func (rpc *Server) ChatListBans(ctx context.Context, req *clientpb.ChatChannelReq) (*clientpb.ChatBans, error) {
	actor, err := chatActor(ctx)
	if err != nil {
		return nil, err
	}
	return operatorChat.ListBans(ctx, actor, req)
}

// ChatSendMessage stores a message using the authenticated sender identity.
func (rpc *Server) ChatSendMessage(ctx context.Context, req *clientpb.ChatSendMessageReq) (*clientpb.ChatEvent, error) {
	actor, err := chatActor(ctx)
	if err != nil {
		return nil, err
	}
	return operatorChat.SendMessage(ctx, actor, req)
}

// ChatGetHistory returns history authorized by the actor's current access.
func (rpc *Server) ChatGetHistory(ctx context.Context, req *clientpb.ChatHistoryReq) (*clientpb.ChatHistory, error) {
	actor, err := chatActor(ctx)
	if err != nil {
		return nil, err
	}
	return operatorChat.GetHistory(ctx, actor, req)
}

// ChatListDMs lists the actor's direct conversations.
func (rpc *Server) ChatListDMs(ctx context.Context, req *clientpb.ChatListDMsReq) (*clientpb.ChatDMs, error) {
	actor, err := chatActor(ctx)
	if err != nil {
		return nil, err
	}
	return operatorChat.ListDMs(ctx, actor, req)
}

// ChatSetAway persists away state and includes current operator connectivity.
func (rpc *Server) ChatSetAway(ctx context.Context, req *clientpb.ChatSetAwayReq) (*clientpb.ChatPresence, error) {
	actor, err := chatActor(ctx)
	if err != nil {
		return nil, err
	}
	presence, err := operatorChat.SetAway(ctx, actor, req)
	if err == nil {
		presence.Online = isOperatorOnline(presence.OperatorName)
	}
	return presence, err
}

// ChatGetPresence returns away state and current operator connectivity.
func (rpc *Server) ChatGetPresence(ctx context.Context, req *clientpb.ChatPresenceReq) (*clientpb.ChatPresence, error) {
	actor, err := chatActor(ctx)
	if err != nil {
		return nil, err
	}
	presence, err := operatorChat.GetPresence(ctx, actor, req)
	if err == nil {
		presence.Online = isOperatorOnline(presence.OperatorName)
	}
	return presence, err
}

// ChatMarkRead advances the authenticated actor's private conversation cursor.
func (rpc *Server) ChatMarkRead(ctx context.Context, req *clientpb.ChatMarkReadReq) (*clientpb.ChatReadState, error) {
	actor, err := chatActor(ctx)
	if err != nil {
		return nil, err
	}
	return operatorChat.MarkRead(ctx, actor, req)
}

// ChatSearch searches messages currently accessible to the authenticated actor.
func (rpc *Server) ChatSearch(ctx context.Context, req *clientpb.ChatSearchReq) (*clientpb.ChatSearchResults, error) {
	actor, err := chatActor(ctx)
	if err != nil {
		return nil, err
	}
	return operatorChat.Search(ctx, actor, req)
}

// ChatOpen enrolls the authenticated identity in the default channel once.
func (rpc *Server) ChatOpen(ctx context.Context, _ *commonpb.Empty) (*clientpb.ChatOpenState, error) {
	actor, err := chatActor(ctx)
	if err != nil {
		return nil, err
	}
	return operatorChat.Open(ctx, actor)
}
