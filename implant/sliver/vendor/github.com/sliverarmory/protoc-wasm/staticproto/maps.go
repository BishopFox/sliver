package staticproto

import (
	"cmp"
	"iter"
	"maps"
	"slices"
)

// Entries orders keys only for deterministic encoding. Ordinary encoding
// iterates directly over the map, with no key slice.
func Entries[K cmp.Ordered, V any](m map[K]V, deterministic bool) iter.Seq2[K, V] {
	if !deterministic {
		return maps.All(m)
	}
	return func(yield func(K, V) bool) {
		for _, k := range slices.Sorted(maps.Keys(m)) {
			if !yield(k, m[k]) {
				return
			}
		}
	}
}

// BoolEntries visits false before true, the protobuf order for boolean keys.
func BoolEntries[V any](m map[bool]V) iter.Seq2[bool, V] {
	return func(yield func(bool, V) bool) {
		if v, ok := m[false]; ok && !yield(false, v) {
			return
		}
		if v, ok := m[true]; ok {
			yield(true, v)
		}
	}
}
