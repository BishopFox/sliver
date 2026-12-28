package netstat

import (
	"encoding/binary"
	"fmt"
	"net"
	"runtime"
	"syscall"
	"unsafe"
)

// These proc_info flavors and fixed-layout records are defined by Darwin's
// sys/proc_info.h. Sizes and offsets match the macOS 15/26 XNU headers and
// the macOS 27.3 SDK.
const (
	darwinProcListPIDs       = 1
	darwinProcPIDInfo        = 2
	darwinProcPIDFDInfo      = 3
	darwinProcAllPIDs        = 1
	darwinProcPIDListFDs     = 1
	darwinProcPIDFDSocket    = 3
	darwinProcFDTypeSocket   = 2
	darwinSocketFDInfoSize   = 792
	darwinSocketIDOffset     = 160
	darwinSocketTypeOffset   = 176
	darwinSocketProtoOffset  = 180
	darwinSocketFamilyOffset = 184
	darwinSocketKindOffset   = 256
	darwinSocketForeignPort  = 264
	darwinSocketLocalPort    = 268
	darwinSocketVersionFlag  = 288
	darwinSocketForeignIP    = 296
	darwinSocketLocalIP      = 312
	darwinSocketTCPState     = 344
	darwinProcInfoMaxSize    = 64 << 20
	darwinProcInfoAttempts   = 3
)

func darwinProcessSockets(transport int, version uint8) ([]darwinSocket, error) {
	data, err := darwinProcInfoList(darwinProcListPIDs, darwinProcAllPIDs, 0, 4)
	if err != nil {
		return nil, fmt.Errorf("netstat: list Darwin processes: %w", err)
	}
	pids, err := parseDarwinPIDs(data)
	if err != nil {
		return nil, err
	}
	sockets := make([]darwinSocket, 0)
	buffer := make([]byte, darwinSocketFDInfoSize)
	for _, pid := range pids {
		fds, err := darwinProcessSocketFDs(pid)
		if err != nil {
			if darwinProcUnavailable(err) {
				continue
			}
			return nil, fmt.Errorf("netstat: list Darwin process %d sockets: %w", pid, err)
		}
		for _, fd := range fds {
			length, err := darwinProcInfo(darwinProcPIDFDInfo, int(pid), darwinProcPIDFDSocket, uint64(fd), buffer)
			if err != nil {
				if darwinProcUnavailable(err) {
					continue
				}
				return nil, fmt.Errorf("netstat: inspect Darwin process %d socket %d: %w", pid, fd, err)
			}
			if length == 0 {
				continue
			}
			socket, err := parseDarwinSocketFDInfo(buffer[:length], transport, version)
			if err != nil {
				return nil, err
			}
			if socket != nil {
				sockets = append(sockets, *socket)
			}
		}
	}
	return sockets, nil
}

func darwinProcessSocketFDs(pid int32) ([]int32, error) {
	data, err := darwinProcInfoList(darwinProcPIDInfo, int(pid), darwinProcPIDListFDs, 8)
	if err != nil {
		return nil, err
	}
	return parseDarwinSocketFDs(data)
}

func darwinProcInfo(call, pid, flavor int, argument uint64, buffer []byte) (int, error) {
	var pointer unsafe.Pointer
	if len(buffer) > 0 {
		pointer = unsafe.Pointer(&buffer[0])
	}
	length, _, errno := syscall.Syscall6(syscall.SYS_PROC_INFO, uintptr(call), uintptr(pid), uintptr(flavor), uintptr(argument), uintptr(pointer), uintptr(len(buffer)))
	runtime.KeepAlive(buffer)
	if errno != 0 {
		return 0, errno
	}
	if length > darwinProcInfoMaxSize || (len(buffer) > 0 && length > uintptr(len(buffer))) {
		return 0, fmt.Errorf("invalid Darwin proc_info result length %d", length)
	}
	return int(length), nil
}

func darwinProcInfoList(call, pid, flavor, recordSize int) ([]byte, error) {
	needed, err := darwinProcInfo(call, pid, flavor, 0, nil)
	if err != nil || needed == 0 {
		return nil, err
	}
	// PIDs and descriptors can appear between sizing and filling the list.
	// Leave headroom, retry a full buffer, and bound both growth and attempts.
	headroom := 32 * recordSize
	for attempt := 0; attempt < darwinProcInfoAttempts; attempt++ {
		if needed > darwinProcInfoMaxSize-headroom {
			return nil, fmt.Errorf("darwin proc_info list exceeds %d bytes", darwinProcInfoMaxSize)
		}
		buffer := make([]byte, needed+headroom)
		length, err := darwinProcInfo(call, pid, flavor, 0, buffer)
		if err != nil {
			return nil, err
		}
		if length < len(buffer) {
			return buffer[:length], nil
		}
		needed = len(buffer) * 2
	}
	return nil, fmt.Errorf("darwin proc_info list changed during %d attempts", darwinProcInfoAttempts)
}

