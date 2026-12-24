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

// CreateChannel creates a channel with the authenticated actor as its owner.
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
		result, err = memberChannelProto(tx, actor, &channel, []models.ChatMember{owner})
		return []Delivery{delivery}, err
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

// ListChannels lists channels visible to the actor without disclosing membership.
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

// GetChannel returns visible channel metadata and, for members, its membership.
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
	if joined {
		result, err := memberChannelProto(tx, actor, channel, members)
		return result, dbError(err)
	}
	return channelProto(channel, members), nil
}

// UpdateChannel updates authorized channel settings and records their events atomically.
func (s *Service) UpdateChannel(ctx context.Context, actor string, req *clientpb.ChatUpdateChannelReq) (*clientpb.ChatChannel, error) {
	if err := validateChannelUpdate(req); err != nil {
		return nil, err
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
		modes := updatesChannelModes(req)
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
		applyChannelUpdate(channel, req)
		if err := tx.Save(channel).Error; err != nil {
			return nil, err
		}
		deliveries, err := recordChannelUpdate(tx, actor, channel, req.Topic != nil, modes)
		if err != nil {
			return nil, err
		}
		result, err = memberChannelProto(tx, actor, channel, members)
		return deliveries, err
	})
	return result, err
}

// JoinChannel joins an eligible actor and consumes any invitation atomically.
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
			result, err = memberChannelProto(tx, actor, channel, members)
			return nil, err
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		members, err := membersForJoin(tx, channel, actor)
		if err != nil {
			return nil, err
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
		result, err = memberChannelProto(tx, actor, channel, members)
		return []Delivery{delivery}, err
	})
	return result, err
}

// PartChannel removes the actor from a channel after ownership has been transferred.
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

// SetMemberRole changes a member role, enforcing ownership and moderation privileges.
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
		if err := authorizeRoleChange(who, target, req.Role); err != nil {
			return nil, err
		}
		deliveries, err := transferChannelOwnership(tx, actor, who, req)
		if err != nil {
			return nil, err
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

// Invite creates an invitation for an eligible operator.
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

// Kick removes a subordinate member from a channel.
func (s *Service) Kick(ctx context.Context, actor string, req *clientpb.ChatMemberActionReq) error {
	return s.remove(ctx, actor, req, false)
}

// Ban bans an eligible operator and removes their membership and invitation.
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
		if err := authorizeRemoval(tx, actor, who, req, ban); err != nil {
			return nil, err
		}
		if ban {
			created, err := createChannelBan(tx, actor, req)
			if err != nil || !created {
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

// Unban removes a channel ban without restoring membership or an invitation.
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

// ListBans returns the ban list to a channel moderator.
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
