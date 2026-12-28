package netstat

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"syscall"
	"testing"
	"time"
)

func TestDarwinNetstatTCPStateValues(t *testing.T) {
	states := []struct {
		state SkState
		name  string
	}{
		{Closed, "CLOSED"}, {Listen, "LISTEN"}, {SynSent, "SYN_SENT"},
		{SynRecvd, "SYN_RCVD"}, {Established, "ESTABLISHED"}, {CloseWait, "CLOSE_WAIT"},
		{FinWait1, "FIN_WAIT_1"}, {Closing, "CLOSING"}, {LastAck, "LAST_ACK"},
		{FinWait2, "FIN_WAIT_2"}, {TimeWait, "TIME_WAIT"},
	}
	for value, state := range states {
		if state.state != SkState(value) {
			t.Errorf("%s constant = %d, want %d", state.name, state.state, value)
		}
		if got := SkState(value).String(); got != state.name {
			t.Errorf("state %d string = %q, want %q", value, got, state.name)
		}
	}
}

func TestDarwinNetstatLiveTCP4(t *testing.T) {
	darwinNetstatLiveTCP(t, "tcp4", net.IPv4(127, 0, 0, 1), TCPSocks, false)
}

func TestDarwinNetstatLiveUDP4(t *testing.T) {
	darwinNetstatLiveUDP(t, "udp4", net.IPv4(127, 0, 0, 1), UDPSocks, false)
}

func TestDarwinNetstatLiveTCP6(t *testing.T) {
	darwinNetstatLiveTCP(t, "tcp6", net.IPv6loopback, TCP6Socks, true)
}

func TestDarwinNetstatLiveUDP6(t *testing.T) {
	darwinNetstatLiveUDP(t, "udp6", net.IPv6loopback, UDP6Socks, true)
}

func TestDarwinNetstatLiveOtherProcess(t *testing.T) {
	fixture := darwinNetstatStartChild(t)
	ip := net.IPv4(127, 0, 0, 1)
	listen := SockAddr{IP: ip, Port: fixture.ListenPort}
	client := SockAddr{IP: ip, Port: fixture.ClientPort}
	wants := []darwinNetstatWant{
		{listen, SockAddr{IP: net.IPv4zero}, 1},
		{client, listen, 4},
		{listen, client, 4},
	}
	t.Run("tcp4", func(t *testing.T) {
		darwinNetstatAwait(t, TCPSocks, wants)
		darwinNetstatCheckFilter(t, TCPSocks, wants[1])
	})
	t.Run("udp4", func(t *testing.T) {
		udp := darwinNetstatWant{SockAddr{IP: ip, Port: fixture.UDPPort}, SockAddr{IP: net.IPv4zero}, 0}
		darwinNetstatAwait(t, UDPSocks, []darwinNetstatWant{udp})
		darwinNetstatCheckFilter(t, UDPSocks, udp)
	})
}

type darwinNetstatChildPorts struct {
	ListenPort uint16
	ClientPort uint16
	UDPPort    uint16
}

func darwinNetstatStartChild(t *testing.T) darwinNetstatChildPorts {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestDarwinNetstatChildFixture$", "-test.timeout=30s")
	cmd.Env = append(os.Environ(), "SLIVER_NETSTAT_TEST_CHILD=1")
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatalf("start fixture child: %v", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	t.Cleanup(func() {
		darwinNetstatStopChild(t, cmd.Process, stdin, exited, cancel)
	})
	var ports darwinNetstatChildPorts
	ready := make(chan error, 1)
	go func() { ready <- json.NewDecoder(stdout).Decode(&ports) }()
	select {
	case err := <-ready:
		if err != nil {
			t.Fatalf("read fixture readiness: %v", err)
		}
	case <-ctx.Done():
		t.Fatalf("fixture readiness: %v", ctx.Err())
	}
	if ports.ListenPort == 0 || ports.ClientPort == 0 || ports.UDPPort == 0 {
		t.Fatalf("fixture child returned invalid ports: %+v", ports)
	}
	return ports
}

func darwinNetstatStopChild(t *testing.T, process *os.Process, input io.Closer, exited <-chan error, cancel context.CancelFunc) {
	t.Helper()
	defer cancel()
	_ = input.Close()
	select {
	case err := <-exited:
		if err != nil {
			t.Errorf("fixture child: %v", err)
		}
	case <-time.After(3 * time.Second):
		_ = process.Kill()
		select {
		case <-exited:
		case <-time.After(3 * time.Second):
			t.Error("fixture child did not exit after kill")
		}
	}
}

func TestDarwinNetstatChildFixture(t *testing.T) {
	if os.Getenv("SLIVER_NETSTAT_TEST_CHILD") != "1" {
		t.Skip("fixture helper is invoked by TestDarwinNetstatLiveOtherProcess")
	}
	ip := net.IPv4(127, 0, 0, 1)
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: ip})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	if err := listener.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	client, err := net.DialTimeout("tcp4", listener.Addr().String(), 3*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	server, err := listener.AcceptTCP()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = server.Close() }()
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{IP: ip})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = udp.Close() }()
	ports := darwinNetstatChildPorts{
		ListenPort: uint16(listener.Addr().(*net.TCPAddr).Port),
		ClientPort: uint16(client.LocalAddr().(*net.TCPAddr).Port),
		UDPPort:    uint16(udp.LocalAddr().(*net.UDPAddr).Port),
	}
	if err := json.NewEncoder(os.Stdout).Encode(ports); err != nil {
		t.Fatal(err)
	}
	stopped := make(chan struct{})
	go func() {
		var request [1]byte
		_, _ = os.Stdin.Read(request[:])
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(20 * time.Second):
		t.Fatal("fixture parent did not release sockets")
	}
}

