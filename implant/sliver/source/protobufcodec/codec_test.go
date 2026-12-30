package protobufcodec

import (
	"bytes"
	"testing"

	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/sliverpb"
)

// These tests cover the shared contract of the upstream and static variants.
func TestRoundTripPreservesUnknownFields(t *testing.T) {
	want := &commonpb.File{Name: "sample", Data: []byte{0x00, 0xff, 0x7f}}
	data, err := Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	// An unknown varint field, number 100, with value 42.
	data = append(data, 0xa0, 0x06, 0x2a)
	got := new(commonpb.File)
	if err := Unmarshal(data, got); err != nil {
		t.Fatal(err)
	}
	if got.Name != want.Name || !bytes.Equal(got.Data, want.Data) {
		t.Fatalf("decoded file = %v", got)
	}
	forwarded, err := Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(forwarded, data) {
		t.Fatalf("forwarded bytes = %x, want %x", forwarded, data)
	}
}

func TestUnmarshalResetAndMerge(t *testing.T) {
	data, err := Marshal(&commonpb.File{Data: []byte{0xff}})
	if err != nil {
		t.Fatal(err)
	}
	reset := &commonpb.File{Name: "old", Data: []byte{0x01}}
	if err := Unmarshal(data, reset); err != nil {
		t.Fatal(err)
	}
	if reset.Name != "" || !bytes.Equal(reset.Data, []byte{0xff}) {
		t.Fatalf("reset decode = %v", reset)
	}
	merged := &commonpb.File{Name: "kept", Data: []byte{0x01}}
	if err := (UnmarshalOptions{Merge: true}).Unmarshal(data, merged); err != nil {
		t.Fatal(err)
	}
	if merged.Name != "kept" || !bytes.Equal(merged.Data, []byte{0xff}) {
		t.Fatalf("merged decode = %v", merged)
	}
}

func TestFileInfoSizeRoundTrip(t *testing.T) {
	for _, size := range []int64{0, -1, 1 << 40} {
		message := &sliverpb.FileInfo{Name: "sample"}
		SetFileInfoSize(message, size)
		data, err := Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		decoded := new(sliverpb.FileInfo)
		if err := Unmarshal(data, decoded); err != nil {
			t.Fatal(err)
		}
		if got := decoded.GetSize(); got != size {
			t.Fatalf("decoded size = %d, want %d", got, size)
		}
	}
}
