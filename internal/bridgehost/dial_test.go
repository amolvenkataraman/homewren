// SPDX-License-Identifier: AGPL-3.0-or-later

package bridgehost

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"
)

// A network whose IPv6 goes nowhere: matrix.org's two IPv6 addresses hang.
// The dialer used to wait 30 seconds for each before trying IPv4.
func TestDialRaceDeadIPv6(t *testing.T) {
	closed := make(chan struct{}, 4)
	d := &Dialer{dial: func(ctx context.Context, _, addr string) (net.Conn, error) {
		if strings.HasPrefix(addr, "[") {
			<-ctx.Done()
			closed <- struct{}{}
			return nil, ctx.Err()
		}
		a, _ := net.Pipe()
		return a, nil
	}}
	began := time.Now()
	c, err := d.race(context.Background(), "tcp", []string{"[2001:db8::1]:443", "192.0.2.1:443", "[2001:db8::2]:443"})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if took := time.Since(began); took > 2*time.Second {
		t.Fatalf("took %v", took)
	}
	select {
	case <-closed: // the losing attempt was cancelled
	case <-time.After(2 * time.Second):
		t.Fatal("the dead attempt was left running")
	}
}

func TestDialRaceAllFail(t *testing.T) {
	first := errors.New("first")
	n := 0
	d := &Dialer{dial: func(context.Context, string, string) (net.Conn, error) {
		n++
		if n == 1 {
			return nil, first
		}
		return nil, errors.New("later")
	}}
	if _, err := d.race(context.Background(), "tcp", []string{"a:1", "b:1", "c:1"}); !errors.Is(err, first) || n != 3 {
		t.Fatalf("err %v after %d tries", err, n)
	}
}

func TestDialInterleave(t *testing.T) {
	var in []netip.Addr
	for _, s := range []string{"2001:db8::1", "2001:db8::2", "192.0.2.1", "::ffff:192.0.2.2", "192.0.2.3"} {
		in = append(in, netip.MustParseAddr(s))
	}
	var got []string
	for _, a := range interleave(in) {
		got = append(got, a.String())
	}
	if want := []string{"2001:db8::1", "192.0.2.1", "2001:db8::2", "192.0.2.2", "192.0.2.3"}; !slices.Equal(got, want) {
		t.Fatalf("got %v", got)
	}
}
