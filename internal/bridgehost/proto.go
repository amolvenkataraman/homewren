// SPDX-License-Identifier: AGPL-3.0-or-later

// Package bridgehost runs homewren's built-in bridges (spec §10.10). homewren
// starts one worker per network from its own binary (`homewren bridge-worker
// <net>`), supervises it, and talks to it over the worker's stdin and
// stdout, one JSON object per line. The worker reaches homewren only through the
// Bridges API (§10), over a private Unix socket, with each person's own
// bridge token: never through homewren's tables.
//
// The worker's own state (and, for Matrix, mautrix's crypto store) lives in
// its own Postgres schema (bridge_<net>), reached with a role that sees only
// that schema where the database allows it (db.go). Secrets (access tokens,
// pickle keys) are sealed by homewren with a key file outside the database
// (seal.go) and handed to the worker in memory only.
package bridgehost

import (
	"bufio"
	"encoding/json"
	"io"
	"sync"
)

// Msg is one control message, in either direction. Type says which fields
// matter.
//
// homewren → worker:
//
//	hello  {api_socket, db_dsn, test_mode, sync_timeout_ms}   first, once
//	start  {bridge, token, owner, scope, catchup, account?}   run (or update) a person's bridge
//	stop   {bridge}                                          stop it (state kept)
//	login  {id, bridge, token, owner, scope, login, account?}  log in a new device beside account (the one in use, which keeps running); answers result
//	logout {id, bridge, scope, account, force?}               log a device out of the network and forget it; force: even if the network can't be reached
//	forget {id, bridge, scope?, account?}                     log account out if possible, and delete the bridge's state
//	ping   {id}
//
// worker → homewren:
//
//	ready  {version, crypto}                                after hello
//	result {id, ok, error?, account?, hosts?}               answers login, logout, forget, ping
//	state  {bridge, state, note?}                           a bridge's state changed
type Msg struct {
	Type string `json:"type"`
	ID   string `json:"id,omitempty"`

	// hello
	APISocket   string `json:"api_socket,omitempty"`
	DBDSN       string `json:"db_dsn,omitempty"`
	TestMode    bool   `json:"test_mode,omitempty"`
	SyncTimeout int    `json:"sync_timeout_ms,omitempty"`

	// start, login, stop, logout, forget, state
	Bridge  string   `json:"bridge,omitempty"`
	Token   string   `json:"token,omitempty"`
	Owner   string   `json:"owner,omitempty"`
	Scope   *Scope   `json:"scope,omitempty"`
	Account *Account `json:"account,omitempty"`
	Login   *Login   `json:"login,omitempty"`
	Catchup *Catchup `json:"catchup,omitempty"`
	Force   bool     `json:"force,omitempty"`

	// ready
	Version string `json:"version,omitempty"`
	Crypto  string `json:"crypto,omitempty"`

	// result
	OK    bool      `json:"ok,omitempty"`
	Error *MsgError `json:"error,omitempty"`
	Hosts []string  `json:"hosts,omitempty"` // a login needs these hosts added to the bridge's reaches

	// state
	State string `json:"state,omitempty"`
	Note  string `json:"note,omitempty"`
}

// Scope is where a person's account may connect (scope.go).
type Scope struct {
	Hosts        []string `json:"hosts"`         // exact names, or *.domain
	AllowRefused bool     `json:"allow_refused"` // an admin approved the refused hosts among them
}

// Catchup is how far back a bridge fetches missed upstream messages after
// an outage (spec §10.8).
type Catchup struct {
	MaxAgeSeconds int `json:"max_age"`
	MaxEvents     int `json:"max_events"`
}

// Account is a logged-in account with its secrets, as the worker needs it.
type Account struct {
	UserID      string `json:"user_id"`
	DeviceID    string `json:"device_id"`
	Homeserver  string `json:"homeserver"`
	AccessToken string `json:"access_token,omitempty"`
	PickleKey   []byte `json:"pickle_key,omitempty"`
	Verified    bool   `json:"verified,omitempty"` // the device was cross-signed at login
}

// Login is a login request from the person's Settings form. The password
// lives only in this message and the worker's memory while it logs in.
type Login struct {
	User       string `json:"user"`                 // @alice:example.org
	Homeserver string `json:"homeserver,omitempty"` // the client API URL; discovered when empty
	Password   string `json:"password"`
	Recovery   string `json:"recovery,omitempty"` // recovery key or passphrase, to cross-sign the new device
	PickleKey  []byte `json:"pickle_key"`
}

// MsgError is a failed request's error, with an HFCP error code.
type MsgError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Conn reads and writes control messages.
type Conn struct {
	mu  sync.Mutex
	w   io.Writer
	dec *json.Decoder
}

// NewConn wraps a reader and writer.
func NewConn(r io.Reader, w io.Writer) *Conn {
	return &Conn{w: w, dec: json.NewDecoder(bufio.NewReaderSize(r, 64<<10))}
}

// Send writes one message.
func (c *Conn) Send(m *Msg) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err = c.w.Write(b)
	return err
}

// Recv reads one message.
func (c *Conn) Recv() (*Msg, error) {
	var m Msg
	if err := c.dec.Decode(&m); err != nil {
		return nil, err
	}
	return &m, nil
}
