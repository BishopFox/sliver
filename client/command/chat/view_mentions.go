package chat

import "strings"

// Mention styling uses identities already visible to this operator. Historical
// authors stay recognizable even after they leave the current channel roster.
type mentionPalette struct {
	self  string
	names map[string]bool
}

func (p mentionPalette) resolve(candidate string) string {
	if p.names[candidate] {
		return candidate
	}
	// Sentence-ending periods are punctuation unless an exact identity owns
	// them. Never match the prefix of a longer dotted identity.
	name := strings.TrimRight(candidate, ".")
	if p.names[name] {
		return name
	}
	return ""
}

func (m *Model) mentionPalette(w *window) mentionPalette {
	palette := mentionPalette{self: m.self, names: make(map[string]bool)}
	add := func(name string) {
		if mentionName(name) {
			palette.names[name] = true
		}
	}
	add(m.self)
	for _, operator := range m.operators {
		add(operator.GetName())
	}
	if w == nil {
		return palette
	}
	for _, member := range w.channel.GetMembers() {
		add(member.GetOperatorName())
	}
	if w.target.ChannelID == "" {
		add(w.target.Name)
	}
	for _, entry := range w.lines {
		add(entry.event.GetActorName())
		add(entry.event.GetTargetName())
		add(entry.searchActorName)
		add(entry.searchTargetName)
	}
	return palette
}

func renderMentionBody(body string, palette mentionPalette) string {
	body = safeText(body, true)
	if len(palette.names) == 0 {
		return body
	}
	runes := []rune(body)
	var out strings.Builder
	start := 0
	for _, span := range mentionSpans(runes) {
		name := palette.resolve(string(runes[span.start+1 : span.end]))
		if name == "" {
			continue
		}
		end := span.start + 1 + len([]rune(name))
		out.WriteString(string(runes[start:span.start]))
		style := ircMention
		if name == palette.self {
			style = ircMentionSelf
		}
		out.WriteString(style.Render(string(runes[span.start:end])))
		start = end
	}
	out.WriteString(string(runes[start:]))
	return out.String()
}
