package chat

import (
	"fmt"
	"strings"
	"time"
	"unicode"

	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/charmbracelet/x/ansi"
)

// Keep the classic sixteen-color IRC palette: a black transcript, bright
// nicknames, colored *** server notices, and solid blue status lines.
var (
	ircBase        = lipgloss.NewStyle().Foreground(lipgloss.Color("7")).Background(lipgloss.Color("0"))
	ircTime        = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	ircNick        = lipgloss.NewStyle().Foreground(lipgloss.Color("15")).Bold(true)
	ircSystem      = lipgloss.NewStyle().Foreground(lipgloss.Color("14"))
	ircAction      = lipgloss.NewStyle().Foreground(lipgloss.Color("13"))
	ircNotice      = lipgloss.NewStyle().Foreground(lipgloss.Color("11"))
	ircBar         = lipgloss.NewStyle().Foreground(lipgloss.Color("15")).Background(lipgloss.Color("4")).Bold(true)
	ircPrompt      = lipgloss.NewStyle().Foreground(lipgloss.Color("14")).Bold(true)
	ircMention     = lipgloss.NewStyle().Foreground(lipgloss.Color("15")).Background(lipgloss.Color("4")).Bold(true)
	ircMentionSelf = lipgloss.NewStyle().Foreground(lipgloss.Color("0")).Background(lipgloss.Color("11")).Bold(true)
)

// safeText is the single display boundary for remote text. Terminal escape
// sequences, C0/C1 controls, and bidirectional formatting are never executable
// transcript content, including when connected to an older or custom server.
func safeText(value string, multiline bool) string {
	value = ansi.Strip(strings.ToValidUTF8(value, "\uFFFD"))
	var out strings.Builder
	for _, r := range value {
		switch {
		case r == '\n' || r == '\u2028' || r == '\u2029':
			if multiline {
				out.WriteByte('\n')
			} else {
				out.WriteByte(' ')
			}
		case r == '\t':
			out.WriteString("    ")
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			continue
		default:
			out.WriteRune(r)
		}
	}
	return out.String()
}

func fitLine(value string, width int) string {
	if width <= 0 {
		return ""
	}
	value = ansi.Truncate(value, width, "")
	return value + strings.Repeat(" ", max(0, width-ansi.StringWidth(value)))
}

func shortText(value string, width int) string {
	return ansi.Truncate(safeText(value, false), max(1, width), "~")
}

func rolePrefix(role clientpb.ChatRole) string {
	switch role {
	case clientpb.ChatRole_CHAT_ROLE_OWNER:
		return "~"
	case clientpb.ChatRole_CHAT_ROLE_OPERATOR:
		return "@"
	case clientpb.ChatRole_CHAT_ROLE_VOICE:
		return "+"
	default:
		return ""
	}
}

func statusChannelModes(channel *clientpb.ChatChannel) string {
	if channel == nil {
		return ""
	}
	var modes strings.Builder
	if channel.Private {
		modes.WriteByte('s')
	}
	if channel.InviteOnly {
		modes.WriteByte('i')
	}
	if channel.Moderated {
		modes.WriteByte('m')
	}
	if channel.TopicRestricted {
		modes.WriteByte('t')
	}
	if channel.MemberLimit != 0 {
		modes.WriteByte('l')
	}
	if modes.Len() == 0 {
		return ""
	}
	return "+" + modes.String()
}

func inputStyles() textinput.Styles {
	styles := textinput.DefaultDarkStyles()
	styles.Focused.Text = ircBase
	styles.Focused.Placeholder = ircTime
	styles.Focused.Suggestion = ircTime
	styles.Focused.Prompt = ircPrompt
	styles.Blurred = styles.Focused
	styles.Cursor.Color = lipgloss.Color("15")
	return styles
}

func inputPrompt(m *Model) string {
	name := m.currentWindow().target.label()
	nick := m.self
	if nick == "" {
		nick = "connecting"
	}
	text := "[" + shortText(nick, 18) + "(" + shortText(name, 24) + ")] "
	if m.width < 60 {
		text = "[" + shortText(name, 16) + "] "
	}
	return ansi.Truncate(text, max(3, m.width/2), "")
}

func inputPromptWidth(m *Model) int { return ansi.StringWidth(inputPrompt(m)) }

