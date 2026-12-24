package rpc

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
	"context"
	"time"

	"github.com/bishopfox/sliver/protobuf/clientpb"
	"github.com/bishopfox/sliver/protobuf/commonpb"
	"github.com/bishopfox/sliver/protobuf/sliverpb"
	"github.com/bishopfox/sliver/server/core"
	"github.com/bishopfox/sliver/server/db"
	"google.golang.org/protobuf/proto"
)

// GetSessions - Get a list of sessions
func (rpc *Server) GetSessions(ctx context.Context, _ *commonpb.Empty) (*clientpb.Sessions, error) {
	resp := &clientpb.Sessions{
		Sessions: []*clientpb.Session{},
	}
	for _, session := range core.Sessions.All() {
		build, err := db.ImplantBuildByName(session.Name)
		if err == nil && build != nil {
			if build.Burned {
				session.Burned = true
			}
		}
		pbSession := session.ToProtobuf()
		pbSession.ActiveOperators = core.Clients.ActiveSessionOperators(session.ID)
		resp.Sessions = append(resp.Sessions, pbSession)
	}
	return resp, nil
}

// SetActiveSession records which session the calling operator is currently using.
func (rpc *Server) SetActiveSession(ctx context.Context, req *clientpb.SetActiveSessionReq) (*commonpb.Empty, error) {
	operatorName := rpc.getClientCommonName(ctx)
	if req == nil || req.SessionID == "" {
		core.Clients.SetActiveSession(operatorName, "")
		return &commonpb.Empty{}, nil
	}
	if core.Sessions.Get(req.SessionID) == nil {
		return &commonpb.Empty{}, ErrInvalidSessionID
	}
	core.Clients.SetActiveSession(operatorName, req.SessionID)
	return &commonpb.Empty{}, nil
}

// KillSession - Kill a session
func (rpc *Server) KillSession(ctx context.Context, kill *sliverpb.KillReq) (*commonpb.Empty, error) {
	if kill == nil || kill.Request == nil {
		return &commonpb.Empty{}, ErrMissingRequestField
	}

	session := core.Sessions.Get(kill.Request.SessionID)
	if session == nil {
		return &commonpb.Empty{}, ErrInvalidSessionID
	}
	core.Sessions.Remove(session.ID)
	data, err := proto.Marshal(kill)
	if err != nil {
		return nil, rpcError(err)
	}
	timeout := time.Duration(kill.Request.GetTimeout())
	session.Request(sliverpb.MsgNumber(kill), timeout, data)
	return &commonpb.Empty{}, nil
}

// OpenSession - Instruct beacon to open a new session on next checkin
func (rpc *Server) OpenSession(ctx context.Context, openSession *sliverpb.OpenSession) (*sliverpb.OpenSession, error) {
	resp := &sliverpb.OpenSession{Response: &commonpb.Response{}}
	err := rpc.GenericHandler(openSession, resp)
	if err != nil {
		return nil, err
	}
	return resp, nil
}

// CloseSession - Close an interactive session, but do not kill the remote process
func (rpc *Server) CloseSession(ctx context.Context, closeSession *sliverpb.CloseSession) (*commonpb.Empty, error) {
	if closeSession == nil || closeSession.Request == nil {
		return nil, ErrMissingRequestField
	}

	session := core.Sessions.Get(closeSession.Request.SessionID)
	if session == nil {
		return nil, ErrInvalidSessionID
	}

	// Make a best effort to tell the implant we're close the connection
	// but its important we don't block on this as the user may be trying to
	// close an unhealthy connection to the implant
	_ = session.Connection.SendEnvelope(&sliverpb.Envelope{Type: sliverpb.MsgCloseSession}, 3*time.Second)
	core.Sessions.Remove(session.ID)

	return &commonpb.Empty{}, nil
}
