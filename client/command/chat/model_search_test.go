package chat

import (
	"reflect"
	"strings"
	"testing"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"google.golang.org/protobuf/proto"
)

func modelSearchResult(events ...*clientpb.ChatEvent) *searchResult {
	return &searchResult{
		Request: &clientpb.ChatSearchReq{Query: "needle", Limit: 50},
		Page:    &clientpb.ChatSearchResults{Events: events},
		Label:   "all conversations",
	}
}

func TestChatModelSearchDoesNotChangeConversationOrReadState(t *testing.T) {
	m, w := modelFixture()
	w.lines = []line{{event: modelEvent(6, "normal message")}}
	w.oldest = 6
	w.readKnown, w.lastReadID, w.readWatermark, w.serverUnread = true, 5, 10, 3
	w.unread, w.highlighted, w.lastHighlightID = 3, true, 8
	m.refreshViewport()
	if !m.canMarkRead(w) {
		t.Fatal("fixture should be eligible to mark the live conversation read")
	}
	result := modelSearchResult(modelEvent(3, "old needle"), modelEvent(12, "future needle"))
	m.applySearchResult(w, result, m.stateVersion)
	if w.cursor != 10 || w.oldest != 6 || w.serverLast != 10 || !reflect.DeepEqual(windowIDs(w), []uint64{6}) {
		t.Fatalf("search modified ordinary event history: cursor=%d oldest=%d last=%d events=%v", w.cursor, w.oldest, w.serverLast, windowIDs(w))
	}
	if w.lastReadID != 5 || w.readWatermark != 10 || w.serverUnread != 3 || w.unread != 3 || !w.highlighted {
		t.Fatal("search modified persisted unread state")
	}
	if !w.searchViewing || m.canMarkRead(w) || m.markCurrentRead() != nil {
		t.Fatal("viewing search results must not acknowledge live history")
	}
}

func TestChatModelSearchCopiesResultsAndKeepsIndependentHistory(t *testing.T) {
	m, w := modelFixture()
	w.lines = []line{{event: modelEvent(6, "normal message")}}
	result := modelSearchResult(modelEvent(3, "old needle"), modelEvent(12, "future needle"))
	m.applySearchResult(w, result, m.stateVersion)
	result.Request.Query = "changed"
	result.Page.Events[0].Body = "changed"
	if w.search.Request.Query != "needle" || w.search.Page.Events[0].Body != "old needle" {
		t.Fatal("saved search aliases the action response")
	}
	m.mergeEvents(w, []*clientpb.ChatEvent{modelEvent(12, "future needle")}, false, false)
	if !reflect.DeepEqual(windowIDs(w), []uint64{6, 12}) {
		t.Fatal("a search row prevented the same message from entering normal history")
	}
	m.jumpToLive()
	if w.searchViewing {
		t.Fatal("Ctrl+End did not leave lastlog view")
	}
}

func TestChatModelSearchContinuationKeepsOriginAndFilters(t *testing.T) {
	m, w := modelFixture()
	request := &clientpb.ChatSearchReq{ChannelID: "room", ActorName: "bob", Query: "needle", AfterTime: 1000, BeforeTime: 50000, Limit: 10}
	w.search = &searchResult{Request: request, Page: &clientpb.ChatSearchResults{Events: []*clientpb.ChatEvent{modelEvent(15, "needle")}, HasMore: true, NextBeforeID: 15}, Label: "#ops"}
	rpc := &searchRPCStub{page: &clientpb.ChatSearchResults{Events: []*clientpb.ChatEvent{modelEvent(5, "older needle")}}}
	m.backend = &backend{rpc: rpc}
	cmd := m.execute("/lastlog --more")
	if cmd == nil || !m.sending {
		t.Fatal("continuation did not start")
	}
	message, ok := cmd().(actionMsg)
	if !ok || message.err != nil {
		t.Fatalf("continuation failed: %#v", message)
	}
	want := proto.Clone(request).(*clientpb.ChatSearchReq)
	want.BeforeID = 15
	if !proto.Equal(rpc.request, want) || request.BeforeID != 0 {
		t.Fatalf("continuation lost filters or mutated saved request: %v", rpc.request)
	}
	m.selectWindow(0)
	m.input.SetValue("draft in status")
	m.applyAction(message)
	if m.currentWindow() != m.windows[0] || m.input.Value() != "draft in status" || w.search.Request.BeforeID != 15 {
		t.Fatal("continuation changed focus, lost draft, or failed to retain the next page")
	}
	if !strings.Contains(renderTranscript(w, 100), "older needle") || w.cursor != 10 {
		t.Fatal("continuation did not display separately in its origin window")
	}
	m.selectWindow(1)
	id := m.actionID
	if m.execute("/search --more") != nil || m.actionID != id || m.sending {
		t.Fatal("exhausted continuation issued another request")
	}
}

