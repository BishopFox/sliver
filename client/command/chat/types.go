// Package chat implements the operator chat terminal client.
package chat

import "github.com/bishopfox/sliver/protobuf/clientpb"

// Local views have no server destination. Keep their names out of Name so
// even an operator called "activity" has an independent private conversation.
type target struct {
	ChannelID string
	Name      string
	feed      string
}

func (t target) local() bool { return t.ChannelID == "" && t.Name == "" }

func (t target) label() string {
	if t.local() {
		return t.key()
	}
	if t.Name == "" {
		return t.ChannelID
	}
	return t.Name
}

func (t target) key() string {
	if t.ChannelID != "" {
		return "c:" + t.ChannelID
	}
	if t.Name != "" {
		return "d:" + t.Name
	}
	if t.feed != "" {
		return t.feed
	}
	return "status"
}

type snapshot struct {
	Self             *clientpb.ChatPresence
	Channels         []*clientpb.ChatChannel
	DMs              []*clientpb.ChatDM
	Operators        []*clientpb.Operator
	DefaultChannelID string
	OpenNotice       string
}

// actionResult contains only acknowledged server results. Rendering and local
// window changes are performed by the Bubble Tea update loop.
type actionResult struct {
	Lines    []string
	Channel  *clientpb.ChatChannel
	Open     *target
	CloseKey string
	Event    *clientpb.ChatEvent
	Presence *clientpb.ChatPresence
	Search   *searchResult
	Refresh  bool
}
