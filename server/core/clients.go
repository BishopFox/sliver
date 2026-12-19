package core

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
	"slices"
	"sync"
	"sync/atomic"

	consts "github.com/bishopfox/sliver/client/constants"
	"github.com/bishopfox/sliver/protobuf/clientpb"
)

var (
	// Clients - Manages client active
	Clients = &clients{
		active:         map[int]*Client{},
		activeSessions: map[string]string{},
		mutex:          &sync.Mutex{},
	}

	clientID atomic.Uint32
)

// Client - Single client connection
type Client struct {
	ID       int
	Operator *clientpb.Operator
}

// ToProtobuf - Get the protobuf version of the object
func (c *Client) ToProtobuf() *clientpb.Client {
	return &clientpb.Client{
		ID:       uint32(c.ID),
		Operator: c.Operator,
	}
}

// clients - Manage active clients
type clients struct {
	mutex          *sync.Mutex
	active         map[int]*Client
	activeSessions map[string]string
}

// AddClient - Add a client struct atomically
func (cc *clients) Add(client *Client) {
	cc.mutex.Lock()
	defer cc.mutex.Unlock()
	cc.active[client.ID] = client
	EventBroker.Publish(Event{
		EventType: consts.JoinedEvent,
		Client:    client,
	})
}

// AddClient - Add a client struct atomically
func (cc *clients) ActiveOperators() []string {
	cc.mutex.Lock()
	defer cc.mutex.Unlock()
	operators := []string{}
	for _, client := range cc.active {
		operators = append(operators, client.Operator.Name)
	}
	return operators
}

// RemoveClient - Remove a client struct atomically
func (cc *clients) Remove(clientID int) {
	cc.mutex.Lock()
	defer cc.mutex.Unlock()
	client := cc.active[clientID]
	delete(cc.active, clientID)
	if client != nil && client.Operator != nil && client.Operator.Name != "" {
		stillConnected := false
		for _, remaining := range cc.active {
			if remaining != nil && remaining.Operator != nil && remaining.Operator.Name == client.Operator.Name {
				stillConnected = true
				break
			}
		}
		if !stillConnected {
			delete(cc.activeSessions, client.Operator.Name)
		}
	}
	EventBroker.Publish(Event{
		EventType: consts.LeftEvent,
		Client:    client,
	})
}

// SetActiveSession records or clears the session currently used by an operator.
func (cc *clients) SetActiveSession(operatorName, sessionID string) {
	if operatorName == "" {
		return
	}
	cc.mutex.Lock()
	defer cc.mutex.Unlock()
	if cc.activeSessions == nil {
		cc.activeSessions = map[string]string{}
	}
	if sessionID == "" {
		delete(cc.activeSessions, operatorName)
		return
	}
	cc.activeSessions[operatorName] = sessionID
}

// ClearActiveSession removes any operator active-session association for sessionID.
func (cc *clients) ClearActiveSession(sessionID string) {
	if sessionID == "" {
		return
	}
	cc.mutex.Lock()
	defer cc.mutex.Unlock()
	for operatorName, activeID := range cc.activeSessions {
		if activeID == sessionID {
			delete(cc.activeSessions, operatorName)
		}
	}
}

// ActiveSessionOperators returns the sorted list of operator names currently using sessionID.
func (cc *clients) ActiveSessionOperators(sessionID string) []string {
	if sessionID == "" {
		return nil
	}
	cc.mutex.Lock()
	defer cc.mutex.Unlock()
	var operators []string
	for operatorName, activeID := range cc.activeSessions {
		if activeID == sessionID {
			operators = append(operators, operatorName)
		}
	}
	slices.Sort(operators)
	return operators
}

// nextClientID - Get a client ID
func nextClientID() int {
	return int(clientID.Add(1))
}

// NewClient - Create a new client object
func NewClient(operatorName string) *Client {
	return &Client{
		ID: nextClientID(),
		Operator: &clientpb.Operator{
			Name: operatorName,
		},
		// mutex: &sync.RWMutex{},
	}
}
