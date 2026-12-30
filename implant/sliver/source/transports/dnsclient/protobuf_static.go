//go:build sliver_staticpb

package dnsclient

// {{if .Config.IncludeDNS}}

import "github.com/bishopfox/sliver/protobuf/dnspb"

func setDNSMessageSize(message *dnspb.DNSMessage, size uint32) {
	message.SetSize(size)
}

// {{end}} -IncludeDNS
