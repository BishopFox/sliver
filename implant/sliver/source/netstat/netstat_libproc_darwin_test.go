package netstat

import (
	"encoding/binary"
	"errors"
	"net"
	"slices"
	"syscall"
	"testing"
)

func TestDarwinSocketFDInfoDecodesEndpointsAndIdentity(t *testing.T) {
	for _, test := range []struct {
		name    string
		tcp     bool
		kind    int
		family  byte
		version uint8
		want    darwinNetstatWant
	}{
		{"tcp4", true, TCP, 1, INP_IPV4, darwinNetstatWant{SockAddr{net.IPv4(192, 0, 2, 1), 0x1234}, SockAddr{net.IPv4(198, 51, 100, 2), 0xabcd}, 4}},
		{"tcp6", true, TCP, 2, INP_IPV6, darwinNetstatWant{SockAddr{net.ParseIP("2001:db8:1::1234"), 0x2345}, SockAddr{net.ParseIP("2001:db8:2::abcd"), 0xbcde}, 10}},
		{"udp4", false, UDP, 1, INP_IPV4, darwinNetstatWant{SockAddr{net.IPv4(203, 0, 113, 3), 65535}, SockAddr{net.IPv4zero, 0}, 0}},
		{"udp6", false, UDP, 2, INP_IPV6, darwinNetstatWant{SockAddr{net.IPv6loopback, 0x3456}, SockAddr{net.IPv6unspecified, 0}, 0}},
	} {
		t.Run(test.name, func(t *testing.T) {
			const identity = uint64(0xfedcba9876543210)
			buf := darwinSocketFDInfoFixture(test.tcp, test.family, test.want, identity)
			entry, err := parseDarwinSocketFDInfo(buf, test.kind, test.version)
			if err != nil || entry == nil {
				t.Fatalf("decode socket_fdinfo: entry=%+v err=%v", entry, err)
			}
			if entry.id != identity || !test.want.matches(&entry.SockTabEntry) {
				t.Fatalf("decoded id=%#x local=%v remote=%v state=%d, want id=%#x %+v", entry.id, entry.LocalAddr, entry.RemoteAddr, entry.State, identity, test.want)
			}
			clear(buf)
			if !test.want.matches(&entry.SockTabEntry) {
				t.Fatal("decoded IP addresses alias the temporary libproc buffer")
			}
		})
	}
}

func TestDarwinSocketFDInfoRejectsTruncationAndInvalidStates(t *testing.T) {
	want := darwinNetstatWant{SockAddr{net.IPv4(127, 0, 0, 1), 12345}, SockAddr{net.IPv4zero, 0}, 1}
	buf := darwinSocketFDInfoFixture(true, 1, want, 11)
	for cut := 0; cut < 792; cut++ {
		if entry, err := parseDarwinSocketFDInfo(buf[:cut], TCP, INP_IPV4); err == nil {
			t.Fatalf("truncated socket_fdinfo prefix %d/792 accepted: %+v", cut, entry)
		}
	}
	for _, state := range []uint32{11, ^uint32(0)} {
		invalid := append([]byte(nil), buf...)
		binary.LittleEndian.PutUint32(invalid[344:348], state)
		if entry, err := parseDarwinSocketFDInfo(invalid, TCP, INP_IPV4); err == nil {
			t.Errorf("invalid TCP state %d accepted: %+v", state, entry)
		}
	}
	udpWant := want
	udpWant.state = 0
	udp := darwinSocketFDInfoFixture(false, 1, udpWant, 12)
	binary.LittleEndian.PutUint32(udp[344:348], ^uint32(0))
	entry, err := parseDarwinSocketFDInfo(udp, UDP, INP_IPV4)
	if err != nil || entry == nil || !udpWant.matches(&entry.SockTabEntry) {
		t.Fatalf("UDP must not interpret the TCP union state: entry=%+v err=%v", entry, err)
	}
}

