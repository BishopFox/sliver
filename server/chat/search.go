package chat

import (
	"context"
	"math"
	"strings"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/server/db/models"
	"gorm.io/gorm"
)

const maxSearchTime = int64(253402300799999) // Final millisecond of year 9999.

func validateSearchRequest(req *clientpb.ChatSearchReq) (int, error) {
	if req == nil {
		return 0, invalid("request is required")
	}
	if req.ChannelID != "" || req.OperatorName != "" {
		if err := validateTarget(req.ChannelID, req.OperatorName); err != nil {
			return 0, err
		}
	}
	if err := validateText(req.Query, MaxMetadataBytes, true); err != nil {
		return 0, err
	}
	if err := validateText(req.ActorName, 128, false); err != nil {
		return 0, err
	}
	if req.BeforeID > math.MaxInt64 {
		return 0, invalid("search cursor out of range")
	}
	if err := validateSearchTimes(req.AfterTime, req.BeforeTime); err != nil {
		return 0, err
	}
	return pageSize(req.Limit)
}

func validateSearchTimes(after, before int64) error {
	if after < 0 || before < 0 || after > maxSearchTime || before > maxSearchTime {
		return invalid("search time out of range")
	}
	if before != 0 && after >= before {
		return invalid("search after time must precede before time")
	}
	return nil
}

func searchScope(tx *gorm.DB, actor string, req *clientpb.ChatSearchReq) (*gorm.DB, error) {
	if req.ChannelID != "" || req.OperatorName != "" {
		return historyQuery(tx, actor, &clientpb.ChatHistoryReq{ChannelID: req.ChannelID, OperatorName: req.OperatorName})
	}
	memberships := exact(tx.Model(&models.ChatMember{}), "operator_name", actor).Select("channel_id")
	bans := exact(tx.Model(&models.ChatBan{}), "operator_name", actor).Select("channel_id")
	return tx.Model(&models.ChatEvent{}).Where(
		"(channel_id IN (?) AND channel_id NOT IN (?)) OR (channel_id = ? AND (actor_name = ? OR target_name = ?))",
		memberships, bans, "", actor, actor), nil
}

func applySearchFilters(query *gorm.DB, req *clientpb.ChatSearchReq) *gorm.DB {
	query = query.Where("type = ?", int32(clientpb.ChatEventType_CHAT_EVENT_TYPE_MESSAGE))
	if req.Query != "" {
		literal := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(req.Query)
		query = query.Where("LOWER(body) LIKE LOWER(?) ESCAPE '!'", "%"+literal+"%")
	}
	if req.ActorName != "" {
		query = exact(query, "actor_name", req.ActorName)
	}
	if req.AfterTime != 0 {
		query = query.Where("created_at >= ?", time.UnixMilli(req.AfterTime).UTC())
	}
	if req.BeforeTime != 0 {
		query = query.Where("created_at < ?", time.UnixMilli(req.BeforeTime).UTC())
	}
	if req.BeforeID != 0 {
		query = query.Where("id < ?", req.BeforeID)
	}
	return query
}

// Search returns bounded message matches from the actor's currently authorized
// conversations. Search never advances read positions or publishes chat events.
func (s *Service) Search(ctx context.Context, actor string, req *clientpb.ChatSearchReq) (*clientpb.ChatSearchResults, error) {
	limit, err := validateSearchRequest(req)
	if err != nil {
		return nil, err
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	tx := s.session().WithContext(ctx)
	if err := eligible(tx, actor); err != nil {
		return nil, dbError(err)
	}
	query, err := searchScope(tx, actor, req)
	if err != nil {
		return nil, dbError(err)
	}
	var events []models.ChatEvent
	if err := applySearchFilters(query, req).Order("id DESC").Limit(limit + 1).Find(&events).Error; err != nil {
		return nil, dbError(err)
	}
	return searchResults(events, limit), nil
}

func searchResults(events []models.ChatEvent, limit int) *clientpb.ChatSearchResults {
	result := &clientpb.ChatSearchResults{HasMore: len(events) > limit}
	if result.HasMore {
		events = events[:limit]
		result.NextBeforeID = events[len(events)-1].ID
	}
	for i := len(events) - 1; i >= 0; i-- {
		result.Events = append(result.Events, eventProto(&events[i]))
	}
	return result
}
