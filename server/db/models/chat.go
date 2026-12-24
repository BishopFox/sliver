package models

import (
	"time"

	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

// ChatName preserves the case-sensitive certificate identity even when the
// database's default text collation is case-insensitive (as on MySQL).
type ChatName string

// GormDataType identifies certificate names as strings to GORM.
func (ChatName) GormDataType() string { return "string" }

// GormDBDataType selects storage that preserves certificate-name case.
func (ChatName) GormDBDataType(db *gorm.DB, _ *schema.Field) string {
	if db.Name() == "mysql" {
		return "VARBINARY(128)"
	}
	return "varchar(128)"
}

// ChatChannel persists channel configuration independently of client connections.
// Channel names are canonicalized by the chat service before storage.
type ChatChannel struct {
	ID              string `gorm:"primaryKey;size:36"`
	Name            string `gorm:"size:64;not null;uniqueIndex"`
	Topic           string `gorm:"type:text"`
	Private         bool
	InviteOnly      bool
	Moderated       bool
	TopicRestricted bool
	MemberLimit     uint32
	CreatedAt       time.Time
	LastEventID     uint64
}

// ChatMember uses certificate names rather than operator token row IDs: several
// valid token records may belong to the same operator identity.
type ChatMember struct {
	ChannelID    string   `gorm:"primaryKey;size:36"`
	OperatorName ChatName `gorm:"primaryKey;size:128;index"`
	Role         int32
	JoinedAt     time.Time
}

// ChatInvitation persists a pending invitation until it is consumed or revoked.
type ChatInvitation struct {
	ChannelID    string   `gorm:"primaryKey;size:36"`
	OperatorName ChatName `gorm:"primaryKey;size:128;index"`
	ActorName    ChatName `gorm:"size:128"`
	Reason       string   `gorm:"type:text"`
	CreatedAt    time.Time
}

// ChatBan prevents an operator from joining a channel until a moderator removes it.
type ChatBan struct {
	ChannelID    string   `gorm:"primaryKey;size:36"`
	OperatorName ChatName `gorm:"primaryKey;size:128"`
	ActorName    ChatName `gorm:"size:128"`
	Reason       string   `gorm:"type:text"`
	CreatedAt    time.Time
}

// ChatEvent is both the conversation history and the replay source for live
// notifications. Mutations and their history records commit in one transaction.
type ChatEvent struct {
	ID          uint64 `gorm:"primaryKey;autoIncrement;index:idx_chat_event_channel,priority:2"`
	Type        int32
	ChannelID   string   `gorm:"size:36;index:idx_chat_event_channel,priority:1"`
	ActorName   ChatName `gorm:"size:128;index"`
	TargetName  ChatName `gorm:"size:128;index"`
	Body        string   `gorm:"type:text"`
	MessageKind int32
	CreatedAt   time.Time
	Role        int32
}

// ChatPresence stores away state and first-launch enrollment; online state is
// derived from active clients.
type ChatPresence struct {
	OperatorName    ChatName `gorm:"primaryKey;size:128"`
	AwayMessage     string   `gorm:"type:text"`
	ChatInitialized bool     `gorm:"not null;default:false"`
}

// ChatReadState stores a private, monotonic read cursor for one operator and
// conversation. ChannelID and PeerName distinguish channels from direct messages.
type ChatReadState struct {
	OperatorName ChatName `gorm:"primaryKey;size:128"`
	ChannelID    string   `gorm:"primaryKey;size:36"`
	PeerName     ChatName `gorm:"primaryKey;size:128"`
	LastReadID   uint64
}
