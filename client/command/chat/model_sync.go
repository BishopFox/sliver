package chat

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func (m *Model) requestSnapshot() tea.Cmd {
	if m.syncing {
		m.refreshQueued = true
		return nil
	}
	m.syncing = true
	m.lastRefresh = m.now
	version, backend, ctx := m.stateVersion, m.backend, m.ctx
	return func() tea.Msg {
		value, err := backend.Snapshot(ctx)
		return snapshotMsg{snapshot: value, err: err, version: version}
	}
}

func (m *Model) applySnapshot(msg snapshotMsg) tea.Cmd {
	m.syncing = false
	if msg.err != nil {
		m.fail(msg.err)
		m.refreshQueued = false
		return nil
	}
	if msg.snapshot == nil || msg.snapshot.Self == nil || msg.snapshot.Self.OperatorName == "" {
		m.fail(fmt.Errorf("server returned an incomplete chat identity"))
		return nil
	}
	if msg.version != m.stateVersion {
		m.refreshQueued = false
		return m.requestSnapshot()
	}
	if !m.online && m.initialized {
		m.appendStatus("Connection restored; reconciling chat history.")
	}
	m.online = true
	m.lastError = ""
	m.self = msg.snapshot.Self.OperatorName
	m.away = msg.snapshot.Self.AwayMessage
	m.channels = msg.snapshot.Channels
	m.operators = msg.snapshot.Operators
	joined := map[string]bool{}
	for _, channel := range m.channels {
		if channel == nil || !m.joined(channel) {
			continue
		}
		t := target{ChannelID: channel.ID, Name: channel.Name}
		joined[t.key()] = true
		delete(m.revoked, t.key())
		m.membershipEvents[t.key()] = max(m.membershipEvents[t.key()], channel.LastEventID)
		w := m.openWindow(t, channel)
		w.serverLast = max(w.serverLast, channel.LastEventID)
		w.needsSync = !w.initialized || w.serverLast > w.cursor
	}
	// A fresh authoritative snapshot revokes stale membership even if the
	// server's best-effort removal event was dropped.
	var removed []string
	for _, w := range m.windows {
		if w.target.ChannelID != "" && !joined[w.target.key()] {
			removed = append(removed, w.target.key())
		}
	}
	for _, key := range removed {
		removedWindow := m.findWindow(key)
		name := removedWindow.target.Name
		m.membershipEvents[key] = max(m.membershipEvents[key], removedWindow.serverLast)
		m.revoked[key] = true
		m.closeWindow(key)
		m.appendStatus("Membership ended in " + name + "; its local window was closed.")
	}
	for _, dm := range msg.snapshot.DMs {
		if dm == nil || dm.OperatorName == "" {
			continue
		}
		t := target{Name: dm.OperatorName}
		if m.closedDMs[t.key()] {
			continue
		}
		w := m.openWindow(t, nil)
		w.serverLast = max(w.serverLast, dm.LastEventID)
		w.needsSync = !w.initialized || w.serverLast > w.cursor
	}
	first := !m.initialized
	m.initialized = true
	if first {
		m.appendStatus(fmt.Sprintf("Connected as %s. %d conversation windows restored. Alt+1..9 switches windows; /list discovers channels.", m.self, len(m.windows)-1))
	}
	cmds := []tea.Cmd{}
	for _, event := range m.pendingEvents {
		cmds = append(cmds, m.receiveEvent(event))
	}
	m.pendingEvents = nil
	if first && m.initialTarget != "" {
		cmds = append(cmds, m.execute("/join "+m.initialTarget))
		m.initialTarget = ""
	}
	cmds = append(cmds, m.syncWindows())
	if m.refreshQueued {
		m.refreshQueued = false
		cmds = append(cmds, m.requestSnapshot())
	}
	m.resize()
	return tea.Batch(cmds...)
}

