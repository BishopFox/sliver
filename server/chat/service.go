// Package chat implements persistent, single-server operator chat. Authentication
// belongs to the transport; this package accepts only the authenticated name.
package chat

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/server/db/models"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Chat limits bound membership, message metadata, and query page sizes.
const (
	MaxMembers       = 1000
	MaxMessageBytes  = 4096
	MaxMetadataBytes = 512
	MaxPageSize      = 200
)

var (
	// Sliver has one server process per database. Serialize transactions and
	// publication across listeners, including multiple Service instances.
	stateMu     sync.Mutex
	channelName = regexp.MustCompile(`^#[a-z0-9_-]{1,63}$`)
)

// Delivery is a committed event and its recipient snapshot. Events are advisory:
// clients recover missed deliveries using GetHistory and refresh channel state.
type Delivery struct {
	Event      *clientpb.ChatEvent
	Recipients []string
}

// Service uses the server's database and existing event broker through callbacks.
type Service struct {
	session func() *gorm.DB
	publish func(Delivery)
}

// New connects the chat service to the server database and event publisher.
func New(session func() *gorm.DB, publish func(Delivery)) *Service {
	return &Service{session: func() *gorm.DB {
		// SQL interpolation must never copy chat contents into server logs.
		return session().Session(&gorm.Session{Logger: logger.Discard})
	}, publish: publish}
}

func dbError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return status.Error(codes.Canceled, "chat request canceled")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return status.Error(codes.DeadlineExceeded, "chat request deadline exceeded")
	}
	if _, ok := status.FromError(err); ok {
		return err
	}
	return status.Error(codes.Internal, "chat database operation failed")
}

func invalid(message string) error { return status.Error(codes.InvalidArgument, message) }
func denied() error                { return status.Error(codes.PermissionDenied, "channel permission denied") }
func hidden() error                { return status.Error(codes.NotFound, "channel not found") }

func validateText(value string, limit int, multiline bool) error {
	if len(value) > limit || !utf8.ValidString(value) {
		return invalid("invalid text length or UTF-8")
	}
	for _, r := range value {
		if unicode.IsControl(r) && (!multiline || (r != '\n' && r != '\t')) {
			return invalid("text contains control characters")
		}
	}
	return nil
}

func pageSize(value uint32) (int, error) {
	if value == 0 {
		return 50, nil
	}
	if value > MaxPageSize {
		return 0, invalid("page limit exceeds 200")
	}
	return int(value), nil
}

func channelID(value string) error {
	id, err := models.ParseUUID(value)
	if err != nil || id == models.NilUUID() || id.String() != value {
		return invalid("invalid channel ID")
	}
	return nil
}

// exact keeps certificate-name comparisons case sensitive even with a MySQL
// database using a case-insensitive default collation. column is never user input.
func exact(tx *gorm.DB, column, value string) *gorm.DB {
	if tx.Name() == "mysql" {
		return tx.Where("BINARY "+column+" = ?", value)
	}
	return tx.Where(column+" = ?", value)
}

func eligible(tx *gorm.DB, name string) error {
	if name == LocalServerName {
		return nil
	}
	if name == "" || len(name) > 128 {
		return status.Error(codes.NotFound, "operator not found")
	}
	var operators []models.Operator
	if err := exact(tx, "name", name).Where("permission_all = ?", true).Find(&operators).Error; err != nil {
		return err
	}
	for _, operator := range operators {
		if operator.Name == name {
			return nil
		}
	}
	return status.Error(codes.NotFound, "operator not found")
}

func eligibleNames(tx *gorm.DB) ([]string, error) {
	var operators []models.Operator
	if err := tx.Where("permission_all = ?", true).Find(&operators).Error; err != nil {
		return nil, err
	}
	seen := map[string]bool{LocalServerName: true}
	for _, operator := range operators {
		if operator.Name != "" && len(operator.Name) <= 128 {
			seen[operator.Name] = true
		}
	}
	result := make([]string, 0, len(seen))
	for name := range seen {
		result = append(result, name)
	}
	sort.Strings(result)
	return result, nil
}

func member(tx *gorm.DB, id, name string) (*models.ChatMember, error) {
	var result models.ChatMember
	err := exact(tx.Where("channel_id = ?", id), "operator_name", name).First(&result).Error
	if err == nil && string(result.OperatorName) != name {
		return nil, gorm.ErrRecordNotFound
	}
	return &result, err
}

func invitation(tx *gorm.DB, id, name string) (bool, error) {
	var value models.ChatInvitation
	err := exact(tx.Where("channel_id = ?", id), "operator_name", name).First(&value).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return err == nil && string(value.OperatorName) == name, err
}

func banned(tx *gorm.DB, id, name string) (bool, error) {
	var value models.ChatBan
	err := exact(tx.Where("channel_id = ?", id), "operator_name", name).First(&value).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return false, nil
	}
	return err == nil && string(value.OperatorName) == name, err
}

func loadChannel(tx *gorm.DB, id string) (*models.ChatChannel, error) {
	if err := channelID(id); err != nil {
		return nil, err
	}
	var channel models.ChatChannel
	if err := tx.Where("id = ?", id).First(&channel).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, hidden()
		}
		return nil, err
	}
	return &channel, nil
}

func requireMember(tx *gorm.DB, id, name string) (*models.ChatMember, error) {
	if yes, err := banned(tx, id, name); err != nil {
		return nil, err
	} else if yes {
		return nil, denied()
	}
	value, err := member(tx, id, name)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, denied()
	}
	return value, err
}

func requireModerator(tx *gorm.DB, id, name string) (*models.ChatMember, error) {
	value, err := requireMember(tx, id, name)
	if err != nil {
		return nil, err
	}
	if value.Role < int32(clientpb.ChatRole_CHAT_ROLE_OPERATOR) {
		return nil, denied()
	}
	return value, nil
}

