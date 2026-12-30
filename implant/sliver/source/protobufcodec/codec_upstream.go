//go:build !sliver_staticpb

// Package protobufcodec provides the implant's protobuf operations. Repository
// tests use upstream messages; generated workspaces select the static variant.
package protobufcodec

import (
	"github.com/bishopfox/sliver/protobuf/sliverpb"
	upstream "google.golang.org/protobuf/proto"
)

// Message is the protobuf message interface selected for this build.
type Message = upstream.Message

// MarshalOptions controls protobuf wire encoding.
type MarshalOptions = upstream.MarshalOptions

// UnmarshalOptions controls protobuf wire decoding.
type UnmarshalOptions = upstream.UnmarshalOptions

// Marshal encodes a message in protobuf wire format.
func Marshal(message Message) ([]byte, error) {
	return upstream.Marshal(message)
}

// Unmarshal decodes protobuf wire data into a message.
func Unmarshal(data []byte, message Message) error {
	return upstream.Unmarshal(data, message)
}

// SetFileInfoSize keeps callers independent of generated storage field names.
func SetFileInfoSize(message *sliverpb.FileInfo, size int64) {
	message.Size = size
}
