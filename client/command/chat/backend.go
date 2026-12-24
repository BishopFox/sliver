package chat

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	chatCallTimeout     = 5 * time.Second
	chatSnapshotTimeout = 30 * time.Second
	chatPageLimit       = 200
	chatMaxPages        = 64
)

type backend struct {
	rpc     rpcpb.SliverRPCClient
	timeout time.Duration
}

// backendCall gives every request its own deadline. Mutations are deliberately
// invoked once: retrying a send after an ambiguous failure can duplicate it.
func backendCall[T any](ctx context.Context, b *backend, call func(context.Context) (T, error)) (T, error) {
	timeout := b.timeout
	if timeout <= 0 {
		timeout = chatCallTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return call(ctx)
}

func (b *backend) available() error {
	if b == nil || b.rpc == nil {
		return errors.New("chat RPC connection is unavailable")
	}
	return nil
}

func (b *backend) Snapshot(ctx context.Context) (*snapshot, error) {
	if err := b.available(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, chatSnapshotTimeout)
	defer cancel()
	self, err := backendCall(ctx, b, func(ctx context.Context) (*clientpb.ChatPresence, error) {
		return b.rpc.ChatGetPresence(ctx, &clientpb.ChatPresenceReq{})
	})
	if err != nil {
		return nil, fmt.Errorf("get chat identity: %w", err)
	}
	if self == nil || self.OperatorName == "" {
		return nil, errors.New("server returned no chat identity")
	}
	result := &snapshot{Self: self}
	channels, err := b.listChannels(ctx)
	if err != nil {
		return nil, err
	}
	for _, channel := range channels {
		detail, err := backendCall(ctx, b, func(ctx context.Context) (*clientpb.ChatChannel, error) {
			return b.rpc.ChatGetChannel(ctx, &clientpb.ChatChannelReq{ChannelID: channel.ID})
		})
		// Membership can change between discovery and detail lookup. A room
		// which became inaccessible must disappear from the next snapshot.
		if status.Code(err) == codes.NotFound || status.Code(err) == codes.PermissionDenied {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("get channel %s: %w", channel.Name, err)
		}
		if detail == nil || detail.ID != channel.ID || detail.Name == "" {
			return nil, errors.New("server returned invalid channel details")
		}
		result.Channels = append(result.Channels, detail)
	}
	cursor := ""
	for page := 0; ; page++ {
		if page >= chatMaxPages {
			return nil, errors.New("too many direct-message pages; narrow the server's chat inventory")
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		response, err := backendCall(ctx, b, func(ctx context.Context) (*clientpb.ChatDMs, error) {
			return b.rpc.ChatListDMs(ctx, &clientpb.ChatListDMsReq{AfterName: cursor, Limit: chatPageLimit})
		})
		if err != nil {
			return nil, fmt.Errorf("list direct messages: %w", err)
		}
		if response == nil {
			return nil, errors.New("server returned no direct-message page")
		}
		for _, conversation := range response.Conversations {
			if conversation == nil || conversation.OperatorName == "" {
				return nil, errors.New("server returned an invalid direct-message conversation")
			}
			result.DMs = append(result.DMs, conversation)
		}
		if response.NextName == "" {
			break
		}
		if response.NextName <= cursor || len(response.Conversations) == 0 {
			return nil, errors.New("server returned a nonadvancing direct-message cursor")
		}
		cursor = response.NextName
	}
	operators, err := backendCall(ctx, b, func(ctx context.Context) (*clientpb.Operators, error) {
		return b.rpc.GetOperators(ctx, &commonpb.Empty{})
	})
	if err != nil {
		return nil, fmt.Errorf("list operators: %w", err)
	}
	if operators == nil {
		return nil, errors.New("server returned no operator list")
	}
	result.Operators = operators.Operators
	return result, nil
}

func (b *backend) listChannels(ctx context.Context) ([]*clientpb.ChatChannel, error) {
	var channels []*clientpb.ChatChannel
	cursor := ""
	seen := map[string]bool{}
	for page := 0; ; page++ {
		if page >= chatMaxPages {
			return nil, errors.New("too many channel pages; chat inventory exceeds the client limit")
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		response, err := backendCall(ctx, b, func(ctx context.Context) (*clientpb.ChatChannels, error) {
			return b.rpc.ChatListChannels(ctx, &clientpb.ChatListChannelsReq{AfterName: cursor, Limit: chatPageLimit})
		})
		if err != nil {
			return nil, fmt.Errorf("list channels: %w", err)
		}
		if response == nil {
			return nil, errors.New("server returned no channel page")
		}
		for _, channel := range response.Channels {
			if channel == nil || channel.ID == "" || channel.Name == "" || seen[channel.ID] {
				return nil, errors.New("server returned an invalid or repeated channel")
			}
			seen[channel.ID] = true
			channels = append(channels, channel)
		}
		if response.NextName == "" {
			break
		}
		if response.NextName <= cursor || len(response.Channels) == 0 {
			return nil, errors.New("server returned a nonadvancing channel cursor")
		}
		cursor = response.NextName
	}
	return channels, nil
}

func (b *backend) History(ctx context.Context, destination target, after, before uint64) (*clientpb.ChatHistory, error) {
	if err := b.available(); err != nil {
		return nil, err
	}
	if destination.Name == "" {
		return nil, errors.New("select a channel or direct-message window first")
	}
	request := &clientpb.ChatHistoryReq{ChannelID: destination.ChannelID, AfterID: after, BeforeID: before, Limit: chatPageLimit}
	if destination.ChannelID == "" {
		request.OperatorName = destination.Name
	}
	response, err := backendCall(ctx, b, func(ctx context.Context) (*clientpb.ChatHistory, error) {
		return b.rpc.ChatGetHistory(ctx, request)
	})
	if err == nil && response == nil {
		return nil, errors.New("server returned no chat history")
	}
	return response, err
}

func splitChatWord(value string) (string, string) {
	value = strings.TrimLeft(value, " \t")
	if index := strings.IndexAny(value, " \t"); index >= 0 {
		return value[:index], strings.TrimLeft(value[index:], " \t")
	}
	return value, ""
}

func stripChatColon(value string) string { return strings.TrimPrefix(value, ":") }

func chatInputText(value string, limit int) error {
	if len(value) > limit || !utf8.ValidString(value) {
		return fmt.Errorf("text must be valid UTF-8 and at most %d bytes", limit)
	}
	for _, character := range value {
		if unicode.IsControl(character) && character != '\n' && character != '\t' {
			return errors.New("text contains unsupported control characters")
		}
	}
	return nil
}

func channelTarget(name string, channels []*clientpb.ChatChannel) (target, error) {
	name = strings.ToLower(name)
	for _, channel := range channels {
		if channel != nil && channel.Name == name {
			return target{ChannelID: channel.ID, Name: channel.Name}, nil
		}
	}
	return target{}, fmt.Errorf("unknown channel %s; use /list or wait for an invitation", name)
}

func destinationTarget(name string, channels []*clientpb.ChatChannel) (target, error) {
	if name == "" {
		return target{}, errors.New("a channel or operator name is required")
	}
	if strings.HasPrefix(name, "#") {
		return channelTarget(name, channels)
	}
	return target{Name: name}, nil
}

func optionalChannel(rest string, current target, channels []*clientpb.ChatChannel) (target, string, error) {
	word, tail := splitChatWord(rest)
	if strings.HasPrefix(word, "#") {
		selected, err := channelTarget(word, channels)
		return selected, tail, err
	}
	if current.ChannelID == "" {
		return target{}, rest, errors.New("select a channel or specify #channel")
	}
	return current, rest, nil
}

func (b *backend) Execute(ctx context.Context, line string, current target, channels []*clientpb.ChatChannel) (*actionResult, error) {
	if err := b.available(); err != nil {
		return nil, err
	}
	if err := chatInputText(line, 8192); err != nil {
		return nil, err
	}
	if !strings.HasPrefix(line, "/") {
		return b.send(ctx, current, line, clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE, false)
	}
	if strings.HasPrefix(line, "//") {
		return b.send(ctx, current, line[1:], clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE, false)
	}
	verb, rest := splitChatWord(line[1:])
	verb = strings.ToLower(verb)
	switch verb {
	case "join", "j", "create":
		name, options := splitChatWord(rest)
		if name == "" || !strings.HasPrefix(name, "#") {
			return nil, errors.New("usage: /join #channel or /create #channel [private]")
		}
		if (verb != "create" && options != "") || (verb == "create" && options != "" && options != "private") {
			return nil, errors.New("usage: /join #channel or /create #channel [private]")
		}
		selected, resolveErr := channelTarget(name, channels)
		var channel *clientpb.ChatChannel
		var err error
		if verb == "create" || resolveErr != nil {
			private := options == "private"
			channel, err = backendCall(ctx, b, func(ctx context.Context) (*clientpb.ChatChannel, error) {
				return b.rpc.ChatCreateChannel(ctx, &clientpb.ChatCreateChannelReq{Name: strings.ToLower(name), Private: private, InviteOnly: private, TopicRestricted: true})
			})
			if status.Code(err) == codes.AlreadyExists {
				return nil, fmt.Errorf("channel already exists; /list to refresh, or ask for an invitation if it is private: %w", err)
			}
		} else {
			channel, err = backendCall(ctx, b, func(ctx context.Context) (*clientpb.ChatChannel, error) {
				return b.rpc.ChatJoinChannel(ctx, &clientpb.ChatJoinChannelReq{ChannelID: selected.ChannelID})
			})
		}
		if err != nil {
			return nil, err
		}
		if channel == nil || channel.ID == "" {
			return nil, errors.New("server returned no joined channel")
		}
		opened := target{ChannelID: channel.ID, Name: channel.Name}
		return &actionResult{Channel: channel, Open: &opened, Refresh: true}, nil
	case "part", "leave":
		selected, reason, err := optionalChannel(rest, current, channels)
		if err != nil {
			return nil, err
		}
		_, err = backendCall(ctx, b, func(ctx context.Context) (*commonpb.Empty, error) {
			return b.rpc.ChatPartChannel(ctx, &clientpb.ChatPartChannelReq{ChannelID: selected.ChannelID, Reason: stripChatColon(reason)})
		})
		if err != nil {
			return nil, err
		}
		return &actionResult{CloseKey: selected.key(), Lines: []string{"You have left " + selected.Name}, Refresh: true}, nil
	case "msg", "m", "notice":
		name, body := splitChatWord(rest)
		selected, err := destinationTarget(name, channels)
		if err != nil {
			return nil, err
		}
		kind := clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_MESSAGE
		if verb == "notice" {
			kind = clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_NOTICE
		}
		return b.send(ctx, selected, stripChatColon(body), kind, true)
	case "me", "action":
		return b.send(ctx, current, stripChatColon(rest), clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_ACTION, false)
	case "topic", "t":
		selected, text, err := optionalChannel(rest, current, channels)
		if err != nil {
			return nil, err
		}
		if text == "" {
			return b.channelInfo(ctx, selected, "topic")
		}
		text = stripChatColon(text)
		channel, err := backendCall(ctx, b, func(ctx context.Context) (*clientpb.ChatChannel, error) {
			return b.rpc.ChatUpdateChannel(ctx, &clientpb.ChatUpdateChannelReq{ChannelID: selected.ChannelID, Topic: &text})
		})
		if err != nil {
			return nil, err
		}
		return &actionResult{Channel: channel, Refresh: true}, nil
	case "list":
		if rest != "" {
			return nil, errors.New("usage: /list")
		}
		visible, err := b.listChannels(ctx)
		if err != nil {
			return nil, err
		}
		lines := []string{"Channel list:"}
		for _, channel := range visible {
			lines = append(lines, fmt.Sprintf("%-20s %-10s %s", channel.Name, channelModes(channel), channel.Topic))
		}
		lines = append(lines, fmt.Sprintf("End of channel list (%d channels)", len(visible)))
		return &actionResult{Lines: lines, Refresh: true}, nil
	case "names", "n":
		selected, tail, err := optionalChannel(rest, current, channels)
		if err != nil {
			return nil, err
		}
		if tail != "" {
			return nil, errors.New("usage: /names [#channel]")
		}
		return b.channelInfo(ctx, selected, "names")
	case "who":
		if rest != "" {
			return nil, errors.New("usage: /who; use /whois operator for details")
		}
		operators, err := backendCall(ctx, b, func(ctx context.Context) (*clientpb.Operators, error) {
			return b.rpc.GetOperators(ctx, &commonpb.Empty{})
		})
		if err != nil {
			return nil, err
		}
		if operators == nil {
			return nil, errors.New("server returned no operators")
		}
		lines := []string{"Operators on this server:"}
		for _, operator := range operators.Operators {
			if operator == nil {
				continue
			}
			state := "offline"
			if operator.Online {
				state = "online"
			}
			lines = append(lines, fmt.Sprintf("%-20s %s", operator.Name, state))
		}
		return &actionResult{Lines: lines}, nil
	case "whois":
		name, tail := splitChatWord(rest)
		if name == "" || tail != "" {
			return nil, errors.New("usage: /whois operator")
		}
		presence, err := backendCall(ctx, b, func(ctx context.Context) (*clientpb.ChatPresence, error) {
			return b.rpc.ChatGetPresence(ctx, &clientpb.ChatPresenceReq{OperatorName: name})
		})
		if err != nil {
			return nil, err
		}
		if presence == nil {
			return nil, errors.New("server returned no operator presence")
		}
		state := "offline"
		if presence.Online {
			state = "online"
		}
		lines := []string{fmt.Sprintf("%s is %s (certificate-authenticated operator)", presence.OperatorName, state)}
		if presence.AwayMessage != "" {
			lines = append(lines, presence.OperatorName+" is away: "+presence.AwayMessage)
		}
		return &actionResult{Lines: lines}, nil
	case "away":
		presence, err := backendCall(ctx, b, func(ctx context.Context) (*clientpb.ChatPresence, error) {
			return b.rpc.ChatSetAway(ctx, &clientpb.ChatSetAwayReq{Message: stripChatColon(rest)})
		})
		if err != nil {
			return nil, err
		}
		if presence == nil {
			return nil, errors.New("server returned no away state")
		}
		text := "You are no longer marked as away"
		if presence.AwayMessage != "" {
			text = "You are marked as away: " + presence.AwayMessage
		}
		return &actionResult{Presence: presence, Lines: []string{text}}, nil
	case "invite":
		name, tail := splitChatWord(rest)
		if name == "" {
			return nil, errors.New("usage: /invite operator [#channel]")
		}
		selected, extra, err := optionalChannel(tail, current, channels)
		if err != nil {
			return nil, err
		}
		if extra != "" {
			return nil, errors.New("usage: /invite operator [#channel]")
		}
		return b.memberAction(ctx, "invite", selected, name, "", clientpb.ChatRole_CHAT_ROLE_MEMBER)
	case "kick", "ban", "unban":
		selected, arguments, err := optionalChannel(rest, current, channels)
		if err != nil {
			return nil, err
		}
		name, reason := splitChatWord(arguments)
		if name == "" || (verb == "unban" && reason != "") {
			return nil, fmt.Errorf("usage: /%s [#channel] operator%s", verb, map[bool]string{true: "", false: " [reason]"}[verb == "unban"])
		}
		return b.memberAction(ctx, verb, selected, name, stripChatColon(reason), clientpb.ChatRole_CHAT_ROLE_MEMBER)
	case "bans":
		selected, tail, err := optionalChannel(rest, current, channels)
		if err != nil {
			return nil, err
		}
		if tail != "" {
			return nil, errors.New("usage: /bans [#channel]")
		}
		return b.bans(ctx, selected)
	case "op", "deop", "voice", "devoice", "owner":
		name, tail := splitChatWord(rest)
		if name == "" {
			return nil, fmt.Errorf("usage: /%s operator [#channel]", verb)
		}
		selected, extra, err := optionalChannel(tail, current, channels)
		if err != nil {
			return nil, err
		}
		if extra != "" {
			return nil, fmt.Errorf("usage: /%s operator [#channel]", verb)
		}
		return b.roleAction(ctx, verb, selected, name)
	case "mode":
		selected, arguments, err := optionalChannel(rest, current, channels)
		if err != nil {
			return nil, err
		}
		if arguments == "" {
			return b.channelInfo(ctx, selected, "mode")
		}
		return b.mode(ctx, selected, arguments)
	default:
		return nil, fmt.Errorf("unknown chat command /%s; type /help", verb)
	}
}

func (b *backend) send(ctx context.Context, selected target, body string, kind clientpb.ChatMessageKind, open bool) (*actionResult, error) {
	if selected.Name == "" {
		return nil, errors.New("select a channel with /join or a direct message with /query")
	}
	if strings.TrimSpace(body) == "" {
		return nil, errors.New("a message is required")
	}
	if err := chatInputText(body, 4096); err != nil {
		return nil, err
	}
	request := &clientpb.ChatSendMessageReq{ChannelID: selected.ChannelID, Body: body, Kind: kind}
	if selected.ChannelID == "" {
		request.OperatorName = selected.Name
	}
	event, err := backendCall(ctx, b, func(ctx context.Context) (*clientpb.ChatEvent, error) { return b.rpc.ChatSendMessage(ctx, request) })
	if err != nil {
		return nil, err
	}
	if event == nil || event.ID == 0 {
		return nil, errors.New("server returned no saved message; delivery is uncertain")
	}
	result := &actionResult{Event: event}
	if open {
		result.Open = &selected
	}
	return result, nil
}

func (b *backend) channelInfo(ctx context.Context, selected target, kind string) (*actionResult, error) {
	channel, err := backendCall(ctx, b, func(ctx context.Context) (*clientpb.ChatChannel, error) {
		return b.rpc.ChatGetChannel(ctx, &clientpb.ChatChannelReq{ChannelID: selected.ChannelID})
	})
	if err != nil {
		return nil, err
	}
	if channel == nil {
		return nil, errors.New("server returned no channel")
	}
	result := &actionResult{Channel: channel}
	switch kind {
	case "topic":
		result.Lines = []string{"Topic for " + channel.Name + ": " + channel.Topic}
	case "mode":
		result.Lines = []string{"Mode for " + channel.Name + ": " + channelModes(channel)}
	case "names":
		if len(channel.Members) == 0 {
			return nil, errors.New("join the channel to view its member list")
		}
		names := make([]string, 0, len(channel.Members))
		for _, member := range channel.Members {
			if member != nil {
				names = append(names, memberMark(member.Role)+member.OperatorName)
			}
		}
		sort.Strings(names)
		result.Lines = []string{"Users on " + channel.Name + ": " + strings.Join(names, " "), fmt.Sprintf("%d users; ~owner @operator +voice", len(names))}
	}
	return result, nil
}

func memberMark(role clientpb.ChatRole) string {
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

func channelModes(channel *clientpb.ChatChannel) string {
	if channel == nil {
		return "+"
	}
	modes := "+"
	if channel.Private {
		modes += "p"
	}
	if channel.InviteOnly {
		modes += "i"
	}
	if channel.Moderated {
		modes += "m"
	}
	if channel.TopicRestricted {
		modes += "t"
	}
	if channel.MemberLimit != 0 {
		modes += "l " + strconv.FormatUint(uint64(channel.MemberLimit), 10)
	}
	return modes
}

func (b *backend) memberAction(ctx context.Context, verb string, selected target, name, reason string, role clientpb.ChatRole) (*actionResult, error) {
	request := &clientpb.ChatMemberActionReq{ChannelID: selected.ChannelID, OperatorName: name, Reason: reason, Role: role}
	_, err := backendCall(ctx, b, func(ctx context.Context) (*commonpb.Empty, error) {
		switch verb {
		case "invite":
			return b.rpc.ChatInvite(ctx, request)
		case "kick":
			return b.rpc.ChatKick(ctx, request)
		case "ban":
			return b.rpc.ChatBan(ctx, request)
		case "unban":
			return b.rpc.ChatUnban(ctx, request)
		case "role":
			return b.rpc.ChatSetMemberRole(ctx, request)
		default:
			return nil, errors.New("unsupported member action")
		}
	})
	if err != nil {
		return nil, err
	}
	return &actionResult{Refresh: true, Lines: []string{fmt.Sprintf("%s: %s on %s", verb, name, selected.Name)}}, nil
}

// roleAction translates IRC privilege toggles to the backend's exclusive roles.
// Read current membership rather than the discovery snapshot: +v must not
// demote an operator, and -v/-o must not remove an unrelated privilege.
func (b *backend) roleAction(ctx context.Context, verb string, selected target, name string) (*actionResult, error) {
	channel, err := backendCall(ctx, b, func(ctx context.Context) (*clientpb.ChatChannel, error) {
		return b.rpc.ChatGetChannel(ctx, &clientpb.ChatChannelReq{ChannelID: selected.ChannelID})
	})
	if err != nil {
		return nil, err
	}
	if channel == nil || channel.ID != selected.ChannelID {
		return nil, errors.New("server returned invalid channel membership")
	}
	var member *clientpb.ChatMember
	for _, candidate := range channel.Members {
		if candidate != nil && candidate.OperatorName == name {
			member = candidate
			break
		}
	}
	if member == nil {
		return nil, fmt.Errorf("%s is not a visible member of %s; operator names are case-sensitive", name, selected.Name)
	}
	if member.Role < clientpb.ChatRole_CHAT_ROLE_MEMBER || member.Role > clientpb.ChatRole_CHAT_ROLE_OWNER {
		return nil, errors.New("server returned an unknown channel role")
	}
	role := clientpb.ChatRole_CHAT_ROLE_MEMBER
	unchanged := ""
	switch verb {
	case "op":
		role = clientpb.ChatRole_CHAT_ROLE_OPERATOR
		if member.Role >= role {
			unchanged = "already has operator or owner privileges"
		}
	case "deop":
		if member.Role != clientpb.ChatRole_CHAT_ROLE_OPERATOR {
			unchanged = "does not have the operator role; other privileges are preserved"
		}
	case "voice":
		role = clientpb.ChatRole_CHAT_ROLE_VOICE
		if member.Role >= role {
			unchanged = "already has voice or higher privileges"
		}
	case "devoice":
		if member.Role != clientpb.ChatRole_CHAT_ROLE_VOICE {
			unchanged = "does not have the voice role; other privileges are preserved"
		}
	case "owner":
		role = clientpb.ChatRole_CHAT_ROLE_OWNER
		if member.Role == role {
			unchanged = "is already the channel owner"
		}
	default:
		return nil, errors.New("unsupported role action")
	}
	if unchanged != "" {
		return &actionResult{Channel: channel, Lines: []string{fmt.Sprintf("%s %s on %s (unchanged)", name, unchanged, selected.Name)}}, nil
	}
	result, err := b.memberAction(ctx, "role", selected, name, "", role)
	if err == nil {
		result.Lines = []string{fmt.Sprintf("%s: %s on %s", verb, name, selected.Name)}
	}
	return result, err
}

func (b *backend) bans(ctx context.Context, selected target) (*actionResult, error) {
	bans, err := backendCall(ctx, b, func(ctx context.Context) (*clientpb.ChatBans, error) {
		return b.rpc.ChatListBans(ctx, &clientpb.ChatChannelReq{ChannelID: selected.ChannelID})
	})
	if err != nil {
		return nil, err
	}
	if bans == nil {
		return nil, errors.New("server returned no ban list")
	}
	lines := []string{"Bans on " + selected.Name + ":"}
	for _, ban := range bans.Bans {
		if ban != nil {
			lines = append(lines, fmt.Sprintf("%s by %s: %s", ban.OperatorName, ban.ActorName, ban.Reason))
		}
	}
	lines = append(lines, fmt.Sprintf("End of ban list (%d entries)", len(bans.Bans)))
	return &actionResult{Lines: lines}, nil
}

func (b *backend) mode(ctx context.Context, selected target, arguments string) (*actionResult, error) {
	letters, tail := splitChatWord(arguments)
	if letters == "+b" && tail == "" {
		return b.bans(ctx, selected)
	}
	values := strings.Fields(tail)
	request := &clientpb.ChatUpdateChannelReq{ChannelID: selected.ChannelID}
	set, signed, changes := false, false, 0
	var memberVerb, memberName string
	var roleVerb string
	for _, mode := range letters {
		if mode == '+' || mode == '-' {
			set, signed = mode == '+', true
			continue
		}
		if !signed {
			return nil, errors.New("mode changes require + or -")
		}
		changes++
		flag := set
		switch mode {
		case 'i':
			request.InviteOnly = &flag
		case 'p', 's':
			request.Private = &flag
		case 'm':
			request.Moderated = &flag
		case 't':
			request.TopicRestricted = &flag
		case 'l':
			limit := uint32(0)
			if set {
				if len(values) == 0 {
					return nil, errors.New("+l requires a member limit (1-1000)")
				}
				parsed, err := strconv.ParseUint(values[0], 10, 32)
				if err != nil || parsed == 0 || parsed > 1000 {
					return nil, errors.New("member limit must be 1-1000; use -l for the default")
				}
				values, limit = values[1:], uint32(parsed)
			}
			request.MemberLimit = &limit
		case 'o', 'v', 'b', 'q':
			if memberVerb != "" {
				return nil, errors.New("apply one member mode at a time")
			}
			if len(values) == 0 {
				return nil, fmt.Errorf("%c requires an operator name", mode)
			}
			memberName, values = values[0], values[1:]
			memberVerb = "role"
			switch mode {
			case 'o':
				roleVerb = "deop"
				if set {
					roleVerb = "op"
				}
			case 'v':
				roleVerb = "devoice"
				if set {
					roleVerb = "voice"
				}
			case 'q':
				if !set {
					return nil, errors.New("transfer ownership with +q operator instead of removing it")
				}
				roleVerb = "owner"
			case 'b':
				memberVerb = "unban"
				if set {
					memberVerb = "ban"
				}
			}
		default:
			return nil, fmt.Errorf("unsupported mode %c; use i p s m t l o v b q", mode)
		}
	}
	if changes == 0 || len(values) != 0 {
		return nil, errors.New("invalid mode arguments")
	}
	if memberVerb != "" {
		if changes != 1 {
			return nil, errors.New("apply member modes separately from other changes")
		}
		if memberVerb == "role" {
			return b.roleAction(ctx, roleVerb, selected, memberName)
		}
		return b.memberAction(ctx, memberVerb, selected, memberName, "", clientpb.ChatRole_CHAT_ROLE_MEMBER)
	}
	channel, err := backendCall(ctx, b, func(ctx context.Context) (*clientpb.ChatChannel, error) { return b.rpc.ChatUpdateChannel(ctx, request) })
	if err != nil {
		return nil, err
	}
	if channel == nil {
		return nil, errors.New("server returned no updated channel")
	}
	return &actionResult{Channel: channel, Refresh: true, Lines: []string{"Mode for " + channel.Name + ": " + channelModes(channel)}}, nil
}