func (m *Model) syncWindows() tea.Cmd {
	if !m.initialized {
		return nil
	}
	cmds := []tea.Cmd{}
	order := append([]*window{m.currentWindow()}, m.windows...)
	for _, w := range order {
		if m.inflightHistory >= maxHistoryRequests {
			break
		}
		if w.target.key() == "status" || w.loading || (!w.needsSync && !w.reloadLatest) || (w.tailMissing && !w.reloadLatest) {
			continue
		}
		after := w.cursor
		if !w.initialized || w.reloadLatest {
			after = 0
		}
		cmds = append(cmds, m.loadHistory(w, after, 0))
	}
	return tea.Batch(cmds...)
}

func (m *Model) loadHistory(w *window, after, before uint64) tea.Cmd {
	if w.loading || w.target.key() == "status" {
		return nil
	}
	w.loading = true
	m.inflightHistory++
	key, id, t, ctx, backend := w.target.key(), w.id, w.target, m.ctx, m.backend
	reload := w.reloadLatest && before == 0
	if reload {
		w.reloadLatest = false
	}
	return func() tea.Msg {
		page, err := backend.History(ctx, t, after, before)
		return historyMsg{key: key, id: id, after: after, before: before, reload: reload, page: page, err: err}
	}
}

func (m *Model) olderHistory() tea.Cmd {
	w := m.currentWindow()
	if !w.initialized || !w.hasOlder || w.oldest == 0 || w.loading {
		if !w.initialized || !w.hasOlder || w.clearedBefore == 0 || w.loading {
			return nil
		}
		return m.loadHistory(w, 0, w.clearedBefore)
	}
	return m.loadHistory(w, 0, w.oldest)
}

func (m *Model) applyHistory(msg historyMsg) tea.Cmd {
	m.inflightHistory = max(0, m.inflightHistory-1)
	w := m.findWindow(msg.key)
	if w == nil || w.id != msg.id {
		return m.syncWindows()
	}
	w.loading = false
	if msg.err != nil {
		w.needsSync = false
		if w.target.ChannelID != "" && (status.Code(msg.err) == codes.PermissionDenied || status.Code(msg.err) == codes.NotFound) {
			m.revoked[msg.key] = true
			m.stateVersion++
			m.appendStatus("Access to " + w.target.Name + " ended; its local history was cleared.")
			m.closeWindow(msg.key)
		} else {
			m.fail(msg.err)
		}
		return m.syncWindows()
	}
	if msg.page == nil {
		m.fail(fmt.Errorf("empty chat history response"))
		w.needsSync = false
		return m.syncWindows()
	}
	var previous uint64
	for _, event := range msg.page.Events {
		if event == nil || event.ID == 0 || (previous != 0 && event.ID <= previous) || (msg.after != 0 && event.ID <= msg.after) || (msg.before != 0 && event.ID >= msg.before) {
			m.fail(fmt.Errorf("server returned a non-advancing history page"))
			w.needsSync = false
			return m.syncWindows()
		}
		previous = event.ID
	}
	if msg.page.HasMore && len(msg.page.Events) == 0 {
		m.fail(fmt.Errorf("server returned an empty continuing history page"))
		w.needsSync = false
		return m.syncWindows()
	}
	older := msg.before != 0
	wasInitialized := w.initialized
	if msg.reload {
		w.lines = nil
		w.tailMissing = false
		w.tailSeen = map[uint64]bool{}
		w.clearedBefore = 0
		w.follow = true
		w.scroll = 0
	}
	m.mergeEvents(w, msg.page.Events, older, wasInitialized && !older && !msg.reload)
	if older {
		w.hasOlder = msg.page.HasMore
		if w.oldest > 0 {
			w.clearedBefore = 0
		}
	} else {
		if !w.initialized || msg.reload {
			w.hasOlder = msg.page.HasMore
		}
		w.initialized = true
		if len(msg.page.Events) > 0 {
			w.cursor = max(w.cursor, msg.page.Events[len(msg.page.Events)-1].ID)
		}
		w.needsSync = len(msg.page.Events) > 0 && ((msg.after != 0 && msg.page.HasMore) || w.serverLast > w.cursor)
	}
	if w == m.currentWindow() {
		m.refreshViewport()
	}
	return m.syncWindows()
}

