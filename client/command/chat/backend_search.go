package chat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"time"
	"unicode"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/kballard/go-shellquote"
	"github.com/spf13/pflag"
	"google.golang.org/protobuf/proto"
)

const (
	chatSearchDefaultLimit = 50
	chatSearchQueryLimit   = 512
	chatSearchMaxTime      = int64(253402300799999) // Last millisecond of year 9999.
)

// Search pages belong to a window's lastlog, never its ordinary event history.
// The model handles /search --more and /lastlog --more by copying Request and
// setting BeforeID to Page.NextBeforeID before calling backend.Search again.
type searchResult struct {
	Request *clientpb.ChatSearchReq
	Page    *clientpb.ChatSearchResults
	Label   string
}

type searchOptions struct {
	all, more               bool
	in, from, after, before string
	limit                   uint32
}

func (b *backend) executeSearch(ctx context.Context, command backendCommand) (*actionResult, error) {
	req, label, err := parseSearchCommand(command)
	if err != nil {
		return nil, err
	}
	page, err := b.Search(ctx, req)
	if err != nil {
		return nil, err
	}
	return &actionResult{Search: &searchResult{Request: req, Page: page, Label: label}}, nil
}

func parseSearchCommand(command backendCommand) (*clientpb.ChatSearchReq, string, error) {
	words, err := shellquote.Split(command.arguments)
	if err != nil {
		return nil, "", fmt.Errorf("invalid search quoting: %w", err)
	}
	options, flags, err := parseSearchOptions(command.verb, words)
	if err != nil {
		return nil, "", err
	}
	selected, label, err := searchScope(command, options, flags)
	if err != nil {
		return nil, "", err
	}
	req := &clientpb.ChatSearchReq{
		ChannelID: selected.ChannelID, ActorName: options.from,
		Query: strings.Join(flags.Args(), " "), Limit: options.limit,
	}
	if selected.ChannelID == "" {
		req.OperatorName = selected.Name
	}
	if err := applySearchDates(req, options, flags); err != nil {
		return nil, "", err
	}
	if err := validateSearchRequest(req); err != nil {
		return nil, "", err
	}
	return req, label, nil
}

