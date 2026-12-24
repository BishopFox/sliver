package notifications

import (
	"context"
	"testing"

	consts "github.com/bishopfox/sliver/client/constants"
	"github.com/bishopfox/sliver/server/core"
)

type chatTestNotifier struct{ sent int }

func (n *chatTestNotifier) Send(context.Context, string, string) error {
	n.sent++
	return nil
}

func TestPrivateChatIsExcludedFromExternalNotifications(t *testing.T) {
	for _, filter := range []map[string]struct{}{nil, {consts.ChatEvent: {}}} {
		notifier := &chatTestNotifier{}
		manager := &Manager{entries: []notifierEntry{{name: "test", notifier: notifier, events: filter}}}
		manager.dispatch(context.Background(), core.Event{EventType: consts.ChatEvent, Data: []byte("private message")})
		if notifier.sent != 0 {
			t.Fatal("private chat generated an external notification")
		}
	}
	// The chat exclusion must not suppress ordinary configured notifications.
	notifier := &chatTestNotifier{}
	manager := &Manager{entries: []notifierEntry{{name: "test", notifier: notifier}}}
	manager.dispatch(context.Background(), core.Event{EventType: consts.JoinedEvent})
	if notifier.sent != 1 {
		t.Fatal("ordinary operator event was suppressed")
	}
}
