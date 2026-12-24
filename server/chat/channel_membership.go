package chat

import (
	"errors"
	"sort"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/server/db/models"
	"gorm.io/gorm"
)

func createChannelWithOwner(tx *gorm.DB, actor string, channel *models.ChatChannel) (models.ChatMember, Delivery, error) {
	owner := models.ChatMember{ChannelID: channel.ID, OperatorName: models.ChatName(actor), Role: int32(clientpb.ChatRole_CHAT_ROLE_OWNER), JoinedAt: channel.CreatedAt}
	if err := tx.Create(channel).Error; err != nil {
		return owner, Delivery{}, err
	}
	if err := tx.Create(&owner).Error; err != nil {
		return owner, Delivery{}, err
	}
	delivery, err := record(tx, &models.ChatEvent{Type: int32(clientpb.ChatEventType_CHAT_EVENT_TYPE_CHANNEL_CREATED), ChannelID: channel.ID, ActorName: models.ChatName(actor)})
	if err == nil {
		channel.LastEventID = delivery.Event.ID
	}
	return owner, delivery, err
}

func joinChannel(tx *gorm.DB, actor string, channel *models.ChatChannel) (*clientpb.ChatChannel, []Delivery, error) {
	if yes, err := banned(tx, channel.ID, actor); err != nil {
		return nil, nil, err
	} else if yes {
		return nil, nil, denied()
	}
	_, err := member(tx, channel.ID, actor)
	if err == nil {
		result, err := memberChannelDetails(tx, actor, channel)
		return result, nil, err
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, err
	}
	members, err := membersForJoin(tx, channel, actor)
	if err != nil {
		return nil, nil, err
	}
	value := models.ChatMember{ChannelID: channel.ID, OperatorName: models.ChatName(actor), Role: int32(clientpb.ChatRole_CHAT_ROLE_MEMBER), JoinedAt: time.Now().UTC()}
	if err := tx.Create(&value).Error; err != nil {
		return nil, nil, err
	}
	if err := exact(tx.Where("channel_id = ?", channel.ID), "operator_name", actor).Delete(&models.ChatInvitation{}).Error; err != nil {
		return nil, nil, err
	}
	delivery, err := record(tx, &models.ChatEvent{Type: int32(clientpb.ChatEventType_CHAT_EVENT_TYPE_JOIN), ChannelID: channel.ID, ActorName: models.ChatName(actor), TargetName: models.ChatName(actor)})
	if err != nil {
		return nil, nil, err
	}
	channel.LastEventID = delivery.Event.ID
	members = append(members, value)
	sort.Slice(members, func(i, j int) bool { return members[i].OperatorName < members[j].OperatorName })
	result, err := memberChannelProto(tx, actor, channel, members)
	return result, []Delivery{delivery}, err
}

func memberChannelDetails(tx *gorm.DB, actor string, channel *models.ChatChannel) (*clientpb.ChatChannel, error) {
	members, err := channelMembers(tx, channel.ID)
	if err != nil {
		return nil, err
	}
	return memberChannelProto(tx, actor, channel, members)
}