func TestDarwinSocketFDInfoDualStackUsesVersionFlags(t *testing.T) {
	for _, protocol := range []struct {
		name string
		tcp  bool
		kind int
	}{
		{"tcp", true, TCP},
		{"udp", false, UDP},
	} {
		t.Run(protocol.name, func(t *testing.T) {
			v6 := darwinNetstatWant{SockAddr{net.IPv6unspecified, 0x1234}, SockAddr{net.IPv6unspecified, 0}, 0}
			if protocol.tcp {
				v6.state = 1
			}
			buf := darwinSocketFDInfoFixture(protocol.tcp, 2, v6, 11)
			// Native AF_INET6 remains30; ordinary dual-stack sockets have both bits.
			buf[288] = 3
			v4 := darwinNetstatWant{SockAddr{net.IPv4zero, 0x1234}, SockAddr{net.IPv4zero, 0}, v6.state}
			for _, family := range []struct {
				version uint8
				want    darwinNetstatWant
			}{
				{INP_IPV4, v4},
				{INP_IPV6, v6},
			} {
				entry, err := parseDarwinSocketFDInfo(buf, protocol.kind, family.version)
				if err != nil || entry == nil || !family.want.matches(&entry.SockTabEntry) {
					t.Fatalf("dual-stack family30/vflag3 version%d: entry=%+v err=%v want=%+v", family.version, entry, err, family.want)
				}
			}
		})
	}
}

func TestDarwinSocketFDInfoSkipsUnrelatedSockets(t *testing.T) {
	for _, protocol := range []struct {
		name string
		tcp  bool
		kind int
	}{
		{"tcp", true, TCP},
		{"udp", false, UDP},
	} {
		t.Run(protocol.name, func(t *testing.T) {
			want := darwinNetstatWant{SockAddr{net.IPv4(127, 0, 0, 1), 12345}, SockAddr{net.IPv4zero, 0}, 0}
			valid := darwinSocketFDInfoFixture(protocol.tcp, 1, want, 11)
			for _, test := range []struct {
				name   string
				mutate func([]byte)
			}{
				{"non-IP family", func(buf []byte) { binary.LittleEndian.PutUint32(buf[184:188], 1) }},
				{"unrelated protocol", func(buf []byte) { binary.LittleEndian.PutUint32(buf[180:184], 1) }},
				{"unrelated socket type", func(buf []byte) { binary.LittleEndian.PutUint32(buf[176:180], 3) }},
				{"unrelated socket kind", func(buf []byte) { binary.LittleEndian.PutUint32(buf[256:260], 3) }},
				{"no IPv4 flag", func(buf []byte) { buf[288] = 2 }},
			} {
				t.Run(test.name, func(t *testing.T) {
					buf := append([]byte(nil), valid...)
					test.mutate(buf)
					entry, err := parseDarwinSocketFDInfo(buf, protocol.kind, INP_IPV4)
					if err != nil || entry != nil {
						t.Fatalf("unrelated socket must be skipped: entry=%+v err=%v", entry, err)
					}
				})
			}
			if entry, err := parseDarwinSocketFDInfo(valid, protocol.kind, INP_IPV6); err != nil || entry != nil {
				t.Fatalf("IPv4 record included in IPv6 query: entry=%+v err=%v", entry, err)
			}
		})
	}
}

