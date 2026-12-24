// Package chat implements the operator chat terminal client.
package chat

import "github.com/bishopfox/sliver/protobuf/clientpb"

// A target always names a conversation on the current authenticated server.
// An empty target identifies the local status window, never an implant.
type target struct {
	ChannelID string
	Name      string
}

func (t target) key() string {
	if t.ChannelID != "" {
		return "c:" + t.ChannelID
	}
	if t.Name != "" {
		return "d:" + t.Name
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