func (m *Model) receiveEvent(event *clientpb.ChatEvent) tea.Cmd {
	if event == nil || event.ID == 0 {
		return nil
	}
	if !m.initialized {
		if len(m.pendingEvents) < maxWindowLines {
			m.pendingEvents = append(m.pendingEvents, event)
		}
		return nil
	}
	if event.ChannelID != "" && event.TargetName == m.self {
		key := (target{ChannelID: event.ChannelID}).key()
		switch event.Type {
		case clientpb.ChatEventType_CHAT_EVENT_TYPE_KICK, clientpb.ChatEventType_CHAT_EVENT_TYPE_BAN, clientpb.ChatEventType_CHAT_EVENT_TYPE_PART:
			if event.ID <= m.membershipEvents[key] {
				return nil
			}
			m.removeMembership(event)
			m.refreshViewport()
			return m.requestSnapshot()
		case clientpb.ChatEventType_CHAT_EVENT_TYPE_INVITE:
			if event.ID <= m.membershipEvents[key] {
				return nil
			}
			m.mergeEvents(m.windows[0], []*clientpb.ChatEvent{event}, false, true)
			m.stateVersion++
			return m.requestSnapshot()
		case clientpb.ChatEventType_CHAT_EVENT_TYPE_JOIN:
			if event.ID <= m.membershipEvents[key] {
				return nil
			}
			m.membershipEvents[key] = event.ID
			delete(m.revoked, key)
		}
	}
	if event.Type == clientpb.ChatEventType_CHAT_EVENT_TYPE_AWAY {
		if event.ActorName == m.self {
			m.away = event.Body
		}
		m.mergeEvents(m.windows[0], []*clientpb.ChatEvent{event}, false, false)
		return nil
	}
	var t target
	if event.ChannelID != "" {
		t = target{ChannelID: event.ChannelID, Name: m.channelName(event.ChannelID)}
		if m.revoked[t.key()] {
			return nil
		}
	} else {
		peer := event.ActorName
		if peer == m.self {
			peer = event.TargetName
		}
		if peer == "" {
			return nil
		}
		t = target{Name: peer}
		delete(m.closedDMs, t.key())
	}
	w := m.openWindow(t, nil)
	// A late live event already covered by a confirmed page must not reappear
	// after /clear or after the bounded local buffer evicted it.
	if w.tailMissing && event.ID > w.cursor {
		if !w.tailSeen[event.ID] && event.Type == clientpb.ChatEventType_CHAT_EVENT_TYPE_MESSAGE && event.ActorName != m.self {
			w.unread++
			if event.ChannelID == "" || mentions(event.Body, m.self) {
				w.highlighted = true
			}
		}
		if len(w.tailSeen) < maxWindowLines {
			w.tailSeen[event.ID] = true
		}
	} else if event.ID > w.cursor {
		m.mergeEvents(w, []*clientpb.ChatEvent{event}, false, true)
	}
	w.serverLast = max(w.serverLast, event.ID)
	w.needsSync = w.needsSync || w.serverLast > w.cursor
	cmds := []tea.Cmd{m.syncWindows()}
	if event.ChannelID != "" && event.Type != clientpb.ChatEventType_CHAT_EVENT_TYPE_MESSAGE {
		m.stateVersion++
		cmds = append(cmds, m.requestSnapshot())
	}
	m.refreshViewport()
	return tea.Batch(cmds...)
}

func (m *Model) execute(input string) tea.Cmd {
	if m.sending {
		m.appendLocal(m.currentWindow(), "A command is still pending; the current draft has been kept.")
		m.refreshViewport()
		return nil
	}
	m.sending = true
	m.actionID++
	w := m.currentWindow()
	id, key, windowID, version := m.actionID, w.target.key(), w.id, m.stateVersion
	backend, ctx, t := m.backend, m.ctx, w.target
	channels := append([]*clientpb.ChatChannel(nil), m.channels...)
	return func() tea.Msg {
		result, err := backend.Execute(ctx, input, t, channels)
		return actionMsg{id: id, key: key, windowID: windowID, version: version, input: input, result: result, err: err}
	}
}