func parseDarwinPIDs(data []byte) ([]int32, error) {
	if len(data)%4 != 0 {
		return nil, fmt.Errorf("netstat: invalid Darwin PID list length %d", len(data))
	}
	pids := make([]int32, 0, len(data)/4)
	for offset := 0; offset < len(data); offset += 4 {
		pid := int32(binary.LittleEndian.Uint32(data[offset : offset+4]))
		if pid > 0 {
			pids = append(pids, pid)
		}
	}
	return pids, nil
}

func parseDarwinSocketFDs(data []byte) ([]int32, error) {
	if len(data)%8 != 0 {
		return nil, fmt.Errorf("netstat: invalid Darwin descriptor list length %d", len(data))
	}
	fds := make([]int32, 0)
	for offset := 0; offset < len(data); offset += 8 {
		fd := int32(binary.LittleEndian.Uint32(data[offset : offset+4]))
		kind := binary.LittleEndian.Uint32(data[offset+4 : offset+8])
		if fd >= 0 && kind == darwinProcFDTypeSocket {
			fds = append(fds, fd)
		}
	}
	return fds, nil
}

func darwinProcUnavailable(err error) bool {
	switch err {
	case syscall.EPERM, syscall.EACCES, syscall.ESRCH, syscall.ENOENT, syscall.EBADF, syscall.ENOTSOCK, syscall.EINVAL:
		return true
	default:
		return false
	}
}

func parseDarwinSocketFDInfo(data []byte, transport int, version uint8) (*darwinSocket, error) {
	if err := validateDarwinSocketQuery(transport, version); err != nil {
		return nil, err
	}
	if len(data) < darwinSocketFDInfoSize {
		return nil, fmt.Errorf("netstat: truncated Darwin socket info (%d bytes)", len(data))
	}
	family := binary.LittleEndian.Uint32(data[darwinSocketFamilyOffset : darwinSocketFamilyOffset+4])
	if family != syscall.AF_INET && family != syscall.AF_INET6 {
		return nil, nil
	}
	if data[darwinSocketVersionFlag]&version == 0 {
		return nil, nil
	}
	kind := binary.LittleEndian.Uint32(data[darwinSocketKindOffset : darwinSocketKindOffset+4])
	protocol := binary.LittleEndian.Uint32(data[darwinSocketProtoOffset : darwinSocketProtoOffset+4])
	socketType := binary.LittleEndian.Uint32(data[darwinSocketTypeOffset : darwinSocketTypeOffset+4])
	if !darwinSocketMatches(transport, socketType, protocol, kind) {
		return nil, nil
	}

	foreignIP := data[darwinSocketForeignIP : darwinSocketForeignIP+net.IPv6len]
	localIP := data[darwinSocketLocalIP : darwinSocketLocalIP+net.IPv6len]
	if version == INP_IPV4 {
		foreignIP = foreignIP[net.IPv6len-net.IPv4len:]
		localIP = localIP[net.IPv6len-net.IPv4len:]
	}
	socket := &darwinSocket{
		id: binary.LittleEndian.Uint64(data[darwinSocketIDOffset : darwinSocketIDOffset+8]),
		SockTabEntry: SockTabEntry{
			LocalAddr: &SockAddr{
				IP:   append(net.IP(nil), localIP...),
				Port: binary.BigEndian.Uint16(data[darwinSocketLocalPort : darwinSocketLocalPort+2]),
			},
			RemoteAddr: &SockAddr{
				IP:   append(net.IP(nil), foreignIP...),
				Port: binary.BigEndian.Uint16(data[darwinSocketForeignPort : darwinSocketForeignPort+2]),
			},
		},
	}
	if transport == TCP {
		state := binary.LittleEndian.Uint32(data[darwinSocketTCPState : darwinSocketTCPState+4])
		if state >= uint32(len(skStates)) {
			return nil, fmt.Errorf("netstat: invalid Darwin TCP state %d", state)
		}
		socket.State = SkState(state)
	}
	return socket, nil
}

func darwinSocketMatches(transport int, socketType, protocol, kind uint32) bool {
	if transport == TCP {
		return socketType == syscall.SOCK_STREAM && protocol == syscall.IPPROTO_TCP && kind == 2
	}
	return socketType == syscall.SOCK_DGRAM && protocol == syscall.IPPROTO_UDP && kind == 1
}

func mergeDarwinSockets(legacy, current []darwinSocket, accept AcceptFn) []SockTabEntry {
	merged := make([]darwinSocket, 0, len(legacy)+len(current))
	positions := make(map[uint64]int)
	for _, records := range [2][]darwinSocket{legacy, current} {
		for _, socket := range records {
			if socket.id != 0 {
				if position, found := positions[socket.id]; found {
					merged[position] = socket
					continue
				}
				positions[socket.id] = len(merged)
			}
			merged = append(merged, socket)
		}
	}
	entries := make([]SockTabEntry, 0, len(merged))
	for index := range merged {
		entry := &merged[index].SockTabEntry
		if accept == nil || accept(entry) {
			entries = append(entries, *entry)
		}
	}
	return entries
}
