package notifications

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/bishopfox/sliver/server/configs"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

// TestBuildDiscordSend makes sure the Discord notifier returned by
// buildDiscord has a usable session and can send a message. A zero-value
// discordgo.Session has a nil rate limiter and panics on send (issue #2464).
func TestBuildDiscordSend(t *testing.T) {
	var gotPath, gotAuth string
	origTransport := http.DefaultTransport
	http.DefaultTransport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		gotPath = req.URL.Path
		gotAuth = req.Header.Get("Authorization")
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"id":"1","channel_id":"123"}`)),
			Request:    req,
		}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = origTransport })

	notifier, err := buildDiscord(&configs.DiscordConfig{
		Token:    "test-token",
		Channels: []string{"123"},
	})
	if err != nil {
		t.Fatalf("buildDiscord: %v", err)
	}

	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Fatalf("discord send panicked: %v", r)
			}
		}()
		if err := notifier.Send(context.Background(), "subject", "body"); err != nil {
			t.Fatalf("discord send: %v", err)
		}
	}()

	if !strings.HasSuffix(gotPath, "/channels/123/messages") {
		t.Fatalf("unexpected request path %q", gotPath)
	}
	if gotAuth != "Bot test-token" {
		t.Fatalf("unexpected authorization header %q", gotAuth)
	}
}