func parseSearchOptions(verb string, words []string) (searchOptions, *pflag.FlagSet, error) {
	options := searchOptions{}
	flags := pflag.NewFlagSet(verb, pflag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.BoolVar(&options.all, "all", false, "search all accessible conversations")
	flags.BoolVar(&options.more, "more", false, "continue the window's previous search")
	flags.StringVar(&options.in, "in", "", "channel or exact operator name")
	flags.StringVar(&options.from, "from", "", "exact sender name")
	flags.StringVar(&options.after, "after", "", "inclusive UTC date or RFC3339 time")
	flags.StringVar(&options.before, "before", "", "exclusive UTC date or RFC3339 time")
	flags.Uint32Var(&options.limit, "limit", chatSearchDefaultLimit, "page size, 1 through 200")
	if err := flags.Parse(words); err != nil {
		return options, flags, fmt.Errorf("invalid /%s options: %w", verb, err)
	}
	if flags.Changed("more") {
		return options, flags, fmt.Errorf("use /%s --more by itself after a successful search in this window", verb)
	}
	if options.all && flags.Changed("in") {
		return options, flags, errors.New("--all and --in cannot be combined")
	}
	if options.limit == 0 || options.limit > chatPageLimit {
		return options, flags, errors.New("search limit must be between 1 and 200")
	}
	if flags.Changed("from") && options.from == "" {
		return options, flags, errors.New("--from requires an operator name")
	}
	return options, flags, nil
}

func searchScope(command backendCommand, options searchOptions, flags *pflag.FlagSet) (target, string, error) {
	if options.all {
		return target{}, "all conversations", nil
	}
	selected := command.current
	if flags.Changed("in") {
		var err error
		selected, err = destinationTarget(options.in, command.channels)
		if err != nil {
			return target{}, "", err
		}
	}
	if selected.key() == "status" {
		return target{}, "", errors.New("select a conversation, or use --all or --in #channel/operator")
	}
	return selected, selected.Name, nil
}

func applySearchDates(req *clientpb.ChatSearchReq, options searchOptions, flags *pflag.FlagSet) error {
	var err error
	if flags.Changed("after") {
		req.AfterTime, err = parseSearchDate(options.after)
		if err != nil {
			return fmt.Errorf("--after: %w", err)
		}
	}
	if flags.Changed("before") {
		req.BeforeTime, err = parseSearchDate(options.before)
		if err != nil {
			return fmt.Errorf("--before: %w", err)
		}
	}
	return nil
}

func parseSearchDate(value string) (int64, error) {
	parsed, err := time.Parse(time.DateOnly, value)
	if err != nil {
		parsed, err = time.Parse(time.RFC3339Nano, value)
	}
	if err != nil {
		return 0, errors.New("use YYYY-MM-DD (UTC) or an RFC3339 timestamp")
	}
	stamp := parsed.UnixMilli()
	if stamp <= 0 || stamp > chatSearchMaxTime {
		return 0, errors.New("date must be after the Unix epoch and no later than year 9999")
	}
	return stamp, nil
}

func validateSearchRequest(req *clientpb.ChatSearchReq) error {
	if req == nil {
		return errors.New("search request is required")
	}
	if req.ChannelID != "" && req.OperatorName != "" {
		return errors.New("search requires at most one channel or operator target")
	}
	if err := chatInputText(req.Query, chatSearchQueryLimit); err != nil {
		return fmt.Errorf("invalid search query: %w", err)
	}
	for _, name := range []string{req.ChannelID, req.OperatorName, req.ActorName} {
		if err := searchName(name); err != nil {
			return err
		}
	}
	if req.Limit > chatPageLimit || req.BeforeID > math.MaxInt64 {
		return errors.New("search page limit or cursor is out of range")
	}
	return validateSearchTimes(req)
}

func searchName(value string) error {
	if err := chatInputText(value, 128); err != nil {
		return fmt.Errorf("invalid search name: %w", err)
	}
	if strings.ContainsFunc(value, unicode.IsControl) {
		return errors.New("search names cannot contain control characters")
	}
	return nil
}

func validateSearchTimes(req *clientpb.ChatSearchReq) error {
	if req.AfterTime < 0 || req.AfterTime > chatSearchMaxTime || req.BeforeTime < 0 || req.BeforeTime > chatSearchMaxTime {
		return errors.New("search dates are out of range")
	}
	if req.AfterTime != 0 && req.BeforeTime != 0 && req.AfterTime >= req.BeforeTime {
		return errors.New("--after must be earlier than --before")
	}
	return nil
}

// Search fetches one page without changing conversation cursors or read state.
func (b *backend) Search(ctx context.Context, req *clientpb.ChatSearchReq) (*clientpb.ChatSearchResults, error) {
	if err := b.available(); err != nil {
		return nil, err
	}
	if err := validateSearchRequest(req); err != nil {
		return nil, err
	}
	request := proto.Clone(req).(*clientpb.ChatSearchReq)
	if request.Limit == 0 {
		request.Limit = chatSearchDefaultLimit
	}
	page, err := backendCall(ctx, b, func(ctx context.Context) (*clientpb.ChatSearchResults, error) {
		return b.rpc.ChatSearch(ctx, request)
	})
	if err != nil {
		return nil, fmt.Errorf("search chat history: %w", err)
	}
	if err := validateSearchPage(request, page); err != nil {
		return nil, err
	}
	return proto.Clone(page).(*clientpb.ChatSearchResults), nil
}

func validateSearchPage(req *clientpb.ChatSearchReq, page *clientpb.ChatSearchResults) error {
	if page == nil || len(page.Events) > int(req.Limit) {
		return errors.New("server returned an invalid search page")
	}
	var previous uint64
	for _, event := range page.Events {
		if event == nil || event.ID <= previous || event.ID > math.MaxInt64 {
			return errors.New("server returned invalid search event IDs")
		}
		if req.BeforeID != 0 && event.ID >= req.BeforeID {
			return errors.New("server returned search events outside the requested page")
		}
		if err := validateSearchEvent(req, event); err != nil {
			return err
		}
		previous = event.ID
	}
	if page.HasMore {
		if len(page.Events) == 0 || page.NextBeforeID != page.Events[0].ID {
			return errors.New("server returned a non-advancing search cursor")
		}
	} else if page.NextBeforeID != 0 {
		return errors.New("server returned a cursor after the final search page")
	}
	return nil
}

func validateSearchEvent(req *clientpb.ChatSearchReq, event *clientpb.ChatEvent) error {
	if event.Type != clientpb.ChatEventType_CHAT_EVENT_TYPE_MESSAGE {
		return errors.New("server returned a non-message search result")
	}
	if req.ChannelID != "" && event.ChannelID != req.ChannelID {
		return errors.New("server returned a search result from another channel")
	}
	if req.OperatorName != "" && !searchMatchesPeer(req.OperatorName, event) {
		return errors.New("server returned a search result from another direct conversation")
	}
	if req.ActorName != "" && event.ActorName != req.ActorName {
		return errors.New("server returned a search result from another sender")
	}
	if event.CreatedAt < req.AfterTime || (req.BeforeTime != 0 && event.CreatedAt >= req.BeforeTime) {
		return errors.New("server returned a search result outside the requested dates")
	}
	return nil
}

func searchMatchesPeer(peer string, event *clientpb.ChatEvent) bool {
	return event.ChannelID == "" && (event.ActorName == peer || event.TargetName == peer)
}
