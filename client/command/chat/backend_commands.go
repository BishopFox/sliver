package chat

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type backendCommand struct {
	verb, arguments string
	current         target
	channels        []*clientpb.ChatChannel
}

var backendCommandHandlers = map[string]func(*backend, context.Context, backendCommand) (*actionResult, error){
	"join":    (*backend).executeJoin,
	"j":       (*backend).executeJoin,
	"create":  (*backend).executeJoin,
	"part":    (*backend).executePart,
	"leave":   (*backend).executePart,
	"msg":     (*backend).executeMsg,
	"m":       (*backend).executeMsg,
	"notice":  (*backend).executeMsg,
	"me":      (*backend).executeMe,
	"action":  (*backend).executeMe,
	"topic":   (*backend).executeTopic,
	"t":       (*backend).executeTopic,
	"list":    (*backend).executeList,
	"names":   (*backend).executeNames,
	"n":       (*backend).executeNames,
	"who":     (*backend).executeWho,
	"whois":   (*backend).executeWhois,
	"away":    (*backend).executeAway,
	"invite":  (*backend).executeInvite,
	"kick":    (*backend).executeKick,
	"ban":     (*backend).executeKick,
	"unban":   (*backend).executeKick,
	"bans":    (*backend).executeBans,
	"op":      (*backend).executeOp,
	"deop":    (*backend).executeOp,
	"voice":   (*backend).executeOp,
	"devoice": (*backend).executeOp,
	"owner":   (*backend).executeOp,
	"mode":    (*backend).executeMode,
	"lastlog": (*backend).executeSearch,
	"search":  (*backend).executeSearch,
}

func (b *backend) executeJoin(ctx context.Context, command backendCommand) (*actionResult, error) {
	verb := command.verb
	rest := command.arguments
	channels := command.channels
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
}

func (b *backend) executePart(ctx context.Context, command backendCommand) (*actionResult, error) {
	rest := command.arguments
	current := command.current
	channels := command.channels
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
}

func (b *backend) executeMsg(ctx context.Context, command backendCommand) (*actionResult, error) {
	verb := command.verb
	rest := command.arguments
	channels := command.channels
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
}

func (b *backend) executeMe(ctx context.Context, command backendCommand) (*actionResult, error) {
	rest := command.arguments
	current := command.current
	return b.send(ctx, current, stripChatColon(rest), clientpb.ChatMessageKind_CHAT_MESSAGE_KIND_ACTION, false)
}

func (b *backend) executeTopic(ctx context.Context, command backendCommand) (*actionResult, error) {
	rest := command.arguments
	current := command.current
	channels := command.channels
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
}

func (b *backend) executeList(ctx context.Context, command backendCommand) (*actionResult, error) {
	rest := command.arguments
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
}

func (b *backend) executeNames(ctx context.Context, command backendCommand) (*actionResult, error) {
	rest := command.arguments
	current := command.current
	channels := command.channels
	selected, tail, err := optionalChannel(rest, current, channels)
	if err != nil {
		return nil, err
	}
	if tail != "" {
		return nil, errors.New("usage: /names [#channel]")
	}
	return b.channelInfo(ctx, selected, "names")
}

func (b *backend) executeWho(ctx context.Context, command backendCommand) (*actionResult, error) {
	rest := command.arguments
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
}

func (b *backend) executeWhois(ctx context.Context, command backendCommand) (*actionResult, error) {
	rest := command.arguments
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
}

func (b *backend) executeAway(ctx context.Context, command backendCommand) (*actionResult, error) {
	rest := command.arguments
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
}

func (b *backend) executeInvite(ctx context.Context, command backendCommand) (*actionResult, error) {
	rest := command.arguments
	current := command.current
	channels := command.channels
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
}

func (b *backend) executeKick(ctx context.Context, command backendCommand) (*actionResult, error) {
	verb := command.verb
	rest := command.arguments
	current := command.current
	channels := command.channels
	selected, arguments, err := optionalChannel(rest, current, channels)
	if err != nil {
		return nil, err
	}
	name, reason := splitChatWord(arguments)
	if name == "" || (verb == "unban" && reason != "") {
		return nil, fmt.Errorf("usage: /%s [#channel] operator%s", verb, map[bool]string{true: "", false: " [reason]"}[verb == "unban"])
	}
	return b.memberAction(ctx, verb, selected, name, stripChatColon(reason), clientpb.ChatRole_CHAT_ROLE_MEMBER)
}

func (b *backend) executeBans(ctx context.Context, command backendCommand) (*actionResult, error) {
	rest := command.arguments
	current := command.current
	channels := command.channels
	selected, tail, err := optionalChannel(rest, current, channels)
	if err != nil {
		return nil, err
	}
	if tail != "" {
		return nil, errors.New("usage: /bans [#channel]")
	}
	return b.bans(ctx, selected)
}

func (b *backend) executeOp(ctx context.Context, command backendCommand) (*actionResult, error) {
	verb := command.verb
	rest := command.arguments
	current := command.current
	channels := command.channels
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
}

func (b *backend) executeMode(ctx context.Context, command backendCommand) (*actionResult, error) {
	rest := command.arguments
	current := command.current
	channels := command.channels
	selected, arguments, err := optionalChannel(rest, current, channels)
	if err != nil {
		return nil, err
	}
	if arguments == "" {
		return b.channelInfo(ctx, selected, "mode")
	}
	return b.mode(ctx, selected, arguments)
}
