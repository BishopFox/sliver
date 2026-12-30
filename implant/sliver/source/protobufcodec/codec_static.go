//go:build sliver_staticpb

package protobufcodec

import (
	"github.com/bishopfox/sliver/protobuf/sliverpb"
	static "github.com/sliverarmory/protoc-wasm/staticproto"
)

// Message is the protobuf message interface selected for this build.
type Message = static.Message

// MarshalOptions controls protobuf wire encoding.
type MarshalOptions = static.MarshalOptions

// UnmarshalOptions controls protobuf wire decoding.
type UnmarshalOptions = static.UnmarshalOptions

// Marshal encodes a message in protobuf wire format.
func Marshal(message Message) ([]byte, error) {
	return static.Marshal(message)
}

// Unmarshal decodes protobuf wire data into a message.
func Unmarshal(data []byte, message Message) error {
	return static.Unmarshal(data, message)
}

// SetFileInfoSize keeps callers independent of generated storage field names.
func SetFileInfoSize(message *sliverpb.FileInfo, size int64) {
	message.SetSize(size)
}
