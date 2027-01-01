package transports

import (
	"bytes"
	"testing"

	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/sliverpb"
	"google.golang.org/protobuf/proto"
)

// The same tests run against upstream messages and staged static messages.
func TestImplantProtobufRoundTripPreservesUnknownFields(t *testing.T) {
	want := &commonpb.File{Name: "sample", Data: []byte{0x00, 0xff, 0x7f}}
	data, err := proto.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	// An unknown varint field, number 100, with value 42.
	data = append(data, 0xa0, 0x06, 0x2a)
	got := new(commonpb.File)
	if err := proto.Unmarshal(data, got); err != nil {
		t.Fatal(err)
	}
	if got.Name != want.Name || !bytes.Equal(got.Data, want.Data) {
		t.Fatalf("decoded file = %v", got)
	}
	forwarded, err := proto.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(forwarded, data) {
		t.Fatalf("forwarded bytes = %x, want %x", forwarded, data)
	}
}

func TestImplantProtobufUnmarshalResetAndMerge(t *testing.T) {
	data, err := proto.Marshal(&commonpb.File{Data: []byte{0xff}})
	if err != nil {
		t.Fatal(err)
	}
	reset := &commonpb.File{Name: "old", Data: []byte{0x01}}
	if err := proto.Unmarshal(data, reset); err != nil {
		t.Fatal(err)
	}
	if reset.Name != "" || !bytes.Equal(reset.Data, []byte{0xff}) {
		t.Fatalf("reset decode = %v", reset)
	}
	merged := &commonpb.File{Name: "kept", Data: []byte{0x01}}
	if err := (proto.UnmarshalOptions{Merge: true}).Unmarshal(data, merged); err != nil {
		t.Fatal(err)
	}
	if merged.Name != "kept" || !bytes.Equal(merged.Data, []byte{0xff}) {
		t.Fatalf("merged decode = %v", merged)
	}
}

func TestImplantProtobufFileInfoSizeRoundTrip(t *testing.T) {
	for _, size := range []int64{0, -1, 1 << 40} {
		messages := []*sliverpb.FileInfo{
			{Name: "literal", Size: size},
			{Name: "assigned"},
		}
		messages[1].Size = size
		for _, message := range messages {
			data, err := proto.Marshal(message)
			if err != nil {
				t.Fatal(err)
			}
			decoded := new(sliverpb.FileInfo)
			if err := proto.Unmarshal(data, decoded); err != nil {
				t.Fatal(err)
			}
			if decoded.Size != size || decoded.GetSize() != size {
				t.Fatalf("decoded size = %d, want %d", decoded.Size, size)
			}
		}
	}
}