func TestDarwinSocketIdentityMatchesLegacyABI(t *testing.T) {
	for _, protocol := range []struct {
		name         string
		tcp          bool
		kind         int
		legacyOffset int
	}{
		{"tcp", true, TCP, 152},
		{"udp", false, UDP, 148},
	} {
		t.Run(protocol.name, func(t *testing.T) {
			const identity = uint64(0x12345678abcdef01)
			want := darwinNetstatWant{SockAddr{net.IPv4(127, 0, 0, 1), 0x1234}, SockAddr{net.IPv4zero, 0}, 0}
			record := darwinPCBFixture(protocol.tcp, 1, want)
			binary.LittleEndian.PutUint64(record[protocol.legacyOffset:protocol.legacyOffset+8], identity)
			legacy, err := parseDarwinPCBRecords64(darwinPCBSnapshot(1, 1, record), protocol.kind, INP_IPV4)
			if err != nil || len(legacy) != 1 {
				t.Fatalf("legacy record: entries=%+v err=%v", legacy, err)
			}
			current, err := parseDarwinSocketFDInfo(darwinSocketFDInfoFixture(protocol.tcp, 1, want, identity), protocol.kind, INP_IPV4)
			if err != nil || current == nil {
				t.Fatalf("libproc record: entry=%+v err=%v", current, err)
			}
			if legacy[0].id != identity || current.id != identity {
				t.Fatalf("identity mismatch: legacy=%#x libproc=%#x want=%#x", legacy[0].id, current.id, identity)
			}
		})
	}
}

func TestDarwinSocketMergeUsesIdentityBeforeFiltering(t *testing.T) {
	old := darwinIdentifiedSocket(11, 1111, 1)
	fresh := darwinIdentifiedSocket(11, 1111, 4)
	twin := darwinIdentifiedSocket(22, 3333, 4)
	distinctTwin := darwinIdentifiedSocket(33, 3333, 4)
	timeWait := darwinIdentifiedSocket(44, 5555, 10)
	legacy := []darwinSocket{old, twin, timeWait}
	current := []darwinSocket{old, distinctTwin, fresh}
	calls := 0
	entries := mergeDarwinSockets(legacy, current, func(entry *SockTabEntry) bool {
		calls++
		if entry.State == 1 {
			t.Error("predicate observed the stale duplicate before current replacement")
		}
		return entry.State != 1
	})
	if calls != 4 {
		t.Fatalf("predicate called %d times, want once for each of four identities", calls)
	}
	wants := []darwinNetstatWant{
		{*fresh.LocalAddr, *fresh.RemoteAddr, 4},
		{*twin.LocalAddr, *twin.RemoteAddr, 4},
		{*timeWait.LocalAddr, *timeWait.RemoteAddr, 10},
		{*distinctTwin.LocalAddr, *distinctTwin.RemoteAddr, 4},
	}
	darwinPCBRequireEntries(t, entries, wants)
	if legacy[0].State != 1 {
		t.Fatal("merge mutated the supplied legacy snapshot")
	}
	calls = 0
	entries = mergeDarwinSockets(legacy, current, func(*SockTabEntry) bool { calls++; return false })
	if calls != 4 || len(entries) != 0 {
		t.Fatalf("reject-all predicate: calls=%d entries=%+v", calls, entries)
	}
	darwinPCBRequireEntries(t, mergeDarwinSockets(legacy, current, nil), wants)
}

func TestDarwinSocketMergeRetainsUnidentifiedSockets(t *testing.T) {
	unknown := darwinIdentifiedSocket(0, 3333, 4)
	entries := mergeDarwinSockets([]darwinSocket{unknown, unknown}, []darwinSocket{unknown}, NoopFilter)
	if len(entries) != 3 {
		t.Fatalf("zero identities must not collapse distinct sockets: got %d entries", len(entries))
	}
}

