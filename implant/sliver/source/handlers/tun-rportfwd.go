package handlers

/*
	Sliver Implant Framework
	Copyright (C) 2019  Bishop Fox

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
	// {{if .Config.Debug}}

	"log"

	// {{end}}
	"time"

	proto "github.com/bishopfox/sliver/implant/sliver/source/protobufcodec"
	rportfwd "github.com/bishopfox/sliver/implant/sliver/source/rportfwd"
	"github.com/bishopfox/sliver/implant/sliver/source/tcpproxy"
	"github.com/bishopfox/sliver/implant/sliver/source/transports"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	pb "github.com/bishopfox/sliver/protobuf/sliverpb"
)

var (
	genericRportFwdHandlers = map[uint32]TunnelHandler{
		pb.MsgRportFwdListenersReq:     rportFwdListenersHandler,
		pb.MsgRportFwdStartListenerReq: rportFwdStartListenerHandler,
		pb.MsgRportFwdStopListenerReq:  rportFwdStopListenerHandler,
	}
)

// GetRportFwdHandlers - Returns a map of reverse port forwarding handlers
func GetRportFwdHandlers() map[uint32]TunnelHandler {
	return genericRportFwdHandlers
}

func rportFwdListenersHandler(envelope *pb.Envelope, connection *transports.Connection) {

	forwards := rportfwd.Portfwds.List()
	var portfwdListeners []*pb.RportFwdListener

	for _, portfwd := range forwards {

		portfwdListeners = append(portfwdListeners, &pb.RportFwdListener{
			ID:              uint32(portfwd.ID),
			BindAddress:     portfwd.BindAddr,
			ForwardAddress:  portfwd.RemoteAddr,
			AuthorizationID: portfwd.AuthorizationID,
		})
	}
	data, _ := proto.Marshal(&pb.RportFwdListeners{
		Listeners: portfwdListeners,
		Response:  &commonpb.Response{},
	})
	connection.SendEnvelope(&pb.Envelope{
		ID:   envelope.ID,
		Data: data,
	})

}
func rportFwdStartListenerHandler(envelope *pb.Envelope, connection *transports.Connection) {
	req := &pb.RportFwdStartListenerReq{}
	resp := &pb.RportFwdListener{Response: &commonpb.Response{}}
	err := proto.Unmarshal(envelope.Data, req)
	if err != nil {
		resp.Response.Err = err.Error()
		data, _ := proto.Marshal(resp)
		connection.SendEnvelope(&pb.Envelope{
			ID:   envelope.ID,
			Data: data,
		})
		return
	}
	rportfwds := rportfwd.Portfwds.List()

	for _, r := range rportfwds {
		if r.BindAddr == req.BindAddress {
			resp.Response.Err = "Already listening on " + r.BindAddr + "\n"
			data, _ := proto.Marshal(resp)
			connection.SendEnvelope(&pb.Envelope{
				ID:   envelope.ID,
				Data: data,
			})
			return
		}
	}
	tcpProxy := &tcpproxy.Proxy{}
	var keepAlivePeriod time.Duration
	if req.KeepAlive > 0 {
		keepAlivePeriod = time.Duration(req.KeepAlive) * time.Second
	} else if req.KeepAlive < 0 {
		keepAlivePeriod = -1 * time.Second
	} else {
		keepAlivePeriod = 30 * time.Second
	}

	channelProxy := &rportfwd.ChannelProxy{
		Conn:            connection,
		RemoteAddr:      req.ForwardAddress,
		BindAddr:        req.BindAddress,
		AuthorizationID: req.AuthorizationID,
		KeepAlivePeriod: keepAlivePeriod,
		DialTimeout:     30 * time.Second,
	}
	tcpProxy.AddRoute(req.BindAddress, channelProxy)
	if err := tcpProxy.Start(); err != nil {
		resp.Response.Err = err.Error()
		data, _ := proto.Marshal(resp)
		connection.SendEnvelope(&pb.Envelope{ID: envelope.ID, Data: data})
		return
	}
	forward := rportfwd.Portfwds.Add(tcpProxy, channelProxy)
	go func() {
		select {
		case <-connection.Done():
			rportfwd.Portfwds.RemoveIf(forward.ID, forward)
		case <-forward.Done():
		}
	}()

	go func() {
		err := tcpProxy.Wait()
		if err != nil {
			// {{if .Config.Debug}}
			log.Printf("Proxy error %s", err)
			// {{end}}
		}
	}()
	resp.BindAddress = req.BindAddress
	resp.ForwardAddress = req.ForwardAddress
	resp.BindPort = req.ForwardPort
	resp.ForwardPort = req.ForwardPort
	resp.AuthorizationID = req.AuthorizationID
	resp.ID = uint32(forward.ID)

	data, _ := proto.Marshal(resp)
	if !connection.SendEnvelope(&pb.Envelope{
		ID:   envelope.ID,
		Data: data,
	}) {
		rportfwd.Portfwds.Remove(forward.ID)
	}
}

func rportFwdStopListenerHandler(envelope *pb.Envelope, connection *transports.Connection) {
	req := &pb.RportFwdStopListenerReq{}
	resp := &pb.RportFwdListener{Response: &commonpb.Response{}}
	err := proto.Unmarshal(envelope.Data, req)
	if err != nil {
		resp.Response.Err = err.Error()
		data, _ := proto.Marshal(resp)
		connection.SendEnvelope(&pb.Envelope{
			ID:   envelope.ID,
			Data: data,
		})
		return
	}

	rportfwd := rportfwd.Portfwds.Remove(int(req.ID))
	if rportfwd != nil {
		resp.ID = uint32(rportfwd.ID)
		resp.BindAddress = rportfwd.ChannelProxy.BindAddr
		resp.ForwardAddress = rportfwd.ChannelProxy.RemoteAddr
		resp.AuthorizationID = rportfwd.ChannelProxy.AuthorizationID
	} else {
		resp.Response.Err = "Invalid ID\n"
	}

	data, _ := proto.Marshal(resp)
	connection.SendEnvelope(&pb.Envelope{
		ID:   envelope.ID,
		Data: data,
	})
}
