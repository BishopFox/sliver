package netstat

import (
	"errors"

	"golang.org/x/sys/unix"
)

var skStates = [...]string{
	"CLOSED",
	"LISTEN",
	"SYN_SENT",
	"SYN_RCVD",
	"ESTABLISHED",
	"CLOSE_WAIT",
	"FIN_WAIT_1",
	"CLOSING",
	"LAST_ACK",
	"FIN_WAIT_2",
	"TIME_WAIT",
}

// Socket states
const (
	Closed SkState = iota
	Listen
	SynSent
	SynRecvd
	Established
	CloseWait
	FinWait1
	Closing
	LastAck
	FinWait2
	TimeWait
)

const (
	TCP = 1 << iota
	UDP
)

func osTCPSocks(accept AcceptFn) ([]SockTabEntry, error) {
	return queryDarwinPCBList64("net.inet.tcp.pcblist64", TCP, INP_IPV4, accept)
}

func osTCP6Socks(accept AcceptFn) ([]SockTabEntry, error) {
	return queryDarwinPCBList64("net.inet.tcp.pcblist64", TCP, INP_IPV6, accept)
}

func osUDPSocks(accept AcceptFn) ([]SockTabEntry, error) {
	return queryDarwinPCBList64("net.inet.udp.pcblist64", UDP, INP_IPV4, accept)
}

func osUDP6Socks(accept AcceptFn) ([]SockTabEntry, error) {
	return queryDarwinPCBList64("net.inet.udp.pcblist64", UDP, INP_IPV6, accept)
}

const (
	INP_IPV4 = 1 << iota
	INP_IPV6
)

func queryDarwinPCBList64(name string, transport int, version uint8, accept AcceptFn) ([]SockTabEntry, error) {
	buf, legacyErr := unix.SysctlRaw(name)
	var legacy []darwinSocket
	if legacyErr == nil {
		legacy, legacyErr = parseDarwinPCBRecords64(buf, transport, version)
	}
	current, currentErr := darwinProcessSockets(transport, version)
	if legacyErr != nil && currentErr != nil {
		return nil, errors.Join(legacyErr, currentErr)
	}
	return mergeDarwinSockets(legacy, current, accept), nil
}
