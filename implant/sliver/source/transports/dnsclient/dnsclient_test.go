package dnsclient

/*
	Sliver Implant Framework
	Copyright (C) 2021  Bishop Fox

	This program is free software: you can redistribute it and/or modify
	it under the terms of the GNU General Public License as published by
	the Free Software Foundation, either version 3 of the License, or
	(at your option) any later version.

	This program is distributed in the hope that it will be useful,
	but WITHOUT ANY WARRANTY; without even the implied warranty of
	MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
	GNU General Public License for more details.

	You should have received a copy of the GNU General Public License
	along with this program.  If not, see <https://www.gnu.org/licenses/>.
*/

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	insecureRand "math/rand"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bishopfox/sliver/implant/sliver/source/encoders"
	"github.com/bishopfox/sliver/protobuf/dnspb"
	"google.golang.org/protobuf/proto"
)

type errorEncoder struct {
	err error
}

func (e errorEncoder) Encode([]byte) ([]byte, error) {
	return nil, e.err
}

func (e errorEncoder) Decode([]byte) ([]byte, error) {
	return nil, e.err
}

const (
	// Do not change these without updating the tests
	parent1        = ".1.example.com."
	parent2        = ".something-longer.example.com."
	parent3        = ".something-even-longer.example.computer."
	base32Alphabet = "ab1c2d3e4f5g6h7j8k9m0npqrtuvwxyz"
)

var (
	// Max NS subdomain + Max Domain + Max TLD = 153 chars
	parentMax = fmt.Sprintf(".%s.%s.%s.", strings.Repeat("a", 63), strings.Repeat("b", 63), strings.Repeat("c", 24))

	opts = &DNSOptions{
		QueryTimeout:       time.Duration(time.Second * 3),
		RetryWait:          time.Duration(time.Second * 3),
		RetryCount:         1,
		WorkersPerResolver: 1,
	}
)

func TestMain(m *testing.M) {
	log.SetOutput(os.Stdout)
	os.Exit(m.Run())
}

func randomDataRandomSize(maxSize int) []byte {
	buf := make([]byte, insecureRand.Intn(maxSize))
	rand.Read(buf)
	return buf
}

func randomData(size int) []byte {
	buf := make([]byte, size)
	rand.Read(buf)
	return buf
}

func TestImplantProtobufDNSMessageSizeRoundTrip(t *testing.T) {
	for _, size := range []uint32{0, 1, 1 << 31, ^uint32(0)} {
		messages := []*dnspb.DNSMessage{
			{Size: size},
			{},
		}
		messages[1].Size = size
		for _, message := range messages {
			data, err := proto.Marshal(message)
			if err != nil {
				t.Fatal(err)
			}
			decoded := new(dnspb.DNSMessage)
			if err := proto.Unmarshal(data, decoded); err != nil {
				t.Fatal(err)
			}
			if decoded.Size != size || decoded.GetSize() != size {
				t.Fatalf("decoded size = %d, want %d", decoded.Size, size)
			}
		}
	}
}

func isBase32String(value string) bool {
	for i := 0; i < len(value); i++ {
		if strings.IndexByte(base32Alphabet, value[i]) == -1 {
			return false
		}
	}
	return true
}

type initSequenceResolver struct {
	responses [][]byte
	index     int
}

func (r *initSequenceResolver) Address() string {
	return "init-sequence"
}

func (r *initSequenceResolver) A(domain string) ([]byte, time.Duration, error) {
	return nil, 0, nil
}

func (r *initSequenceResolver) AAAA(domain string) ([]byte, time.Duration, error) {
	return nil, 0, nil
}

func (r *initSequenceResolver) TXT(domain string) ([]byte, time.Duration, error) {
	if r.index >= len(r.responses) {
		return nil, 0, nil
	}
	resp := r.responses[r.index]
	r.index++
	return resp, 0, nil
}

func TestSplitBufferBase32(t *testing.T) {

	t.Logf("Testing with client1")
	client1 := NewDNSClient(parent1, opts)
	testData := randomData(2048)
	clientSplitBuffer(t, client1, encoders.Base32Encoder{}, testData)

	t.Logf("Testing with client2")
	client2 := NewDNSClient(parent2, opts)
	testData2 := randomData(2048)
	clientSplitBuffer(t, client2, encoders.Base32Encoder{}, testData2)

	t.Logf("Testing with client3")
	client3 := NewDNSClient(parent3, opts)
	testData3 := randomData(2048)
	clientSplitBuffer(t, client3, encoders.Base32Encoder{}, testData3)

	t.Logf("Testing with client max")
	clientMax := NewDNSClient(parentMax, opts)
	testDataMax := randomData(2048)
	clientSplitBuffer(t, clientMax, encoders.Base32Encoder{}, testDataMax)

	t.Logf("Testing all clients with randomly sized data")
	for _, client := range []*SliverDNSClient{client1, client2, client3} {
		for count := 0; count < 10; count++ {
			testData := randomDataRandomSize(2 * 1024 * 1024)
			clientSplitBuffer(t, client, encoders.Base32Encoder{}, testData)
		}
	}
}

