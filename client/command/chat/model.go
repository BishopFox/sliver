package chat

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	consts "github.com/bishopfox/sliver/client/constants"
	"github.com/bishopfox/sliver/client/termio"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	"golang.org/x/term"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	maxWindowLines     = 2000
	maxInputHistory    = 100
	maxHistoryRequests = 8
	refreshInterval    = 5 * time.Second
)

type line struct {
	event            *clientpb.ChatEvent
	source           string // Non-empty for a display-only copy from another window.
	text             string
	at               time.Time
	searchChannelID  string
	searchBodyOffset int
	searchActorName  string
	searchTargetName string
}

type window struct {
	id              uint64 // Never reused, including when a display number is recycled.
	number          int
	hidden          bool
	levels          windowLevels
	target          target
	channel         *clientpb.ChatChannel
	lines           []line
	unread          int
	highlighted     bool
	cursor          uint64 // Only successful history pages advance this cursor.
	oldest          uint64
	hasOlder        bool
	loading         bool
	initialized     bool
	needsSync       bool
	serverLast      uint64
	draft           string
	scroll          int
	follow          bool
	tailMissing     bool
	reloadLatest    bool
	tailSeen        map[uint64]bool
	clearedBefore   uint64
	readKnown       bool
	lastReadID      uint64
	readWatermark   uint64
	serverUnread    uint64
	unreadLive      map[uint64]struct{}
	lastHighlightID uint64
	readBoundary    uint64
	readDividerID   uint64
	readDividerSet  bool
	readInFlight    bool
	readRetryAt     time.Time
	search          *searchResult
	searchViewing   bool
}

// Model is the terminal chat state. All changes happen in Update; RPC commands
// capture immutable request values and return messages to this event loop.
type Model struct {
	ctx               context.Context
	backend           *backend
	listener          <-chan *clientpb.Event
	width             int
	height            int
	input             textinput.Model
	viewport          viewport.Model
	windows           []*window // Ordered by display number, with status always first.
	active            int
	panes             []string
	paneWeights       []int
	focusedPane       int
	terminalFocused   bool
	self              string
	server            string
	online            bool
	syncing           bool
	lastError         string
	now               time.Time
	away              string
	channels          []*clientpb.ChatChannel
	operators         []*clientpb.Operator
	initialTarget     string
	initialized       bool
	refreshQueued     bool
	lastRefresh       time.Time
	stateVersion      uint64
	nextWindowID      uint64
	inflightHistory   int
	pendingEvents     []*clientpb.ChatEvent
	closedDMs         map[string]bool
	revoked           map[string]bool
	membershipEvents  map[string]uint64
	sending           bool
	actionID          uint64
	inputHistory      []string
	historyPosition   int
	historyDraft      string
	completionPrefix  string
	completionSuffix  string
	completionChoices []string
	completionIndex   int
}

type snapshotMsg struct {
	snapshot *snapshot
	err      error
	version  uint64
}

type historyMsg struct {
	key    string
	id     uint64
	after  uint64
	before uint64
	reload bool
	page   *clientpb.ChatHistory
	err    error
}

type actionMsg struct {
	id       uint64
	key      string
	windowID uint64
	version  uint64
	input    string
	result   *actionResult
	err      error
}

type eventMsg struct {
	event  *clientpb.Event
	closed bool
}
type tickMsg time.Time
type terminalSizeMsg struct{ width, height int }

