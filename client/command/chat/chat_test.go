package chat

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/bishopfox/sliver/client/console"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
)

type launchTestRPC struct{ rpcpb.SliverRPCClient }
type launchTestModel struct{}

func (launchTestModel) Init() tea.Cmd                         { return nil }
func (m launchTestModel) Update(tea.Msg) (tea.Model, tea.Cmd) { return m, nil }
func (launchTestModel) View() tea.View                        { return tea.NewView("") }

func preserveLaunchSeams(t *testing.T) {
	t.Helper()
	prepare, build, run, suppress := prepareChatTerminal, newChatProgramModel, runChatProgram, suppressChatNotifications
	t.Cleanup(func() {
		prepareChatTerminal, newChatProgramModel, runChatProgram, suppressChatNotifications = prepare, build, run, suppress
	})
}

func TestChatLaunchCleansUpAfterProgramFailure(t *testing.T) {
	preserveLaunchSeams(t)
	con := &console.SliverClient{Rpc: &launchTestRPC{}, EventListeners: &sync.Map{}}
	closedTerminal, restoredNotifications, ran := false, false, false
	prepareChatTerminal = func() (chatTerminal, error) {
		return chatTerminal{input: os.Stdin, output: os.Stdout, width: 90, height: 25, close: func() { closedTerminal = true }}, nil
	}
	suppressChatNotifications = func(got *console.SliverClient) func() {
		if got != con {
			t.Fatal("suppressed another console")
		}
		return func() { restoredNotifications = true }
	}
	var capturedCtx context.Context
	var capturedEvents <-chan *clientpb.Event
	newChatProgramModel = func(ctx context.Context, rpc rpcpb.SliverRPCClient, events <-chan *clientpb.Event, server, initial string, timeout time.Duration) tea.Model {
		capturedCtx, capturedEvents = ctx, events
		if rpc != con.Rpc || server != "current server" || initial != "#Ops" || timeout != 5*time.Second {
			t.Fatalf("unexpected launch context: %q %q %v", server, initial, timeout)
		}
		return launchTestModel{}
	}
	runChatProgram = func(model tea.Model, _ ...tea.ProgramOption) (tea.Model, error) {
		ran = true
		if capturedCtx.Err() != nil {
			t.Fatal("program started with canceled context")
		}
		count := 0
		con.EventListeners.Range(func(_, _ any) bool { count++; return true })
		if count != 1 {
			t.Fatalf("chat listeners = %d, want one", count)
		}
		return model, errors.New("renderer failed")
	}
	command := Commands(con)[0]
	command.SetArgs([]string{"#Ops"})
	err := command.Execute()
	if err == nil || !strings.Contains(err.Error(), "renderer failed") {
		t.Fatalf("program failure lost: %v", err)
	}
	if !ran || !closedTerminal || !restoredNotifications || capturedCtx.Err() != context.Canceled {
		t.Fatalf("cleanup state: ran=%v terminal=%v notifications=%v context=%v", ran, closedTerminal, restoredNotifications, capturedCtx.Err())
	}
	requireClosedChatListener(t, con, capturedEvents)
}

func TestChatLaunchLocalServerUsesExistingRPCAndEvents(t *testing.T) {
	preserveLaunchSeams(t)
	con := &console.SliverClient{Rpc: &launchTestRPC{}, IsServer: true, EventListeners: &sync.Map{}}
	closedTerminal, restoredNotifications := false, false
	prepareChatTerminal = func() (chatTerminal, error) {
		return chatTerminal{input: os.Stdin, output: os.Stdout, width: 80, height: 24, close: func() { closedTerminal = true }}, nil
	}
	suppressChatNotifications = func(got *console.SliverClient) func() {
		if got != con {
			t.Fatal("suppressed another console")
		}
		return func() { restoredNotifications = true }
	}
	var launched *Model
	runChatProgram = func(value tea.Model, _ ...tea.ProgramOption) (tea.Model, error) {
		var ok bool
		launched, ok = value.(*Model)
		if !ok {
			t.Fatalf("unexpected chat model %T", value)
		}
		if launched.backend.rpc != con.Rpc || launched.server != "local server" || launched.listener == nil {
			t.Fatal("server chat did not reuse its local RPC and event connection")
		}
		if launched.self != "" || launched.initialized {
			t.Fatal("launcher assigned an identity before the server authenticated it")
		}
		count := 0
		con.EventListeners.Range(func(_, _ any) bool { count++; return true })
		if count != 1 || launched.ctx.Err() != nil {
			t.Fatal("server chat did not start one live event listener")
		}
		return value, nil
	}
	command := Commands(con)[0]
	command.SetArgs([]string{})
	if err := command.Execute(); err != nil {
		t.Fatalf("local server could not enter chat without an operator config: %v", err)
	}
	if launched == nil || !closedTerminal || !restoredNotifications || launched.ctx.Err() != context.Canceled {
		t.Fatal("server chat did not clean up terminal, notifications, and context")
	}
	requireClosedChatListener(t, con, launched.listener)
}

