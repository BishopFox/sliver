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
	opening := !m.initialized
	return func() tea.Msg {
		fetch := backend.Snapshot
		if opening {
			fetch = backend.OpenSnapshot
		}
		value, err := fetch(ctx)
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
	m.restoreSnapshotChannels()
	m.restoreSnapshotDMs(msg.snapshot.DMs)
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
	if first {
		cmds = append(cmds, m.openInitialWindow(msg.snapshot))
	}
	cmds = append(cmds, m.syncWindows())
	if m.refreshQueued {
		m.refreshQueued = false
		cmds = append(cmds, m.requestSnapshot())
	}
	m.resize()
	return tea.Batch(cmds...)
}

func (m *Model) openInitialWindow(value *snapshot) tea.Cmd {
	if value.OpenNotice != "" {
		m.appendStatus(value.OpenNotice)
	}
	if m.initialTarget != "" {
		cmd := m.execute("/join " + m.initialTarget)
		m.initialTarget = ""
		return cmd
	}
	if value.DefaultChannelID == "" {
		return nil
	}
	t := target{ChannelID: value.DefaultChannelID}
	// The opening response may predate a kick or a membership change observed
	// by the authoritative snapshot or queued events. It is only a focus hint.
	w := m.findWindow(t.key())
	if w != nil && m.joined(w.channel) && !m.revoked[t.key()] {
		m.selectTarget(w.target)
	}
	return nil
}

func (m *Model) restoreSnapshotChannels() {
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
	m.purgeUnauthorizedSearch(joined)
	// A fresh authoritative snapshot revokes stale membership even if the
	// server's best-effort removal event was dropped.
	var removed []string
	for _, w := range m.windows {
		if w.target.ChannelID != "" && !joined[w.target.key()] {
			removed = append(removed, w.target.key())
		}
	}
	for _, key := range removed {
		m.stateVersion++
		removedWindow := m.findWindow(key)
		name := removedWindow.target.Name
		m.membershipEvents[key] = max(m.membershipEvents[key], removedWindow.serverLast)
		m.revoked[key] = true
		m.closeWindow(key)
		m.appendStatus("Membership ended in " + name + "; its local window was closed.")
	}
}

func (m *Model) restoreSnapshotDMs(dms []*clientpb.ChatDM) {
	for _, dm := range dms {
		if dm == nil || dm.OperatorName == "" {
			continue
		}
		t := target{Name: dm.OperatorName}
		if m.closedDMs[t.key()] {
			continue
		}
		w := m.openWindow(t, nil)
		m.applyReadState(w, dm.ReadState)
		w.serverLast = max(w.serverLast, dm.LastEventID)
		w.needsSync = !w.initialized || w.serverLast > w.cursor
	}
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
		if w.target.local() || w.loading || (!w.needsSync && !w.reloadLatest) || (w.tailMissing && !w.reloadLatest) {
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
	if w.loading || w.target.local() {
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
		m.historyFailed(w, msg.err)
		return m.syncWindows()
	}
	if err := validateHistoryPage(msg); err != nil {
		m.fail(err)
		w.needsSync = false
		return m.syncWindows()
	}
	m.applyReadState(w, msg.page.ReadState)
	m.mergeHistoryPage(w, msg)
	if w == m.currentWindow() {
		m.refreshViewport()
	}
	return m.syncWindows()
}

func (m *Model) historyFailed(w *window, err error) {
	w.needsSync = false
	if w.target.ChannelID != "" && (status.Code(err) == codes.PermissionDenied || status.Code(err) == codes.NotFound) {
		key := w.target.key()
		m.revoked[key] = true
		m.stateVersion++
		m.appendStatus("Access to " + w.target.Name + " ended; its local history was cleared.")
		m.closeWindow(key)
		m.purgeSearchChannel(w.target.ChannelID)
		return
	}
	m.fail(err)
}

func validateHistoryPage(msg historyMsg) error {
	if msg.page == nil {
		return fmt.Errorf("empty chat history response")
	}
	var previous uint64
	for _, event := range msg.page.Events {
		if event == nil || event.ID == 0 || (previous != 0 && event.ID <= previous) || (msg.after != 0 && event.ID <= msg.after) || (msg.before != 0 && event.ID >= msg.before) {
			return fmt.Errorf("server returned a non-advancing history page")
		}
		previous = event.ID
	}
	if msg.page.HasMore && len(msg.page.Events) == 0 {
		return fmt.Errorf("server returned an empty continuing history page")
	}
	return nil
}

func (m *Model) mergeHistoryPage(w *window, msg historyMsg) {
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
		return
	}
	if !w.initialized || msg.reload {
		w.hasOlder = msg.page.HasMore
	}
	w.initialized = true
	if len(msg.page.Events) > 0 {
		w.cursor = max(w.cursor, msg.page.Events[len(msg.page.Events)-1].ID)
	}
	w.needsSync = len(msg.page.Events) > 0 && ((msg.after != 0 && msg.page.HasMore) || w.serverLast > w.cursor)
}