func TestDarwinProcListsDecodeOnlyCompleteUsableRecords(t *testing.T) {
	var pids []byte
	for _, pid := range []uint32{0, 1, 0x7fffffff, 0xffffffff, 42} {
		pids = binary.LittleEndian.AppendUint32(pids, pid)
	}
	gotPIDs, err := parseDarwinPIDs(pids)
	if err != nil || !slices.Equal(gotPIDs, []int32{1, 0x7fffffff, 42}) {
		t.Fatalf("PID decoding: got=%v err=%v", gotPIDs, err)
	}
	var fds []byte
	for _, record := range [][2]uint32{
		{0, 2},
		{4, 1},
		{5, 2},
		{0xffffffff, 2},
		{12, 3},
	} {
		fds = binary.LittleEndian.AppendUint32(fds, record[0])
		fds = binary.LittleEndian.AppendUint32(fds, record[1])
	}
	gotFDs, err := parseDarwinSocketFDs(fds)
	if err != nil || !slices.Equal(gotFDs, []int32{0, 5}) {
		t.Fatalf("socket descriptor decoding: got=%v err=%v", gotFDs, err)
	}
	for cut := 1; cut < 8; cut++ {
		if _, err := parseDarwinSocketFDs(fds[:cut]); err == nil {
			t.Errorf("partial eight-byte descriptor record accepted at length%d", cut)
		}
		if cut < 4 {
			if _, err := parseDarwinPIDs(pids[:cut]); err == nil {
				t.Errorf("partial four-byte PID record accepted at length%d", cut)
			}
		}
	}
	if empty, err := parseDarwinPIDs(nil); err != nil || len(empty) != 0 {
		t.Fatalf("empty PID list: entries=%v err=%v", empty, err)
	}
	if empty, err := parseDarwinSocketFDs(nil); err != nil || len(empty) != 0 {
		t.Fatalf("empty descriptor list: entries=%v err=%v", empty, err)
	}
}

func TestDarwinProcUnavailableDistinguishesChurnFromResourceErrors(t *testing.T) {
	for _, err := range []error{syscall.EPERM, syscall.EACCES, syscall.ESRCH, syscall.ENOENT, syscall.EBADF, syscall.EINVAL, syscall.ENOTSOCK} {
		if !darwinProcUnavailable(err) {
			t.Errorf("transient or inaccessible process/descriptor error %v not recognized", err)
		}
	}
	for _, err := range []error{nil, syscall.EIO, syscall.ENOMEM, errors.New("unexpected failure")} {
		if darwinProcUnavailable(err) {
			t.Errorf("unexpected resource error %v silently treated as vanished/inaccessible descriptor", err)
		}
	}
}

func darwinIdentifiedSocket(id uint64, port uint16, state SkState) darwinSocket {
	return darwinSocket{
		SockTabEntry: SockTabEntry{
			LocalAddr:  &SockAddr{IP: net.IPv4(127, 0, 0, 1), Port: port},
			RemoteAddr: &SockAddr{IP: net.IPv4(127, 0, 0, 1), Port: port + 1},
			State:      state,
		},
		id: id,
	}
}

// Literal offsets come from the independently probed Darwin socket_fdinfo ABI.
// The 32-bit port fields hold the network-order port in their low native16 bits.
func darwinSocketFDInfoFixture(tcp bool, family byte, want darwinNetstatWant, identity uint64) []byte {
	buf := make([]byte, 792)
	binary.LittleEndian.PutUint64(buf[160:168], identity)
	socketType, protocol, kind := uint32(2), uint32(17), uint32(1)
	if tcp {
		socketType, protocol, kind = 1, 6, 2
	}
	binary.LittleEndian.PutUint32(buf[176:180], socketType)
	binary.LittleEndian.PutUint32(buf[180:184], protocol)
	nativeFamily := uint32(2)
	if family == 2 {
		nativeFamily = 30
	}
	binary.LittleEndian.PutUint32(buf[184:188], nativeFamily)
	binary.LittleEndian.PutUint32(buf[256:260], kind)
	binary.BigEndian.PutUint16(buf[264:266], want.remote.Port)
	binary.BigEndian.PutUint16(buf[268:270], want.local.Port)
	buf[288] = family
	for _, addr := range []struct {
		offset int
		ip     net.IP
	}{
		{296, want.remote.IP},
		{312, want.local.IP},
	} {
		if family == 1 {
			for i := 0; i < 12; i++ {
				buf[addr.offset+i] = 0xa5
			}
			copy(buf[addr.offset+12:addr.offset+16], addr.ip.To4())
		} else {
			copy(buf[addr.offset:addr.offset+16], addr.ip.To16())
		}
	}
	if tcp {
		binary.LittleEndian.PutUint32(buf[344:348], uint32(want.state))
	}
	return buf
}