func TestSplitBufferVarintBoundary(t *testing.T) {
	// At this parent length, growing msg.Data from 127 to 128 bytes makes the
	// encoded protobuf jump from 215 to 218 bytes while only 217 bytes fit.
	// SplitBuffer must step back before joining the encoded data to the parent.
	parent := fmt.Sprintf(".%s.example.com.", strings.Repeat("x", 19))
	client := NewDNSClient(parent, opts)
	if client.subdataSpace != 217 {
		t.Fatalf("Unexpected subdata space for parent %s: %d", parent, client.subdataSpace)
	}
	clientSplitBuffer(t, client, encoders.Base32Encoder{}, randomData(256))
}

func TestSplitBufferErrors(t *testing.T) {
	client := NewDNSClient(parent1, opts)
	if _, err := client.SplitBuffer(nil, encoders.Base32Encoder{}, []byte{1}); !errors.Is(err, ErrInvalidMsg) {
		t.Fatalf("Expected %s, got %v", ErrInvalidMsg, err)
	}

	encodeErr := errors.New("encode failed")
	msg := &dnspb.DNSMessage{Type: dnspb.DNSMessageType_DATA_FROM_IMPLANT, Size: 1}
	if _, err := client.SplitBuffer(msg, errorEncoder{err: encodeErr}, []byte{1}); !errors.Is(err, encodeErr) {
		t.Fatalf("Expected %s, got %v", encodeErr, err)
	}

	// Leave one encoded byte of space so no non-empty protobuf can fit.
	client = NewDNSClient("."+strings.Repeat("a", 250)+".", opts)
	if client.subdataSpace != 1 {
		t.Fatalf("Unexpected subdata space: %d", client.subdataSpace)
	}
	if _, err := client.SplitBuffer(msg, encoders.Base32Encoder{}, []byte{1}); !errors.Is(err, errMsgTooLong) {
		t.Fatalf("Expected %s, got %v", errMsgTooLong, err)
	}
}

func TestSplitBufferDomainConstraints(t *testing.T) {
	client := NewDNSClient(parent1, opts)
	testData := randomData(8192)
	msg := &dnspb.DNSMessage{
		Type: dnspb.DNSMessageType_DATA_FROM_IMPLANT,
		Size: uint32(len(testData)),
	}
	domains, err := client.SplitBuffer(msg, encoders.Base32Encoder{}, testData)
	if err != nil {
		t.Fatalf("Unexpected error splitting buffer: %s", err)
	}
	for _, domain := range domains {
		if !strings.HasSuffix(domain, parent1) {
			t.Fatalf("Domain missing parent suffix: %s", domain)
		}
		if len(domain) > 254 {
			t.Fatalf("Domain exceeds DNS length limit: %d", len(domain))
		}
		subdata := strings.TrimSuffix(domain, parent1)
		if !isBase32String(strings.ReplaceAll(subdata, ".", "")) {
			t.Fatalf("Subdata contains non-base32 characters: %s", subdata)
		}
		for _, label := range strings.Split(subdata, ".") {
			if len(label) > 63 {
				t.Fatalf("Label exceeds 63 chars: %s", label)
			}
		}
	}
}

func TestSendInitAllowsEmptyResponses(t *testing.T) {
	client := NewDNSClient(parent1, opts)
	testData := randomData(4096)
	msg := &dnspb.DNSMessage{
		Type: dnspb.DNSMessageType_INIT,
		ID:   1,
		Size: uint32(len(testData)),
	}
	domains, err := client.SplitBuffer(msg, encoders.Base32Encoder{}, testData)
	if err != nil {
		t.Fatalf("Unexpected error splitting buffer: %s", err)
	}
	if len(domains) < 2 {
		t.Fatalf("expected multiple subdata domains, got %d", len(domains))
	}

	expected := []byte{1, 2, 3, 4}
	responses := make([][]byte, len(domains))
	responses[len(responses)-1] = expected
	resolver := &initSequenceResolver{responses: responses}

	resp, err := client.sendInit(resolver, encoders.Base32Encoder{}, msg, testData)
	if err != nil {
		t.Fatalf("sendInit failed: %s", err)
	}
	if !bytes.Equal(resp, expected) {
		t.Fatalf("unexpected init response: %v", resp)
	}
	if resolver.index != len(domains) {
		t.Fatalf("expected %d resolver calls, got %d", len(domains), resolver.index)
	}
}

