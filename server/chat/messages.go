package chat

import (
	"context"
	"errors"
	"math"
	"sort"
	"strings"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/server/db/models"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
)

func validateTarget(channel, operator string) error {
	if (channel == "") == (operator == "") {
		return invalid("specify exactly one channel ID or operator name")
	}
	if channel != "" {
		return channelID(channel)
	}
	if len(operator) > 128 || validateText(operator, 128, false) != nil {
		return invalid("invalid operator name")
	}
	return nil
}

// SendMessage stores an authorized channel or direct message and publishes its committed event.
func (s *Service) SendMessage(ctx context.Context, actor string, req *clientpb.ChatSendMessageReq) (*clientpb.ChatEvent, error) {
	if req == nil {
		return nil, invalid("request is required")
	}
	if err := validateTarget(req.ChannelID, req.OperatorName); err != nil {
		return nil, err
	}
	if err := validateText(req.Body, MaxMessageBytes, true); err != nil {
		return nil, err
	}
	if strings.TrimSpace(req.Body) == "" {
		return nil, invalid("message body is required")
	}
	if req.Kind < clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE || req.Kind > clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_ACTION {
		return nil, invalid("invalid message kind")
	}
	var result *clientpb.ChatEvent
	err := s.mutate(ctx, actor, func(tx *gorm.DB) ([]Delivery, error) {
		if req.ChannelID != "" {
			channel, err := loadChannel(tx, req.ChannelID)
			if err != nil {
				return nil, err
			}
			who, err := requireMember(tx, channel.ID, actor)
			if err != nil {
				return nil, err
			}
			if channel.Moderated && who.Role < int32(clientpb.ChatRole_CHAT_ROLE_VOICE) {
				return nil, denied()
			}
		} else if err := eligible(tx, req.OperatorName); err != nil {
			return nil, err
		}
		delivery, err := record(tx, &models.ChatEvent{Type: int32(clientpb.ChatEventType_CHAT_EVENT_TYPE_MESSAGE), ChannelID: req.ChannelID,
			ActorName: models.ChatName(actor), TargetName: models.ChatName(req.OperatorName), Body: req.Body, MessageKind: int32(req.Kind)})
		if err != nil {
			return nil, err
		}
		result = delivery.Event
		return []Delivery{delivery}, nil
	})
	return result, err
}

