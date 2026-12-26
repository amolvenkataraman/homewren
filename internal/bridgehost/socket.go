// SPDX-License-Identifier: AGPL-3.0-or-later

package bridgehost

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// SocketAPI is the base URL a worker uses for homewren's API over the socket.
// The host name is a placeholder: every request goes to the socket.
const SocketAPI = "http://homewren.socket/v1"

// Listen opens homewren's private API socket at path, in a directory only
// homewren's user can enter; a stale socket from an earlier run is replaced.
func Listen(path string) (net.Listener, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, err
	}
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, errors.New(path + " exists and isn't a socket")
		}
		_ = os.Remove(path)
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// SocketClient is the worker's HTTP client for homewren's API: it dials only
// the socket, whatever the URL says.
func SocketClient(path string) *http.Client {
	var d net.Dialer
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return d.DialContext(ctx, "unix", path)
		},
		MaxIdleConns:        64,
		MaxIdleConnsPerHost: 64,
		IdleConnTimeout:     90 * time.Second,
	}
	return &http.Client{Transport: tr, Timeout: 2 * time.Minute}
}

type privateKey struct{}

// MarkPrivate marks a connection's requests as coming over the private
// socket (http.Server.ConnContext).
func MarkPrivate(ctx context.Context, _ net.Conn) context.Context {
	return context.WithValue(ctx, privateKey{}, true)
}

// IsPrivate reports whether a request came over the private socket: from
// the worker homewren started, on this machine, through a socket only homewren's
// user can open. Such requests count as encrypted (nothing crosses a
// network) and have their own lane, outside the bridges' rate budget.
func IsPrivate(r *http.Request) bool {
	v, _ := r.Context().Value(privateKey{}).(bool)
	return v
}
