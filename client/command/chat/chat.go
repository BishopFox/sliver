package chat

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/bishopfox/sliver/client/console"
	"github.com/bishopfox/sliver/client/termio"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	"github.com/charmbracelet/colorprofile"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

type chatTerminal struct {
	input, output *os.File
	width, height int
	close         func()
}

var (
	chatInteractiveInput      = termio.InteractiveInput
	chatInteractiveOutput     = termio.InteractiveOutput
	chatIsTerminal            = func(file *os.File) bool { return file != nil && term.IsTerminal(int(file.Fd())) }
	openChatTTY               = tea.OpenTTY
	prepareChatTerminal       = configureChatTerminal
	suppressChatNotifications = (*console.SliverClient).SuppressEventNotifications
	newChatProgramModel       = func(ctx context.Context, rpc rpcpb.SliverRPCClient, events <-chan *clientpb.Event, server, initial string, timeout time.Duration) tea.Model {
		return NewModel(ctx, rpc, events, server, initial, timeout)
	}
	runChatProgram = func(model tea.Model, options ...tea.ProgramOption) (tea.Model, error) {
		return tea.NewProgram(model, options...).Run()
	}
)

func runChat(cmd *cobra.Command, con *console.SliverClient, args []string) error {
	if con == nil || con.Rpc == nil {
		return errors.New("connect to a server before using chat")
	}
	if err := validateChatArgs(cmd, args); err != nil {
		return err
	}
	seconds, _ := cmd.Flags().GetInt("timeout")
	initial := ""
	if len(args) != 0 {
		initial = args[0]
	}
	terminal, err := prepareChatTerminal()
	if err != nil {
		return err
	}
	if terminal.close != nil {
		defer terminal.close()
	}
	if con.EventListeners == nil {
		return errors.New("chat requires an initialized operator event connection")
	}

	ctx, cancel := context.WithCancel(cmd.Context())
	defer cancel()
	listenerID, events := con.CreateEventListener()
	defer con.RemoveEventListener(listenerID)
	restoreNotifications := suppressChatNotifications(con)
	defer restoreNotifications()

	server := chatServerName(con)
	model := newChatProgramModel(ctx, con.Rpc, events, server, initial, time.Duration(seconds)*time.Second)
	_, err = runChatProgram(model,
		tea.WithContext(ctx),
		tea.WithInput(terminal.input),
		tea.WithOutput(terminal.output),
		tea.WithWindowSize(terminal.width, terminal.height),
		tea.WithColorProfile(colorprofile.TrueColor),
	)
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, tea.ErrInterrupted) && !errors.Is(err, tea.ErrProgramKilled) {
		return fmt.Errorf("chat interface: %w", err)
	}
	return nil
}

func validateChatArgs(cmd *cobra.Command, args []string) error {
	if err := cobra.MaximumNArgs(1)(cmd, args); err != nil {
		return err
	}
	seconds, err := cmd.Flags().GetInt("timeout")
	if err != nil {
		return err
	}
	if seconds < 1 || seconds > 300 {
		return errors.New("--timeout must be between 1 and 300 seconds")
	}
	if len(args) != 0 && !validInitialChannel(args[0]) {
		return errors.New("chat argument must be a #channel with 1-63 ASCII letters, digits, underscores or hyphens")
	}
	return nil
}

func validInitialChannel(name string) bool {
	if len(name) < 2 || len(name) > 64 || name[0] != '#' {
		return false
	}
	for _, char := range name[1:] {
		if !validChannelCharacter(char) {
			return false
		}
	}
	return true
}

// configureChatTerminal bypasses the console's optional stdout logging pipe.
// Chat messages remain in server history rather than the local console log.
// A redirected stdin must not unexpectedly open and consume the controlling TTY.
func configureChatTerminal() (chatTerminal, error) {
	input, output := chatInteractiveInput(), chatInteractiveOutput()
	if !chatIsTerminal(input) {
		return chatTerminal{}, errors.New("chat requires an interactive terminal; redirected stdin is not supported")
	}
	terminal := chatTerminal{input: input, output: output, width: 100, height: 30}
	if !chatIsTerminal(output) {
		inTTY, outTTY, err := openChatTTY()
		if err != nil {
			return chatTerminal{}, fmt.Errorf("open chat terminal: %w", err)
		}
		closeTTY := func() {
			if inTTY != nil {
				_ = inTTY.Close()
			}
			if outTTY != nil && outTTY != inTTY {
				_ = outTTY.Close()
			}
		}
		if !chatIsTerminal(inTTY) || !chatIsTerminal(outTTY) {
			closeTTY()
			return chatTerminal{}, errors.New("chat requires an interactive terminal for input and output")
		}
		terminal.input, terminal.output, terminal.close = inTTY, outTTY, closeTTY
	}
	if width, height, err := term.GetSize(int(terminal.input.Fd())); err == nil && width > 0 && height > 0 {
		terminal.width, terminal.height = width, height
	}
	return terminal, nil
}

func chatServerName(con *console.SliverClient) string {
	if con.IsServer {
		return "local server"
	}
	if details, _, _ := con.CurrentConnection(); details != nil && details.Config != nil && details.Config.LHost != "" {
		return net.JoinHostPort(details.Config.LHost, strconv.Itoa(details.Config.LPort))
	}
	return "current server"
}

func validChannelCharacter(char rune) bool {
	return (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z') ||
		(char >= '0' && char <= '9') || char == '_' || char == '-'
}
