package cli

import (
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"

	"github.com/bishopfox/sliver/client/assets"
	"github.com/bishopfox/sliver/client/command/chat"
	"github.com/bishopfox/sliver/client/console"
	"github.com/spf13/cobra"
)

func preserveDirectChatSeams(t *testing.T) {
	t.Helper()
	runner, terminal := chatConsoleRunner, chatStdinIsTerminal
	t.Cleanup(func() { chatConsoleRunner, chatStdinIsTerminal = runner, terminal })
}

func TestRootChatCommandAvailableWithoutConnecting(t *testing.T) {
	cmd, _, err := rootCmd.Find([]string{"chat"})
	if err != nil || cmd == nil || cmd.Name() != "chat" {
		t.Fatalf("resolve chat: %v, %v", cmd, err)
	}
	if cmd.GroupID != "" || cmd.RunE == nil {
		t.Fatal("standalone chat is not runnable on the root command")
	}
	if err := cmd.Args(cmd, []string{"#operations"}); err != nil {
		t.Fatalf("initial channel rejected: %v", err)
	}
	if cmd.Flags().Lookup("timeout") == nil {
		t.Fatal("chat timeout flag missing")
	}
}

func TestDirectChatConnectionLifecycle(t *testing.T) {
	connectErr, runErr, closeErr := errors.New("connect failed"), errors.New("TUI failed"), errors.New("close failed")
	for _, tc := range []struct {
		name              string
		connect, run, end error
		wantCalls         []string
	}{
		{"quit", nil, nil, nil, []string{"connect", "chat", "close"}},
		{"connect failure", connectErr, nil, nil, []string{"connect", "close"}},
		{"TUI failure", nil, runErr, nil, []string{"connect", "chat", "close"}},
		{"close failure", nil, nil, closeErr, []string{"connect", "chat", "close"}},
		{"both failures", nil, runErr, closeErr, []string{"connect", "chat", "close"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			preserveDirectChatSeams(t)
			chatStdinIsTerminal = func() bool { return true }
			settings := &assets.ClientSettings{ConsoleLogs: true}
			con := &console.SliverClient{Settings: settings}
			var calls []string
			chatConsoleRunner = func(got *console.SliverClient, run bool) (func(*cobra.Command, []string) error, func(*cobra.Command, []string) error) {
				if got != con || run {
					t.Fatal("chat attempted to start the interactive console")
				}
				return func(_ *cobra.Command, args []string) error {
						calls = append(calls, "connect")
						if con.Settings.ConsoleLogs || !settings.ConsoleLogs {
							t.Fatal("standalone chat changed saved logging settings or enabled console logging")
						}
						if !reflect.DeepEqual(args, []string{"#Ops"}) {
							t.Fatalf("channel arguments lost: %v", args)
						}
						return tc.connect
					}, func(*cobra.Command, []string) error {
						calls = append(calls, "close")
						return tc.end
					}
			}
			cmd := chat.Commands(con)[0]
			cmd.RunE = directChatRunner(con, func(*cobra.Command, []string) error {
				calls = append(calls, "chat")
				return tc.run
			})
			cmd.SetArgs([]string{"#Ops"})
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			err := cmd.Execute()
			if !reflect.DeepEqual(calls, tc.wantCalls) {
				t.Fatalf("lifecycle: %v, want %v", calls, tc.wantCalls)
			}
			assertDirectChatErrors(t, err, tc.connect, tc.run, tc.end)
			if con.Settings != settings || !con.Settings.ConsoleLogs {
				t.Fatal("saved console settings were not restored")
			}
		})
	}
}

func TestDirectChatRejectsInputBeforeConnecting(t *testing.T) {
	for _, tc := range []struct {
		name string
		args []string
		tty  bool
		want string
	}{
		{"redirected input", nil, false, "interactive terminal"},
		{"channel", []string{"not-a-channel"}, true, "#channel"},
		{"two channels", []string{"#one", "#two"}, true, "at most 1"},
		{"zero timeout", []string{"--timeout=0"}, true, "between 1 and 300"},
		{"large timeout", []string{"--timeout=301"}, true, "between 1 and 300"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			preserveDirectChatSeams(t)
			chatStdinIsTerminal = func() bool { return tc.tty }
			chatConsoleRunner = func(*console.SliverClient, bool) (func(*cobra.Command, []string) error, func(*cobra.Command, []string) error) {
				unexpected := func(*cobra.Command, []string) error { t.Fatal("invalid input touched a connection"); return nil }
				return unexpected, unexpected
			}
			cmd := chatCmd(&console.SliverClient{})
			cmd.SetArgs(append([]string{}, tc.args...))
			cmd.SetOut(io.Discard)
			cmd.SetErr(io.Discard)
			if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("input error: %v; want %q", err, tc.want)
			}
		})
	}
}

func assertDirectChatErrors(t *testing.T, got error, expected ...error) {
	t.Helper()
	hasError := false
	for _, want := range expected {
		if want == nil {
			continue
		}
		hasError = true
		if !errors.Is(got, want) {
			t.Fatalf("lost error %v: %v", want, got)
		}
	}
	if !hasError && got != nil {
		t.Fatalf("normal chat exit failed: %v", got)
	}
}
