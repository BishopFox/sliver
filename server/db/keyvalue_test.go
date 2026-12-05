package db

import (
	"slices"
	"sync"
	"testing"

	"github.com/bishopfox/sliver/server/db/models"
)

func TestLoadOrStoreKeyValueConcurrent(t *testing.T) {
	key := "test-first-writer-" + models.NewUUID().String()
	t.Cleanup(func() {
		if err := Session().Where(&models.KeyValue{Key: key}).Delete(&models.KeyValue{}).Error; err != nil {
			t.Errorf("clean up key: %v", err)
		}
	})

	candidates := []string{"first", "second", "third", "fourth"}
	values := make([]string, len(candidates))
	start := make(chan struct{})
	var callers sync.WaitGroup
	for i, candidate := range candidates {
		callers.Go(func() {
			<-start
			value, err := LoadOrStoreKeyValue(key, candidate)
			if err != nil {
				t.Errorf("initialize with %q: %v", candidate, err)
			}
			values[i] = value
		})
	}
	close(start)
	callers.Wait()

	stored, err := GetKeyValue(key)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(candidates, stored) {
		t.Fatalf("stored %q, want one of %v", stored, candidates)
	}
	for i, got := range values {
		if got != stored {
			t.Errorf("caller %d received %q, stored %q", i, got, stored)
		}
	}
	got, err := LoadOrStoreKeyValue(key, "later value")
	if err != nil || got != stored {
		t.Errorf("subsequent initialization returned (%q, %v), want (%q, nil)", got, err, stored)
	}
	reloaded, err := GetKeyValue(key)
	if err != nil || reloaded != stored {
		t.Errorf("reloaded (%q, %v), want (%q, nil)", reloaded, err, stored)
	}
}
