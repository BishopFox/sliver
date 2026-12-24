package amd64

import (
	"bytes"
	"testing"
)

func TestSelectPayloadTermFallsBackTo4Bytes(t *testing.T) {
	allowed := allowedDynamicCharsFor(xorDynamicBadchars)

	// Populate the encoded payload with every allowed *distinct* 2-byte sequence
	// so no 2-byte terminator can be selected.
	encoded := make([]byte, 0, len(allowed)*len(allowed)*2)
	for _, first := range allowed {
		for _, second := range allowed {
			if first == second {
				continue
			}
			encoded = append(encoded, first, second)
		}
	}

	term, err := selectPayloadTerm(encoded, xorDynamicBadchars)
	if err != nil {
		t.Fatalf("selectPayloadTerm failed: %v", err)
	}
	if len(term) != 4 {
		t.Fatalf("expected 4-byte terminator, got %d bytes", len(term))
	}
	if bytes.Contains(encoded, term) {
		t.Fatalf("4-byte terminator unexpectedly present in encoded payload")
	}

	seen := map[byte]bool{}
	for _, b := range term {
		if seen[b] {
			t.Fatalf("terminator bytes are not distinct: %x", term)
		}
		seen[b] = true
	}
}

func TestXorDynamicLargePayloadIsPageAligned(t *testing.T) {
	if !keystoneAvailable() {
		t.Skip("keystone assembler not available")
	}

	payload := make([]byte, 64*1024)
	for i := range payload {
		payload[i] = byte(i)
	}

	key, err := XorDynamicKeyGenForPayload(payload, nil)
	if err != nil {
		t.Fatalf("XorDynamicKeyGenForPayload failed: %v", err)
	}

	encoded, err := XorDynamicWithBadChars(payload, key, nil)
	if err != nil {
		t.Fatalf("XorDynamicWithBadChars failed: %v", err)
	}

	if len(encoded) < xorDynamicStubSizeDword {
		t.Fatalf("encoded output too short: %d", len(encoded))
	}
	if stubLen := len(encoded) - len(key) - 1 - len(payload) - 4; stubLen != xorDynamicStubSizeDword {
		t.Fatalf("stub length = %d, expected dword stub %d", stubLen, xorDynamicStubSizeDword)
	}
	if offset := xorDynamicStubSizeDword + len(key) + 1; offset%xorDynamicPayloadAlignment != 0 {
		t.Fatalf("decoded payload starts at offset %d, not page-aligned (alignment %d)", offset, xorDynamicPayloadAlignment)
	}

	// The full output must still decode to the original payload via the
	// decoder stub semantics: XOR with the key (restarting at each keyTerm
	// occurrence after the first key byte) until the payload terminator.
	decoded := decodeXorDynamicForTest(t, encoded)
	if !bytes.Equal(decoded, payload) {
		t.Fatalf("decoded payload mismatch: got %d bytes, want %d", len(decoded), len(payload))
	}
}

func decodeXorDynamicForTest(t *testing.T, encoded []byte) []byte {
	t.Helper()

	stub := encoded[:xorDynamicStubSizeDword]
	keyTerm := stub[bytes.Index(stub, []byte{0xB0})+1]
	termIdx := bytes.Index(stub, []byte{0x81, 0x3F})
	payloadTerm := stub[termIdx+2 : termIdx+6]

	rest := encoded[xorDynamicStubSizeDword:]
	keyEnd := bytes.IndexByte(rest, keyTerm)
	if keyEnd == -1 {
		t.Fatal("key terminator not found")
	}
	stream := rest[:keyEnd+1] // key + keyTerm
	body := rest[keyEnd+1:]

	out := make([]byte, len(body))
	copy(out, body)
	rsi := 0
	for rdi := 0; rdi < len(out); rdi++ {
		out[rdi] ^= stream[rsi]
		rsi++
		if rdi+1+len(payloadTerm) <= len(out) && bytes.Equal(out[rdi+1:rdi+1+len(payloadTerm)], payloadTerm) {
			return out[:rdi+1]
		}
		if rsi < len(stream) && stream[rsi] == keyTerm {
			rsi = 0
		}
	}
	t.Fatal("payload terminator not found")
	return nil
}
