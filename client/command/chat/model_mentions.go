package chat

import (
	"sort"
	"strings"
	"unicode"
)

// Mention names remain case sensitive identities. Prefix lookup is forgiving,
// but insertion always uses the server's exact name (including its case).
func (m *Model) mentionCandidates(fragment string) []string {
	if !strings.HasPrefix(fragment, "@") || strings.ContainsAny(fragment[1:], "@\\") {
		return nil
	}
	prefix := strings.ToLower(fragment[1:])
	members := []string{}
	for _, member := range m.currentWindow().channel.GetMembers() {
		if member != nil {
			members = append(members, member.OperatorName)
		}
	}
	operators := []string{}
	for _, operator := range m.operators {
		if operator != nil {
			operators = append(operators, operator.Name)
		}
	}
	sort.Strings(members)
	sort.Strings(operators)
	choices := []string{}
	seen := make(map[string]bool)
	for _, name := range append(members, operators...) {
		if !seen[name] && mentionName(name) && strings.HasPrefix(strings.ToLower(name), prefix) {
			choices = append(choices, "@"+name+" ")
			seen[name] = true
		}
	}
	return choices
}

func mentionName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		if !mentionNameRune(r) {
			return false
		}
	}
	return true
}

func mentionNameRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.'
}

func inputFragment(value string, position int) (prefix, fragment, suffix string) {
	runes := []rune(value)
	position = max(0, min(position, len(runes)))
	start := position
	for start > 0 && !unicode.IsSpace(runes[start-1]) {
		start--
	}
	return string(runes[:start]), string(runes[start:position]), string(runes[position:])
}

func (m *Model) startMentionCompletion(fragment string) {
	m.completionChoices = m.mentionCandidates(fragment)
	// A cursor inside a mention replaces its remaining name, while preserving
	// punctuation and the rest of the input line after that token.
	end := 0
	for _, r := range m.completionSuffix {
		if !mentionNameRune(r) {
			break
		}
		end += len(string(r))
	}
	m.completionSuffix = m.completionSuffix[end:]
	if m.completionSuffix != "" {
		for i := range m.completionChoices {
			m.completionChoices[i] = strings.TrimSuffix(m.completionChoices[i], " ")
		}
	}
}

func (m *Model) mentionHint() string {
	choices := m.completionChoices
	selected := -1
	if len(choices) > 0 && strings.HasPrefix(choices[0], "@") {
		selected = m.completionIndex
	} else {
		_, fragment, _ := inputFragment(m.input.Value(), m.input.Position())
		choices = m.mentionCandidates(fragment)
	}
	if len(choices) == 0 {
		return ""
	}
	start := max(0, selected-2)
	end := min(len(choices), start+5)
	labels := make([]string, 0, end-start)
	for i := start; i < end; i++ {
		label := strings.TrimSpace(choices[i])
		if i == selected {
			label = ">" + label + "<"
		}
		labels = append(labels, safeText(label, false))
	}
	more := ""
	if start != 0 || end < len(choices) {
		more = " ..."
	}
	return "[@] " + strings.Join(labels, " ") + more + " [Tab/Shift+Tab]"
}

// explicitMention recognizes a complete canonical @identity, not an email,
// escaped literal, differently cased name, or a longer identity's prefix.
func explicitMention(text, name string) bool {
	if !mentionName(name) {
		return false
	}
	return explicitMentionWithPalette(text, mentionPalette{self: name, names: map[string]bool{name: true}})
}

func explicitMentionWithPalette(text string, palette mentionPalette) bool {
	runes := []rune(text)
	for _, span := range mentionSpans(runes) {
		candidate := string(runes[span.start+1 : span.end])
		if name := palette.resolve(candidate); name != "" && name == palette.self {
			return true
		}
	}
	return false
}

type mentionSpan struct{ start, end int }

// Use the same token boundaries for inline styling and activity highlights.
func mentionSpans(runes []rune) []mentionSpan {
	var spans []mentionSpan
	for i, r := range runes {
		if r != '@' || !mentionStart(runes, i) {
			continue
		}
		end := i + 1
		for end < len(runes) && mentionNameRune(runes[end]) {
			end++
		}
		if end > i+1 && mentionEnd(runes, end) {
			spans = append(spans, mentionSpan{start: i, end: end})
		}
	}
	return spans
}

func mentionEnd(text []rune, index int) bool {
	return index == len(text) || !strings.ContainsRune("@/\\", text[index])
}

func mentionStart(text []rune, index int) bool {
	if index == 0 {
		return true
	}
	r := text[index-1]
	return unicode.IsSpace(r) || strings.ContainsRune("([{\"'", r)
}