func (m *Model) applyAction(msg actionMsg) tea.Cmd {
	if msg.id != m.actionID {
		return nil
	}
	m.sending = false
	w := m.findWindow(msg.key)
	if w != nil && w.id != msg.windowID {
		w = nil
	}
	if msg.err != nil {
		m.fail(msg.err)
		if w != nil {
			m.appendLocal(w, "Command failed; the draft was kept. Sends are never retried automatically.")
		}
		m.refreshViewport()
		return nil
	}
	if w != nil {
		// Do not erase edits typed while the RPC was in flight, or a draft in a
		// different window which the operator switched to in the meantime.
		if w == m.currentWindow() {
			w.draft = m.input.Value()
		}
		if w.draft == msg.input {
			w.draft = ""
			if w == m.currentWindow() {
				m.input.SetValue("")
			}
		}
	}
	m.lastError = ""
	if msg.result == nil {
		m.refreshViewport()
		return nil
	}
	result := msg.result
	allowOpen := true
	if result.Channel != nil {
		channel := result.Channel
		t := target{ChannelID: channel.ID, Name: channel.Name}
		// Read-only metadata about an unjoined public room does not authorize a
		// new chat window. A delayed mutation result cannot undo a later kick.
		allowOpen = m.joined(channel) && !(m.revoked[t.key()] && msg.version != m.stateVersion)
		if allowOpen {
			delete(m.revoked, t.key())
			existing := m.findWindow(t.key())
			if existing != nil && existing.channel != nil && existing.channel.LastEventID > channel.LastEventID {
				channel = existing.channel
			}
			channelWindow := m.openWindow(t, channel)
			channelWindow.serverLast = max(channelWindow.serverLast, channel.LastEventID)
			channelWindow.needsSync = true
			m.membershipEvents[t.key()] = max(m.membershipEvents[t.key()], channel.LastEventID)
			m.stateVersion++
		}
	}
	if result.Open != nil && result.Open.ChannelID != "" && m.revoked[result.Open.key()] && msg.version != m.stateVersion {
		allowOpen = false
	}
	if result.Open != nil && allowOpen {
		delete(m.closedDMs, result.Open.key())
		m.openWindow(*result.Open, nil)
		if w == m.currentWindow() {
			m.selectTarget(*result.Open)
		}
	}
	for _, text := range result.Lines {
		destination := w
		if destination == nil || result.Open != nil {
			destination = m.currentWindow()
		}
		m.appendLocal(destination, text)
	}
	cmds := []tea.Cmd{}
	if result.Event != nil {
		cmds = append(cmds, m.receiveEvent(result.Event))
	}
	if result.Presence != nil {
		m.away = result.Presence.AwayMessage
	}
	if result.CloseKey != "" && (msg.version == m.stateVersion || m.revoked[result.CloseKey]) {
		m.revoked[result.CloseKey] = true
		m.stateVersion++
		m.closeWindow(result.CloseKey)
	}
	if result.Refresh {
		m.stateVersion++
		cmds = append(cmds, m.requestSnapshot())
	}
	cmds = append(cmds, m.syncWindows())
	m.refreshViewport()
	return tea.Batch(cmds...)
}

func (m *Model) jumpToLive() tea.Cmd {
	w := m.currentWindow()
	w.follow = true
	w.scroll = 0
	if w.tailMissing {
		w.reloadLatest = true
		w.needsSync = true
		return m.syncWindows()
	}
	m.viewport.GotoBottom()
	m.saveScroll()
	return nil
}

func (m *Model) channelByName(name string) *clientpb.ChatChannel {
	for _, channel := range m.channels {
		if channel != nil && strings.EqualFold(channel.Name, name) {
			return channel
		}
	}
	return nil
}