func channelMembers(tx *gorm.DB, id string) ([]models.ChatMember, error) {
	var values []models.ChatMember
	err := tx.Where("channel_id = ?", id).Find(&values).Error
	sort.Slice(values, func(i, j int) bool { return values[i].OperatorName < values[j].OperatorName })
	return values, err
}

func memberNames(tx *gorm.DB, id string) ([]string, error) {
	values, err := channelMembers(tx, id)
	if err != nil {
		return nil, err
	}
	result := make([]string, 0, len(values))
	for _, value := range values {
		result = append(result, string(value.OperatorName))
	}
	return result, nil
}

func eventProto(value *models.ChatEvent) *clientpb.ChatEvent {
	return &clientpb.ChatEvent{ID: value.ID, Type: clientpb.ChatEventType(value.Type), ChannelID: value.ChannelID,
		ActorName: string(value.ActorName), TargetName: string(value.TargetName), Body: value.Body, MessageKind: clientpb.ChatMessageKind(value.MessageKind),
		CreatedAt: value.CreatedAt.UnixMilli(), Role: clientpb.ChatRole(value.Role)}
}

func channelProto(value *models.ChatChannel, members []models.ChatMember) *clientpb.ChatChannel {
	result := &clientpb.ChatChannel{ID: value.ID, Name: value.Name, Topic: value.Topic, Private: value.Private,
		InviteOnly: value.InviteOnly, Moderated: value.Moderated, TopicRestricted: value.TopicRestricted,
		MemberLimit: value.MemberLimit, CreatedAt: value.CreatedAt.UnixMilli(), LastEventID: value.LastEventID}
	for _, member := range members {
		result.Members = append(result.Members, &clientpb.ChatMember{OperatorName: string(member.OperatorName), Role: clientpb.ChatRole(member.Role), JoinedAt: member.JoinedAt.UnixMilli()})
	}
	return result
}

func record(tx *gorm.DB, event *models.ChatEvent, extra ...string) (Delivery, error) {
	event.CreatedAt = time.Now().UTC()
	if err := tx.Create(event).Error; err != nil {
		return Delivery{}, err
	}
	var names []string
	var err error
	if event.ChannelID != "" {
		if err = tx.Model(&models.ChatChannel{}).Where("id = ?", event.ChannelID).Update("last_event_id", event.ID).Error; err != nil {
			return Delivery{}, err
		}
		names, err = memberNames(tx, event.ChannelID)
	} else if event.Type == int32(clientpb.ChatEventType_CHAT_EVENT_TYPE_AWAY) {
		names, err = eligibleNames(tx)
	} else {
		names = []string{string(event.ActorName), string(event.TargetName)}
	}
	if err != nil {
		return Delivery{}, err
	}
	names = append(names, extra...)
	seen := map[string]bool{}
	result := make([]string, 0, len(names))
	for _, name := range names {
		if name != "" && !seen[name] {
			seen[name] = true
			result = append(result, name)
		}
	}
	sort.Strings(result)
	return Delivery{Event: eventProto(event), Recipients: result}, nil
}

func (s *Service) mutate(ctx context.Context, actor string, fn func(*gorm.DB) ([]Delivery, error)) error {
	stateMu.Lock()
	defer stateMu.Unlock()
	var deliveries []Delivery
	err := s.session().WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := eligible(tx, actor); err != nil {
			return err
		}
		var err error
		deliveries, err = fn(tx)
		return err
	})
	if err != nil {
		return dbError(err)
	}
	// Never publish an event for a transaction which failed to commit.
	if s.publish != nil {
		for _, delivery := range deliveries {
			s.publish(delivery)
		}
	}
	return nil
}

// CanReceive rechecks authorization when queued live events are delivered. The
// caller must additionally enforce Delivery.Recipients, captured at commit time.
func (s *Service) CanReceive(ctx context.Context, name string, event *clientpb.ChatEvent) bool {
	if event == nil || name == "" {
		return false
	}
	stateMu.Lock()
	defer stateMu.Unlock()
	tx := s.session().WithContext(ctx)
	if err := eligible(tx, name); err != nil {
		return false
	}
	if event.Type == clientpb.ChatEventType_CHAT_EVENT_TYPE_READ_STATE {
		return readEventVisible(tx, name, event)
	}
	if event.ChannelID == "" {
		return event.Type == clientpb.ChatEventType_CHAT_EVENT_TYPE_AWAY || event.ActorName == name || event.TargetName == name
	}
	return channelEventVisible(tx, name, event)
}

func channelEventVisible(tx *gorm.DB, name string, event *clientpb.ChatEvent) bool {
	// Removed participants must receive their removal and invitees their invite,
	// but neither is allowed to receive any earlier queued message content.
	if event.TargetName == name {
		switch event.Type {
		case clientpb.ChatEventType_CHAT_EVENT_TYPE_KICK, clientpb.ChatEventType_CHAT_EVENT_TYPE_BAN,
			clientpb.ChatEventType_CHAT_EVENT_TYPE_PART:
			return true
		case clientpb.ChatEventType_CHAT_EVENT_TYPE_INVITE:
			if yes, err := banned(tx, event.ChannelID, name); err != nil || yes {
				return false
			}
			if _, err := member(tx, event.ChannelID, name); err == nil {
				return true
			} else if !errors.Is(err, gorm.ErrRecordNotFound) {
				return false
			}
			invited, err := invitation(tx, event.ChannelID, name)
			return invited && err == nil
		}
	}
	_, err := requireMember(tx, event.ChannelID, name)
	return err == nil
}
