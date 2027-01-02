package c2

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
	"bufio"
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"

	consts "github.com/bishopfox/sliver/client/constants"
	"github.com/bishopfox/sliver/protobuf/sliverpb"
	"github.com/bishopfox/sliver/server/certs"
	"github.com/bishopfox/sliver/server/core"
	serverHandlers "github.com/bishopfox/sliver/server/handlers"
	"github.com/bishopfox/sliver/server/log"
	"github.com/hashicorp/yamux"
)

const (
	// defaultServerCert - Default certificate name if bind is "" (all interfaces)
	defaultServerCert = ""

	// ServerMaxMessageSize - Server-side max GRPC message size
	ServerMaxMessageSize = (2 * 1024 * 1024 * 1024) - 1

	mtlsYamuxPreface = "MUX/1"

	mtlsYamuxMaxConcurrentStreams = 128
	mtlsYamuxMaxConcurrentSends  = 64

	// mtlsHandshakeTimeout bounds how long the server waits for an
	// incoming mTLS connection to complete the TLS handshake and send
	// the yamux preface.  Without a timeout a slow or stuck peer can
	// hold a goroutine (and the accepted socket) indefinitely.
	mtlsHandshakeTimeout = 30 * time.Second
)

var (
	mtlsLog = log.NamedLogger("c2", consts.MtlsStr)

	mtlsYamuxPrefaceBytes = []byte(mtlsYamuxPreface)
)

// StartMutualTLSListener - Start a mutual TLS listener
func StartMutualTLSListener(bindIface string, port uint16) (net.Listener, error) {
	mtlsLog.Infof("Starting raw TCP/mTLS listener on %s:%d", bindIface, port)
	host := bindIface
	if host == "" {
		host = defaultServerCert
	}
	_, _, err := certs.GetCertificate(certs.MtlsServerCA, certs.ECCKey, host)
	if err != nil {
		certs.MtlsC2ServerGenerateECCCertificate(host)
	}
	tlsConfig := getServerTLSConfig(host)
	ln, err := tls.Listen("tcp", fmt.Sprintf("%s:%d", bindIface, port), tlsConfig)
	if err != nil {
		mtlsLog.Error(err)
		return nil, err
	}
	go acceptSliverConnections(ln)
	return ln, nil
}

func acceptSliverConnections(ln net.Listener) {
	defer recoverAndLogPanic(mtlsLog.Errorf, "mtls acceptSliverConnections")

	for {
		conn, err := ln.Accept()
		if err != nil {
			if errType, ok := err.(*net.OpError); ok && errType.Op == "accept" {
				break // Listener was closed by the user
			}
			mtlsLog.Errorf("Accept failed: %v", err)
			continue
		}
		go handleSliverConnection(conn)
	}
}

func handleSliverConnection(conn net.Conn) {
	defer recoverAndLogPanic(mtlsLog.Errorf, "mtls handleSliverConnection")

	mtlsLog.Infof("Accepted incoming connection: %s", conn.RemoteAddr())
	implantConn := core.NewImplantConnection(consts.MtlsStr, conn.RemoteAddr().String())

	defer func() {
		mtlsLog.Debugf("mtls connection closing")
		conn.Close()
		implantConn.Close()
	}()

	// Perform the TLS handshake explicitly so that handshake errors
	// (expired certs, CA mismatch, protocol version) are reported
	// separately from application-level protocol issues.
	if tlsConn, ok := conn.(*tls.Conn); ok {
		conn.SetDeadline(time.Now().Add(mtlsHandshakeTimeout))
		if err := tlsConn.Handshake(); err != nil {
			mtlsLog.Warnf("TLS handshake failed for %s: %v", conn.RemoteAddr(), err)
			return
		}
		conn.SetDeadline(time.Time{}) // clear
	}

	// Read the yamux preface with a timeout.  We close the connection
	// from a goroutine if the preface is not received in time, because
	// SetReadDeadline on *tls.Conn may not interrupt a pending Read
	// that is blocked inside the TLS record layer.
	prefaceDone := make(chan struct{})
	defer close(prefaceDone)
	go func() {
		select {
		case <-prefaceDone:
		case <-time.After(mtlsHandshakeTimeout):
			mtlsLog.Warnf("Timed out waiting for yamux preface from %s", conn.RemoteAddr())
			conn.Close()
		}
	}()

	br := bufio.NewReader(conn)
	bufferedConn := &mtlsBufferedConn{Conn: conn, r: br}

	preface, err := br.Peek(len(mtlsYamuxPrefaceBytes))
	if err != nil {
		mtlsLog.Warnf("Failed to read yamux preface from %s: %v", conn.RemoteAddr(), err)
		return
	}
	if bytes.Equal(preface, mtlsYamuxPrefaceBytes) {
		if _, err := br.Discard(len(mtlsYamuxPrefaceBytes)); err != nil {
			mtlsLog.Errorf("Failed to discard yamux preface: %v", err)
			return
		}
		handleSliverConnectionYamux(bufferedConn, implantConn)
		return
	}
	mtlsLog.Warnf("Rejecting connection from %s: expected yamux preface %q, got 0x%s",
		conn.RemoteAddr(), mtlsYamuxPreface, hex.EncodeToString(preface))
}

type mtlsBufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *mtlsBufferedConn) Read(p []byte) (int, error) {
	return c.r.Read(p)
}

func handleSliverConnectionYamux(conn net.Conn, implantConn *core.ImplantConnection) {
	handleSliverConnectionYamuxWithDispatch(conn, implantConn, serverHandlers.GetHandlers(), nil, nil)
}

