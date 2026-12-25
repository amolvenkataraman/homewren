// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

import (
	"bytes"
	"math"
	"time"
)

// How well each person in the call is connected to this server, measured
// here from what arrives and what their app reports (spec §6.9).

const (
	qualityPoor = 1
	qualityFair = 2
	qualityGood = 3
)

type quality struct {
	Level   int     `json:"level"`    // 3 good, 2 fair, 1 poor
	LossIn  float64 `json:"loss_in"`  // share of the packets to this client that got lost, before repeats
	LossOut float64 `json:"loss_out"` // from it
	RTT     int     `json:"rtt_ms"`
	KBPS    int     `json:"kbps,omitempty"` // what its link carries, while that limits what it gets
}

type qualityFrame struct {
	Op     string    `json:"op"` // call.quality
	Call   string    `json:"call"`
	SID    string    `json:"sid"`
	You    *quality  `json:"you,omitempty"`
	People []levelOf `json:"people"` // everyone whose link is known
	Paused []string  `json:"paused"` // mids of pictures this client's link has no room for
	Small  []string  `json:"small"`  // and of those it gets the small copy of
}

type levelOf struct {
	Device string `json:"device"`
	Level  int    `json:"level"`
}

func (p *participant) quality() (q *quality, paused, small []string) {
	paused, small = []string{}, []string{}
	if p.down == nil || !p.isConnected() {
		return nil, paused, small
	}
	for _, d := range p.slotList() {
		if d.kind == 0 || d.source() == nil || d.tx == nil {
			continue
		}
		switch d.feeds() {
		case feedNone:
			paused = append(paused, d.tx.Mid())
		case feedSmall:
			small = append(small, d.tx.Mid())
		}
	}
	st := p.down.est.state()
	in := st.loss
	if !st.known {
		for _, d := range p.slotList() {
			d.mu.Lock()
			in = max(in, d.lost)
			d.mu.Unlock()
		}
	}
	out := 0.0
	if u := p.audio(); u != nil {
		out = u.lossIn.rate()
	}
	rtt := time.Duration(p.down.rtt.Load())
	q = &quality{Level: qualityGood, LossIn: coarse(in), LossOut: coarse(out), RTT: int(rtt/(20*time.Millisecond)) * 20}
	worst := max(in, out)
	narrow := st.known && st.limited && p.short.Load() && st.bps < 1_000_000
	if narrow {
		q.KBPS = int(st.bps/50_000) * 50
	}
	switch {
	case len(paused) > 0, worst >= 0.15, rtt > 600*time.Millisecond, narrow && st.bps < 200_000:
		q.Level = qualityPoor
	case len(small) > 0, worst >= 0.04, rtt > 300*time.Millisecond, narrow && st.bps < 500_000:
		q.Level = qualityFair
	}
	return q, paused, small
}

func coarse(f float64) float64 { return math.Round(f*50) / 50 }

// tellQuality sends everyone how everyone is connected, if that changed.
func (r *room) tellQuality() {
	r.qualityMu.Lock()
	defer r.qualityMu.Unlock()
	type one struct {
		p             *participant
		q             *quality
		paused, small []string
	}
	var all []one
	levels := []levelOf{}
	for _, p := range r.list() {
		q, paused, small := p.quality()
		all = append(all, one{p, q, paused, small})
		if q != nil {
			levels = append(levels, levelOf{p.who.Device, q.Level})
		}
	}
	for _, o := range all {
		if o.p.link != nil || o.p.app != nil {
			continue
		}
		b := frame(qualityFrame{Op: "call.quality", Call: r.id, SID: o.p.sid, You: o.q, People: levels, Paused: o.paused, Small: o.small})
		o.p.mu.Lock()
		same := bytes.Equal(b, o.p.toldQuality)
		o.p.toldQuality = b
		o.p.mu.Unlock()
		if !same {
			o.p.send(b)
		}
	}
}

// qualityChanged: a picture was paused or came back; said at once.
func (r *room) qualityChanged() {
	if r != nil {
		go r.tellQuality()
	}
}