func TestChatLaunchRejectsInvalidContextsBeforeTakingTerminal(t *testing.T) {
	preserveLaunchSeams(t)
	prepareChatTerminal = func() (chatTerminal, error) {
		t.Fatal("invalid chat command took terminal control")
		return chatTerminal{}, nil
	}
	for _, test := range []struct {
		name string
		con  *console.SliverClient
		args []string
	}{
		{name: "disconnected", con: &console.SliverClient{}},
		{name: "bad target", con: &console.SliverClient{Rpc: &launchTestRPC{}}, args: []string{"operator"}},
		{name: "injected target", con: &console.SliverClient{Rpc: &launchTestRPC{}}, args: []string{"#ops\n/quit"}},
		{name: "zero timeout", con: &console.SliverClient{Rpc: &launchTestRPC{}}, args: []string{"--timeout", "0"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			command := Commands(test.con)[0]
			command.SetArgs(append([]string{}, test.args...))
			if err := command.Execute(); err == nil {
				t.Fatal("invalid launch succeeded")
			}
		})
	}
}

func TestChatTerminalUsesOriginalHandlesAndRejectsScriptInput(t *testing.T) {
	input, output, ttyCheck, open := chatInteractiveInput, chatInteractiveOutput, chatIsTerminal, openChatTTY
	t.Cleanup(func() {
		chatInteractiveInput, chatInteractiveOutput, chatIsTerminal, openChatTTY = input, output, ttyCheck, open
	})
	in, out, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = in.Close(); _ = out.Close() })
	chatInteractiveInput = func() *os.File { return in }
	chatInteractiveOutput = func() *os.File { return out }
	chatIsTerminal = func(file *os.File) bool { return file == in || file == out }
	openChatTTY = func() (*os.File, *os.File, error) { t.Fatal("reopened an existing terminal"); return nil, nil, nil }
	terminal, err := configureChatTerminal()
	if err != nil || terminal.input != in || terminal.output != out || terminal.close != nil {
		t.Fatalf("original terminal handles were not preserved: %+v %v", terminal, err)
	}
	chatIsTerminal = func(*os.File) bool { return false }
	if _, err := configureChatTerminal(); err == nil || !strings.Contains(err.Error(), "redirected stdin") {
		t.Fatalf("script input did not fail cleanly: %v", err)
	}
}

func TestChatTerminalFallbackClosesOnlyOpenedHandles(t *testing.T) {
	input, output, ttyCheck, open := chatInteractiveInput, chatInteractiveOutput, chatIsTerminal, openChatTTY
	t.Cleanup(func() {
		chatInteractiveInput, chatInteractiveOutput, chatIsTerminal, openChatTTY = input, output, ttyCheck, open
	})
	originalIn, originalOut, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = originalIn.Close(); _ = originalOut.Close() })
	openedIn, openedOut, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = openedIn.Close(); _ = openedOut.Close() })
	chatInteractiveInput = func() *os.File { return originalIn }
	chatInteractiveOutput = func() *os.File { return originalOut }
	chatIsTerminal = func(file *os.File) bool { return file != originalOut }
	openChatTTY = func() (*os.File, *os.File, error) { return openedIn, openedOut, nil }
	terminal, err := configureChatTerminal()
	if err != nil || terminal.input != openedIn || terminal.output != openedOut || terminal.close == nil {
		t.Fatalf("fallback: %+v %v", terminal, err)
	}
	terminal.close()
	// A second Close reports os.ErrClosed on all platforms; Stat returns a
	// native invalid-handle error on Windows instead.
	if err := openedIn.Close(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("opened input not closed: %v", err)
	}
	if err := openedOut.Close(); !errors.Is(err, os.ErrClosed) {
		t.Fatalf("opened output not closed: %v", err)
	}
	if _, err := originalIn.Stat(); err != nil {
		t.Fatalf("closed original input: %v", err)
	}
	if _, err := originalOut.Stat(); err != nil {
		t.Fatalf("closed original output: %v", err)
	}
}

func requireClosedChatListener(t *testing.T, con *console.SliverClient, events <-chan *clientpb.Event) {
	t.Helper()
	con.EventListeners.Range(func(_, _ any) bool {
		t.Error("chat event listener survived exit")
		return false
	})
	select {
	case _, open := <-events:
		if open {
			t.Fatal("chat event channel remained open")
		}
	default:
		t.Fatal("chat event channel was not closed")
	}
}