// NewModel creates an IRC-style interface on the already-authenticated console
// connection. It reuses that console's event subscription rather than creating
// another operator presence or event stream.
func NewModel(ctx context.Context, rpc rpcpb.SliverRPCClient, listener <-chan *clientpb.Event, serverLabel, initialTarget string, timeout time.Duration) *Model {
	if ctx == nil {
		ctx = context.Background()
	}
	input := textinput.New()
	input.Prompt = ""
	input.Placeholder = ""
	input.CharLimit = 4608
	input.SetVirtualCursor(false)
	input.Focus()
	m := &Model{
		ctx: ctx, backend: &backend{rpc: rpc, timeout: timeout}, listener: listener,
		width: 100, height: 30, input: input, viewport: viewport.New(viewport.WithWidth(100), viewport.WithHeight(27)),
		terminalFocused: true, server: serverLabel, initialTarget: initialTarget, now: time.Now(),
		closedDMs: map[string]bool{}, revoked: map[string]bool{}, membershipEvents: map[string]uint64{}, historyPosition: 0,
	}
	m.openWindow(target{}, nil)
	m.appendLocal(m.windows[0], "Welcome to Sliver operator chat. Type /help for commands.")
	m.appendLocal(m.windows[0], "/join #channel   /query operator   /window   /quit")
	m.resize()
	return m
}

// Init starts history reconciliation and the existing event subscription.
func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.requestSnapshot(), clockTick(m.ctx)}
	if m.listener != nil {
		cmds = append(cmds, waitEvent(m.ctx, m.listener))
	}
	if runtime.GOOS == "windows" {
		cmds = append(cmds, pollTerminalSize(m.ctx))
	}
	return tea.Batch(cmds...)
}

// updateMessage applies ordinary terminal input and asynchronous chat results.
func (m *Model) updateMessage(message tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := message.(type) {
	case tea.WindowSizeMsg:
		m.resizeTerminal(msg.Width, msg.Height)
		return m, nil
	case terminalSizeMsg:
		return m, m.updateTerminalSize(msg)
	case tickMsg:
		return m, m.updateClock(msg)
	case snapshotMsg:
		return m, m.applySnapshot(msg)
	case historyMsg:
		return m, m.applyHistory(msg)
	case actionMsg:
		return m, m.applyAction(msg)
	case eventMsg:
		return m, m.updateEvent(msg)
	case tea.KeyPressMsg:
		return m, m.handleKey(msg)
	case tea.PasteMsg:
		return m, m.pasteInput(msg.Content)
	case tea.MouseWheelMsg:
		return m, m.scrollMouse(msg)
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(message)
	return m, cmd
}

func (m *Model) updateTerminalSize(msg terminalSizeMsg) tea.Cmd {
	if msg.width > 0 && msg.height > 0 && (msg.width != m.width || msg.height != m.height) {
		m.resizeTerminal(msg.width, msg.height)
	}
	return pollTerminalSize(m.ctx)
}

func (m *Model) updateClock(msg tickMsg) tea.Cmd {
	m.now = time.Time(msg)
	cmds := []tea.Cmd{clockTick(m.ctx), m.markCurrentRead()}
	if m.now.Sub(m.lastRefresh) >= refreshInterval {
		cmds = append(cmds, m.requestSnapshot())
	}
	return tea.Batch(cmds...)
}

func (m *Model) updateEvent(msg eventMsg) tea.Cmd {
	if msg.closed {
		m.appendStatus("Live events ended; history reconciliation remains active.")
		m.refreshViewport()
		return nil
	}
	cmds := []tea.Cmd{waitEvent(m.ctx, m.listener)}
	if msg.event != nil {
		switch msg.event.EventType {
		case consts.ChatEvent:
			cmds = append(cmds, m.receiveEvent(msg.event.Chat))
		case consts.ClientToastEvent:
			m.appendStatus(string(msg.event.Data))
		case consts.JoinedEvent, consts.LeftEvent:
			cmds = append(cmds, m.requestSnapshot())
		}
	}
	m.refreshViewport()
	return tea.Batch(cmds...)
}

func (m *Model) pasteInput(content string) tea.Cmd {
	// Pasting newlines must not become a sequence of executable slash
	// commands. Insert a single inert input line and require Enter.
	text := strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, content)
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(tea.PasteMsg{Content: text})
	m.saveDraft()
	m.resetCompletion()
	return cmd
}

