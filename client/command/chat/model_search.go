package chat

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"google.golang.org/protobuf/proto"
)

func isSearchContinuation(input string) bool {
	words := strings.Fields(input)
	return len(words) == 2 && (strings.EqualFold(words[0], "/search") || strings.EqualFold(words[0], "/lastlog")) && words[1] == "--more"
}

func (m *Model) continueSearch(input string) tea.Cmd {
	w := m.currentWindow()
	if m.sending {
		m.appendLocal(w, "A command is still pending; the current draft has been kept.")
		m.refreshViewport()
		return nil
	}
	if w.search == nil || !w.search.Page.HasMore || w.search.Page.NextBeforeID == 0 {
		m.appendLocal(w, "No more search results. Start a new /search or /lastlog in this window.")
		m.refreshViewport()
		return nil
	}
	m.sending = true
	m.actionID++
	id, key, windowID, version := m.actionID, w.target.key(), w.id, m.stateVersion
	request := proto.Clone(w.search.Request).(*clientpb.ChatSearchReq)
	request.BeforeID = w.search.Page.NextBeforeID
	label, backend, ctx := w.search.Label, m.backend, m.ctx
	return func() tea.Msg {
		page, err := backend.Search(ctx, request)
		result := &actionResult{Search: &searchResult{Request: request, Page: page, Label: label}}
		return actionMsg{id: id, key: key, windowID: windowID, version: version, input: input, result: result, err: err}
	}
}

func (m *Model) applySearchResult(w *window, result *searchResult, version uint64) {
	if w == nil || result == nil || result.Request == nil || result.Page == nil {
		return
	}
	if version != m.stateVersion || searchContainsRevoked(result, func(id string) bool {
		return !m.revoked[(target{ChannelID: id}).key()]
	}) {
		m.appendLocal(w, "Channel state changed during search; repeat the search.")
		return
	}
	m.appendLocal(w, fmt.Sprintf("Lastlog: %d matches in %s", len(result.Page.Events), result.Label))
	for _, event := range result.Page.Events {
		m.appendLocal(w, m.searchLine(event))
		entry := &w.lines[len(w.lines)-1]
		entry.searchChannelID = event.ChannelID
		entry.searchBodyOffset = len(entry.text) - len(event.Body)
		entry.searchActorName = event.ActorName
		entry.searchTargetName = event.TargetName
	}
	if result.Page.HasMore {
		m.appendLocal(w, "End of lastlog. /search --more retrieves earlier matches; Ctrl+End returns to live chat.")
	} else {
		m.appendLocal(w, "End of lastlog. Ctrl+End returns to live chat.")
	}
	w.search = &searchResult{
		Request: proto.Clone(result.Request).(*clientpb.ChatSearchReq),
		Page:    proto.Clone(result.Page).(*clientpb.ChatSearchResults), Label: result.Label,
	}
	w.searchViewing = true
}

func (m *Model) searchLine(event *clientpb.ChatEvent) string {
	conversation := m.channelName(event.ChannelID)
	if event.ChannelID == "" {
		conversation = event.ActorName
		if conversation == m.self {
			conversation = event.TargetName
		}
		conversation = "query:" + conversation
	}
	stamp := time.UnixMilli(event.CreatedAt).UTC().Format("2006-01-02 15:04:05Z")
	nick := "<" + event.ActorName + ">"
	switch event.MessageKind {
	case clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_ACTION:
		nick = "* " + event.ActorName
	case clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_NOTICE:
		nick = "-" + event.ActorName + "-"
	}
	return fmt.Sprintf("[lastlog %s #%d %s] %s %s", stamp, event.ID, conversation, nick, event.Body)
}

func (m *Model) purgeSearchChannel(channelID string) {
	if channelID == "" {
		return
	}
	m.filterSearchChannels(func(id string) bool { return id != channelID })
}

func (m *Model) purgeUnauthorizedSearch(joined map[string]bool) {
	m.filterSearchChannels(func(id string) bool { return joined[(target{ChannelID: id}).key()] })
}

func (m *Model) filterSearchChannels(allowed func(string) bool) {
	for _, w := range m.windows {
		anchor := captureAnchor(w, m.width)
		lines := make([]line, 0, len(w.lines))
		for _, entry := range w.lines {
			if entry.searchChannelID == "" || allowed(entry.searchChannelID) {
				lines = append(lines, entry)
			}
		}
		w.lines = lines
		if w.search != nil && searchContainsRevoked(w.search, allowed) {
			w.search = nil
		}
		restoreAnchor(w, anchor, m.width)
	}
}

func searchContainsRevoked(result *searchResult, allowed func(string) bool) bool {
	if result.Request.ChannelID != "" && !allowed(result.Request.ChannelID) {
		return true
	}
	for _, event := range result.Page.Events {
		if event.ChannelID != "" && !allowed(event.ChannelID) {
			return true
		}
	}
	return false
}

func (m *Model) leaveSearchView(event *clientpb.ChatEvent) {
	if event.Type != clientpb.ChatEventType_CHAT_EVENT_TYPE_MESSAGE || event.ActorName != m.self {
		return
	}
	t := target{ChannelID: event.ChannelID, Name: event.TargetName}
	if w := m.findWindow(t.key()); w != nil {
		w.searchViewing = false
	}
}