// GetHistory returns chronological pages. AfterID walks forward; BeforeID or no
// cursor returns the newest page before that ID. IDs are global, not contiguous
// per conversation. Current membership authorizes all earlier channel history.
func (s *Service) GetHistory(ctx context.Context, actor string, req *clientpb.ChatHistoryReq) (*clientpb.ChatHistory, error) {
	limit, err := validateHistoryRequest(req)
	if err != nil {
		return nil, err
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	tx := s.session().WithContext(ctx)
	if err := eligible(tx, actor); err != nil {
		return nil, dbError(err)
	}
	query, err := historyQuery(tx, actor, req)
	if err != nil {
		return nil, dbError(err)
	}
	if req.AfterID != 0 {
		query = query.Where("id > ?", req.AfterID).Order("id ASC")
	} else {
		if req.BeforeID != 0 {
			query = query.Where("id < ?", req.BeforeID)
		}
		query = query.Order("id DESC")
	}
	var events []models.ChatEvent
	if err := query.Limit(limit + 1).Find(&events).Error; err != nil {
		return nil, dbError(err)
	}
	state, err := readState(tx, actor, req.ChannelID, req.OperatorName)
	if err != nil {
		return nil, dbError(err)
	}
	return historyResults(events, limit, req.AfterID == 0, state), nil
}

func historyResults(events []models.ChatEvent, limit int, reverse bool, state *clientpb.ChatReadState) *clientpb.ChatHistory {
	result := &clientpb.ChatHistory{HasMore: len(events) > limit, ReadState: state}
	if result.HasMore {
		events = events[:limit]
	}
	if reverse {
		for i, j := 0, len(events)-1; i < j; i, j = i+1, j-1 {
			events[i], events[j] = events[j], events[i]
		}
	}
	for i := range events {
		result.Events = append(result.Events, eventProto(&events[i]))
	}
	return result
}

func validateHistoryRequest(req *clientpb.ChatHistoryReq) (int, error) {
	if req == nil {
		return 0, invalid("request is required")
	}
	if err := validateTarget(req.ChannelID, req.OperatorName); err != nil {
		return 0, err
	}
	if req.AfterID != 0 && req.BeforeID != 0 {
		return 0, invalid("after and before cursors are mutually exclusive")
	}
	if req.AfterID > math.MaxInt64 || req.BeforeID > math.MaxInt64 {
		return 0, invalid("history cursor out of range")
	}
	return pageSize(req.Limit)
}

func historyQuery(tx *gorm.DB, actor string, req *clientpb.ChatHistoryReq) (*gorm.DB, error) {
	query := tx.Model(&models.ChatEvent{})
	if req.ChannelID != "" {
		if _, err := loadChannel(tx, req.ChannelID); err != nil {
			return nil, err
		}
		if _, err := requireMember(tx, req.ChannelID, actor); err != nil {
			return nil, err
		}
		query = query.Where("channel_id = ?", req.ChannelID)
	} else {
		// Retained direct history remains readable after a peer is revoked. The
		// peer need not currently have an operator record, unlike a send target.
		query = query.Where("channel_id = ? AND type = ?", "", int32(clientpb.ChatEventType_CHAT_EVENT_TYPE_MESSAGE)).Where(
			"(actor_name = ? AND target_name = ?) OR (actor_name = ? AND target_name = ?)", actor, req.OperatorName, req.OperatorName, actor)
	}
	return query, nil
}

// ListDMs lists the actor's direct conversations in operator-name order.
func (s *Service) ListDMs(ctx context.Context, actor string, req *clientpb.ChatListDMsReq) (*clientpb.ChatDMs, error) {
	if req == nil {
		return nil, invalid("request is required")
	}
	limit, err := pageSize(req.Limit)
	if err != nil {
		return nil, err
	}
	if err := validateText(req.AfterName, 128, false); err != nil {
		return nil, err
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	tx := s.session().WithContext(ctx)
	if err := eligible(tx, actor); err != nil {
		return nil, dbError(err)
	}
	type conversationRow struct {
		ActorName   models.ChatName
		TargetName  models.ChatName
		LastEventID uint64
	}
	var rows []conversationRow
	if err := tx.Model(&models.ChatEvent{}).Select("actor_name, target_name, MAX(id) AS last_event_id").
		Where("channel_id = ? AND type = ?", "", int32(clientpb.ChatEventType_CHAT_EVENT_TYPE_MESSAGE)).
		Where("actor_name = ? OR target_name = ?", actor, actor).
		Group("actor_name, target_name").Scan(&rows).Error; err != nil {
		return nil, dbError(err)
	}
	latest := map[string]uint64{}
	for _, row := range rows {
		peer := string(row.ActorName)
		if peer == actor {
			peer = string(row.TargetName)
		} else if string(row.TargetName) != actor {
			continue
		}
		if peer > req.AfterName && row.LastEventID > latest[peer] {
			latest[peer] = row.LastEventID
		}
	}
	names := make([]string, 0, len(latest))
	for name := range latest {
		names = append(names, name)
	}
	sort.Strings(names)
	result := &clientpb.ChatDMs{}
	if len(names) > limit {
		names = names[:limit]
		result.NextName = names[len(names)-1]
	}
	return directConversations(tx, actor, names, latest, result)
}

func directConversations(tx *gorm.DB, actor string, names []string, latest map[string]uint64, result *clientpb.ChatDMs) (*clientpb.ChatDMs, error) {
	for _, name := range names {
		state, err := readState(tx, actor, "", name)
		if err != nil {
			return nil, dbError(err)
		}
		result.Conversations = append(result.Conversations, &clientpb.ChatDM{OperatorName: name, LastEventID: latest[name], ReadState: state})
	}
	return result, nil
}

// SetAway persists the actor's away text and publishes a presence update.
func (s *Service) SetAway(ctx context.Context, actor string, req *clientpb.ChatSetAwayReq) (*clientpb.ChatPresence, error) {
	if req == nil {
		return nil, invalid("request is required")
	}
	if err := validateText(req.Message, MaxMetadataBytes, false); err != nil {
		return nil, err
	}
	result := &clientpb.ChatPresence{OperatorName: actor, AwayMessage: req.Message}
	err := s.mutate(ctx, actor, func(tx *gorm.DB) ([]Delivery, error) {
		var value models.ChatPresence
		err := exact(tx, "operator_name", actor).First(&value).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		if err == nil && value.AwayMessage == req.Message {
			return nil, nil
		}
		value = models.ChatPresence{OperatorName: models.ChatName(actor), AwayMessage: req.Message}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			err = tx.Create(&value).Error
		} else {
			err = exact(tx.Model(&models.ChatPresence{}), "operator_name", actor).Update("away_message", req.Message).Error
		}
		if err != nil {
			return nil, err
		}
		delivery, err := record(tx, &models.ChatEvent{Type: int32(clientpb.ChatEventType_CHAT_EVENT_TYPE_AWAY), ActorName: models.ChatName(actor), Body: req.Message})
		return []Delivery{delivery}, err
	})
	return result, err
}

// GetPresence returns an eligible operator's persisted away state.
func (s *Service) GetPresence(ctx context.Context, actor string, req *clientpb.ChatPresenceReq) (*clientpb.ChatPresence, error) {
	if req == nil {
		return nil, invalid("request is required")
	}
	name := req.OperatorName
	if name == "" {
		name = actor
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	tx := s.session().WithContext(ctx)
	if err := eligible(tx, actor); err != nil {
		return nil, dbError(err)
	}
	if err := eligible(tx, name); err != nil {
		return nil, dbError(err)
	}
	result := &clientpb.ChatPresence{OperatorName: name}
	var value models.ChatPresence
	if err := exact(tx, "operator_name", name).First(&value).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return result, nil
		}
		return nil, dbError(err)
	}
	if string(value.OperatorName) != name {
		return nil, status.Error(codes.NotFound, "operator not found")
	}
	result.AwayMessage = value.AwayMessage
	return result, nil
}