func (m *Model) scrollMouse(msg tea.MouseWheelMsg) tea.Cmd {
	var cmd tea.Cmd
	m.viewport, cmd = m.viewport.Update(msg)
	m.saveScroll()
	if m.viewport.AtTop() {
		return tea.Batch(cmd, m.olderHistory())
	}
	return cmd
}

func (m *Model) currentWindow() *window {
	if m.active < 0 || m.active >= len(m.windows) {
		m.active = 0
	}
	return m.windows[m.active]
}

func (m *Model) findWindow(key string) *window {
	for _, w := range m.windows {
		if w.target.key() == key {
			return w
		}
	}
	return nil
}

func (m *Model) openWindow(t target, channel *clientpb.ChatChannel) *window {
	if w := m.findWindow(t.key()); w != nil {
		if channel != nil {
			w.channel, w.target.Name = channel, channel.Name
			m.applyReadState(w, channel.ReadState)
		}
		return w
	}
	m.nextWindowID++
	// Fill the first gap without renumbering or changing the selected window.
	number := 0
	for number < len(m.windows) && m.windows[number].number == number {
		number++
	}
	w := &window{id: m.nextWindowID, number: number, target: t, channel: channel, follow: true, needsSync: !t.local(), tailSeen: map[uint64]bool{}, unreadLive: map[uint64]struct{}{}}
	if number <= m.active && len(m.windows) > 0 {
		m.active++
	}
	m.windows = slices.Insert(m.windows, number, w)
	if channel != nil {
		m.applyReadState(w, channel.ReadState)
	}
	return w
}

func (m *Model) closeWindow(key string) {
	if key == "status" {
		return
	}
	for i, w := range m.windows {
		if w.target.key() != key {
			continue
		}
		m.removePane(w)
		m.windows = slices.Delete(m.windows, i, i+1)
		if m.active > i {
			m.active--
		}
		m.purgeRoutes(w.target)
		return
	}
}

func (m *Model) selectWindow(index int) {
	if index < 0 || index >= len(m.windows) {
		return
	}
	m.saveDraft()
	m.saveScroll()
	m.resetReadDivider(m.currentWindow())
	m.active = index
	m.currentWindow().hidden = false
	m.syncSelectedPane()
	m.restoreWindow()
}

func (m *Model) selectTarget(t target) {
	for i, w := range m.windows {
		if w.target.key() == t.key() {
			m.selectWindow(i)
			return
		}
	}
}

func (m *Model) restoreWindow() {
	w := m.currentWindow()
	m.resetReadDivider(w)
	m.input.SetValue(w.draft)
	m.input.CursorEnd()
	m.resetCompletion()
	m.historyPosition = len(m.inputHistory)
	m.historyDraft = w.draft
	m.resize()
	m.viewport.SetYOffset(w.scroll)
	if w.follow {
		m.viewport.GotoBottom()
		if !w.readKnown {
			w.unread = 0
			w.highlighted = false
		}
	}
}

func (m *Model) saveDraft() { m.currentWindow().draft = m.input.Value() }

func (m *Model) saveScroll() {
	w := m.currentWindow()
	w.scroll, w.follow = m.viewport.YOffset(), m.viewport.AtBottom()
	if w.follow {
		if !w.readKnown {
			w.unread = 0
			w.highlighted = false
		}
	}
}

func (m *Model) resize() {
	m.viewport.SetWidth(max(1, m.width))
	m.viewport.SetHeight(m.activeTranscriptHeight())
	m.input.SetWidth(max(1, m.width-inputPromptWidth(m)-1))
	m.refreshViewport()
}

func (m *Model) refreshViewport() {
	w := m.currentWindow()
	m.viewport.SetContent(m.renderTranscript(w, max(1, m.width)))
	if w.follow {
		m.viewport.GotoBottom()
	} else {
		m.viewport.SetYOffset(w.scroll)
	}
	w.scroll = m.viewport.YOffset()
}

