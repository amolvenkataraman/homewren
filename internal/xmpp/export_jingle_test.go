// SPDX-License-Identifier: AGPL-3.0-or-later

package xmpp

import (
	"strings"
	"time"
)

// JingleToSDP and SDPToJingle let the tests' apps speak Jingle too. mids,
// when given, replace the contents' names.
func JingleToSDP(j *Element, initiator bool, mids ...string) ([]string, bool, error) {
	m, err := parseJingle(j, initiator)
	if err != nil {
		return nil, false, err
	}
	for i := range m.contents {
		c := &m.contents[i]
		mid := c.name
		if len(mids) > 0 {
			mid = mids[i]
		} else if m.split() {
			mid = "0"
		}
		c.sdp = strings.Replace(c.sdp, "a=mid:"+c.name+"\r\n", "a=mid:"+mid+"\r\n", 1)
		c.name = mid
	}
	return m.sdps(), m.bundle, nil
}

func SDPToJingle(texts, names []string, bundle bool) (string, error) {
	j := E(nsJingle, "jingle")
	if err := toJingle(j, texts, names, "initiator", bundle); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, c := range j.Children {
		b.Write(c.Bytes())
	}
	return b.String(), nil
}

// SetCallWaits shortens the waits for the other end, and puts them back.
func SetCallWaits(connect, away time.Duration) func() {
	c, a := connectWait, awayWait
	connectWait, awayWait = connect, away
	return func() { connectWait, awayWait = c, a }
}
