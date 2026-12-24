package chat

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/server/db/models"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
)

func (s *Service) CreateChannel(ctx context.Context, actor string, req *clientpb.ChatCreateChannelReq) (*clientpb.ChatChannel, error) {
	if req == nil {
		return nil, invalid("request is required")
	}
	name := strings.ToLower(req.Name)
	if !channelName.MatchString(name) {
		return nil, invalid("channel name must be # followed by 1-63 ASCII letters, digits, underscores or hyphens")
	}
	if err := validateText(req.Topic, MaxMetadataBytes, false); err != nil {
		return nil, err
	}
	if req.MemberLimit > MaxMembers {
		return nil, invalid("member limit exceeds 1000")
	}
	var result *clientpb.ChatChannel
	err := s.mutate(ctx, actor, func(tx *gorm.DB) ([]Delivery, error) {
		var count int64
		if err := tx.Model(&models.ChatChannel{}).Where("name = ?", name).Count(&count).Error; err != nil {
			return nil, err
		}
		if count > 0 {
			return nil, status.Error(codes.AlreadyExists, "channel name already exists")
		}
		now := time.Now().UTC()
		channel := models.ChatChannel{ID: models.NewUUID().String(), Name: name, Topic: req.Topic,
			Private: req.Private, InviteOnly: req.InviteOnly, Moderated: req.Moderated, TopicRestricted: req.TopicRestricted,
			MemberLimit: req.MemberLimit, CreatedAt: now}
		if err := tx.Create(&channel).Error; err != nil {
			return nil, err
		}
		owner := models.ChatMember{ChannelID: channel.ID, OperatorName: models.ChatName(actor), Role: int32(clientpb.ChatRole_CHAT_ROLE_OWNER), JoinedAt: now}
		if err := tx.Create(&owner).Error; err != nil {
			return nil, err
		}
		delivery, err := record(tx, &models.ChatEvent{Type: int32(clientpb.ChatEventType_CHAT_EVENT_TYPE_CHANNEL_CREATED), ChannelID: channel.ID, ActorName: models.ChatName(actor)})
		if err != nil {
			return nil, err
		}
		channel.LastEventID = delivery.Event.ID
		result = channelProto(&channel, []models.ChatMember{owner})
		return []Delivery{delivery}, nil
	})
	return result, err
}

// channelVisible permits metadata discovery. Membership alone grants access to
// membership lists and history; an invitation does not grant those privileges.
func channelVisible(tx *gorm.DB, channel *models.ChatChannel, actor string) (bool, bool, error) {
	if yes, err := banned(tx, channel.ID, actor); err != nil {
		return false, false, err
	} else if yes {
		return false, false, nil
	}
	_, err := member(tx, channel.ID, actor)
	if err == nil {
		return true, true, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return false, false, err
	}
	if !channel.Private {
		return true, false, nil
	}
	invited, err := invitation(tx, channel.ID, actor)
	return invited, false, err
}

