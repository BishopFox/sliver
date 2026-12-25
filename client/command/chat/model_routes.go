package chat

import (
	"fmt"
	"slices"
	"strings"

	"github.com/bishopfox/sliver/protobuf/clientpb"
)

// Levels are subscriptions to incoming output. Copies are local to a window,
// never a second conversation, read cursor or source of routed events.
type windowLevels uint8

const (
	levelPublic windowLevels = 1 << iota
	levelMsgs
	levelMentions
	levelNotices
	levelActions
	levelEvents
	levelAll = levelPublic | levelMsgs | levelMentions | levelNotices | levelActions | levelEvents
)

type levelName struct {
	name string
	mask windowLevels
}

var levelNames = []levelName{
	{"public", levelPublic}, {"msgs", levelMsgs}, {"mentions", levelMentions},
	{"notices", levelNotices}, {"actions", levelActions}, {"events", levelEvents},
}

func (levels windowLevels) String() string {
	switch levels {
	case 0:
		return "none"
	case levelAll:
		return "all"
	}
	var names []string
	for _, level := range levelNames {
		if levels&level.mask != 0 {
			names = append(names, level.name)
		}
	}
	return strings.Join(names, ",")
}

func parseLevels(value string, current windowLevels) (windowLevels, bool) {
	value = strings.ToLower(value)
	switch value {
	case "":
		return current, true
	case "none", "off":
		return 0, true
	case "all":
		return levelAll, true
	}
	var levels windowLevels
	if value[0] == '+' || value[0] == '-' {
		levels = current
	}
	for _, name := range strings.Split(value, ",") {
		plain := name
		if strings.HasPrefix(name, "+") || strings.HasPrefix(name, "-") {
			plain = name[1:]
		}
		i := slices.IndexFunc(levelNames, func(l levelName) bool { return l.name == plain })
		if i < 0 {
			return current, false
		}
		if strings.HasPrefix(name, "-") {
			levels &^= levelNames[i].mask
		} else {
			levels |= levelNames[i].mask
		}
	}
	return levels, true
}

func (m *Model) routeCommand(arg string) {
	value, ref := splitChatWord(arg)
	destination := m.currentWindow()
	if ref != "" {
		index := m.existingWindow(ref)
		if index < 0 {
			m.appendLocal(m.currentWindow(), "No such window. Use /window to list windows.")
			return
		}
		destination = m.windows[index]
	}
	levels, ok := parseLevels(value, destination.levels)
	if !ok {
		m.appendLocal(m.currentWindow(), "Use /window level public,msgs,mentions,notices,actions,events or all|none.")
		return
	}
	destination.levels = levels
	m.appendLocal(m.currentWindow(), fmt.Sprintf("Window %d (%s) level %s", destination.number, destination.target.label(), levels))
}

func (m *Model) openFeed(name string) int {
	if index := m.windowIndex(name); index >= 0 {
		return index
	}
	feed := m.openWindow(target{feed: name}, nil)
	feed.levels = levelPublic | levelMsgs
	if name == "mentions" {
		feed.levels = levelMentions | levelMsgs
	}
	// Seed on demand from already loaded conversations, never from copies
	// or search results. No history requests are made on behalf of a feed.
	for _, source := range m.windows {
		if source.target.local() {
			continue
		}
		var events []*clientpb.ChatEvent
		for _, entry := range source.lines {
			if entry.event != nil && entry.source == "" {
				events = append(events, entry.event)
			}
		}
		m.copyOutput(source, feed, events)
	}
	return m.windowIndex(name)
}

func (m *Model) routeEvents(source *window, events []*clientpb.ChatEvent, initial bool) {
	if source.target.local() || len(events) == 0 {
		return
	}
	for _, destination := range m.windows {
		if destination == source || destination.levels == 0 || (initial && destination.target.feed == "") {
			continue
		}
		m.copyOutput(source, destination, events)
	}
}

func (m *Model) copyOutput(source, destination *window, events []*clientpb.ChatEvent) {
	var matches []*clientpb.ChatEvent
	var palette mentionPalette
	if destination.levels&levelMentions != 0 {
		palette = m.mentionPalette(source)
	}
	for _, event := range events {
		if event.ActorName != m.self && matchesLevel(destination.levels, event, palette) {
			matches = append(matches, event)
		}
	}
	if len(matches) == 0 {
		return
	}
	label := source.target.label()
	if source.target.ChannelID == "" {
		label = "query:" + label
	}
	m.insertEvents(destination, matches, false, false, label)
	if destination == m.currentWindow() {
		m.refreshViewport()
	}
}

func matchesLevel(levels windowLevels, event *clientpb.ChatEvent, palette mentionPalette) bool {
	if event.Type != clientpb.ChatEventType_CHAT_EVENT_TYPE_MESSAGE {
		return levels&levelEvents != 0
	}
	class := levelPublic
	if event.ChannelID == "" {
		class = levelMsgs
	}
	switch event.MessageKind {
	case clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_NOTICE:
		class |= levelNotices
	case clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_ACTION:
		class |= levelActions
	}
	return levels&class != 0 || (levels&levelMentions != 0 && mentionsWithPalette(event.Body, palette))
}

// Every membership loss path closes the source window, including an
// authoritative snapshot after a missed removal. Drop copies at the same time.
func (m *Model) purgeRoutes(t target) {
	if t.local() {
		return
	}
	for _, w := range m.windows {
		remove := func(entry line) bool {
			if entry.source == "" || entry.event.ChannelID != t.ChannelID {
				return false
			}
			return t.ChannelID != "" || entry.event.ActorName == t.Name
		}
		if !slices.ContainsFunc(w.lines, remove) {
			continue
		}
		anchor := captureAnchor(w, m.width)
		w.lines = slices.DeleteFunc(w.lines, remove)
		restoreAnchor(w, anchor, m.width)
		if w == m.currentWindow() {
			m.refreshViewport()
		}
	}
}