// View renders the transcript, status bars, and active input line.
func (m *Model) View() tea.View {
	width, height := max(1, m.width), max(1, m.height)
	if width < 26 || height < 6 {
		lines := strings.Split(ansi.Wrap("Chat needs a terminal at least 26 x 6. Ctrl+C exits chat.", width, ""), "\n")
		for len(lines) < height {
			lines = append(lines, "")
		}
		for i := range lines {
			lines[i] = fitLine(lines[i], width)
		}
		view := tea.NewView(ircBase.Render(strings.Join(lines[:min(height, len(lines))], "\n")))
		view.AltScreen = true
		view.ReportFocus = true
		return view
	}
	rows := m.paneRows(width)
	rows = append(rows, ircBar.Render(fitLine(m.activityLine(), width)))
	input := m.input
	input.SetStyles(inputStyles())
	input.Prompt = ""
	input.SetWidth(max(1, width-inputPromptWidth(m)-1))
	rows = append(rows, fitLine(ircPrompt.Render(inputPrompt(m))+input.View(), width))
	view := tea.NewView(ircBase.Render(strings.Join(rows, "\n")))
	view.AltScreen = true
	view.ReportFocus = true
	// Leave mouse selection to the terminal, like a traditional IRC client.
	view.MouseMode = tea.MouseModeNone
	view.Cursor = input.Cursor()
	if view.Cursor != nil {
		view.Cursor.X = min(width-1, view.Cursor.X+inputPromptWidth(m))
		view.Cursor.Y = height - 1
	}
	return view
}

func (m *Model) paneRows(width int) []string {
	panes := m.visiblePanes()
	heights := m.paneHeights(len(panes))
	rows := make([]string, 0, max(1, m.height-2))
	for i, key := range panes {
		w := m.findWindow(key)
		height := heights[i]
		rows = append(rows, m.paneTranscript(w, width, height)...)
		status := m.statusLineFor(w)
		if len(panes) > 1 {
			marker := " "
			if key == m.currentWindow().target.key() {
				marker = "*"
			}
			status = fmt.Sprintf(" [%s%d:%d]", marker, i+1, w.number) + status
		}
		rows = append(rows, ircBar.Render(fitLine(status, width)))
	}
	return rows
}

func (m *Model) paneTranscript(w *window, width, height int) []string {
	content := m.viewport.View()
	if w != m.currentWindow() {
		// Passive views must not change scroll, drafts, focus, or read cursors.
		passive := viewport.New(viewport.WithWidth(width), viewport.WithHeight(height))
		passive.SetContent(m.renderTranscript(w, width))
		if w != nil && w.follow {
			passive.GotoBottom()
		} else if w != nil {
			passive.SetYOffset(w.scroll)
		}
		content = passive.View()
	}
	rows := strings.Split(content, "\n")
	rows = rows[:min(height, len(rows))]
	for len(rows) < height {
		rows = append(rows, "")
	}
	for i := range rows {
		rows[i] = fitLine(rows[i], width)
	}
	return rows
}

func (m *Model) statusLineFor(w *window) string {
	now := m.now
	if now.IsZero() {
		now = time.Now()
	}
	name, modes, prefix := "status", "", ""
	var members int
	if w != nil {
		name = w.target.label()
		modes = statusChannelModes(w.channel)
		if w.channel != nil {
			members = len(w.channel.Members)
			for _, member := range w.channel.Members {
				if member != nil && member.OperatorName == m.self {
					prefix = rolePrefix(member.Role)
					break
				}
			}
		}
	}
	nick := m.self
	if nick == "" {
		nick = "connecting"
	}
	modeLabel := ""
	if modes != "" {
		modeLabel = "(" + modes + ")"
	}
	status := fmt.Sprintf(" [%s] [%s%s] [%s%s]", now.Format("15:04"), prefix, shortText(nick, 18), shortText(name, 24), modeLabel)
	if w != nil && w.target.feed != "" {
		status += " [read-only]"
	}
	if members != 0 {
		status += fmt.Sprintf(" [%d users]", members)
	}
	if m.server != "" {
		status += " [" + shortText(m.server, 28) + "]"
	}
	return status
}

func (m *Model) activityLine() string {
	if hint := m.mentionHint(); hint != "" {
		return fmt.Sprintf(" [Win:%d] %s", m.currentWindow().number, hint)
	}
	return m.windowActivityLine()
}

func (m *Model) windowActivityLine() string {
	state := "ONLINE"
	if !m.online {
		state = "OFFLINE"
	} else if m.syncing {
		state = "SYNC"
	}
	activity := make([]string, 0)
	for i, w := range m.windows {
		if i == m.active || w.unread == 0 {
			continue
		}
		entry := fmt.Sprintf("%d", w.number)
		if w.highlighted {
			entry += "!"
		}
		activity = append(activity, entry)
	}
	line := fmt.Sprintf(" [sliver] [Win:%d] [%s]", m.currentWindow().number, state)
	if len(activity) != 0 {
		line += " [Act:" + strings.Join(activity, ",") + "]"
	}
	if unread := m.currentWindow().unread; unread != 0 {
		line += fmt.Sprintf(" [Unread:%d]", unread)
	}
	if !m.viewport.AtBottom() {
		line += fmt.Sprintf(" [Scroll:%d%%]", int(m.viewport.ScrollPercent()*100))
	}
	if w := m.currentWindow(); w != nil && w.loading {
		line += " [History...]"
	}
	if m.lastError != "" {
		line += " [" + shortText(m.lastError, max(10, m.width/2)) + "]"
	} else if m.active == 0 {
		line += " /help  /join #channel"
	}
	return line
}