func (m *Model) appendLocal(w *window, text string) {
	anchor := captureAnchor(w, m.width)
	w.lines = append(w.lines, line{text: text, at: m.now})
	m.trimLines(w, false)
	restoreAnchor(w, anchor, m.width)
}

func (m *Model) appendStatus(text string) {
	m.appendLocal(m.windows[0], text)
	if m.active != 0 {
		m.windows[0].unread++
	}
}

func (m *Model) trimLines(w *window, older bool) {
	if len(w.lines) > maxWindowLines {
		var dropped []line
		if older {
			dropped, w.lines = w.lines[maxWindowLines:], w.lines[:maxWindowLines]
		} else {
			cut := len(w.lines) - maxWindowLines
			dropped, w.lines = w.lines[:cut], w.lines[cut:]
		}
		for _, entry := range dropped {
			if entry.event == nil || entry.source != "" {
				continue
			}
			if older {
				w.tailMissing = true
				break
			}
			// A busy route can evict every original line. Keep a bookmark
			// for /history even when no conversation ID remains on screen.
			w.hasOlder = true
			w.clearedBefore = max(w.clearedBefore, entry.event.ID+1)
		}
		clear(dropped)
	}
	w.oldest = 0
	for _, l := range w.lines {
		if l.event != nil && l.source == "" && l.event.ID > 0 && (w.oldest == 0 || l.event.ID < w.oldest) {
			w.oldest = l.event.ID
		}
	}
}

func (m *Model) mergeEvents(w *window, events []*clientpb.ChatEvent, older, notify bool) {
	added := m.insertEvents(w, events, older, notify, "")
	if !older && (notify || !w.initialized) {
		m.routeEvents(w, added, !notify)
	}
}

func (m *Model) insertEvents(w *window, events []*clientpb.ChatEvent, older, notify bool, source string) []*clientpb.ChatEvent {
	anchor := captureAnchor(w, m.width)
	var added []*clientpb.ChatEvent
	seen := make(map[uint64]bool, len(w.lines))
	for _, l := range w.lines {
		if l.event != nil {
			seen[l.event.ID] = true
		}
	}
	for _, event := range events {
		if event == nil || event.ID == 0 || seen[event.ID] {
			continue
		}
		seen[event.ID] = true
		w.lines = append(w.lines, line{event: event, at: time.UnixMilli(event.CreatedAt), source: source})
		added = append(added, event)
		if source == "" && (notify || w.readKnown) {
			m.markUnread(w, event)
		}
	}
	sort.SliceStable(w.lines, func(i, j int) bool {
		a, b := w.lines[i], w.lines[j]
		if a.event != nil && b.event != nil {
			return a.event.ID < b.event.ID
		}
		return a.at.Before(b.at)
	})
	m.trimLines(w, older)
	m.updateReadDivider(w)
	restoreAnchor(w, anchor, m.width)
	return added
}

func (m *Model) markUnread(w *window, event *clientpb.ChatEvent) {
	if w.readKnown {
		m.trackUnread(w, event)
		return
	}
	if event.Type != clientpb.ChatEventType_CHAT_EVENT_TYPE_MESSAGE || event.ActorName == m.self || (w == m.currentWindow() && w.follow) {
		return
	}
	w.unread++
	if event.ChannelID == "" || m.mentions(w, event.Body) {
		w.highlighted = true
	}
}

type transcriptAnchor struct {
	valid   bool
	eventID uint64
	text    string
	at      time.Time
	offset  int
}

func captureAnchor(w *window, width int) transcriptAnchor {
	if w.follow || len(w.lines) == 0 {
		return transcriptAnchor{}
	}
	row := 0
	for _, entry := range w.lines {
		height := transcriptLineRows(w, entry, width)
		if row+height > w.scroll {
			anchor := transcriptAnchor{valid: true, text: entry.text, at: entry.at, offset: w.scroll - row}
			if entry.event != nil {
				anchor.eventID = entry.event.ID
			}
			return anchor
		}
		row += height
	}
	return transcriptAnchor{}
}

