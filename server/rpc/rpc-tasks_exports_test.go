package rpc

import (
	"context"
	"encoding/binary"
	"testing"

	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/sliverpb"
	"github.com/bishopfox/sliver/server/core"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// exportNameTestDLL is an inert PE with one named export; it is only parsed.
func exportNameTestDLL() []byte {
	data := make([]byte, 1024)
	put16 := func(offset int, value uint16) { binary.LittleEndian.PutUint16(data[offset:], value) }
	put32 := func(offset int, value uint32) { binary.LittleEndian.PutUint32(data[offset:], value) }
	put16(0, 0x5a4d)
	put32(0x3c, 0x80)
	copy(data[0x80:], "PE\x00\x00")
	put16(0x84, 0x8664) // AMD64
	put16(0x86, 1)      // One section
	put16(0x94, 240)    // Optional header size
	put16(0x96, 0x2022)
	put16(0x98, 0x20b) // PE32+
	put32(0x98+108, 16)
	put32(0x98+112, 0x1000) // Export directory RVA
	put32(0x98+116, 0x50)
	copy(data[0x188:], ".edata")
	put32(0x188+8, 0x200)
	put32(0x188+12, 0x1000)
	put32(0x188+16, 0x200)
	put32(0x188+20, 0x200)
	put32(0x200+20, 1)      // One function
	put32(0x200+24, 1)      // One name
	put32(0x200+28, 0x1030) // Function table
	put32(0x200+32, 0x1040) // Name table
	put32(0x200+36, 0x1050) // Ordinal table
	put32(0x230, 0x1180)    // Export's file offset is 0x380
	put32(0x240, 0x1100)    // Name's file offset is 0x300
	copy(data[0x300:], "ReflectiveLoader\x00")
	return data
}

func TestGetExportOffsetFromMemoryValidName(t *testing.T) {
	offset, err := getExportOffsetFromMemory(exportNameTestDLL(), "ReflectiveLoader")
	if err != nil || offset != 0x380 {
		t.Fatalf("offset = %#x, error = %v; want %#x", offset, err, 0x380)
	}
}

func TestSpawnDllRejectsMalformedExportName(t *testing.T) {
	connection := core.NewImplantConnection("mtls", "export-name-test")
	session := core.NewSession(connection)
	core.Sessions.Add(session)
	t.Cleanup(func() { core.Sessions.Remove(session.ID) })
	for _, name := range []string{"unterminated", "name outside data", "pointer outside data"} {
		t.Run(name, func(t *testing.T) {
			data := exportNameTestDLL()
			switch name {
			case "unterminated":
				for i := 0x300; i < len(data); i++ {
					data[i] = 'A'
				}
			case "name outside data":
				binary.LittleEndian.PutUint32(data[0x240:], 0x1200) // File offset 0x400
			case "pointer outside data":
				binary.LittleEndian.PutUint32(data[0x200+32:], 0x11fe) // File offset 0x3fe
			}
			_, err := (&Server{}).SpawnDll(context.Background(), &sliverpb.InvokeSpawnDllReq{
				Data:       data,
				EntryPoint: "ReflectiveLoader",
				Request:    &commonpb.Request{SessionID: session.ID},
			})
			if status.Code(err) != codes.InvalidArgument {
				t.Fatalf("SpawnDll error = %v, want InvalidArgument", err)
			}
		})
	}
}
