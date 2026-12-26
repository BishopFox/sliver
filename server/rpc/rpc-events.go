package rpc

import (
	consts "github.com/bishopfox/sliver/client/constants"
	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/rpcpb"
	"github.com/bishopfox/sliver/server/chat"
	"github.com/bishopfox/sliver/server/core"
	"github.com/bishopfox/sliver/server/log"
)

var (
	rpcEventsLog = log.NamedLogger("rpc", "events")
)

// Events - Stream events to client
func (rpc *Server) Events(_ *commonpb.Empty, stream rpcpb.SliverRPC_EventsServer) error {
	commonName := rpc.getClientCommonName(stream.Context())
	localServer := chat.IsLocalServer(stream.Context())
	if localServer {
		commonName = chat.LocalServerName
	}
	client := core.NewClient(commonName)
	// The reserved server presence belongs only to the in-process console.
	// A pre-existing remote account with that certificate name may still use
	// non-chat events, but cannot impersonate the local console's presence.
	trackClient := localServer || commonName != chat.LocalServerName
	if trackClient {
		core.Clients.Add(client)
	}
	events := core.EventBroker.Subscribe()

	defer func() {
		rpcEventsLog.Infof("%d client disconnected", client.ID)
		core.EventBroker.Unsubscribe(events)
		if trackClient {
			core.Clients.Remove(client.ID)
		}
	}()

	for {
		select {
		case <-stream.Context().Done():
			return nil
		case event, ok := <-events:
			if !ok {
				return nil
			}
			if event.EventType == consts.ChatEvent && !chatEventVisible(stream.Context(), event) {
				continue
			}
			pbEvent := &clientpb.Event{
				EventType: event.EventType,
				Data:      event.Data,
			}
			if event.EventType == consts.ChatEvent {
				pbEvent.Chat = event.Chat
			}

			if event.Job != nil {
				pbEvent.Job = event.Job.ToProtobuf()
			}
			if event.Client != nil {
				pbEvent.Client = event.Client.ToProtobuf()
			}
			if event.Session != nil {
				pbEvent.Session = event.Session.ToProtobuf()
			}
			if event.Err != nil {
				pbEvent.Err = event.Err.Error()
			}

			err := stream.Send(pbEvent)
			if err != nil {
				rpcEventsLog.Warnf(err.Error())
				return rpcError(err)
			}
		}
	}
}