type darwinNetstatWant struct {
	local  SockAddr
	remote SockAddr
	state  SkState
}

func (want darwinNetstatWant) matches(entry *SockTabEntry) bool {
	return entry.LocalAddr != nil && entry.RemoteAddr != nil && entry.State == want.state &&
		entry.LocalAddr.IP.Equal(want.local.IP) && entry.LocalAddr.Port == want.local.Port &&
		entry.RemoteAddr.IP.Equal(want.remote.IP) && entry.RemoteAddr.Port == want.remote.Port
}

func darwinNetstatLiveTCP(t *testing.T, network string, ip net.IP, query func(AcceptFn) ([]SockTabEntry, error), optional bool) {
	t.Helper()
	listener, err := net.ListenTCP(network, &net.TCPAddr{IP: ip})
	if err != nil {
		darwinNetstatListenError(t, optional, err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if err := listener.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	client, err := (&net.Dialer{}).DialContext(ctx, network, listener.Addr().String())
	if err != nil {
		t.Fatalf("dial fixture: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	server, err := listener.AcceptTCP()
	if err != nil {
		t.Fatalf("accept fixture: %v", err)
	}
	t.Cleanup(func() { _ = server.Close() })
	local := client.LocalAddr().(*net.TCPAddr)
	remote := client.RemoteAddr().(*net.TCPAddr)
	unspecified := net.IPv4zero
	if network == "tcp6" {
		unspecified = net.IPv6unspecified
	}
	wants := []darwinNetstatWant{
		{SockAddr{IP: ip, Port: uint16(remote.Port)}, SockAddr{IP: unspecified}, 1},
		{SockAddr{IP: local.IP, Port: uint16(local.Port)}, SockAddr{IP: remote.IP, Port: uint16(remote.Port)}, 4},
		{SockAddr{IP: remote.IP, Port: uint16(remote.Port)}, SockAddr{IP: local.IP, Port: uint16(local.Port)}, 4},
	}
	darwinNetstatAwait(t, query, wants)
	darwinNetstatCheckFilter(t, query, wants[1])
}

func darwinNetstatLiveUDP(t *testing.T, network string, ip net.IP, query func(AcceptFn) ([]SockTabEntry, error), optional bool) {
	t.Helper()
	conn, err := net.ListenUDP(network, &net.UDPAddr{IP: ip})
	if err != nil {
		darwinNetstatListenError(t, optional, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	local := conn.LocalAddr().(*net.UDPAddr)
	unspecified := net.IPv4zero
	if network == "udp6" {
		unspecified = net.IPv6unspecified
	}
	want := darwinNetstatWant{SockAddr{IP: local.IP, Port: uint16(local.Port)}, SockAddr{IP: unspecified}, 0}
	darwinNetstatAwait(t, query, []darwinNetstatWant{want})
	darwinNetstatCheckFilter(t, query, want)
}

func darwinNetstatListenError(t *testing.T, optional bool, err error) {
	t.Helper()
	if optional && (errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EPROTONOSUPPORT) || errors.Is(err, syscall.EADDRNOTAVAIL)) {
		t.Skipf("IPv6 loopback unavailable: %v", err)
	}
	t.Fatalf("listen fixture: %v", err)
}

func darwinNetstatAwait(t *testing.T, query func(AcceptFn) ([]SockTabEntry, error), wants []darwinNetstatWant) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	var entries []SockTabEntry
	var lastErr error
	for {
		entries, lastErr = query(NoopFilter)
		allFound := lastErr == nil
		for _, want := range wants {
			found := false
			for i := range entries {
				if want.matches(&entries[i]) {
					found = true
					break
				}
			}
			allFound = allFound && found
		}
		if allFound {
			return
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	var relevant []string
	for _, entry := range entries {
		for _, want := range wants {
			if entry.LocalAddr != nil && entry.LocalAddr.Port == want.local.Port {
				relevant = append(relevant, fmt.Sprintf("local=%v remote=%v state=%d", entry.LocalAddr, entry.RemoteAddr, entry.State))
				break
			}
		}
	}
	t.Fatalf("fixture sockets missing: want=%+v, matching local ports=%v, total entries=%d, last error=%v", wants, relevant, len(entries), lastErr)
}

func darwinNetstatCheckFilter(t *testing.T, query func(AcceptFn) ([]SockTabEntry, error), want darwinNetstatWant) {
	t.Helper()
	called := false
	entries, err := query(func(entry *SockTabEntry) bool {
		called = true
		return want.matches(entry)
	})
	if err != nil {
		t.Fatalf("filtered snapshot: %v", err)
	}
	if !called || len(entries) != 1 || !want.matches(&entries[0]) {
		t.Fatalf("filter must return only exact owned socket: called=%t entries=%+v", called, entries)
	}
	entries, err = query(func(*SockTabEntry) bool { return false })
	if err != nil {
		t.Fatalf("reject-all snapshot: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("reject-all filter returned %d entries", len(entries))
	}
}

func TestDarwinPCBList64FramingAndSnapshotChurn(t *testing.T) {
	// Embedded implant sources are Go templates, so keep nested composite literal
	// opening braces on separate lines.
	for _, protocol := range []struct {
		name string
		tcp  bool
		kind int
	}{
		{"tcp", true, TCP},
		{"udp", false, UDP},
	} {
		t.Run(protocol.name, func(t *testing.T) {
			state := SkState(0)
			if protocol.tcp {
				state = 4
			}
			first := darwinNetstatWant{SockAddr{net.IPv4(192, 0, 2, 11), 0x1234}, SockAddr{net.IPv4(198, 51, 100, 12), 0xabcd}, state}
			last := darwinNetstatWant{SockAddr{net.IPv4(203, 0, 113, 21), 0x4321}, SockAddr{net.IPv4(192, 0, 2, 22), 0xdcba}, state}
			record := darwinPCBFixture(protocol.tcp, 1, first)
			padded := append(darwinPCBFixture(protocol.tcp, 1, first), make([]byte, 16)...)
			darwinPCBSetRecordLength(padded, protocol.tcp, uint64(len(padded)))
			for _, test := range []struct {
				name string
				buf  []byte
				want []darwinNetstatWant
			}{
				{"zero count header only", darwinPCBHeader(0, 7, 9), nil},
				{"count without emitted rows", darwinPCBSnapshot(3, 0), nil},
				{"exactly one row", darwinPCBSnapshot(1, 1, record), []darwinNetstatWant{first}},
				{"first and last rows", darwinPCBSnapshot(2, 2, record, darwinPCBFixture(protocol.tcp, 1, last)), []darwinNetstatWant{first, last}},
				{"count smaller than rows", darwinPCBSnapshot(1, 1, record, darwinPCBFixture(protocol.tcp, 1, last)), []darwinNetstatWant{first, last}},
				{"count larger than rows", darwinPCBSnapshot(^uint32(0), 1, record), []darwinNetstatWant{first}},
				{"zero advisory count with rows", darwinPCBSnapshot(0, 0, record), []darwinNetstatWant{first}},
				{"record has extended tail", darwinPCBSnapshot(2, 2, padded, darwinPCBFixture(protocol.tcp, 1, last)), []darwinNetstatWant{first, last}},
			} {
				t.Run(test.name, func(t *testing.T) {
					entries, err := parseDarwinPCBList64(test.buf, protocol.kind, INP_IPV4, NoopFilter)
					if err != nil {
						t.Fatal(err)
					}
					darwinPCBRequireEntries(t, entries, test.want)
				})
			}
			t.Run("snapshot generation changed", func(t *testing.T) {
				buf := darwinPCBSnapshot(8, 3, record)
				trailer := buf[len(buf)-24:]
				binary.LittleEndian.PutUint64(trailer[8:16], 99)
				binary.LittleEndian.PutUint64(trailer[16:24], 101)
				entries, err := parseDarwinPCBList64(buf, protocol.kind, INP_IPV4, NoopFilter)
				if err != nil {
					t.Fatalf("socket churn must not discard a complete record: %v", err)
				}
				darwinPCBRequireEntries(t, entries, []darwinNetstatWant{first})
			})
		})
	}
}

func TestDarwinPCBList64AddressFamiliesAndFilters(t *testing.T) {
	for _, protocol := range []struct {
		name string
		tcp  bool
		kind int
	}{
		{"tcp", true, TCP},
		{"udp", false, UDP},
	} {
		t.Run(protocol.name, func(t *testing.T) {
			v4 := darwinNetstatWant{SockAddr{net.IPv4(192, 0, 2, 5), 0x1234}, SockAddr{net.IPv4(198, 51, 100, 7), 0xabcd}, 0}
			v6 := darwinNetstatWant{SockAddr{net.ParseIP("2001:db8:1::1234"), 0x2345}, SockAddr{net.ParseIP("2001:db8:2::abcd"), 0xbcde}, 0}
			last := darwinNetstatWant{SockAddr{net.IPv4(203, 0, 113, 8), 0x3456}, SockAddr{net.IPv4(192, 0, 2, 9), 0xcdef}, 0}
			if protocol.tcp {
				v4.state, v6.state, last.state = 4, 10, 1
			}
			buf := darwinPCBSnapshot(3, 3, darwinPCBFixture(protocol.tcp, 1, v4), darwinPCBFixture(protocol.tcp, 2, v6), darwinPCBFixture(protocol.tcp, 1, last))
			for _, family := range []struct {
				version uint8
				want    []darwinNetstatWant
			}{
				{INP_IPV4, []darwinNetstatWant{v4, last}},
				{INP_IPV6, []darwinNetstatWant{v6}},
			} {
				entries, err := parseDarwinPCBList64(buf, protocol.kind, family.version, NoopFilter)
				if err != nil {
					t.Fatal(err)
				}
				darwinPCBRequireEntries(t, entries, family.want)
			}
			calls := 0
			entries, err := parseDarwinPCBList64(buf, protocol.kind, INP_IPV4, func(entry *SockTabEntry) bool {
				calls++
				return last.matches(entry)
			})
			if err != nil || calls != 2 {
				t.Fatalf("family filter must precede AcceptFn: calls=%d err=%v", calls, err)
			}
			darwinPCBRequireEntries(t, entries, []darwinNetstatWant{last})
			entries, err = parseDarwinPCBList64(buf, protocol.kind, INP_IPV4, func(*SockTabEntry) bool { return false })
			if err != nil || len(entries) != 0 {
				t.Fatalf("reject-all filter: entries=%+v err=%v", entries, err)
			}
			entries, err = parseDarwinPCBList64(buf, protocol.kind, INP_IPV6, nil)
			if err != nil {
				t.Fatal(err)
			}
			darwinPCBRequireEntries(t, entries, []darwinNetstatWant{v6})
			clear(buf)
			darwinPCBRequireEntries(t, entries, []darwinNetstatWant{v6})
		})
	}
}

func TestDarwinPCBList64RejectsMalformedSnapshots(t *testing.T) {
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
			record := darwinPCBFixture(protocol.tcp, 1, want)
			valid := darwinPCBSnapshot(1, 1, record)
			for cut := 0; cut < len(valid); cut++ {
				if _, err := parseDarwinPCBList64(valid[:cut], protocol.kind, INP_IPV4, NoopFilter); err == nil {
					t.Fatalf("truncated snapshot prefix %d/%d accepted", cut, len(valid))
				}
			}
			for _, test := range []struct {
				name   string
				mutate func([]byte)
			}{
				{"zero header length", func(buf []byte) { binary.LittleEndian.PutUint32(buf[:4], 0) }},
				{"short header length", func(buf []byte) { binary.LittleEndian.PutUint32(buf[:4], 16) }},
				{"header length overruns buffer", func(buf []byte) { binary.LittleEndian.PutUint32(buf[:4], ^uint32(0)) }},
				{"zero record length", func(buf []byte) { darwinPCBSetRecordLength(buf[24:], protocol.tcp, 0) }},
				{"short record length", func(buf []byte) { darwinPCBSetRecordLength(buf[24:], protocol.tcp, uint64(len(record)-1)) }},
				{"record length overruns buffer", func(buf []byte) { darwinPCBSetRecordLength(buf[24:], protocol.tcp, ^uint64(0)) }},
				{"zero trailer length", func(buf []byte) { binary.LittleEndian.PutUint32(buf[len(buf)-24:], 0) }},
				{"short trailer length", func(buf []byte) { binary.LittleEndian.PutUint32(buf[len(buf)-24:], 16) }},
				{"oversized trailer length", func(buf []byte) { binary.LittleEndian.PutUint32(buf[len(buf)-24:], 25) }},
			} {
				t.Run(test.name, func(t *testing.T) {
					buf := append([]byte(nil), valid...)
					test.mutate(buf)
					if entries, err := parseDarwinPCBList64(buf, protocol.kind, INP_IPV4, NoopFilter); err == nil {
						t.Fatalf("malformed snapshot accepted: %+v", entries)
					}
				})
			}
			if _, err := parseDarwinPCBList64(append(valid, 0), protocol.kind, INP_IPV4, NoopFilter); err == nil {
				t.Fatal("data after trailer accepted")
			}
			if !protocol.tcp {
				buf := append([]byte(nil), valid...)
				binary.LittleEndian.PutUint64(buf[24:32], 1<<32|260)
				if _, err := parseDarwinPCBList64(buf, UDP, INP_IPV4, NoopFilter); err == nil {
					t.Fatal("UDP record length high32 bits ignored")
				}
			}
		})
	}
	for _, state := range []uint32{11, ^uint32(0)} {
		want := darwinNetstatWant{SockAddr{net.IPv4(127, 0, 0, 1), 12345}, SockAddr{net.IPv4zero, 0}, 0}
		record := darwinPCBFixture(true, 1, want)
		binary.LittleEndian.PutUint32(record[292:296], state)
		if _, err := parseDarwinPCBList64(darwinPCBSnapshot(1, 1, record), TCP, INP_IPV4, NoopFilter); err == nil {
			t.Errorf("invalid TCP state %d accepted", state)
		}
	}
}

func darwinPCBRequireEntries(t *testing.T, entries []SockTabEntry, wants []darwinNetstatWant) {
	t.Helper()
	if len(entries) != len(wants) {
		t.Fatalf("got %d entries, want %d: %+v", len(entries), len(wants), entries)
	}
	for i, want := range wants {
		if !want.matches(&entries[i]) {
			t.Errorf("entry %d: got local=%v remote=%v state=%d, want %+v", i, entries[i].LocalAddr, entries[i].RemoteAddr, entries[i].State, want)
		}
	}
}

func darwinPCBHeader(count uint32, generation, socketGeneration uint64) []byte {
	header := make([]byte, 24)
	binary.LittleEndian.PutUint32(header[0:4], 24)
	binary.LittleEndian.PutUint32(header[4:8], count)
	binary.LittleEndian.PutUint64(header[8:16], generation)
	binary.LittleEndian.PutUint64(header[16:24], socketGeneration)
	return header
}

func darwinPCBSnapshot(initialCount, finalCount uint32, records ...[]byte) []byte {
	buf := darwinPCBHeader(initialCount, 7, 9)
	for _, record := range records {
		buf = append(buf, record...)
	}
	return append(buf, darwinPCBHeader(finalCount, 7, 9)...)
}

// Encode the independently SDK-verified pack(4) ABI, without production structs.
// TCP's embedded xi_len remains zero in XNU; only its outer xt_len is set.
func darwinPCBFixture(tcp bool, family byte, want darwinNetstatWant) []byte {
	size, inpOffset := 260, 0
	if tcp {
		size, inpOffset = 472, 4
	}
	record := make([]byte, size)
	darwinPCBSetRecordLength(record, tcp, uint64(size))
	binary.BigEndian.PutUint16(record[inpOffset+16:inpOffset+18], want.remote.Port)
	binary.BigEndian.PutUint16(record[inpOffset+18:inpOffset+20], want.local.Port)
	record[inpOffset+92] = family
	for _, addr := range []struct {
		offset int
		ip     net.IP
	}{
		{inpOffset + 96, want.remote.IP},
		{inpOffset + 112, want.local.IP},
	} {
		if family == 1 {
			for i := 0; i < 12; i++ {
				record[addr.offset+i] = 0xa5
			}
			copy(record[addr.offset+12:addr.offset+16], addr.ip.To4())
		} else {
			copy(record[addr.offset:addr.offset+16], addr.ip.To16())
		}
	}
	if tcp {
		binary.LittleEndian.PutUint32(record[292:296], uint32(want.state))
	}
	return record
}

func darwinPCBSetRecordLength(record []byte, tcp bool, length uint64) {
	if tcp {
		binary.LittleEndian.PutUint32(record[:4], uint32(length))
	} else {
		binary.LittleEndian.PutUint64(record[:8], length)
	}
}

func parseDarwinPCBList64(buf []byte, transport int, version uint8, accept AcceptFn) ([]SockTabEntry, error) {
	records, err := parseDarwinPCBRecords64(buf, transport, version)
	if err != nil {
		return nil, err
	}
	return mergeDarwinSockets(records, nil, accept), nil
}
