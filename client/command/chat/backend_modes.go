package chat

import (
	"errors"
	"fmt"
	"strconv"

	"github.com/bishopfox/sliver/protobuf/clientpb"
)

// channelModePatch is fully validated before any mode mutation reaches the server.
type channelModePatch struct {
	request                          *clientpb.ChatUpdateChannelReq
	values                           []string
	memberVerb, memberName, roleVerb string
}

func parseChannelModes(channelID, letters string, values []string) (*channelModePatch, error) {
	patch := &channelModePatch{request: &clientpb.ChatUpdateChannelReq{ChannelID: channelID}, values: values}
	set, signed, changes := false, false, 0
	for _, mode := range letters {
		if mode == '+' || mode == '-' {
			set, signed = mode == '+', true
			continue
		}
		if !signed {
			return nil, errors.New("mode changes require + or -")
		}
		changes++
		if err := patch.apply(mode, set); err != nil {
			return nil, err
		}
	}
	if changes == 0 || len(patch.values) != 0 {
		return nil, errors.New("invalid mode arguments")
	}
	if patch.memberVerb != "" && changes != 1 {
		return nil, errors.New("apply member modes separately from other changes")
	}
	return patch, nil
}

func (p *channelModePatch) apply(mode rune, set bool) error {
	switch mode {
	case 'i':
		p.request.InviteOnly = &set
	case 'p', 's':
		p.request.Private = &set
	case 'm':
		p.request.Moderated = &set
	case 't':
		p.request.TopicRestricted = &set
	case 'l':
		return p.setMemberLimit(set)
	case 'o', 'v', 'b', 'q':
		return p.setMemberMode(mode, set)
	default:
		return fmt.Errorf("unsupported mode %c; use i p s m t l o v b q", mode)
	}
	return nil
}

func (p *channelModePatch) setMemberLimit(set bool) error {
	limit := uint32(0)
	if set {
		if len(p.values) == 0 {
			return errors.New("+l requires a member limit (1-1000)")
		}
		parsed, err := strconv.ParseUint(p.values[0], 10, 32)
		if err != nil || parsed == 0 || parsed > 1000 {
			return errors.New("member limit must be 1-1000; use -l for the default")
		}
		p.values, limit = p.values[1:], uint32(parsed)
	}
	p.request.MemberLimit = &limit
	return nil
}

func (p *channelModePatch) setMemberMode(mode rune, set bool) error {
	if p.memberVerb != "" {
		return errors.New("apply one member mode at a time")
	}
	if len(p.values) == 0 {
		return fmt.Errorf("%c requires an operator name", mode)
	}
	p.memberName, p.values = p.values[0], p.values[1:]
	p.memberVerb = "role"
	switch mode {
	case 'o':
		p.roleVerb = "deop"
		if set {
			p.roleVerb = "op"
		}
	case 'v':
		p.roleVerb = "devoice"
		if set {
			p.roleVerb = "voice"
		}
	case 'q':
		if !set {
			return errors.New("transfer ownership with +q operator instead of removing it")
		}
		p.roleVerb = "owner"
	case 'b':
		p.memberVerb = "unban"
		if set {
			p.memberVerb = "ban"
		}
	}
	return nil
}
