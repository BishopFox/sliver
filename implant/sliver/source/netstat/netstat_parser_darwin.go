package netstat

import (
	"encoding/binary"
	"fmt"
	"net"
)

// Darwin's pcblist64 ABI uses four-byte-packed C structures. These offsets
// follow xinpgen, xinpcb64 and xtcpcb64 in XNU's in_pcb.h and tcp_var.h.
const (
	darwinXinpgenSize    = 24
	darwinXinpcb64Size   = 260
	darwinXTcpcb64Size   = 472
	darwinTCPInpcbOffset = 4
	darwinTCPStateOffset = 292
	darwinForeignPort    = 16
	darwinLocalPort      = 18
	darwinVersionFlag    = 92
	darwinForeignIP      = 96
	darwinLocalIP        = 112
	darwinPCBIDOffset    = 148
)

type darwinSocket struct {
	SockTabEntry
	id uint64
}

func parseDarwinPCBRecords64(buf []byte, transport int, version uint8) ([]darwinSocket, error) {
	if err := validateDarwinSocketQuery(transport, version); err != nil {
		return nil, err
	}
	if len(buf) < darwinXinpgenSize {
		return nil, fmt.Errorf("netstat: truncated Darwin PCB list header (%d bytes)", len(buf))
	}
	if length := binary.LittleEndian.Uint32(buf[:4]); length != darwinXinpgenSize {
		return nil, fmt.Errorf("netstat: invalid Darwin PCB list header length %d", length)
	}

	entries := make([]darwinSocket, 0)
	// An empty kernel PCB population produces only the initial xinpgen.
	if len(buf) == darwinXinpgenSize && binary.LittleEndian.Uint32(buf[4:8]) == 0 {
		return entries, nil
	}

	// Snapshot counts can exceed the emitted records and change during the
	// sysctl. Traverse encoded lengths instead of using either count as a bound.
	for offset := darwinXinpgenSize; offset < len(buf); {
		record, err := darwinPCBRecord64(buf[offset:], transport)
		if err != nil {
			return nil, fmt.Errorf("netstat: Darwin PCB record at byte %d: %w", offset, err)
		}
		if len(record) == darwinXinpgenSize {
			return entries, nil
		}
		entry, err := darwinPCBEntry64(record, transport, version)
		if err != nil {
			return nil, fmt.Errorf("netstat: Darwin PCB record at byte %d: %w", offset, err)
		}
		if entry != nil {
			entries = append(entries, *entry)
		}
		offset += len(record)
	}
	return nil, fmt.Errorf("netstat: Darwin PCB list ended at byte %d without a trailer", len(buf))
}

func darwinPCBRecord64(remaining []byte, transport int) ([]byte, error) {
	if len(remaining) < 4 {
		return nil, fmt.Errorf("truncated record length (%d bytes)", len(remaining))
	}
	length := uint64(binary.LittleEndian.Uint32(remaining[:4]))
	if length == darwinXinpgenSize {
		if len(remaining) != darwinXinpgenSize {
			return nil, fmt.Errorf("invalid trailer length %d", len(remaining))
		}
		return remaining, nil
	}

	minimumSize := darwinXinpcb64Size
	if transport == TCP {
		minimumSize = darwinXTcpcb64Size
	} else {
		if len(remaining) < 8 {
			return nil, fmt.Errorf("truncated UDP record length (%d bytes)", len(remaining))
		}
		length = binary.LittleEndian.Uint64(remaining[:8])
	}
	if length < uint64(minimumSize) || length > uint64(len(remaining)) {
		return nil, fmt.Errorf("invalid record length %d with %d bytes remaining", length, len(remaining))
	}
	return remaining[:int(length)], nil
}

func darwinPCBEntry64(record []byte, transport int, version uint8) (*darwinSocket, error) {
	inpcb := record
	if transport == TCP {
		inpcb = record[darwinTCPInpcbOffset:]
	}
	if inpcb[darwinVersionFlag]&version == 0 {
		return nil, nil
	}
	foreignIP := inpcb[darwinForeignIP : darwinForeignIP+net.IPv6len]
	localIP := inpcb[darwinLocalIP : darwinLocalIP+net.IPv6len]
	if version == INP_IPV4 {
		foreignIP = foreignIP[net.IPv6len-net.IPv4len:]
		localIP = localIP[net.IPv6len-net.IPv4len:]
	}
	entry := &darwinSocket{
		id: binary.LittleEndian.Uint64(inpcb[darwinPCBIDOffset : darwinPCBIDOffset+8]),
		SockTabEntry: SockTabEntry{
			LocalAddr: &SockAddr{
				IP:   append(net.IP(nil), localIP...),
				Port: binary.BigEndian.Uint16(inpcb[darwinLocalPort : darwinLocalPort+2]),
			},
			RemoteAddr: &SockAddr{
				IP:   append(net.IP(nil), foreignIP...),
				Port: binary.BigEndian.Uint16(inpcb[darwinForeignPort : darwinForeignPort+2]),
			},
		},
	}
	if transport == TCP {
		state := binary.LittleEndian.Uint32(record[darwinTCPStateOffset : darwinTCPStateOffset+4])
		if state >= uint32(len(skStates)) {
			return nil, fmt.Errorf("invalid TCP state %d", state)
		}
		entry.State = SkState(state)
	}
	return entry, nil
}

func validateDarwinSocketQuery(transport int, version uint8) error {
	switch transport {
	case TCP, UDP:
	default:
		return fmt.Errorf("netstat: unsupported Darwin PCB transport %d", transport)
	}
	switch version {
	case INP_IPV4, INP_IPV6:
	default:
		return fmt.Errorf("netstat: unsupported Darwin PCB IP version %d", version)
	}
	return nil
}
