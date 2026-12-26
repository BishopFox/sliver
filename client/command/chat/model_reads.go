package chat

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type readAckMsg struct {
	key   string
	id    uint64
	state *clientpb.ChatReadState
	err   error
}

// Update applies terminal focus and private read acknowledgments before the
// ordinary chat event loop. Only the focused conversation can advance a cursor.
func (m *Model) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := message.(type) {
	case tea.FocusMsg:
		m.terminalFocused = true
		return m, nil
	case tea.BlurMsg:
		m.terminalFocused = false
		return m, nil
	case readAckMsg:
		return m, m.applyReadAck(msg)
	}
	return m.updateMessage(message)
}

func (m *Model) applyReadState(w *window, state *clientpb.ChatReadState) {
	if !readStateMatches(w.target, state) || state.LastReadID < w.lastReadID || state.LastEventID < w.readWatermark {
		return
	}
	w.readKnown = true
	w.lastReadID, w.readWatermark, w.serverUnread = state.LastReadID, state.LastEventID, state.UnreadCount
	w.serverLast = max(w.serverLast, state.LastEventID)
	for id := range w.unreadLive {
		if id <= state.LastEventID || id <= state.LastReadID {
			delete(w.unreadLive, id)
		}
	}
	m.recountUnread(w)
	if w.unread > 0 && !w.readDividerSet {
		m.resetReadDivider(w)
	}
}

func (m *Model) recountUnread(w *window) {
	maxInt := uint64(^uint(0) >> 1)
	// Saturate before converting to the platform's signed integer width.
	count := min(w.serverUnread, maxInt)
	count += min(uint64(len(w.unreadLive)), maxInt-count)
	w.unread = int(count)
	w.highlighted = w.lastHighlightID > w.lastReadID || (w.target.ChannelID == "" && w.unread > 0)
}

func (m *Model) trackUnread(w *window, event *clientpb.ChatEvent) {
	if event.Type != clientpb.ChatEventType_CHAT_EVENT_TYPE_MESSAGE || event.ActorName == m.self || event.ID <= w.lastReadID {
		return
	}
	if w.unreadLive == nil {
		w.unreadLive = map[uint64]struct{}{}
	}
	if event.ID > w.readWatermark {
		w.unreadLive[event.ID] = struct{}{}
	}
	if m.mentions(w, event.Body) {
		w.lastHighlightID = max(w.lastHighlightID, event.ID)
	}
	m.recountUnread(w)
	if w.unread > 0 && !w.readDividerSet {
		m.resetReadDivider(w)
	}
}

func (m *Model) markCurrentRead() tea.Cmd {
	w := m.currentWindow()
	if !m.canMarkRead(w) {
		return nil
	}
	w.readInFlight = true
	key, id, t, through := w.target.key(), w.id, w.target, w.cursor
	ctx, backend := m.ctx, m.backend
	return func() tea.Msg {
		state, err := backend.MarkRead(ctx, t, through)
		return readAckMsg{key: key, id: id, state: state, err: err}
	}
}

func (m *Model) canMarkRead(w *window) bool {
	if !m.online || !m.initialized || !m.terminalFocused || m.width < 26 || m.height < 6 {
		return false
	}
	if !readHistoryReady(w) {
		return false
	}
	return !w.target.local() && w.follow && m.viewport.AtBottom() && w.cursor > w.lastReadID && !w.readInFlight && !m.now.Before(w.readRetryAt)
}

func readHistoryReady(w *window) bool {
	return w.readKnown && w.initialized && !w.loading && !w.needsSync && !w.tailMissing && !w.searchViewing
}

func (m *Model) applyReadAck(msg readAckMsg) tea.Cmd {
	w := m.findWindow(msg.key)
	if w == nil || w.id != msg.id {
		return nil
	}
	w.readInFlight = false
	if msg.err != nil {
		w.readRetryAt = m.now.Add(5 * time.Second)
		if status.Code(msg.err) == codes.Unimplemented {
			w.readKnown = false
		}
		if status.Code(msg.err) == codes.PermissionDenied || status.Code(msg.err) == codes.NotFound {
			m.historyFailed(w, msg.err)
		} else {
			m.fail(msg.err)
		}
		return nil
	}
	m.applyReadState(w, msg.state)
	w.needsSync = w.needsSync || w.serverLast > w.cursor
	m.refreshViewport()
	return m.syncWindows()
}

func (m *Model) receiveReadState(event *clientpb.ChatEvent) tea.Cmd {
	if !m.initialized {
		if len(m.pendingEvents) < maxWindowLines {
			m.pendingEvents = append(m.pendingEvents, event)
		}
		return nil
	}
	if event.ActorName != m.self || event.ID != 0 || event.ReadState == nil {
		return nil
	}
	t := target{ChannelID: event.ChannelID, Name: event.TargetName}
	w := m.findWindow(t.key())
	if w == nil || !readStateMatches(t, event.ReadState) || m.revoked[t.key()] {
		return nil
	}
	m.applyReadState(w, event.ReadState)
	w.needsSync = w.needsSync || w.serverLast > w.cursor
	m.refreshViewport()
	return m.syncWindows()
}

func (m *Model) resetReadDivider(w *window) {
	w.readDividerSet = w.readKnown && w.unread > 0
	w.readBoundary = w.lastReadID
	m.updateReadDivider(w)
}

func (m *Model) updateReadDivider(w *window) {
	w.readDividerID = 0
	if !w.readDividerSet {
		return
	}
	for _, entry := range w.lines {
		event := entry.event
		if entry.source != "" || event == nil || event.Type != clientpb.ChatEventType_CHAT_EVENT_TYPE_MESSAGE || event.ActorName == m.self || event.ID <= w.readBoundary {
			continue
		}
		if w.readDividerID == 0 || event.ID < w.readDividerID {
			w.readDividerID = event.ID
		}
	}
}

func unreadDividerBefore(w *window, event *clientpb.ChatEvent) bool {
	return w.readDividerSet && event != nil && event.ID != 0 && event.ID == w.readDividerID
}

func transcriptLineRows(w *window, entry line, width int) int {
	single := &window{lines: []line{entry}, readDividerSet: w.readDividerSet, readDividerID: w.readDividerID}
	return strings.Count(renderTranscript(single, max(1, width)), "\n") + 1
}

// Bare IRC nick highlights remain supported, but an email or an escaped @name
// must not become a bare-nick highlight after tokenization removes the @.
func withoutMentionTokens(text string) string {
	words := strings.Fields(text)
	for i, word := range words {
		if strings.ContainsRune(word, '@') {
			words[i] = ""
		}
	}
	return strings.Join(words, " ")
}