//nolint:gocyclo // The transport loop keeps stream admission, shutdown, dispatch, and response handling together.
func handleSliverConnectionYamuxWithDispatch(conn net.Conn, implantConn *core.ImplantConnection, handlers map[uint32]serverHandlers.ServerHandler, beforeDispatch func(), afterStream func()) {
	defer recoverAndLogPanic(mtlsLog.Errorf, "mtls handleSliverConnectionYamux")

	session, err := yamux.Server(conn, nil)
	if err != nil {
		mtlsLog.Errorf("Failed to initialize yamux session: %v", err)
		return
	}
	defer session.Close()

	done := make(chan struct{})
	var doneOnce sync.Once
	closeDone := func() {
		doneOnce.Do(func() {
			close(done)
			session.Close()
		})
	}
	go func() {
		select {
		case <-implantConn.Done():
			closeDone()
		case <-done:
		}
	}()

	identity := &envelopeIdentity{}
	streamSem := make(chan struct{}, mtlsYamuxMaxConcurrentStreams)
	sendSem := make(chan struct{}, mtlsYamuxMaxConcurrentSends)
	go func() {
		defer closeDone()
		defer recoverAndLogPanic(mtlsLog.Errorf, "mtls yamux accept loop")
		for {
			stream, err := session.Accept()
			if err != nil {
				if !errors.Is(err, io.EOF) {
					mtlsLog.Errorf("yamux accept error: %v", err)
				}
				return
			}

			select {
			case streamSem <- struct{}{}:
			case <-done:
				stream.Close()
				return
			}

			go func(stream net.Conn) {
				defer func() {
					<-streamSem
				}()
				if afterStream != nil {
					defer afterStream()
				}
				defer recoverAndLogPanic(mtlsLog.Errorf, "mtls yamux stream")
				defer stream.Close()

				envelope, err := readSignedEnvelopeForIdentity(stream, identity)
				if err != nil {
					mtlsLog.Errorf("Stream read error %v", err)
					closeDone()
					return
				}
				if beforeDispatch != nil {
					beforeDispatch()
				}
				select {
				case <-implantConn.Done():
					return
				default:
				}
				implantConn.UpdateLastMessage()

				if envelope.ID != 0 {
					implantConn.DeliverResponse(envelope)
					return
				}

				if handler, ok := handlers[envelope.Type]; ok {
					mtlsLog.Debugf("Received new mtls message type %d, data: %s", envelope.Type, envelope.Data)
					go func(envelope *sliverpb.Envelope) {
						defer recoverAndLogPanic(mtlsLog.Errorf, "mtls message handler")
						select {
						case <-implantConn.Done():
							return
						case <-done:
							return
						default:
						}

						respEnvelope := handler(implantConn, envelope.Data)
						if respEnvelope != nil {
							if err := implantConn.SendEnvelope(respEnvelope, core.DefaultImplantSendTimeout); err != nil {
								implantConn.Close()
							}
						}
					}(envelope)
				}
			}(stream)
		}
	}()

	go func() {
		defer closeDone()
		defer recoverAndLogPanic(mtlsLog.Errorf, "mtls yamux sender loop")
		for {
			select {
			case <-implantConn.Done():
				return
			case envelope := <-implantConn.Send:
				select {
				case <-implantConn.Done():
					return
				case <-done:
					return
				default:
				}
				if envelope == nil {
					continue
				}
				select {
				case sendSem <- struct{}{}:
				case <-done:
					return
				}

				go func(envelope *sliverpb.Envelope) {
					defer func() {
						<-sendSem
					}()
					defer recoverAndLogPanic(mtlsLog.Errorf, "mtls yamux sender stream")

					stream, err := session.Open()
					if err != nil {
						mtlsLog.Errorf("yamux open stream error: %v", err)
						closeDone()
						return
					}
					defer stream.Close()

					if err := socketWriteEnvelope(stream, envelope); err != nil {
						mtlsLog.Errorf("Stream write failed %v", err)
						closeDone()
						return
					}
				}(envelope)

			case <-done:
				return
			}
		}
	}()

	<-done
}

// socketWriteEnvelope writes one hybrid-authenticated envelope.
func socketWriteEnvelope(connection net.Conn, envelope *sliverpb.Envelope) error {
	return writeSignedEnvelope(connection, envelope)
}

func socketReadEnvelope(connection net.Conn) (*sliverpb.Envelope, error) {
	return readSignedEnvelope(connection)
}

// getServerTLSConfig - Generate the TLS configuration, we do now allow the end user
// to specify any TLS paramters, we choose sensible defaults instead
func getServerTLSConfig(host string) *tls.Config {

	mtlsCACert, _, err := certs.GetCertificateAuthority(certs.MtlsImplantCA)
	if err != nil {
		mtlsLog.Fatalf("Failed to find ca type (%s)", certs.MtlsImplantCA)
	}
	mtlsCACertPool := x509.NewCertPool()
	mtlsCACertPool.AddCert(mtlsCACert)

	certPEM, keyPEM, err := certs.GetECCCertificate(certs.MtlsServerCA, host)
	if err != nil {
		mtlsLog.Errorf("Failed to generate or fetch certificate %s", err)
		return nil
	}

	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		mtlsLog.Fatalf("Error loading server certificate: %v", err)
	}

	// We're not going to randomize the JARM on this one, the traffic
	// going over mTLS needs to be secure, and the JARM is fairly
	// common Golang TLS server so it's not going to be too suspicious
	tlsConfig := &tls.Config{
		RootCAs:      mtlsCACertPool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
		ClientCAs:    mtlsCACertPool,
		Certificates: []tls.Certificate{cert},
		MinVersion:   tls.VersionTLS13, // Force TLS v1.3
	}
	if certs.TLSKeyLogger != nil {
		tlsConfig.KeyLogWriter = certs.TLSKeyLogger
	}
	return tlsConfig
}