func (s *Service) ListChannels(ctx context.Context, actor string, req *clientpb.ChatListChannelsReq) (*clientpb.ChatChannels, error) {
	if req == nil {
		return nil, invalid("request is required")
	}
	limit, err := pageSize(req.Limit)
	if err != nil {
		return nil, err
	}
	if req.AfterName != "" && !channelName.MatchString(req.AfterName) {
		return nil, invalid("invalid channel cursor")
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	tx := s.session().WithContext(ctx)
	if err := eligible(tx, actor); err != nil {
		return nil, dbError(err)
	}
	result := &clientpb.ChatChannels{}
	// Scan in bounded batches: private channels may occupy a whole DB page.
	cursor := req.AfterName
	for {
		var channels []models.ChatChannel
		if err := tx.Where("name > ?", cursor).Order("name ASC").Limit(MaxPageSize).Find(&channels).Error; err != nil {
			return nil, dbError(err)
		}
		for i := range channels {
			channel := &channels[i]
			cursor = channel.Name
			visible, _, err := channelVisible(tx, channel, actor)
			if err != nil {
				return nil, dbError(err)
			}
			if !visible {
				continue
			}
			if len(result.Channels) == limit {
				result.NextName = result.Channels[len(result.Channels)-1].Name
				return result, nil
			}
			result.Channels = append(result.Channels, channelProto(channel, nil))
		}
		if len(channels) < MaxPageSize {
			return result, nil
		}
	}
}

func (s *Service) GetChannel(ctx context.Context, actor string, req *clientpb.ChatChannelReq) (*clientpb.ChatChannel, error) {
	if req == nil {
		return nil, invalid("request is required")
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	tx := s.session().WithContext(ctx)
	if err := eligible(tx, actor); err != nil {
		return nil, dbError(err)
	}
	channel, err := loadChannel(tx, req.ChannelID)
	if err != nil {
		return nil, dbError(err)
	}
	visible, joined, err := channelVisible(tx, channel, actor)
	if err != nil {
		return nil, dbError(err)
	}
	if !visible {
		return nil, hidden()
	}
	var members []models.ChatMember
	if joined {
		members, err = channelMembers(tx, channel.ID)
	}
	if err != nil {
		return nil, dbError(err)
	}
	return channelProto(channel, members), nil
}

func (s *Service) UpdateChannel(ctx context.Context, actor string, req *clientpb.ChatUpdateChannelReq) (*clientpb.ChatChannel, error) {
	if req == nil {
		return nil, invalid("request is required")
	}
	if req.Topic != nil {
		if err := validateText(*req.Topic, MaxMetadataBytes, false); err != nil {
			return nil, err
		}
	}
	if req.MemberLimit != nil && *req.MemberLimit > MaxMembers {
		return nil, invalid("member limit exceeds 1000")
	}
	var result *clientpb.ChatChannel
	err := s.mutate(ctx, actor, func(tx *gorm.DB) ([]Delivery, error) {
		channel, err := loadChannel(tx, req.ChannelID)
		if err != nil {
			return nil, err
		}
		who, err := requireMember(tx, channel.ID, actor)
		if err != nil {
			return nil, err
		}
		modes := req.Private != nil || req.InviteOnly != nil || req.Moderated != nil || req.TopicRestricted != nil || req.MemberLimit != nil
		if (modes || (req.Topic != nil && channel.TopicRestricted)) && who.Role < int32(clientpb.ChatRole_CHAT_ROLE_OPERATOR) {
			return nil, denied()
		}
		members, err := channelMembers(tx, channel.ID)
		if err != nil {
			return nil, err
		}
		if req.MemberLimit != nil && *req.MemberLimit != 0 && int(*req.MemberLimit) < len(members) {
			return nil, status.Error(codes.FailedPrecondition, "member limit is below current membership")
		}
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
		if err := tx.Save(channel).Error; err != nil {
			return nil, err
		}
		var deliveries []Delivery
		if req.Topic != nil {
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
		result = channelProto(channel, members)
		return deliveries, nil
	})
	return result, err
}

func (s *Service) JoinChannel(ctx context.Context, actor string, req *clientpb.ChatJoinChannelReq) (*clientpb.ChatChannel, error) {
	if req == nil {
		return nil, invalid("request is required")
	}
	var result *clientpb.ChatChannel
	err := s.mutate(ctx, actor, func(tx *gorm.DB) ([]Delivery, error) {
		channel, err := loadChannel(tx, req.ChannelID)
		if err != nil {
			return nil, err
		}
		if yes, err := banned(tx, channel.ID, actor); err != nil {
			return nil, err
		} else if yes {
			return nil, denied()
		}
		_, err = member(tx, channel.ID, actor)
		if err == nil {
			members, err := channelMembers(tx, channel.ID)
			if err != nil {
				return nil, err
			}
			result = channelProto(channel, members)
			return nil, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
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
		value := models.ChatMember{ChannelID: channel.ID, OperatorName: models.ChatName(actor), Role: int32(clientpb.ChatRole_CHAT_ROLE_MEMBER), JoinedAt: time.Now().UTC()}
		if err := tx.Create(&value).Error; err != nil {
			return nil, err
		}
		if err := exact(tx.Where("channel_id = ?", channel.ID), "operator_name", actor).Delete(&models.ChatInvitation{}).Error; err != nil {
			return nil, err
		}
		delivery, err := record(tx, &models.ChatEvent{Type: int32(clientpb.ChatEventType_CHAT_EVENT_TYPE_JOIN), ChannelID: channel.ID, ActorName: models.ChatName(actor), TargetName: models.ChatName(actor)})
		if err != nil {
			return nil, err
		}
		channel.LastEventID = delivery.Event.ID
		members = append(members, value)
		sort.Slice(members, func(i, j int) bool { return members[i].OperatorName < members[j].OperatorName })
		result = channelProto(channel, members)
		return []Delivery{delivery}, nil
	})
	return result, err
}

func (s *Service) PartChannel(ctx context.Context, actor string, req *clientpb.ChatPartChannelReq) error {
	if req == nil {
		return invalid("request is required")
	}
	if err := validateText(req.Reason, MaxMetadataBytes, false); err != nil {
		return err
	}
	return s.mutate(ctx, actor, func(tx *gorm.DB) ([]Delivery, error) {
		if _, err := loadChannel(tx, req.ChannelID); err != nil {
			return nil, err
		}
		who, err := requireMember(tx, req.ChannelID, actor)
		if err != nil {
			return nil, err
		}
		if who.Role == int32(clientpb.ChatRole_CHAT_ROLE_OWNER) {
			return nil, status.Error(codes.FailedPrecondition, "transfer channel ownership before leaving")
		}
		if err := exact(tx.Where("channel_id = ?", req.ChannelID), "operator_name", actor).Delete(&models.ChatMember{}).Error; err != nil {
			return nil, err
		}
		delivery, err := record(tx, &models.ChatEvent{Type: int32(clientpb.ChatEventType_CHAT_EVENT_TYPE_PART), ChannelID: req.ChannelID, ActorName: models.ChatName(actor), TargetName: models.ChatName(actor), Body: req.Reason}, actor)
		return []Delivery{delivery}, err
	})
}

func (s *Service) SetMemberRole(ctx context.Context, actor string, req *clientpb.ChatMemberActionReq) error {
	if req == nil {
		return invalid("request is required")
	}
	if req.Role < clientpb.ChatRole_CHAT_ROLE_MEMBER || req.Role > clientpb.ChatRole_CHAT_ROLE_OWNER {
		return invalid("invalid member role")
	}
	if err := validateText(req.Reason, MaxMetadataBytes, false); err != nil {
		return err
	}
	return s.mutate(ctx, actor, func(tx *gorm.DB) ([]Delivery, error) {
		if _, err := loadChannel(tx, req.ChannelID); err != nil {
			return nil, err
		}
		who, err := requireModerator(tx, req.ChannelID, actor)
		if err != nil {
			return nil, err
		}
		target, err := requireMember(tx, req.ChannelID, req.OperatorName)
		if err != nil {
			return nil, err
		}
		if target.Role == int32(req.Role) {
			return nil, nil
		}
		if target.Role == int32(clientpb.ChatRole_CHAT_ROLE_OWNER) {
			return nil, status.Error(codes.FailedPrecondition, "transfer channel ownership instead of demoting the owner")
		}
		// Only the owner can appoint/demote operators, or transfer ownership.
		if who.Role != int32(clientpb.ChatRole_CHAT_ROLE_OWNER) && (target.Role >= int32(clientpb.ChatRole_CHAT_ROLE_OPERATOR) || req.Role >= clientpb.ChatRole_CHAT_ROLE_OPERATOR) {
			return nil, denied()
		}
		var deliveries []Delivery
		if req.Role == clientpb.ChatRole_CHAT_ROLE_OWNER {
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
			deliveries = append(deliveries, delivery)
		}
		if err := exact(tx.Model(&models.ChatMember{}).Where("channel_id = ?", req.ChannelID), "operator_name", req.OperatorName).Update("role", int32(req.Role)).Error; err != nil {
			return nil, err
		}
		delivery, err := record(tx, &models.ChatEvent{Type: int32(clientpb.ChatEventType_CHAT_EVENT_TYPE_ROLE), ChannelID: req.ChannelID, ActorName: models.ChatName(actor), TargetName: models.ChatName(req.OperatorName), Role: int32(req.Role), Body: req.Reason})
		if err != nil {
			return nil, err
		}
		return append(deliveries, delivery), nil
	})
}

func (s *Service) Invite(ctx context.Context, actor string, req *clientpb.ChatMemberActionReq) error {
	if req == nil {
		return invalid("request is required")
	}
	if err := validateText(req.Reason, MaxMetadataBytes, false); err != nil {
		return err
	}
	return s.mutate(ctx, actor, func(tx *gorm.DB) ([]Delivery, error) {
		if _, err := loadChannel(tx, req.ChannelID); err != nil {
			return nil, err
		}
		if _, err := requireModerator(tx, req.ChannelID, actor); err != nil {
			return nil, err
		}
		if err := eligible(tx, req.OperatorName); err != nil {
			return nil, err
		}
		if yes, err := banned(tx, req.ChannelID, req.OperatorName); err != nil {
			return nil, err
		} else if yes {
			return nil, status.Error(codes.FailedPrecondition, "operator is banned")
		}
		if _, err := member(tx, req.ChannelID, req.OperatorName); err == nil {
			return nil, status.Error(codes.AlreadyExists, "operator is already a channel member")
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		if yes, err := invitation(tx, req.ChannelID, req.OperatorName); err != nil {
			return nil, err
		} else if yes {
			return nil, nil
		}
		value := models.ChatInvitation{ChannelID: req.ChannelID, OperatorName: models.ChatName(req.OperatorName), ActorName: models.ChatName(actor), Reason: req.Reason, CreatedAt: time.Now().UTC()}
		if err := tx.Create(&value).Error; err != nil {
			return nil, err
		}
		delivery, err := record(tx, &models.ChatEvent{Type: int32(clientpb.ChatEventType_CHAT_EVENT_TYPE_INVITE), ChannelID: req.ChannelID, ActorName: models.ChatName(actor), TargetName: models.ChatName(req.OperatorName), Body: req.Reason}, req.OperatorName)
		return []Delivery{delivery}, err
	})
}

func (s *Service) Kick(ctx context.Context, actor string, req *clientpb.ChatMemberActionReq) error {
	return s.remove(ctx, actor, req, false)
}

func (s *Service) Ban(ctx context.Context, actor string, req *clientpb.ChatMemberActionReq) error {
	return s.remove(ctx, actor, req, true)
}

func (s *Service) remove(ctx context.Context, actor string, req *clientpb.ChatMemberActionReq, ban bool) error {
	if req == nil {
		return invalid("request is required")
	}
	if err := validateText(req.Reason, MaxMetadataBytes, false); err != nil {
		return err
	}
	return s.mutate(ctx, actor, func(tx *gorm.DB) ([]Delivery, error) {
		if _, err := loadChannel(tx, req.ChannelID); err != nil {
			return nil, err
		}
		who, err := requireModerator(tx, req.ChannelID, actor)
		if err != nil {
			return nil, err
		}
		if req.OperatorName == actor {
			return nil, invalid("use part to leave a channel")
		}
		target, err := member(tx, req.ChannelID, req.OperatorName)
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		if err == nil {
			if target.Role == int32(clientpb.ChatRole_CHAT_ROLE_OWNER) || (target.Role >= int32(clientpb.ChatRole_CHAT_ROLE_OPERATOR) && who.Role != int32(clientpb.ChatRole_CHAT_ROLE_OWNER)) {
				return nil, denied()
			}
		} else if !ban {
			return nil, status.Error(codes.NotFound, "channel member not found")
		}
		if ban {
			if err := eligible(tx, req.OperatorName); err != nil {
				return nil, err
			}
			if yes, err := banned(tx, req.ChannelID, req.OperatorName); err != nil {
				return nil, err
			} else if yes {
				return nil, nil
			}
			value := models.ChatBan{ChannelID: req.ChannelID, OperatorName: models.ChatName(req.OperatorName), ActorName: models.ChatName(actor), Reason: req.Reason, CreatedAt: time.Now().UTC()}
			if err := tx.Create(&value).Error; err != nil {
				return nil, err
			}
		}
		if err := exact(tx.Where("channel_id = ?", req.ChannelID), "operator_name", req.OperatorName).Delete(&models.ChatMember{}).Error; err != nil {
			return nil, err
		}
		if err := exact(tx.Where("channel_id = ?", req.ChannelID), "operator_name", req.OperatorName).Delete(&models.ChatInvitation{}).Error; err != nil {
			return nil, err
		}
		kind := clientpb.ChatEventType_CHAT_EVENT_TYPE_KICK
		if ban {
			kind = clientpb.ChatEventType_CHAT_EVENT_TYPE_BAN
		}
		delivery, err := record(tx, &models.ChatEvent{Type: int32(kind), ChannelID: req.ChannelID, ActorName: models.ChatName(actor), TargetName: models.ChatName(req.OperatorName), Body: req.Reason}, req.OperatorName)
		return []Delivery{delivery}, err
	})
}

func (s *Service) Unban(ctx context.Context, actor string, req *clientpb.ChatMemberActionReq) error {
	if req == nil {
		return invalid("request is required")
	}
	if err := validateText(req.Reason, MaxMetadataBytes, false); err != nil {
		return err
	}
	return s.mutate(ctx, actor, func(tx *gorm.DB) ([]Delivery, error) {
		if _, err := loadChannel(tx, req.ChannelID); err != nil {
			return nil, err
		}
		if _, err := requireModerator(tx, req.ChannelID, actor); err != nil {
			return nil, err
		}
		if yes, err := banned(tx, req.ChannelID, req.OperatorName); err != nil {
			return nil, err
		} else if !yes {
			return nil, status.Error(codes.NotFound, "channel ban not found")
		}
		if err := exact(tx.Where("channel_id = ?", req.ChannelID), "operator_name", req.OperatorName).Delete(&models.ChatBan{}).Error; err != nil {
			return nil, err
		}
		delivery, err := record(tx, &models.ChatEvent{Type: int32(clientpb.ChatEventType_CHAT_EVENT_TYPE_UNBAN), ChannelID: req.ChannelID, ActorName: models.ChatName(actor), TargetName: models.ChatName(req.OperatorName), Body: req.Reason})
		return []Delivery{delivery}, err
	})
}

func (s *Service) ListBans(ctx context.Context, actor string, req *clientpb.ChatChannelReq) (*clientpb.ChatBans, error) {
	if req == nil {
		return nil, invalid("request is required")
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	tx := s.session().WithContext(ctx)
	if err := eligible(tx, actor); err != nil {
		return nil, dbError(err)
	}
	if _, err := loadChannel(tx, req.ChannelID); err != nil {
		return nil, dbError(err)
	}
	if _, err := requireModerator(tx, req.ChannelID, actor); err != nil {
		return nil, dbError(err)
	}
	var bans []models.ChatBan
	if err := tx.Where("channel_id = ?", req.ChannelID).Find(&bans).Error; err != nil {
		return nil, dbError(err)
	}
	sort.Slice(bans, func(i, j int) bool { return bans[i].OperatorName < bans[j].OperatorName })
	result := &clientpb.ChatBans{}
	for _, ban := range bans {
		result.Bans = append(result.Bans, &clientpb.ChatBan{OperatorName: string(ban.OperatorName), ActorName: string(ban.ActorName), Reason: ban.Reason, CreatedAt: ban.CreatedAt.UnixMilli()})
	}
	return result, nil
}
