package chat

import (
	"errors"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/server/db/models"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
)

func validateChannelUpdate(req *clientpb.ChatUpdateChannelReq) error {
	if req == nil {
		return invalid("request is required")
	}
	if req.Topic != nil {
		if err := validateText(*req.Topic, MaxMetadataBytes, false); err != nil {
			return err
		}
	}
	if req.MemberLimit != nil && *req.MemberLimit > MaxMembers {
		return invalid("member limit exceeds 1000")
	}
	return nil
}

func updatesChannelModes(req *clientpb.ChatUpdateChannelReq) bool {
	return req.Private != nil || req.InviteOnly != nil || req.Moderated != nil || req.TopicRestricted != nil || req.MemberLimit != nil
}

func applyChannelUpdate(channel *models.ChatChannel, req *clientpb.ChatUpdateChannelReq) {
	if req.Topic != nil {
		channel.Topic = *req.Topic
	}
	if req.Private != nil {
		channel.Private = *req.Private
	}
	if req.InviteOnly != nil {
		channel.InviteOnly = *req.InviteOnly
	}
	if req.Moderated != nil {
		channel.Moderated = *req.Moderated
	}
	if req.TopicRestricted != nil {
		channel.TopicRestricted = *req.TopicRestricted
	}
	if req.MemberLimit != nil {
		channel.MemberLimit = *req.MemberLimit
	}
}

func recordChannelUpdate(tx *gorm.DB, actor string, channel *models.ChatChannel, topic, modes bool) ([]Delivery, error) {
	var deliveries []Delivery
	if topic {
		delivery, err := record(tx, &models.ChatEvent{Type: int32(clientpb.ChatEventType_CHAT_EVENT_TYPE_TOPIC), ChannelID: channel.ID, ActorName: models.ChatName(actor), Body: channel.Topic})
		if err != nil {
			return nil, err
		}
		deliveries = append(deliveries, delivery)
		channel.LastEventID = delivery.Event.ID
	}
	if modes {
		delivery, err := record(tx, &models.ChatEvent{Type: int32(clientpb.ChatEventType_CHAT_EVENT_TYPE_MODE), ChannelID: channel.ID, ActorName: models.ChatName(actor)})
		if err != nil {
			return nil, err
		}
		deliveries = append(deliveries, delivery)
		channel.LastEventID = delivery.Event.ID
	}
	return deliveries, nil
}

func membersForJoin(tx *gorm.DB, channel *models.ChatChannel, actor string) ([]models.ChatMember, error) {
	invited, err := invitation(tx, channel.ID, actor)
	if err != nil {
		return nil, err
	}
	if channel.InviteOnly && !invited {
		return nil, denied()
	}
	members, err := channelMembers(tx, channel.ID)
	if err != nil {
		return nil, err
	}
	limit := channel.MemberLimit
	if limit == 0 {
		limit = MaxMembers
	}
	if len(members) >= int(limit) {
		return nil, status.Error(codes.ResourceExhausted, "channel is full")
	}
	return members, nil
}

func authorizeRoleChange(who, target *models.ChatMember, role clientpb.ChatRole) error {
	if target.Role == int32(clientpb.ChatRole_CHAT_ROLE_OWNER) {
		return status.Error(codes.FailedPrecondition, "transfer channel ownership instead of demoting the owner")
	}
	// Only the owner can appoint/demote operators, or transfer ownership.
	if who.Role != int32(clientpb.ChatRole_CHAT_ROLE_OWNER) && (target.Role >= int32(clientpb.ChatRole_CHAT_ROLE_OPERATOR) || role >= clientpb.ChatRole_CHAT_ROLE_OPERATOR) {
		return denied()
	}
	return nil
}

func transferChannelOwnership(tx *gorm.DB, actor string, who *models.ChatMember, req *clientpb.ChatMemberActionReq) ([]Delivery, error) {
	if req.Role != clientpb.ChatRole_CHAT_ROLE_OWNER {
		return nil, nil
	}
	// Durable membership survives account revocation. Never transfer the
	// sole ownership role to an account that can no longer use chat.
	if err := eligible(tx, req.OperatorName); err != nil {
		return nil, err
	}
	if who.Role != int32(clientpb.ChatRole_CHAT_ROLE_OWNER) {
		return nil, denied()
	}
	if err := exact(tx.Model(&models.ChatMember{}).Where("channel_id = ?", req.ChannelID), "operator_name", actor).Update("role", int32(clientpb.ChatRole_CHAT_ROLE_OPERATOR)).Error; err != nil {
		return nil, err
	}
	delivery, err := record(tx, &models.ChatEvent{Type: int32(clientpb.ChatEventType_CHAT_EVENT_TYPE_ROLE), ChannelID: req.ChannelID, ActorName: models.ChatName(actor), TargetName: models.ChatName(actor), Role: int32(clientpb.ChatRole_CHAT_ROLE_OPERATOR)})
	if err != nil {
		return nil, err
	}
	return []Delivery{delivery}, nil
}

func authorizeRemoval(tx *gorm.DB, actor string, who *models.ChatMember, req *clientpb.ChatMemberActionReq, ban bool) error {
	if req.OperatorName == actor {
		return invalid("use part to leave a channel")
	}
	target, err := member(tx, req.ChannelID, req.OperatorName)
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	if err == nil {
		if target.Role == int32(clientpb.ChatRole_CHAT_ROLE_OWNER) || (target.Role >= int32(clientpb.ChatRole_CHAT_ROLE_OPERATOR) && who.Role != int32(clientpb.ChatRole_CHAT_ROLE_OWNER)) {
			return denied()
		}
	} else if !ban {
		return status.Error(codes.NotFound, "channel member not found")
	}
	return nil
}

func createChannelBan(tx *gorm.DB, actor string, req *clientpb.ChatMemberActionReq) (bool, error) {
	if err := eligible(tx, req.OperatorName); err != nil {
		return false, err
	}
	if yes, err := banned(tx, req.ChannelID, req.OperatorName); err != nil {
		return false, err
	} else if yes {
		return false, nil
	}
	value := models.ChatBan{ChannelID: req.ChannelID, OperatorName: models.ChatName(req.OperatorName), ActorName: models.ChatName(actor), Reason: req.Reason, CreatedAt: time.Now().UTC()}
	if err := tx.Create(&value).Error; err != nil {
		return false, err
	}
	return true, nil
}