type bootstrapResolver struct {
	parent     string
	data       []byte
	failAt     uint32
	failOnce   bool
	wrongStart bool
	shortChunk bool
	queries    int
	aaaa       int
	txt        int
}

func (r *bootstrapResolver) Address() string                         { return "bootstrap-test" }
func (r *bootstrapResolver) A(string) ([]byte, time.Duration, error) { return nil, 0, nil }
func (r *bootstrapResolver) AAAA(domain string) ([]byte, time.Duration, error) {
	r.aaaa++
	return r.read(domain)
}
func (r *bootstrapResolver) TXT(domain string) ([]byte, time.Duration, error) {
	r.txt++
	return r.read(domain)
}
func (r *bootstrapResolver) read(domain string) ([]byte, time.Duration, error) {
	r.queries++
	encoded := strings.ReplaceAll(strings.TrimSuffix(domain, r.parent), ".", "")
	raw, err := encoders.Base32Encoder{}.Decode([]byte(encoded))
	if err != nil {
		return nil, 0, err
	}
	msg := &dnspb.DNSMessage{}
	if err := proto.Unmarshal(raw, msg); err != nil {
		return nil, 0, err
	}
	if msg.Type != dnspb.DNSMessageType_DATA_TO_IMPLANT || msg.Stop <= msg.Start || msg.Stop > uint32(len(r.data)) || msg.Stop-msg.Start > 192 {
		return nil, 0, ErrInvalidResponse
	}
	if r.failOnce && msg.Start >= r.failAt {
		r.failOnce = false
		return nil, 0, ErrTimeout
	}
	chunk := &dnspb.DNSMessage{Start: msg.Start, Data: r.data[msg.Start:msg.Stop]}
	if r.wrongStart {
		chunk.Start++
	}
	if r.shortChunk {
		chunk.Data = chunk.Data[:len(chunk.Data)-1]
	}
	data, err := proto.Marshal(chunk)
	return data, 0, err
}

func TestReadBootstrapFragmentedResponse(t *testing.T) {
	for _, noTXT := range []bool{false, true} {
		t.Run(fmt.Sprintf("AAAA=%t", noTXT), func(t *testing.T) {
			client := NewDNSClient(parent1, opts)
			client.dnsSessionID = 42
			client.noTXT = noTXT
			data := randomData(3500)
			manifest, err := proto.Marshal(&dnspb.DNSMessage{Type: dnspb.DNSMessageType_MANIFEST, ID: 0x0100002a, Size: uint32(len(data))})
			if err != nil {
				t.Fatal(err)
			}
			resolver := &bootstrapResolver{parent: parent1, data: data, failAt: 1000, failOnce: true}
			if _, _, err := client.readBootstrap(resolver, manifest); err != ErrTimeout {
				t.Fatalf("expected dropped fragment error, got %v", err)
			}
			got, id, err := client.readBootstrap(resolver, manifest)
			if err != nil || id != 0x0100002a || !bytes.Equal(got, data) {
				t.Fatalf("retried bootstrap: id=%x, error=%v, equal=%t", id, err, bytes.Equal(got, data))
			}
			if resolver.queries < 20 || (noTXT && resolver.txt != 0) || (!noTXT && resolver.aaaa != 0) {
				t.Fatal("incorrect bootstrap fragmentation or query type")
			}
		})
	}
}