func (m *Model) receiveEvent(event *clientpb.ChatEvent) tea.Cmd {
	if event != nil && event.Type == clientpb.ChatEventType_CHAT_EVENT_TYPE_READ_STATE {
		return m.receiveReadState(event)
	}
	if event == nil || event.ID == 0 {
		return nil
	}
	if !m.initialized {
		if len(m.pendingEvents) < maxWindowLines {
			m.pendingEvents = append(m.pendingEvents, event)
		}
		return nil
	}
	if cmd, handled := m.receiveMembershipEvent(event); handled {
		return cmd
	}
	if event.Type == clientpb.ChatEventType_CHAT_EVENT_TYPE_AWAY {
		if event.ActorName == m.self {
			m.away = event.Body
		}
		m.mergeEvents(m.windows[0], []*clientpb.ChatEvent{event}, false, false)
		return nil
	}
	t, allowed := m.eventTarget(event)
	if !allowed {
		return nil
	}
	w := m.openWindow(t, nil)
	m.mergeLiveEvent(w, event)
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

func (m *Model) receiveMembershipEvent(event *clientpb.ChatEvent) (tea.Cmd, bool) {
	if event.ChannelID == "" || event.TargetName != m.self {
		return nil, false
	}
	key := (target{ChannelID: event.ChannelID}).key()
	switch event.Type {
	case clientpb.ChatEventType_CHAT_EVENT_TYPE_KICK, clientpb.ChatEventType_CHAT_EVENT_TYPE_BAN, clientpb.ChatEventType_CHAT_EVENT_TYPE_PART:
		if event.ID <= m.membershipEvents[key] {
			return nil, true
		}
		m.removeMembership(event)
		m.refreshViewport()
		return m.requestSnapshot(), true
	case clientpb.ChatEventType_CHAT_EVENT_TYPE_INVITE:
		if event.ID <= m.membershipEvents[key] {
			return nil, true
		}
		m.mergeEvents(m.windows[0], []*clientpb.ChatEvent{event}, false, true)
		m.stateVersion++
		return m.requestSnapshot(), true
	case clientpb.ChatEventType_CHAT_EVENT_TYPE_JOIN:
		if event.ID <= m.membershipEvents[key] {
			return nil, true
		}
		m.membershipEvents[key] = event.ID
		delete(m.revoked, key)
	}
	return nil, false
}

func (m *Model) eventTarget(event *clientpb.ChatEvent) (target, bool) {
	if event.ChannelID != "" {
		t := target{ChannelID: event.ChannelID, Name: m.channelName(event.ChannelID)}
		return t, !m.revoked[t.key()]
	}
	peer := event.ActorName
	if peer == m.self {
		peer = event.TargetName
	}
	if peer == "" {
		return target{}, false
	}
	t := target{Name: peer}
	delete(m.closedDMs, t.key())
	return t, true
}

func (m *Model) mergeLiveEvent(w *window, event *clientpb.ChatEvent) {
	// A late live event already covered by a confirmed page must not reappear
	// after /clear or after the bounded local buffer evicted it.
	if w.tailMissing && event.ID > w.cursor {
		if !w.tailSeen[event.ID] {
			m.routeEvents(w, []*clientpb.ChatEvent{event}, false)
		}
		if w.readKnown {
			m.trackUnread(w, event)
		} else if !w.tailSeen[event.ID] && event.Type == clientpb.ChatEventType_CHAT_EVENT_TYPE_MESSAGE && event.ActorName != m.self {
			w.unread++
			if event.ChannelID == "" || m.mentions(w, event.Body) {
				w.highlighted = true
			}
		}
		if len(w.tailSeen) < maxWindowLines {
			w.tailSeen[event.ID] = true
		}
	} else if event.ID > w.cursor {
		m.mergeEvents(w, []*clientpb.ChatEvent{event}, false, true)
	}
}

func (m *Model) execute(input string) tea.Cmd {
	if isSearchContinuation(input) {
		return m.continueSearch(input)
	}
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
	m.clearSubmittedDraft(w, msg.input)
	m.lastError = ""
	if msg.result == nil {
		m.refreshViewport()
		return nil
	}
	result := msg.result
	if result.Search != nil {
		m.applySearchResult(w, result.Search, msg.version)
		m.refreshViewport()
		return nil
	}
	allowOpen := m.applyActionChannel(result.Channel, msg.version)
	m.openActionWindow(result.Open, w, msg.version, allowOpen)
	m.appendActionLines(w, result)
	cmds := []tea.Cmd{}
	if result.Event != nil {
		m.leaveSearchView(result.Event)
		cmds = append(cmds, m.receiveEvent(result.Event))
	}
	if result.Presence != nil {
		m.away = result.Presence.AwayMessage
	}
	if result.CloseKey != "" && (msg.version == m.stateVersion || m.revoked[result.CloseKey]) {
		m.revoked[result.CloseKey] = true
		m.stateVersion++
		m.closeWindow(result.CloseKey)
		m.purgeSearchChannel(strings.TrimPrefix(result.CloseKey, "c:"))
	}
	if result.Refresh {
		m.stateVersion++
		cmds = append(cmds, m.requestSnapshot())
	}
	cmds = append(cmds, m.syncWindows())
	m.refreshViewport()
	return tea.Batch(cmds...)
}

func (m *Model) clearSubmittedDraft(w *window, input string) {
	if w == nil {
		return
	}
	// Do not erase edits typed while the RPC was in flight, or a draft in a
	// different window which the operator switched to in the meantime.
	if w == m.currentWindow() {
		w.draft = m.input.Value()
	}
	if w.draft == input {
		w.draft = ""
		if w == m.currentWindow() {
			m.input.SetValue("")
		}
	}
}

func (m *Model) applyActionChannel(channel *clientpb.ChatChannel, version uint64) bool {
	if channel == nil {
		return true
	}
	t := target{ChannelID: channel.ID, Name: channel.Name}
	// Read-only metadata about an unjoined public room does not authorize a
	// new chat window. A delayed mutation result cannot undo a later kick.
	if !m.joined(channel) || (m.revoked[t.key()] && version != m.stateVersion) {
		return false
	}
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
	return true
}

func (m *Model) openActionWindow(t *target, origin *window, version uint64, allowed bool) {
	if t == nil || !allowed {
		return
	}
	if t.ChannelID != "" && m.revoked[t.key()] && version != m.stateVersion {
		return
	}
	delete(m.closedDMs, t.key())
	m.openWindow(*t, nil)
	if origin == m.currentWindow() {
		m.selectTarget(*t)
	}
}

func (m *Model) appendActionLines(origin *window, result *actionResult) {
	for _, text := range result.Lines {
		destination := origin
		if destination == nil || result.Open != nil {
			destination = m.currentWindow()
		}
		m.appendLocal(destination, text)
	}
}

func (m *Model) jumpToLive() tea.Cmd {
	w := m.currentWindow()
	w.searchViewing = false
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
