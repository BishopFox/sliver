package cli

import (
	"errors"

	"github.com/bishopfox/sliver/client/command/chat"
	"github.com/bishopfox/sliver/client/console"
	"github.com/bishopfox/sliver/client/termio"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

var (
	chatConsoleRunner   = consoleRunnerCmd
	chatStdinIsTerminal = func() bool {
		input := termio.InteractiveInput()
		return input != nil && term.IsTerminal(int(input.Fd()))
	}
)

func chatCmd(con *console.SliverClient) *cobra.Command {
	cmd := chat.Commands(con)[0]
	cmd.GroupID = ""
	cmd.Short = "Connect to a server and open operator chat"
	cmd.Long = "Connect using --config or the existing operator config selector, then open chat directly.\n\n" +
		"An optional quoted #channel joins that channel or creates a public one.\n" +
		"Use /help inside chat for commands. /quit or Ctrl+C exits to your shell.\n" +
		"Channel memberships and server history persist after exiting."
	cmd.Example = "  sliver-client chat\n  sliver-client chat '#operations' --config ./operator.cfg"
	cmd.RunE = directChatRunner(con, cmd.RunE)
	return cmd
}

func directChatRunner(con *console.SliverClient, run func(*cobra.Command, []string) error) func(*cobra.Command, []string) error {
	connect, closeConnection := chatConsoleRunner(con, false)
	return func(cmd *cobra.Command, args []string) (err error) {
		if !chatStdinIsTerminal() {
			return errors.New("chat requires an interactive terminal; redirected stdin is not supported")
		}
		// Standalone chat has no console transcript to log. Keep the user's
		// saved settings intact and avoid initializing unused log streams.
		settings := con.Settings
		if settings != nil {
			chatSettings := *settings
			chatSettings.ConsoleLogs = false
			con.Settings = &chatSettings
			defer func() { con.Settings = settings }()
		}
		// Cover connection startup and teardown as well as the TUI itself, so
		// asynchronous console notifications never take over its terminal.
		restoreNotifications := con.SuppressEventNotifications()
		defer restoreNotifications()
		// Cobra skips post-run hooks on errors. Always release the event stream
		// and connection, including after a failed connection or TUI startup.
		defer func() { err = errors.Join(err, closeConnection(cmd, args)) }()
		if err = connect(cmd, args); err != nil {
			return err
		}
		return run(cmd, args)
	}
}