func TestChatModelSearchContinuationParsing(t *testing.T) {
	for _, command := range []string{"/search --more", "/LASTLOG   --more", " /Search\t--more "} {
		if !isSearchContinuation(command) {
			t.Fatalf("did not recognize continuation %q", command)
		}
	}
	for _, command := range []string{"/search --more query", "/search -- --more", "/search '--more'", "/search --more=false", "/other --more"} {
		if isSearchContinuation(command) {
			t.Fatalf("misinterpreted a new query as continuation: %q", command)
		}
	}
	m, w := modelFixture()
	m.input.SetValue("draft")
	m.sending = true
	if m.continueSearch("/search --more") != nil || m.input.Value() != "draft" || w.search != nil {
		t.Fatal("concurrent continuation changed draft or search state")
	}
}

func TestChatModelSearchRejectsStaleAndReopenedWindowResults(t *testing.T) {
	m, w := modelFixture()
	result := modelSearchResult(modelEvent(3, "private needle"))
	m.stateVersion++
	m.applySearchResult(w, result, m.stateVersion-1)
	if w.search != nil || strings.Contains(renderTranscript(w, 100), "private needle") {
		t.Fatal("stale search response was retained or displayed")
	}
	oldID := w.id
	m.closeWindow(w.target.key())
	reopened := m.openWindow(w.target, w.channel)
	m.actionID = 3
	m.applyAction(actionMsg{id: 3, key: w.target.key(), windowID: oldID, version: m.stateVersion, result: &actionResult{Search: result}})
	if reopened.search != nil || strings.Contains(renderTranscript(reopened, 100), "private needle") {
		t.Fatal("search response entered a replacement window")
	}
}

func TestChatModelSearchPurgesRevokedChannelAcrossWindows(t *testing.T) {
	m, w := modelFixture()
	dm := m.openWindow(target{Name: "Bob"}, nil)
	direct := &clientpb.ChatEvent{ID: 4, ActorName: "Bob", TargetName: "alice", Body: "direct needle"}
	for _, destination := range []*window{m.windows[0], dm} {
		m.applySearchResult(destination, modelSearchResult(modelEvent(3, "private needle"), direct), m.stateVersion)
	}
	m.removeMembership(&clientpb.ChatEvent{ID: 30, ChannelID: "room", TargetName: "alice", Type: clientpb.ChatEventType_CHAT_EVENT_TYPE_KICK})
	if m.findWindow(w.target.key()) != nil {
		t.Fatal("revoked channel window remained open")
	}
	for _, destination := range []*window{m.windows[0], dm} {
		text := renderTranscript(destination, 100)
		if destination.search != nil || strings.Contains(text, "private needle") || !strings.Contains(text, "direct needle") {
			t.Fatal("revocation failed to remove channel search rows and pagination while preserving direct rows")
		}
	}
}

func TestChatModelSearchRejectsRevokedPageBeforeCaching(t *testing.T) {
	m, _ := modelFixture()
	m.revoked["c:room"] = true
	w := m.windows[0]
	m.applySearchResult(w, modelSearchResult(modelEvent(3, "private needle")), m.stateVersion)
	if w.search != nil || strings.Contains(renderTranscript(w, 100), "private needle") {
		t.Fatal("revoked search response was cached or displayed")
	}
	result := modelSearchResult()
	result.Request.ChannelID = "room"
	m.applySearchResult(w, result, m.stateVersion)
	if w.search != nil {
		t.Fatal("empty revoked-channel search retained a continuation")
	}
}

func TestChatModelSearchSnapshotRemovalRejectsInFlightResponse(t *testing.T) {
	m, _ := modelFixture()
	m.selectWindow(0)
	origin := m.currentWindow()
	m.actionID = 7
	version := m.stateVersion
	m.applySnapshot(snapshotMsg{version: version, snapshot: &snapshot{Self: &clientpb.ChatPresence{OperatorName: "alice"}}})
	m.applyAction(actionMsg{id: 7, key: origin.target.key(), windowID: origin.id, version: version, result: &actionResult{Search: modelSearchResult(modelEvent(3, "private needle"))}})
	if origin.search != nil || strings.Contains(renderTranscript(origin, 100), "private needle") {
		t.Fatal("snapshot revocation was undone by an in-flight search response")
	}
	if m.stateVersion == version {
		t.Fatal("snapshot membership removal did not invalidate in-flight state")
	}
}

func TestChatModelSearchPresentationEscapesRemoteText(t *testing.T) {
	m, w := modelFixture()
	event := modelEvent(3, "needle\x1b]52;c;clipboard\a\x1b[2J")
	m.applySearchResult(w, modelSearchResult(event), m.stateVersion)
	text := renderTranscript(w, 100)
	if strings.Contains(text, "\x1b]52") || strings.Contains(text, "\x1b[2J") {
		t.Fatal("search output retained remote terminal control sequences")
	}
	if !strings.Contains(text, "1970-01-01 00:00:03Z #3 #ops") || !strings.Contains(text, "<bob>") {
		t.Fatal("search output omitted source date, ID, conversation, or sender")
	}
}