func TestReadBootstrapRejectsInvalidManifestAndChunks(t *testing.T) {
	client := NewDNSClient(parent1, opts)
	client.dnsSessionID = 42
	resolver := &bootstrapResolver{parent: parent1, data: randomData(3500)}
	for _, manifest := range []*dnspb.DNSMessage{
		{Type: dnspb.DNSMessageType_INIT, ID: 42, Size: 3500},
		{Type: dnspb.DNSMessageType_MANIFEST, ID: 43, Size: 3500},
		{Type: dnspb.DNSMessageType_MANIFEST, ID: 42},
		{Type: dnspb.DNSMessageType_MANIFEST, ID: 42, Size: maxBootstrapSize + 1},
		{Type: dnspb.DNSMessageType_MANIFEST, ID: 42, Size: 3500, Data: []byte{1}},
	} {
		data, err := proto.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := client.readBootstrap(resolver, data); err == nil {
			t.Fatalf("accepted invalid manifest %v", manifest)
		}
	}
	if resolver.queries != 0 {
		t.Fatal("requested chunks for invalid manifest")
	}
	manifest, err := proto.Marshal(&dnspb.DNSMessage{Type: dnspb.DNSMessageType_MANIFEST, ID: 42, Size: 3500})
	if err != nil {
		t.Fatal(err)
	}
	resolver.wrongStart = true
	if _, _, err := client.readBootstrap(resolver, manifest); err == nil {
		t.Fatal("accepted misplaced chunk")
	}
	resolver.wrongStart = false
	resolver.shortChunk = true
	if _, _, err := client.readBootstrap(resolver, manifest); err == nil {
		t.Fatal("accepted missing chunk bytes")
	}
}

func clientSplitBuffer(t *testing.T, client *SliverDNSClient, encoder encoders.Encoder, testData []byte) {
	msg := &dnspb.DNSMessage{
		Type: dnspb.DNSMessageType_DATA_FROM_IMPLANT,
		Size: uint32(len(testData)),
	}
	domains, err := client.SplitBuffer(msg, encoder, testData)
	if err != nil {
		t.Fatalf("Unexpected error splitting buffer: %s", err)
	}
	t.Logf("Domains: %v", domains)
	allData := []byte{}
	for _, domain := range domains {
		subdata := strings.TrimSuffix(domain, client.parent)
		subdata = strings.ReplaceAll(subdata, ".", "")
		data, err := encoder.Decode([]byte(subdata))
		if err != nil {
			t.Fatalf("Unexpected error decoding subdata: %s", err)
		}
		msg := &dnspb.DNSMessage{}
		err = proto.Unmarshal(data, msg)
		if err != nil {
			t.Fatalf("Unexpected error un-marshaling subdata: %s", err)
		}
		allData = append(allData, msg.Data...)
	}
	if !bytes.Equal(allData, testData) {
		t.Fatalf("Unexpected data returned from splitting buffer\nSample: %v\nData: %v\n", testData, allData)
	}
}

func TestRandomDNSSessionID(t *testing.T) {
	client := NewDNSClient(parent1, opts)
	sid, err := client.randomDNSSessionID()
	if err != nil {
		t.Fatalf("Unexpected randomDNSSessionID error: %s", err)
	}
	if sid == 0 {
		t.Fatal("expected non-zero dns session id")
	}
	if (sid & ^uint32(sessionIDBitMask)) != 0 {
		t.Fatalf("expected 24-bit session id, got: 0x%08x", sid)
	}
}

func TestPollAndClearMsgRoundTrip(t *testing.T) {
	client := NewDNSClient(parent1, opts)
	client.dnsSessionID = 42
	pollEncoded, err := client.pollMsg()
	if err != nil {
		t.Fatalf("Unexpected pollMsg error: %s", err)
	}
	clearEncoded, err := client.clearMsg(99)
	if err != nil {
		t.Fatalf("Unexpected clearMsg error: %s", err)
	}
	for _, test := range []struct {
		name       string
		encoded    string
		wantType   dnspb.DNSMessageType
		wantID     uint32
		wantDataSz int
	}{
		{name: "poll", encoded: pollEncoded, wantType: dnspb.DNSMessageType_POLL, wantID: 42, wantDataSz: 8},
		{name: "clear", encoded: clearEncoded, wantType: dnspb.DNSMessageType_CLEAR, wantID: 99, wantDataSz: 8},
	} {
		if !isBase32String(test.encoded) {
			t.Fatalf("%s contains non-base32 characters: %s", test.name, test.encoded)
		}
		raw, err := encoders.Base32Encoder{}.Decode([]byte(test.encoded))
		if err != nil {
			t.Fatalf("%s decode error: %s", test.name, err)
		}
		msg := &dnspb.DNSMessage{}
		if err := proto.Unmarshal(raw, msg); err != nil {
			t.Fatalf("%s unmarshal error: %s", test.name, err)
		}
		if msg.Type != test.wantType {
			t.Fatalf("%s type mismatch: %v", test.name, msg.Type)
		}
		if msg.ID != test.wantID {
			t.Fatalf("%s id mismatch: %d", test.name, msg.ID)
		}
		if len(msg.Data) != test.wantDataSz {
			t.Fatalf("%s data length mismatch: %d", test.name, len(msg.Data))
		}
	}
}

