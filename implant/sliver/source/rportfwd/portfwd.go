package rportfwd

/*
	Sliver Implant Framework
	Copyright (C) 2022  Bishop Fox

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

	"context"
	"encoding/binary"
	"io"
	"math/rand"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/bishopfox/sliver/implant/sliver/source/tcpproxy"
	"github.com/bishopfox/sliver/implant/sliver/source/transports"
	"github.com/bishopfox/sliver/protobuf/sliverpb"
)

var (
	// Portfwds - Struct instance that holds all the portfwds
	Portfwds = portfwds{
		forwards: map[int]*Portfwd{},
		mutex:    &sync.RWMutex{},
	}

	portfwdID = 0
)

// PortfwdMeta - Metadata about a portfwd listener
type PortfwdMeta struct {
	ID              int
	SessionID       string
	BindAddr        string
	RemoteAddr      string
	AuthorizationID string
}

// Portfwd - Tracks portfwd<->tcpproxy
type Portfwd struct {
	ID           int
	TCPProxy     *tcpproxy.Proxy
	ChannelProxy *ChannelProxy
	done         chan struct{}
}

// Done is closed after this exact listener generation has been removed from
// the registry and its TCP proxy has been closed.
func (p *Portfwd) Done() <-chan struct{} {
	if p == nil {
		return nil
	}
	return p.done
}

// GetMetadata - Get metadata about the portfwd
func (p *Portfwd) GetMetadata() *PortfwdMeta {
	return &PortfwdMeta{
		ID:              p.ID,
		BindAddr:        p.ChannelProxy.BindAddr,
		RemoteAddr:      p.ChannelProxy.RemoteAddr,
		AuthorizationID: p.ChannelProxy.AuthorizationID,
	}
}

type portfwds struct {
	forwards map[int]*Portfwd
	mutex    *sync.RWMutex
}

// Add - Add a TCP proxy instance
func (f *portfwds) Add(tcpProxy *tcpproxy.Proxy, channelProxy *ChannelProxy) *Portfwd {
	f.mutex.Lock()
	defer f.mutex.Unlock()
	portfwd := &Portfwd{
		ID:           nextPortfwdID(),
		TCPProxy:     tcpProxy,
		ChannelProxy: channelProxy,
		done:         make(chan struct{}),
	}
	f.forwards[portfwd.ID] = portfwd
	return portfwd
}

// Remove - Remove a TCP proxy instance
func (f *portfwds) Remove(portfwdID int) *Portfwd {
	f.mutex.Lock()
	portfwd, ok := f.forwards[portfwdID]
	if ok {
		delete(f.forwards, portfwdID)
	}
	f.mutex.Unlock()
	if !ok {
		return nil
	}
	portfwd.close()
	return portfwd
}

// RemoveIf removes portfwdID only when it still refers to expected. C2
// teardown uses this compare-delete operation so cleanup for an old connection
// can never detach a newer listener generation.
func (f *portfwds) RemoveIf(portfwdID int, expected *Portfwd) *Portfwd {
	if expected == nil {
		return nil
	}
	f.mutex.Lock()
	portfwd, ok := f.forwards[portfwdID]
	if !ok || portfwd != expected {
		f.mutex.Unlock()
		return nil
	}
	delete(f.forwards, portfwdID)
	f.mutex.Unlock()
	portfwd.close()
	return portfwd
}

// List - List all TCP proxy instances
func (f *portfwds) List() []*PortfwdMeta {
	f.mutex.RLock()
	defer f.mutex.RUnlock()
	portForwards := []*PortfwdMeta{}
	for _, portfwd := range f.forwards {
		portForwards = append(portForwards, portfwd.GetMetadata())
	}
	return portForwards
}

func (p *Portfwd) close() {
	if p.TCPProxy != nil {
		_ = p.TCPProxy.Close()
	}
	if p.done != nil {
		close(p.done)
	}
}

// ChannelProxy binds the Sliver Tunnel to a net.Conn object
// one ChannelProxy per port bind.
//
// Implements the Target interface from tcpproxy pkg
type tunnelConnection interface {
	AddTunnel(*transports.Tunnel) bool
	CloseTunnelLocal(*transports.Tunnel) bool
	QueueTunnelData(*transports.Tunnel, transports.TunnelEnvelopeBuilder) error
}

type ChannelProxy struct {
	Conn tunnelConnection
	//Session  *clientpb.Session

	BindAddr        string
	RemoteAddr      string
	AuthorizationID string
	KeepAlivePeriod time.Duration
	DialTimeout     time.Duration
}

// HandleConn - Handle a TCP connection
func (p *ChannelProxy) HandleConn(src net.Conn) {
	// {{if .Config.Debug}}
	log.Printf("[tcpproxy] Handling new connection")
	// {{end}}
	ctx := context.Background()
	cancelContext := func() {}
	if p.DialTimeout >= 0 {
		ctx, cancelContext = context.WithTimeout(ctx, p.dialTimeout())
	}
	if conn, ok := src.(*net.TCPConn); ok {
		// {{if .Config.Debug}}
		log.Printf("[portfwd] Configuring keep alive")
		// {{end}}
		if p.KeepAlivePeriod < 0 {
			conn.SetKeepAlive(false)
		} else {
			conn.SetKeepAlive(true)
			if p.KeepAlivePeriod > 0 {
				conn.SetKeepAlivePeriod(p.KeepAlivePeriod)
			} else {
				conn.SetKeepAlivePeriod(30 * time.Second)
			}
		}
	}
	// Add tunnel
	// {{if .Config.Debug}}
	log.Printf("[rportfwd] Creating tcp tunnel")
	// {{end}}

	tId := NewTunnelID()
	// {{if .Config.Debug}}
	log.Printf("[tcpproxy] Created new tunnel with id %d", tId)
	// {{end}}

	tunnel := transports.NewReverseTunnel(
		tId,
		src,
		src,
	)
	if !p.Conn.AddTunnel(tunnel) {
		tunnel.Close()
		cancelContext()
		return
	}
	cleanup := func(reason error) {
		// {{if .Config.Debug}}
		log.Printf("[portfwd] Closing tunnel %d (%s)", tunnel.ID, reason)
		// {{end}}
		p.Conn.CloseTunnelLocal(tunnel)
		cancelContext()
	}

	go func() {
		tWriter := tunnelWriter{
			tun:             tunnel,
			conn:            p.Conn,
			host:            p.Host(),
			port:            p.Port(),
			protocol:        sliverpb.PortFwdProtoTCP,
			tunnelID:        tId,
			authorizationID: p.AuthorizationID,
		}
		// portfwd only uses one reader, hence the tunnel.Readers[0]
		n, err := io.Copy(tWriter, tunnel.Readers[0])
		_ = n // avoid not used compiler error if debug mode is disabled
		// {{if .Config.Debug}}
		log.Printf("[tunnel] Tunnel done, wrote %v bytes", n)
		// {{end}}

		cleanup(err)
	}()
}

// HostPort - Returns the host and port of the TCP proxy
func (p *ChannelProxy) HostPort() (string, uint32) {
	defaultPort := uint32(8080)
	host, rawPort, err := net.SplitHostPort(p.RemoteAddr)
	if err != nil {
		// {{if .Config.Debug}}
		log.Printf("Failed to parse addr %s", p.RemoteAddr)
		// {{end}}
		return "", defaultPort
	}
	portNumber, err := strconv.Atoi(rawPort)
	if err != nil {
		// {{if .Config.Debug}}
		log.Printf("Failed to parse number from %s", rawPort)
		// {{end}}
		return "", defaultPort
	}
	port := uint32(portNumber)
	if port < 1 || 65535 < port {
		// {{if .Config.Debug}}
		log.Printf("Invalid port number %d", port)
		// {{end}}
		return "", defaultPort
	}
	return host, port
}

// Port - Returns the TCP port of the proxy
func (p *ChannelProxy) Port() uint32 {
	_, port := p.HostPort()
	return port
}

// Host - Returns the host (i.e., interface) of the TCP proxy
func (p *ChannelProxy) Host() string {
	host, _ := p.HostPort()
	return host
}

func (p *ChannelProxy) dialTimeout() time.Duration {
	if p.DialTimeout > 0 {
		return p.DialTimeout
	}
	return 30 * time.Second
}

func nextPortfwdID() int {
	portfwdID++
	return portfwdID
}

// NewTunnelID - New 64-bit identifier
func NewTunnelID() uint64 {
	randBuf := make([]byte, 8)
	rand.Read(randBuf)
	return binary.LittleEndian.Uint64(randBuf)
}
