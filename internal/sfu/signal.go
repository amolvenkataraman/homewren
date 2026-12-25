// SPDX-License-Identifier: AGPL-3.0-or-later

package sfu

// Server → client frames of the Calls profile v2 (spec §6.9), sent on the
// WebSocket that owns the session. Client → server ops are parsed by the API.

// Sources a participant publishes, by the mid of its publish transceiver.
const (
	SourceMic    = "mic"
	SourceCamera = "camera"
	SourceScreen = "screen"
)

var sourceNames = [3]string{SourceMic, SourceCamera, SourceScreen}

// TrackInfo says whose track a mid of this client's PeerConnection carries.
type TrackInfo struct {
	Device string `json:"device"`
	Addr   string `json:"addr"`
	Source string `json:"source"`
}

type offerFrame struct {
	Op     string               `json:"op"` // call.offer
	Call   string               `json:"call"`
	SID    string               `json:"sid"`
	SDP    string               `json:"sdp"`
	Tracks map[string]TrackInfo `json:"tracks"`
	Small  string               `json:"small,omitempty"` // the mid for the small copy of the camera, for apps that can send one
}

// smallFrame asks an app for the small copy of its camera, at most this big;
// 0 stops it.
type smallFrame struct {
	Op   string `json:"op"` // call.small
	Call string `json:"call"`
	SID  string `json:"sid"`
	KBPS int    `json:"kbps"`
}

type rosterEntry struct {
	Device    string `json:"device"`
	User      string `json:"user"`
	Addr      string `json:"addr"`
	Audio     bool   `json:"audio"`  // publishing sound (not muted)
	Video     bool   `json:"video"`  // camera on
	Screen    bool   `json:"screen"` // sharing the screen
	Connected bool   `json:"connected"`
}

type rosterFrame struct {
	Op     string               `json:"op"` // call.roster
	Call   string               `json:"call"`
	SID    string               `json:"sid"`
	People []rosterEntry        `json:"people"`
	Tracks map[string]TrackInfo `json:"tracks"`
}

type speakersFrame struct {
	Op       string   `json:"op"` // call.speakers
	Call     string   `json:"call"`
	SID      string   `json:"sid"`
	Speakers []string `json:"speakers"` // device ids, loudest first
}

type dtmfFrame struct {
	Op     string `json:"op"` // call.dtmf, to the bridge that carries the call
	Call   string `json:"call"`
	SID    string `json:"sid"`
	Digits string `json:"digits"`
}

type closedFrame struct {
	Op     string `json:"op"` // call.closed
	Call   string `json:"call"`
	SID    string `json:"sid"`
	Reason string `json:"reason"`
}