func TestSubdataSpace(t *testing.T) {

	// 1.example.com. (14 chars parent, 240 chars subdata)
	// Grand Total: 254 chars
	//       parent |  subdata with '.'    | subdata without '.'
	// 254 -   15   -  [64 - 64 - 64 - 47] = 63 + 63 + 63 + 46 (235)
	// expected value is thus 235 (max chars without '.'), rounded down if applicable
	client1 := NewDNSClient(parent1, opts)
	if client1.subdataSpace != 235 {
		t.Fatalf("Unexpected subdata space for parent %s: %d", parent1, client1.subdataSpace)
	}

	// .something-longer.example.com. (30 chars parent, 224 chars subdata)
	// Grand Total: 254 chars
	//       parent |  subdata with '.'    | subdata without '.'
	// 254 -   30   -  [64 - 64 - 64 - 32] = 63 + 63 + 63 + 31 (220)
	// expected value is thus 235 (max chars without '.'), rounded down if applicable
	client2 := NewDNSClient(parent2, opts)
	if client2.subdataSpace != 220 {
		t.Fatalf("Unexpected subdata space for parent %s: %d", parent2, client2.subdataSpace)
	}

	// .something-even-longer.example.computer. (40 chars parent, 214 chars subdata)
	// Grand Total: 254 chars
	//       parent |  subdata with '.'    | subdata without '.'
	// 254 -   40   -  [64 - 64 - 64 - 22] = 63 + 63 + 63 + 21 (210)
	// expected value is thus 235 (max chars without '.'), rounded down if applicable
	client3 := NewDNSClient(parent3, opts)
	if client3.subdataSpace != 210 {
		t.Fatalf("Unexpected subdata space for parent %s: %d", parent3, client3.subdataSpace)
	}

	// "maxParent" (154 chars parent, 100 chars subdata)
	// Grand Total: 254 chars
	//       parent  |  subdata with '.'    | subdata without '.'
	// 254 -   154   -  [64 - 36]           = 63 + 35 (98)
	// expected value is thus 98 (max chars without '.'), rounded down if applicable
	clientMax := NewDNSClient(parentMax, opts)
	if clientMax.subdataSpace != 98 {
		t.Fatalf("Unexpected subdata space for parent %s: %d", parentMax, clientMax.subdataSpace)
	}
}

func TestJoinSubdata(t *testing.T) {
	subdata := strings.Repeat("1234567890", 9) // 90 chars

	client1 := NewDNSClient(parent1, opts)
	domain, err := client1.joinSubdataToParent(subdata)
	if err != nil {
		t.Fatalf("Error joining subdata to parent: %s", err)
	}
	if domain != "123456789012345678901234567890123456789012345678901234567890123.456789012345678901234567890.1.example.com." {
		t.Fatalf("Unexpected domain value: %s", domain)
	}

	client2 := NewDNSClient(parent2, opts)
	domain, err = client2.joinSubdataToParent(subdata)
	if err != nil {
		t.Fatalf("Error joining subdata to parent: %s", err)
	}
	if domain != "123456789012345678901234567890123456789012345678901234567890123.456789012345678901234567890.something-longer.example.com." {
		t.Fatalf("Unexpected domain value: %s", domain)
	}

	client3 := NewDNSClient(parent3, opts)
	domain, err = client3.joinSubdataToParent(subdata)
	if err != nil {
		t.Fatalf("Error joining subdata to parent: %s", err)
	}
	if domain != "123456789012345678901234567890123456789012345678901234567890123.456789012345678901234567890.something-even-longer.example.computer." {
		t.Fatalf("Unexpected domain value: %s", domain)
	}

	clientMax := NewDNSClient(parentMax, opts)
	domain, err = clientMax.joinSubdataToParent(subdata)
	if err != nil {
		t.Fatalf("Error joining subdata to parent: %s", err)
	}
	if domain != fmt.Sprintf("123456789012345678901234567890123456789012345678901234567890123.456789012345678901234567890%s", parentMax) {
		t.Fatalf("Unexpected domain value: %s", domain)
	}

	subdataTooLong := strings.Repeat("1234567890", 10)
	_, err = clientMax.joinSubdataToParent(subdataTooLong)
	if err != errMsgTooLong {
		t.Fatalf("Expected error: %s", errMsgTooLong)
	}
}