func renderTranscript(w *window, width int) string {
	return renderTranscriptWithMentions(w, width, mentionPalette{})
}

func (m *Model) renderTranscript(w *window, width int) string {
	return renderTranscriptWithMentions(w, width, m.mentionPalette(w))
}

func renderTranscriptWithMentions(w *window, width int, palette mentionPalette) string {
	if w == nil {
		return ""
	}
	rows := make([]string, 0, len(w.lines))
	dividerShown := false
	for _, entry := range w.lines {
		if !dividerShown && unreadDividerBefore(w, entry.event) {
			rows = append(rows, ircNotice.Render(fitLine("--- unread messages ---", width)))
			dividerShown = true
		}
		stamp := entry.at
		if entry.event != nil {
			stamp = time.UnixMilli(entry.event.CreatedAt)
		}
		timeLabel := "--:--"
		if !stamp.IsZero() {
			timeLabel = stamp.Local().Format("15:04")
		}
		prefix := ircTime.Render("[" + timeLabel + "] ")
		body := ""
		if entry.event == nil {
			text := safeText(entry.text, true)
			if offset := entry.searchBodyOffset; offset > 0 && offset <= len(entry.text) {
				text = safeText(entry.text[:offset], true) + renderMentionBody(entry.text[offset:], palette)
			}
			body = ircSystem.Render("*** ") + text
		} else {
			body = renderEventWithMentions(entry.event, palette)
			if entry.source != "" {
				body = ircSystem.Render("["+safeText(entry.source, false)+"] ") + body
			}
		}
		rows = append(rows, ansi.Wrap(prefix+body, max(1, width), ""))
	}
	return strings.Join(rows, "\n")
}

func renderEvent(event *clientpb.ChatEvent) string {
	return renderEventWithMentions(event, mentionPalette{})
}

func renderEventWithMentions(event *clientpb.ChatEvent, palette mentionPalette) string {
	nick := safeText(event.ActorName, false)
	target := safeText(event.TargetName, false)
	body := safeText(event.Body, true)
	if event.Type == clientpb.ChatEventType_CHAT_EVENT_TYPE_MESSAGE {
		return renderMessage(event, nick, renderMentionBody(event.Body, palette))
	}
	note := ""
	switch event.Type {
	case clientpb.ChatEventType_CHAT_EVENT_TYPE_CHANNEL_CREATED:
		note = nick + " created this channel"
	case clientpb.ChatEventType_CHAT_EVENT_TYPE_JOIN:
		note = nick + " has joined the channel"
	case clientpb.ChatEventType_CHAT_EVENT_TYPE_PART:
		note = nick + " has left the channel"
	case clientpb.ChatEventType_CHAT_EVENT_TYPE_TOPIC:
		note = nick + " changed the topic to: " + body
		body = ""
	case clientpb.ChatEventType_CHAT_EVENT_TYPE_MODE:
		note = "Channel modes changed by " + nick
	case clientpb.ChatEventType_CHAT_EVENT_TYPE_ROLE:
		note = nick + " set " + target + " to " + roleName(event.Role)
	case clientpb.ChatEventType_CHAT_EVENT_TYPE_INVITE:
		note = nick + " invited " + target
	case clientpb.ChatEventType_CHAT_EVENT_TYPE_KICK:
		note = target + " was kicked by " + nick
	case clientpb.ChatEventType_CHAT_EVENT_TYPE_BAN:
		note = target + " was banned by " + nick
	case clientpb.ChatEventType_CHAT_EVENT_TYPE_UNBAN:
		note = nick + " removed the ban on " + target
	case clientpb.ChatEventType_CHAT_EVENT_TYPE_AWAY:
		return ircSystem.Render("*** ") + renderAway(nick, body)
	default:
		note = "Channel state changed"
	}
	if body != "" {
		note += " (" + body + ")"
	}
	return ircSystem.Render("*** ") + note
}

func renderAway(nick, body string) string {
	if body == "" {
		return nick + " is back"
	}
	return nick + " is away: " + body
}

func renderMessage(event *clientpb.ChatEvent, nick, body string) string {
	switch event.MessageKind {
	case clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_ACTION:
		return ircAction.Render("* "+nick+" ") + body
	case clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_NOTICE:
		return ircNotice.Render("-"+nick+"- ") + body
	default:
		if event.ChannelID == "" {
			return ircSystem.Render("*"+nick+"* ") + body
		}
		return ircNick.Render("<"+nick+"> ") + body
	}
}

func roleName(role clientpb.ChatRole) string {
	switch role {
	case clientpb.ChatRole_CHAT_ROLE_OWNER:
		return "owner (~)"
	case clientpb.ChatRole_CHAT_ROLE_OPERATOR:
		return "operator (@)"
	case clientpb.ChatRole_CHAT_ROLE_VOICE:
		return "voice (+)"
	default:
		return "member"
	}
}
