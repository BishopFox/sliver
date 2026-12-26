//go:build windows || darwin || linux

// Package wireguard implements the WireGuard transport for Sliver implants.
package wireguard

import (
	"encoding/binary"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/bishopfox/sliver/implant/sliver/source/cryptography/signatures"
)

func envelopeHeader(n uint32) []byte {
	b := make([]byte, signatures.HeaderSize)
	copy(b[:4], "SLV2")
	b[4], b[5], b[6], b[7] = signatures.Version, signatures.SuiteEd25519MLDSA65, signatures.RoleServer, signatures.PurposeEnvelope
	binary.LittleEndian.PutUint32(b[40:44], n)
	return b
}

func readEnvelopeWithTimeout(t *testing.T, conn net.Conn) error {
	t.Helper()
	ch := make(chan error, 1)
	go func() {
		_, err := ReadEnvelope(conn)
		ch <- err
	}()
	select {
	case err := <-ch:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("ReadEnvelope did not return in time (possible unbounded allocation)")
		return nil
	}
}

func TestReadEnvelopeRejectsOversizedFrame(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = client.Close() }()
	defer func() { _ = server.Close() }()

	go func() {
		_, _ = client.Write(envelopeHeader(uint32(maxEnvelopeLength) + 1))
	}()

	err := readEnvelopeWithTimeout(t, server)
	if !errors.Is(err, errEnvelopeTooLarge) {
		t.Fatalf("expected errEnvelopeTooLarge, got %v", err)
	}
}

func TestReadEnvelopeRejectsZeroLength(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = client.Close() }()
	defer func() { _ = server.Close() }()

	go func() {
		_, _ = client.Write(envelopeHeader(0))
	}()

	err := readEnvelopeWithTimeout(t, server)
	if err == nil {
		t.Fatal("expected error for zero-length envelope")
	}
}