func restoreAnchor(w *window, anchor transcriptAnchor, width int) {
	if !anchor.valid || w.follow {
		return
	}
	row := 0
	for _, entry := range w.lines {
		height := transcriptLineRows(w, entry, width)
		matches := (anchor.eventID != 0 && entry.event != nil && entry.event.ID == anchor.eventID) || (anchor.eventID == 0 && entry.event == nil && entry.text == anchor.text && entry.at.Equal(anchor.at))
		if matches {
			w.scroll = row + min(anchor.offset, height-1)
			return
		}
		row += height
	}
	// The bounded buffer evicted the anchor. Keep the oldest remaining entry
	// visible; /history can retrieve the preceding server history again.
	w.scroll = 0
}

func mentions(text, name string) bool {
	return mentionsWithPalette(text, mentionPalette{self: name, names: map[string]bool{name: mentionName(name)}})
}

func (m *Model) mentions(w *window, text string) bool {
	return mentionsWithPalette(text, m.mentionPalette(w))
}

func mentionsWithPalette(text string, palette mentionPalette) bool {
	name := palette.self
	if name == "" {
		return false
	}
	text = safeText(text, true)
	if explicitMentionWithPalette(text, palette) {
		return true
	}
	text = withoutMentionTokens(text)
	for _, word := range strings.FieldsFunc(text, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-' }) {
		if word == name {
			return true
		}
	}
	return false
}

func waitEvent(ctx context.Context, listener <-chan *clientpb.Event) tea.Cmd {
	return func() tea.Msg {
		select {
		case <-ctx.Done():
			return nil
		case event, ok := <-listener:
			return eventMsg{event: event, closed: !ok}
		}
	}
}

func clockTick(ctx context.Context) tea.Cmd {
	return func() tea.Msg {
		timer := time.NewTimer(time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil
		case now := <-timer.C:
			return tickMsg(now)
		}
	}
}

func pollTerminalSize(ctx context.Context) tea.Cmd {
	return func() tea.Msg {
		timer := time.NewTimer(250 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
		for _, f := range []*os.File{termio.InteractiveInput(), termio.InteractiveOutput(), os.Stdin, os.Stdout} {
			if f != nil && term.IsTerminal(int(f.Fd())) {
				if w, h, err := term.GetSize(int(f.Fd())); err == nil {
					return terminalSizeMsg{width: w, height: h}
				}
			}
		}
		return terminalSizeMsg{}
	}
}

func connectionError(err error) bool {
	switch status.Code(err) {
	case codes.Unavailable, codes.Unauthenticated, codes.DeadlineExceeded:
		return true
	}
	return false
}

func (m *Model) fail(err error) {
	if err == nil {
		return
	}
	message := err.Error()
	if status.Code(err) == codes.Unimplemented {
		message = "This server does not support operator chat. Update the server first."
	}
	if m.lastError != message {
		m.appendStatus(message)
	}
	m.lastError = message
	if connectionError(err) {
		m.online = false
	}
	m.refreshViewport()
}

func (m *Model) channelName(id string) string {
	for _, channel := range m.channels {
		if channel.ID == id {
			return channel.Name
		}
	}
	return id
}

func (m *Model) joined(channel *clientpb.ChatChannel) bool {
	for _, member := range channel.GetMembers() {
		if member.GetOperatorName() == m.self {
			return true
		}
	}
	return false
}

func (m *Model) removeMembership(event *clientpb.ChatEvent) {
	key := (target{ChannelID: event.ChannelID}).key()
	name := m.channelName(event.ChannelID)
	m.revoked[key] = true
	m.membershipEvents[key] = max(m.membershipEvents[key], event.ID)
	m.stateVersion++
	m.closeWindow(key)
	m.purgeSearchChannel(event.ChannelID)
	m.appendStatus(fmt.Sprintf("You are no longer a member of %s (%s).", name, event.Type.String()))
}
