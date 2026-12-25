package chat

import (
	"context"
	"errors"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/server/db/models"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
)

// DefaultChannelName is the initial public conversation on this server.
const DefaultChannelName = "#default"

// Open creates the default channel when needed and enrolls an identity at most
// once. Keeping enrollment in the database makes retries and multiple clients
// idempotent, including after the operator leaves or is removed from the room.
func (s *Service) Open(ctx context.Context, actor string) (*clientpb.ChatOpenState, error) {
	result := &clientpb.ChatOpenState{}
	err := s.mutate(ctx, actor, func(tx *gorm.DB) ([]Delivery, error) {
		channel, deliveries, err := ensureDefaultChannel(tx)
		if err != nil {
			return nil, err
		}
		first, err := initializeChat(tx, actor)
		if err != nil {
			return nil, err
		}
		var joined []Delivery
		if first {
			result.DefaultChannel, joined, err = enrollDefaultChannel(tx, actor, channel)
		} else {
			result.DefaultChannel, err = currentDefaultChannel(tx, actor, channel)
		}
		if enrollmentDenied(err) {
			if first {
				result.Notice = "Could not automatically join #default; use /join #default if access changes."
			}
			return deliveries, nil
		}
		return append(deliveries, joined...), err
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func ensureDefaultChannel(tx *gorm.DB) (*models.ChatChannel, []Delivery, error) {
	var channel models.ChatChannel
	err := tx.Where("name = ?", DefaultChannelName).First(&channel).Error
	if err == nil {
		return &channel, nil, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, err
	}
	channel = models.ChatChannel{ID: models.NewUUID().String(), Name: DefaultChannelName, TopicRestricted: true, CreatedAt: time.Now().UTC()}
	_, delivery, err := createChannelWithOwner(tx, LocalServerName, &channel)
	return &channel, []Delivery{delivery}, err
}

func initializeChat(tx *gorm.DB, actor string) (bool, error) {
	var value models.ChatPresence
	err := exact(tx, "operator_name", actor).First(&value).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		value = models.ChatPresence{OperatorName: models.ChatName(actor), ChatInitialized: true}
		return true, tx.Create(&value).Error
	}
	if err != nil || value.ChatInitialized {
		return false, err
	}
	err = exact(tx.Model(&models.ChatPresence{}), "operator_name", actor).Update("chat_initialized", true).Error
	return true, err
}

func enrollDefaultChannel(tx *gorm.DB, actor string, channel *models.ChatChannel) (*clientpb.ChatChannel, []Delivery, error) {
	visible, _, err := channelVisible(tx, channel, actor)
	if err != nil {
		return nil, nil, err
	}
	if !visible {
		return nil, nil, denied()
	}
	return joinChannel(tx, actor, channel)
}

func currentDefaultChannel(tx *gorm.DB, actor string, channel *models.ChatChannel) (*clientpb.ChatChannel, error) {
	if _, err := requireMember(tx, channel.ID, actor); err != nil {
		return nil, err
	}
	return memberChannelDetails(tx, actor, channel)
}

func enrollmentDenied(err error) bool {
	return status.Code(err) == codes.PermissionDenied || status.Code(err) == codes.ResourceExhausted
}
