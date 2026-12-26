package chat

import (
	"github.com/bishopfox/sliver/client/console"
	consts "github.com/bishopfox/sliver/client/constants"
	"github.com/spf13/cobra"
)

// Commands registers operator chat in the server command menu. The console's
// server-command fallback also makes it available while an implant is selected.
func Commands(con *console.SliverClient) []*cobra.Command {
	command := &cobra.Command{
		Use:   consts.ChatStr + " [#channel]",
		Short: "Chat with other operators in an IRC-style terminal interface",
		Long: "Open operator chat using the current server connection and authenticated identity.\n" +
			"The local server console participates as server; clients use their operator certificate names.\n\n" +
			"Without an argument, restore your channels and direct conversations.\n" +
			"An optional #channel joins an existing channel or creates a public one.\n" +
			"Quote the channel in the console: chat '#operations'.\n" +
			"Inside chat, use /help for commands and /quit to return to the console.\n" +
			"Channel membership and server history persist after leaving the interface.",
		Args:    validateChatArgs,
		GroupID: consts.GenericHelpGroup,
		RunE: func(cmd *cobra.Command, args []string) error {
			return runChat(cmd, con, args)
		},
	}
	command.Flags().IntP("timeout", "t", 5, "Timeout per chat RPC in seconds")
	return []*cobra.Command{command}
}
