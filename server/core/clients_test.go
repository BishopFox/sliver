package core

import (
	"sync"
	"testing"

	"github.com/bishopfox/sliver/protobuf/clientpb"
)

func TestConcurrentClientIDsAreUnique(t *testing.T) {
	const clients = 256
	ids := make(chan int, clients)
	var workers sync.WaitGroup
	for range clients {
		workers.Go(func() { ids <- NewClient("operator").ID })
	}
	workers.Wait()
	close(ids)
	seen := make(map[int]struct{}, clients)
	for id := range ids {
		if _, exists := seen[id]; exists {
			t.Fatalf("concurrent event streams received duplicate client ID %d", id)
		}
		seen[id] = struct{}{}
	}
}

func TestClientsActiveSessionTracking(t *testing.T) {
	c := &clients{
		active:         map[int]*Client{},
		activeSessions: map[string]string{},
		mutex:          Clients.mutex,
	}

	alice := &Client{ID: 1, Operator: &clientpb.Operator{Name: "alice"}}
	bob1 := &Client{ID: 2, Operator: &clientpb.Operator{Name: "bob"}}
	bob2 := &Client{ID: 3, Operator: &clientpb.Operator{Name: "bob"}}

	c.Add(alice)
	c.Add(bob1)
	c.Add(bob2)

	c.SetActiveSession("bob", "sess-1")
	c.SetActiveSession("alice", "sess-1")

	got := c.ActiveSessionOperators("sess-1")
	if len(got) != 2 || got[0] != "alice" || got[1] != "bob" {
		t.Fatalf("expected [alice bob], got %v", got)
	}

	// Switching bob to sess-2 moves bob out of sess-1.
	c.SetActiveSession("bob", "sess-2")
	got1 := c.ActiveSessionOperators("sess-1")
	if len(got1) != 1 || got1[0] != "alice" {
		t.Fatalf("expected [alice] on sess-1, got %v", got1)
	}
	got2 := c.ActiveSessionOperators("sess-2")
	if len(got2) != 1 || got2[0] != "bob" {
		t.Fatalf("expected [bob] on sess-2, got %v", got2)
	}

	// Removing one of bob's two connections keeps bob on sess-2.
	c.Remove(bob1.ID)
	if got := c.ActiveSessionOperators("sess-2"); len(got) != 1 || got[0] != "bob" {
		t.Fatalf("expected [bob] to remain while second connection is active, got %v", got)
	}

	// Removing bob's last connection clears bob from sess-2.
	c.Remove(bob2.ID)
	if got := c.ActiveSessionOperators("sess-2"); len(got) != 0 {
		t.Fatalf("expected [] after bob's last connection disconnected, got %v", got)
	}

	// ClearActiveSession removes all operators from sess-1.
	c.ClearActiveSession("sess-1")
	if got := c.ActiveSessionOperators("sess-1"); len(got) != 0 {
		t.Fatalf("expected [] after ClearActiveSession, got %v", got)
	}

	c.Remove(alice.ID)
}
