package chat

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/server/db/models"
	"gorm.io/gorm"
)

func readMarkerQuery(tx *gorm.DB, actor, channel, peer string) *gorm.DB {
	query := tx.Model(&models.ChatReadState{}).Where("channel_id = ?", channel)
	return exact(exact(query, "operator_name", actor), "peer_name", peer)
}

// conversationEvents is used only after the caller has authorized this target.
func conversationEvents(tx *gorm.DB, actor, channel, peer string) *gorm.DB {
	query := tx.Model(&models.ChatEvent{}).Where("channel_id = ?", channel)
	if channel == "" {
		query = query.Where("type = ?", int32(clientpb.ChatEventType_CHAT_EVENT_TYPE_MESSAGE)).Where(
			"(actor_name = ? AND target_name = ?) OR (actor_name = ? AND target_name = ?)", actor, peer, peer, actor)
	}
	return query
}

func readState(tx *gorm.DB, actor, channel, peer string) (*clientpb.ChatReadState, error) {
	var marker models.ChatReadState
	err := readMarkerQuery(tx, actor, channel, peer).First(&marker).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	state := &clientpb.ChatReadState{ChannelID: channel, OperatorName: peer, LastReadID: marker.LastReadID}
	if err := conversationEvents(tx, actor, channel, peer).Select("COALESCE(MAX(id), 0)").Scan(&state.LastEventID).Error; err != nil {
		return nil, err
	}
	var count int64
	if err := conversationEvents(tx, actor, channel, peer).
		Where("id > ? AND type = ? AND actor_name <> ?", marker.LastReadID, int32(clientpb.ChatEventType_CHAT_EVENT_TYPE_MESSAGE), actor).
		Count(&count).Error; err != nil {
		return nil, err
	}
	state.UnreadCount = uint64(count)
	return state, nil
}

func validateReadRequest(req *clientpb.ChatMarkReadReq) error {
	if req == nil {
		return invalid("request is required")
	}
	if req.ThroughID > math.MaxInt64 {
		return invalid("read cursor out of range")
	}
	return validateTarget(req.ChannelID, req.OperatorName)
}

func authorizeReadCursor(tx *gorm.DB, actor string, req *clientpb.ChatMarkReadReq) error {
	query, err := historyQuery(tx, actor, &clientpb.ChatHistoryReq{ChannelID: req.ChannelID, OperatorName: req.OperatorName})
	if err != nil || req.ThroughID == 0 {
		return err
	}
	var count int64
	if err := query.Where("id = ?", req.ThroughID).Count(&count).Error; err != nil {
		return err
	}
	if count != 1 {
		return invalid("read cursor does not belong to this conversation")
	}
	return nil
}

func advanceReadMarker(tx *gorm.DB, actor string, req *clientpb.ChatMarkReadReq) (bool, error) {
	if req.ThroughID == 0 {
		return false, nil
	}
	var marker models.ChatReadState
	err := readMarkerQuery(tx, actor, req.ChannelID, req.OperatorName).First(&marker).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		marker = models.ChatReadState{OperatorName: models.ChatName(actor), ChannelID: req.ChannelID,
			PeerName: models.ChatName(req.OperatorName), LastReadID: req.ThroughID}
		return true, tx.Create(&marker).Error
	}
	if err != nil || req.ThroughID <= marker.LastReadID {
		return false, err
	}
	err = readMarkerQuery(tx, actor, req.ChannelID, req.OperatorName).Update("last_read_id", req.ThroughID).Error
	return true, err
}

// MarkRead advances a private read cursor and notifies only the actor's clients.
// A cursor must name an authorized conversation event, including system events.
func (s *Service) MarkRead(ctx context.Context, actor string, req *clientpb.ChatMarkReadReq) (*clientpb.ChatReadState, error) {
	if err := validateReadRequest(req); err != nil {
		return nil, err
	}
	var result *clientpb.ChatReadState
	err := s.mutate(ctx, actor, func(tx *gorm.DB) ([]Delivery, error) {
		if err := authorizeReadCursor(tx, actor, req); err != nil {
			return nil, err
		}
		changed, err := advanceReadMarker(tx, actor, req)
		if err != nil {
			return nil, err
		}
		result, err = readState(tx, actor, req.ChannelID, req.OperatorName)
		if err != nil || !changed {
			return nil, err
		}
		event := &clientpb.ChatEvent{Type: clientpb.ChatEventType_CHAT_EVENT_TYPE_READ_STATE, ActorName: actor,
			ChannelID: req.ChannelID, TargetName: req.OperatorName, ReadState: result, CreatedAt: time.Now().UTC().UnixMilli()}
		return []Delivery{{Event: event, Recipients: []string{actor}}}, nil
	})
	return result, err
}

func readEventVisible(tx *gorm.DB, name string, event *clientpb.ChatEvent) bool {
	if event.ActorName != name || event.ReadState == nil {
		return false
	}
	if event.ChannelID == "" {
		return true
	}
	_, err := requireMember(tx, event.ChannelID, name)
	return err == nil
}

// memberChannelProto attaches private state only after membership is authorized.
func memberChannelProto(tx *gorm.DB, actor string, channel *models.ChatChannel, members []models.ChatMember) (*clientpb.ChatChannel, error) {
	state, err := readState(tx, actor, channel.ID, "")
	if err != nil {
		return nil, err
	}
	result := channelProto(channel, members)
	result.ReadState = state
	return result, nil
}
