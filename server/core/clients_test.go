package core

import (
	"sync"
	"testing"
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
