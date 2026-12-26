// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"homewren/internal/herr"
	"homewren/internal/ids"
	"homewren/internal/media"
)

// visibleMsg: the viewer ($1) can read message m: it was sent before they
// left, and after they joined unless the conversation's history is shared.
// Bridges (spec §10.2, §10.6): a bridge's own user reads the conversations
// it is in, and everything in its portals while its owner is in them;
// bridged users always read history as "joined", whatever the setting. Bots (spec §11.2) too, and a bot that
// reads only mentions reads only what botReads allows.
const visibleMsg = `((EXISTS (SELECT 1 FROM members mb JOIN conversations vc ON vc.id = mb.conv_id JOIN users mu ON mu.id = mb.user_id
	WHERE mb.conv_id = m.conv_id AND mb.user_id = $1 AND mb.hold IS NULL
	AND ((vc.history = 'shared' AND mu.bridge_id IS NULL AND mu.kind <> 'bot') OR m.seq >= mb.joined_seq) AND (mb.left_seq IS NULL OR m.seq <= mb.left_seq))
	OR ` + bridgeSeesMsg + `) AND ` + botReads + `)`

// txnHash is a hash of the canonical request, to tell a retry from a reuse.
func txnHash(convID string, in *SendInput) []byte {
	type ref struct{ ID, Name string }
	refs := make([]ref, len(in.Files))
	for i, f := range in.Files {
		refs[i] = ref{f.ID, f.Name}
	}
	var card any
	if k, ok := cardKinds[in.Type]; ok {
		card, _ = k.start(in)
	}
	b, _ := json.Marshal(struct {
		Conv     string
		Type     string
		Body     *Body
		Fallback *string
		ReplyTo  *string
		Files    []ref
		Actions  []Action   `json:",omitempty"` // omitted when absent, so older hashes still match
		VM       *Voicemail `json:",omitempty"`
		Card     any        `json:",omitempty"`
	}{convID, in.Type, in.Body, in.Fallback, in.ReplyTo, refs, in.Actions, in.Voicemail, card})
	h := sha256.Sum256(b)
	return h[:]
}

// Send stores a message, numbers it and appends msg.new, all in one transaction.
// A retry with the same (device, txn) returns the original with created=false.
func (s *Store) Send(ctx context.Context, me User, deviceID, convID string, in *SendInput) (*Message, bool, int64, error) {
	if err := in.Validate(); err != nil {
		return nil, false, 0, err
	}
	if !in.Persistent() {
		return nil, false, 0, herr.BadRequestf("use Ephemeral for persist:false")
	}
	hash := txnHash(convID, in)
	if m, err := s.replay(ctx, me.ID, deviceID, convID, in.Txn, hash); m != nil || err != nil {
		return m, false, 0, err
	}
	msgID := ids.New(ids.Message)
	var seq int64
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		var err error
		seq, _, err = s.sendTx(ctx, tx, me, deviceID, convID, in, hash, msgID)
		return err
	})
	if isUnique(err, "messages_device_id_txn_key") { // lost a race with the same txn
		m, err := s.replay(ctx, me.ID, deviceID, convID, in.Txn, hash)
		return m, false, 0, err
	}
	if isUnique(err, "messages_origin_remote") {
		return nil, false, 0, herr.New(herr.ConflictTxn, "origin.remote_id was already used for another message in this conversation")
	}
	if err != nil {
		return nil, false, 0, err
	}
	m, err := s.Message(context.WithoutCancel(ctx), me.ID, msgID) // stored: its members must hear of it
	return m, true, seq, err
}

// sendTx stores one message in tx: the sender must be a current member. It
// numbers it, moves the sender's read marker and appends msg.new.
func (s *Store) sendTx(ctx context.Context, tx pgx.Tx, me User, deviceID, convID string, in *SendInput, hash []byte, msgID string) (int64, int64, error) {
	var seq int64
	// Lock order: conversation row, then event_seq (inside appendEvent). The
	// lock comes before the check, so nobody writes after their removal.
	if _, _, err := lockConv(ctx, tx, convID); err != nil {
		return 0, 0, err
	}
	if _, ok, err := memberRole(ctx, tx, convID, me.ID); err != nil {
		return 0, 0, err
	} else if !ok {
		return 0, 0, herr.NotFoundf("no such conversation")
	}
	if in.BridgeUser == "" { // what a bridge relays was sent on its network already
		if err := s.checkQuiet(ctx, tx, me.ID, convID); err != nil { // spec §6.13
			return 0, 0, err
		}
	}
	if err := checkReplyTo(ctx, tx, me, convID, in); err != nil {
		return 0, 0, err
	}
	files, err := s.resolveFiles(ctx, tx, me.ID, in.BridgeUser, in.Files)
	if err != nil {
		return 0, 0, err
	}
	if in.BridgeUser == "" {
		if err := s.checkSend(ctx, tx, me.ID, convID, in); err != nil { // spec §6.15
			return 0, 0, err
		}
	}
	var voicemail []byte
	if in.Voicemail != nil {
		var ok, theirs, takes bool
		if err := tx.QueryRow(ctx, `SELECT true, k.caller_id = $3 AND k.state = 'ended', `+takesVoicemail+`
			FROM calls k JOIN conversations c ON c.id = k.conv_id WHERE k.id=$1 AND k.conv_id=$2`,
			in.Voicemail.Call, convID, me.ID).Scan(&ok, &theirs, &takes); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return 0, 0, err
		}
		if !ok || !strings.HasPrefix(files[0].Mime, "audio/") {
			return 0, 0, herr.BadRequestf("a voicemail is an audio file left for a call in this conversation")
		}
		if in.BridgeUser == "" { // a person, about a call here (§6.9); bridges answer for their own (§10.11)
			if !theirs {
				return 0, 0, herr.BadRequestf("a voicemail is left by the caller, after the call")
			}
			if !takes {
				return 0, 0, herr.Forbiddenf("They don't take voicemail, or the call was answered.")
			}
		}
		voicemail, _ = json.Marshal(in.Voicemail)
	}
	filesJSON, _ := json.Marshal(files)
	// Bots that read only mentions receive this message if it mentions
	// them or replies to them (spec §11.2), decided now.
	toBots, err := s.mentionedBots(ctx, tx, convID, in)
	if err != nil {
		return 0, 0, err
	}
	var origin []byte
	if in.Origin != nil {
		origin, _ = json.Marshal(in.Origin)
	}
	card, fallback, err := newCard(in)
	if err != nil {
		return 0, 0, err
	}
	var n int64
	var callsOnly bool
	if err := tx.QueryRow(ctx, `UPDATE conversations SET last_n = last_n + 1 WHERE id=$1 RETURNING last_n, shared_to IS NOT NULL`, convID).Scan(&n, &callsOnly); err != nil {
		return 0, 0, err
	}
	if callsOnly { // someone allowed on a line calls from it, nothing else (§10.11)
		return 0, 0, herr.Forbiddenf("This chat is for calls only.")
	}
	if !in.Later {
		if _, err := tx.Exec(ctx, `UPDATE members SET read_n=$3 WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL AND read_n < $3`, convID, me.ID, n); err != nil {
			return 0, 0, err
		}
	}
	if seq, err = appendEvent(ctx, tx, &convID, nil, "msg.new", msgRef{ID: msgID}); err != nil {
		return 0, 0, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO messages (id, conv_id, n, seq, sender_id, device_id, txn, txn_hash, type, body, fallback, files, reply_to, sent_at, origin,
		to_bots, actions, interaction, voicemail, card)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20)`,
		msgID, convID, n, seq, me.ID, deviceID, in.Txn, hash, in.Type, in.Body, fallback, filesJSON, in.ReplyTo, in.Sent, origin,
		toBots, actionsJSON(in.Actions), interactionJSON(in.Interaction), voicemail, card); err != nil {
		return 0, 0, err
	}
	for _, f := range files {
		if _, err := tx.Exec(ctx, `INSERT INTO message_files (message_id, file_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, msgID, f.ID); err != nil {
			return 0, 0, err
		}
	}
	// The XMPP id commits with the message: a session that reads the
	// message must already know the id its sender chose.
	if err := recordXMPPID(ctx, tx, msgID, convID, in.XMPPID); err != nil {
		return 0, 0, err
	}
	return seq, n, nil
}

// checkReplyTo: a reply is to a message of the same conversation that the
// sender can see (spec §6.5).
func checkReplyTo(ctx context.Context, q querier, me User, convID string, in *SendInput) error {
	if in.ReplyTo == nil {
		return nil
	}
	viewer := me.ID
	if in.BridgeUser != "" {
		viewer = in.BridgeUser
	}
	var ok bool
	if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM messages m WHERE m.id=$2 AND m.conv_id=$3 AND `+visibleMsg+`)`,
		viewer, *in.ReplyTo, convID).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return herr.BadRequestf("reply_to is not a message in this conversation")
	}
	return nil
}

// replay returns the message already sent with (device, txn), or nil.
func (s *Store) replay(ctx context.Context, viewerID, deviceID, convID, txn string, hash []byte) (*Message, error) {
	var id, conv string
	var old []byte
	err := s.Pool.QueryRow(ctx, `SELECT id, conv_id, txn_hash FROM messages WHERE device_id=$1 AND txn=$2`, deviceID, txn).Scan(&id, &conv, &old)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if conv != convID || !bytes.Equal(old, hash) {
		return nil, herr.New(herr.ConflictTxn, "txn was already used for a different message")
	}
	return s.Message(ctx, viewerID, id)
}

// resolveFiles checks the sender may use each file (they uploaded it, or can
// see a message carrying it) and fills in mime, size and dimensions.
func (s *Store) resolveFiles(ctx context.Context, q querier, userID, alsoUploader string, in []FileRef) ([]FileRef, error) {
	out := make([]FileRef, 0, len(in))
	for _, f := range in {
		var ok bool
		if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM uploads WHERE file_id=$2 AND (user_id=$1 OR user_id=$3))`,
			userID, f.ID, alsoUploader).Scan(&ok); err != nil {
			return nil, err
		}
		if !ok {
			var err error
			if ok, err = s.canSeeFile(ctx, q, userID, f.ID); err != nil {
				return nil, err
			}
		}
		if !ok {
			return nil, herr.BadRequestf("unknown file " + f.ID)
		}
		r := FileRef{ID: f.ID, Name: f.Name, DurationMS: f.DurationMS}
		if err := q.QueryRow(ctx, `SELECT mime, size, width, height FROM files WHERE id=$1`, f.ID).Scan(&r.Mime, &r.Size, &r.W, &r.H); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

// Ephemeral builds a persist:false message (n=0) for the hub; nothing is stored.
// It returns the message and the conversation's current member IDs. A retry
// with the same (device, txn) within a couple of minutes returns the original
// message and nil members: it was delivered already (ephemeral.go).
func (s *Store) Ephemeral(ctx context.Context, me User, deviceID, convID string, in *SendInput) (*Message, []string, error) {
	if err := in.Validate(); err != nil {
		return nil, nil, err
	}
	hash := txnHash(convID, in)
	if m, err := s.ephTxns.recall(deviceID, in.Txn, hash, time.Now()); m != nil || err != nil {
		return m, nil, err
	}
	if _, ok, err := memberRole(ctx, s.Pool, convID, me.ID); err != nil {
		return nil, nil, err
	} else if !ok {
		return nil, nil, herr.NotFoundf("no such conversation")
	}
	if err := s.checkQuiet(ctx, s.Pool, me.ID, convID); err != nil {
		return nil, nil, err
	}
	if err := checkReplyTo(ctx, s.Pool, me, convID, in); err != nil {
		return nil, nil, err
	}
	if err := s.checkSend(ctx, s.Pool, me.ID, convID, in); err != nil {
		return nil, nil, err
	}
	fed, err := convFed(ctx, s.Pool, convID)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now().UTC()
	m := &Message{ID: ids.New(ids.Message), Conv: convID, N: 0, From: From{Addr: s.addr(me.Addr, fed), Device: deviceID},
		TS: TS{Sent: in.Sent, Recv: now}, Type: in.Type, Body: in.Body, Fallback: in.Fallback, ReplyTo: in.ReplyTo, Persist: false}
	members, err := s.MemberIDs(ctx, convID)
	if err != nil {
		return nil, nil, err
	}
	if members, err = s.withoutHeld(ctx, convID, members); err != nil { // spec §6.10
		return nil, nil, err
	}
	members, err = s.ephemeralAudience(ctx, convID, members, in) // bots read only what concerns them (§11.2)
	if err == nil {
		s.ephTxns.remember(deviceID, in.Txn, hash, m, now)
	}
	return m, members, err
}

// withoutHeld drops the users held in a conversation (spec §6.10).
func (s *Store) withoutHeld(ctx context.Context, convID string, users []string) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT user_id FROM members WHERE conv_id=$1 AND left_seq IS NULL AND hold IS NOT NULL`, convID)
	if err != nil {
		return nil, err
	}
	held, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(held) == 0 {
		return users, err
	}
	out := users[:0:0]
	for _, u := range users {
		if !slices.Contains(held, u) {
			out = append(out, u)
		}
	}
	return out, nil
}

// VisibleMessage returns one message if the viewer may read it (§6.4).
func (s *Store) VisibleMessage(ctx context.Context, viewerID, id string) (*Message, error) {
	var ok bool
	if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM messages m WHERE m.id=$2 AND `+visibleMsg+`)`, viewerID, id).Scan(&ok); err != nil {
		return nil, err
	}
	if !ok {
		return nil, herr.NotFoundf("no such message")
	}
	return s.Message(ctx, viewerID, id)
}

// Message returns one message as the viewer sees it.
func (s *Store) Message(ctx context.Context, viewerID, id string) (*Message, error) {
	ms, err := s.loadMessages(ctx, s.Pool, viewerID, []string{id})
	if err != nil {
		return nil, err
	}
	if m, ok := ms[id]; ok {
		return m, nil
	}
	return nil, herr.NotFoundf("no such message")
}

// loadMessages builds messages (current state, with reactions and signed file
// URLs for the viewer). It does not check visibility; callers do.
func (s *Store) loadMessages(ctx context.Context, q querier, viewerID string, idList []string) (map[string]*Message, error) {
	out := map[string]*Message{}
	if len(idList) == 0 {
		return out, nil
	}
	rows, err := q.Query(ctx, `SELECT m.id, m.conv_id, m.n, u.localpart, c.federation, m.device_id, m.sent_at, m.recv_at, m.type,
		m.body, m.fallback, m.files, m.reply_to, m.origin, m.edited, m.deleted, m.actions, m.interaction,
		CASE WHEN (m.sender_id = $1 OR m.device_id IN (SELECT device_id FROM bridges WHERE user_id = $1)) AND m.type NOT LIKE 'hfcp.%' THEN m.txn ELSE '' END, m.call_id, m.voicemail, CASE WHEN m.sender_id = $1 THEN m.undelivered END,
		m.recording, `+inRecordedCall+`, m.transcript, coalesce(m.transcript_lang, ''), m.card,
		m.sender_id, u.domain IS NULL AND u.kind <> 'bridged'
		FROM messages m JOIN users u ON u.id = m.sender_id JOIN conversations c ON c.id = m.conv_id
		WHERE m.id = ANY($2)`, viewerID, idList)
	if err != nil {
		return nil, err
	}
	callOf := map[string]string{} // call id -> message id
	senders := map[string]sender{}
	for rows.Next() {
		m := &Message{Persist: true}
		var lp, fed string
		var body, files, origin, actions, inter, voicemail, recording, card []byte
		var heard bool
		var callID, said *string
		var lang string
		var from sender
		if err := rows.Scan(&m.ID, &m.Conv, &m.N, &lp, &fed, &m.From.Device, &m.TS.Sent, &m.TS.Recv, &m.Type,
			&body, &m.Fallback, &files, &m.ReplyTo, &origin, &m.Edited, &m.Deleted, &actions, &inter, &m.Txn, &callID, &voicemail, &m.Undelivered, &recording, &heard, &said, &lang, &card, &from.id, &from.home); err != nil {
			return nil, err
		}
		if callID != nil && !m.Deleted {
			callOf[*callID] = m.ID
		}
		m.size = 500 + len(body) + len(files) + len(origin) + len(actions)
		if m.Fallback != nil {
			m.size += len(*m.Fallback)
		}
		m.From.Addr = s.addr(lp, fed)
		m.TS.Recv = m.TS.Recv.UTC()
		if m.TS.Sent != nil {
			t := m.TS.Sent.UTC()
			m.TS.Sent = &t
		}
		if len(origin) > 0 {
			m.Origin = origin
		}
		if !m.Deleted {
			if len(voicemail) > 0 {
				m.Voicemail = &Voicemail{}
				if err := json.Unmarshal(voicemail, m.Voicemail); err != nil {
					return nil, err
				}
			}
			if said != nil && *said != "" {
				m.Transcript = &Transcript{Text: *said, Lang: lang}
			}
			if len(body) > 0 && string(body) != "null" {
				m.Body = &Body{}
				if err := json.Unmarshal(body, m.Body); err != nil {
					return nil, err
				}
			}
			if err := json.Unmarshal(files, &m.Files); err != nil {
				return nil, err
			}
			if len(recording) > 0 {
				m.Recording = &RecordingRef{}
				if err := json.Unmarshal(recording, m.Recording); err != nil {
					return nil, err
				}
				if !heard {
					m.Files = nil
				}
			}
			if len(actions) > 0 {
				if err := json.Unmarshal(actions, &m.Actions); err != nil {
					return nil, err
				}
			}
			if len(inter) > 0 {
				m.Interaction = &InteractionRef{}
				if err := json.Unmarshal(inter, m.Interaction); err != nil {
					return nil, err
				}
				m.Interaction.By = s.addr(m.Interaction.By, fed)
			}
			if k, ok := cardKinds[m.Type]; ok && len(card) > 0 {
				if err := k.serve(s, m, card, fed); err != nil {
					return nil, err
				}
			}
			if from.lp = lp; len(m.Files) > 0 && m.Voicemail == nil && m.Recording == nil {
				senders[m.ID] = from
			}
			for i := range m.Files {
				m.Files[i].URL = s.Signer.URL(m.Files[i].ID, viewerID, time.Now())
				if media.HasThumb(m.Files[i].Mime, m.Files[i].W, m.Files[i].H) {
					m.Files[i].Thumb = s.Signer.ThumbURL(m.Files[i].ID, viewerID, time.Now())
				}
				m.size += len(m.Files[i].URL) + len(m.Files[i].Thumb)
			}
		}
		out[m.ID] = m
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := s.withoutBlocked(ctx, q, viewerID, out, senders); err != nil {
		return nil, err
	}
	if len(callOf) > 0 {
		callIDs := make([]string, 0, len(callOf))
		for k := range callOf {
			callIDs = append(callIDs, k)
		}
		calls, err := s.loadCalls(ctx, q, callIDs)
		if err != nil {
			return nil, err
		}
		for k, mid := range callOf {
			out[mid].Call = calls[k]
		}
	}
	rrows, err := q.Query(ctx, `SELECT r.message_id, r.key, u.localpart, c.federation FROM reactions r
		JOIN users u ON u.id = r.user_id JOIN messages m ON m.id = r.message_id JOIN conversations c ON c.id = m.conv_id
		WHERE r.message_id = ANY($1) ORDER BY r.created_at, u.localpart`, idList)
	if err != nil {
		return nil, err
	}
	for rrows.Next() {
		var mid, key, lp, fed string
		if err := rrows.Scan(&mid, &key, &lp, &fed); err != nil {
			return nil, err
		}
		if m := out[mid]; m != nil && !m.Deleted {
			if m.Reactions == nil {
				m.Reactions = map[string][]string{}
			}
			a := s.addr(lp, fed)
			m.Reactions[key] = append(m.Reactions[key], a)
			m.size += len(key) + len(a)
		}
	}
	return out, rrows.Err()
}

// History pages messages before n (0 means from the end), ascending by n.
// A past member can still page the history from their membership.
func (s *Store) History(ctx context.Context, viewerID, convID string, before int64, limit int) ([]*Message, bool, error) {
	var ok bool
	if b := s.BridgeOfUser(viewerID); b != nil {
		var err error
		if ok, err = s.BridgeMayView(ctx, s.Pool, b, convID); err != nil {
			return nil, false, err
		}
	} else if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM members WHERE conv_id=$1 AND user_id=$2)`,
		convID, viewerID).Scan(&ok); err != nil {
		return nil, false, err
	}
	if !ok {
		return nil, false, herr.NotFoundf("no such conversation")
	}
	ms, _, more, err := s.history(ctx, s.Pool, viewerID, convID, before, limit, maxPageBytes)
	return ms, more, err
}

// An answer ends when it has this many bytes of messages, however few they
// are: one member's huge messages must not make everyone else's requests
// take up the server's memory. Clients ask for the rest as for any next page.
const (
	maxPageBytes = 4 << 20 // a page of history, a batch of events
	maxSyncBytes = 8 << 20 // GET /sync altogether…
	maxSyncConv  = 1 << 20 // …and for one conversation
	loadChunk    = 50      // messages loaded before looking at their size
)

// history returns the newest messages before a number, oldest first, how many
// bytes they take, and whether there are more. It ends at maxBytes, with one
// message at least.
func (s *Store) history(ctx context.Context, q querier, viewerID, convID string, before int64, limit, maxBytes int) ([]*Message, int, bool, error) {
	if before <= 0 {
		before = 1<<62 - 1
	}
	rows, err := q.Query(ctx, `SELECT m.id FROM messages m WHERE m.conv_id=$2 AND m.n < $3 AND `+visibleMsg+`
		ORDER BY m.n DESC LIMIT $4`, viewerID, convID, before, limit+1)
	if err != nil {
		return nil, 0, false, err
	}
	idList, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, 0, false, err
	}
	more := len(idList) > limit
	if more {
		idList = idList[:limit]
	}
	out := []*Message{} // newest first
	size := 0
	for i := 0; i < len(idList) && size < maxBytes; i += loadChunk {
		part := idList[i:min(i+loadChunk, len(idList))]
		ms, err := s.loadMessages(ctx, q, viewerID, part)
		if err != nil {
			return nil, 0, false, err
		}
		for _, id := range part {
			m := ms[id]
			if len(out) > 0 && size+m.size > maxBytes {
				size = maxBytes // full
				break
			}
			out, size = append(out, m), size+m.size
		}
	}
	more = more || len(out) < len(idList)
	slices.Reverse(out)
	return out, size, more, nil
}

// lockMessage locks a message row the viewer can act on as a current member.
// The conversation is locked first, as in a removal: once someone is out,
// nothing of theirs is written any more.
func lockMessage(ctx context.Context, tx pgx.Tx, viewerID, msgID string) (convID, senderID, typ string, deleted bool, role string, err error) {
	if _, err = tx.Exec(ctx, `SELECT 1 FROM conversations WHERE id=(SELECT conv_id FROM messages WHERE id=$1) FOR NO KEY UPDATE`, msgID); err != nil {
		return
	}
	err = tx.QueryRow(ctx, `SELECT m.conv_id, m.sender_id, m.type, m.deleted, mb.role FROM messages m
		JOIN conversations c ON c.id = m.conv_id
		JOIN members mb ON mb.conv_id = m.conv_id AND mb.user_id = $1 AND mb.left_seq IS NULL AND mb.hold IS NULL
		JOIN users mu ON mu.id = mb.user_id
			AND ((c.history = 'shared' AND mu.bridge_id IS NULL AND mu.kind <> 'bot') OR m.seq >= mb.joined_seq)
		WHERE m.id = $2 AND `+botReads+` FOR NO KEY UPDATE OF m`, viewerID, msgID).Scan(&convID, &senderID, &typ, &deleted, &role)
	if errors.Is(err, pgx.ErrNoRows) {
		err = herr.NotFoundf("no such message")
	}
	return
}

// Edit replaces a message's body (sender only), keeping the old one as a revision.
func (s *Store) Edit(ctx context.Context, me User, msgID string, body *Body) (*Message, int64, error) {
	if body == nil {
		return nil, 0, herr.BadRequestf("body is required")
	}
	if err := body.Validate(); err != nil {
		return nil, 0, err
	}
	var seq int64
	var convID string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		conv, sender, typ, deleted, _, err := lockMessage(ctx, tx, me.ID, msgID)
		if err != nil {
			return err
		}
		convID = conv
		if err := editable(sender == me.ID, typ, deleted, body); err != nil {
			return err
		}
		if err := s.checkQuiet(ctx, tx, me.ID, conv); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO revisions (message_id, rev, body)
			SELECT id, (SELECT coalesce(max(rev), 0) + 1 FROM revisions WHERE message_id=$1), coalesce(body, '{"text":""}')
			FROM messages WHERE id=$1`, msgID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE messages SET body=$2, edited=true WHERE id=$1`, msgID, body); err != nil {
			return err
		}
		seq, err = appendEvent(ctx, tx, &convID, nil, "msg.edited", msgRef{ID: msgID})
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	m, err := s.Message(ctx, me.ID, msgID)
	return m, seq, err
}

// editable: whether a message takes this new body, from its sender.
func editable(own bool, typ string, deleted bool, body *Body) error {
	switch {
	case !own:
		return herr.Forbiddenf("only the sender can edit")
	case deleted:
		return herr.BadRequestf("message is deleted")
	case strings.HasPrefix(typ, "hfcp."):
		return herr.BadRequestf("messages written by the server can't be edited")
	case cardKinds[typ].start != nil:
		return herr.BadRequestf("a " + typ + " is changed through its own endpoints")
	case typ == "msg.text" && strings.TrimSpace(body.Text) == "":
		return herr.BadRequestf("msg.text needs body.text")
	}
	return nil
}

// purgeMessage tombstones a locked message: its body, files, reactions and
// revisions go, and msg.deleted is appended.
func purgeMessage(ctx context.Context, tx pgx.Tx, conv, msgID string) (int64, error) {
	for _, q := range []string{
		`UPDATE messages SET body=NULL, fallback=NULL, files='[]', call_id=NULL, actions=NULL, interaction=NULL, voicemail=NULL, transcript=NULL, transcript_lang=NULL, recording=NULL, undelivered=NULL, card=NULL, deleted=true WHERE id=$1`,
		`DELETE FROM revisions WHERE message_id=$1`,
		`DELETE FROM reactions WHERE message_id=$1`,
		`DELETE FROM message_files WHERE message_id=$1`,
		`DELETE FROM pins WHERE message_id=$1`,
	} {
		if _, err := tx.Exec(ctx, q, msgID); err != nil {
			return 0, err
		}
	}
	return appendEvent(ctx, tx, &conv, nil, "msg.deleted", msgRef{ID: msgID})
}

// Delete tombstones a message (sender or conversation owner) and purges its
// content: body, files, reactions and every revision. n stays reserved.
func (s *Store) Delete(ctx context.Context, me User, msgID string) (*Message, int64, error) {
	var seq int64
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		conv, sender, _, deleted, role, err := lockMessage(ctx, tx, me.ID, msgID)
		if err != nil {
			return err
		}
		if sender != me.ID && (role != "owner" || s.BotOf(me.ID) != nil) {
			// Bots are owners of their direct conversations, but delete only their own messages (§11.3).
			return herr.Forbiddenf("only the sender or an owner can delete")
		}
		if deleted {
			return nil
		}
		seq, err = purgeMessage(ctx, tx, conv, msgID)
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	m, err := s.Message(ctx, me.ID, msgID)
	return m, seq, err
}

type reactionChange struct {
	Message string `json:"message"`
	Key     string `json:"key"`
	Addr    string `json:"addr"`
}

// React adds or removes the viewer's reaction. It returns seq 0 if nothing changed.
func (s *Store) React(ctx context.Context, me User, msgID, key string, add bool) (string, int64, error) {
	if !ValidReactionKey(key) {
		return "", 0, herr.BadRequestf("a reaction is one emoji, at most 64 bytes")
	}
	var seq int64
	var convID string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		conv, _, _, deleted, _, err := lockMessage(ctx, tx, me.ID, msgID)
		if err != nil {
			return err
		}
		convID = conv
		if deleted {
			return herr.BadRequestf("message is deleted")
		}
		var q, typ string
		if add {
			if err := s.checkQuiet(ctx, tx, me.ID, convID); err != nil {
				return err
			}
			var others int // the message row is locked: nobody adds one meanwhile
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM reactions WHERE message_id=$1 AND user_id=$2 AND key<>$3`, msgID, me.ID, key).Scan(&others); err != nil {
				return err
			}
			if others >= MaxReactions {
				return herr.BadRequestf(fmt.Sprintf("at most %d reactions per person on a message", MaxReactions))
			}
			q, typ = `INSERT INTO reactions (message_id, key, user_id) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, "reaction.added"
		} else {
			q, typ = `DELETE FROM reactions WHERE message_id=$1 AND key=$2 AND user_id=$3`, "reaction.removed"
		}
		tag, err := tx.Exec(ctx, q, msgID, key, me.ID)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		fed, err := convFed(ctx, tx, convID)
		if err != nil {
			return err
		}
		seq, err = appendEvent(ctx, tx, &convID, nil, typ, reactionChange{Message: msgID, Key: key, Addr: s.addr(me.Addr, fed)})
		return err
	})
	return convID, seq, err
}

// MarkRead moves the viewer's read marker forward (never back). It returns
// seq 0 if nothing changed.
func (s *Store) MarkRead(ctx context.Context, me User, convID string, n int64) (int64, error) {
	if n < 0 {
		return 0, herr.BadRequestf("n must be >= 0")
	}
	var seq int64
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		_, fed, err := lockConv(ctx, tx, convID)
		if err != nil {
			return err
		}
		var lastN int64
		if err := tx.QueryRow(ctx, `SELECT last_n FROM conversations WHERE id=$1`, convID).Scan(&lastN); err != nil {
			return err
		}
		if n > lastN {
			n = lastN
		}
		tag, err := tx.Exec(ctx, `UPDATE members SET read_n=$3 WHERE conv_id=$1 AND user_id=$2 AND left_seq IS NULL AND hold IS NULL AND read_n < $3`, convID, me.ID, n)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			if _, ok, err := memberRole(ctx, tx, convID, me.ID); err != nil {
				return err
			} else if !ok {
				return herr.NotFoundf("no such conversation")
			}
			return nil
		}
		seq, err = appendEvent(ctx, tx, &convID, nil, "read.updated", struct {
			Addr string `json:"addr"`
			N    int64  `json:"n"`
		}{s.addr(me.Addr, fed), n})
		return err
	})
	return seq, err
}

// Typing checks the viewer is a current member and returns their address in
// this conversation and the IDs of the other current members.
func (s *Store) Typing(ctx context.Context, me User, convID string) (string, []string, error) {
	// Held members (spec §6.10) neither see typing nor type.
	rows, err := s.Pool.Query(ctx, `SELECT mb.user_id, c.federation FROM members mb JOIN conversations c ON c.id = mb.conv_id
		WHERE mb.conv_id=$1 AND mb.left_seq IS NULL AND mb.hold IS NULL`, convID)
	if err != nil {
		return "", nil, err
	}
	defer rows.Close()
	var others []string
	var fed string
	member := false
	for rows.Next() {
		var uid string
		if err := rows.Scan(&uid, &fed); err != nil {
			return "", nil, err
		}
		if uid == me.ID {
			member = true
		} else {
			others = append(others, uid)
		}
	}
	if err := rows.Err(); err != nil {
		return "", nil, err
	}
	if !member {
		return "", nil, herr.NotFoundf("no such conversation")
	}
	if s.checkQuiet(ctx, s.Pool, me.ID, convID) != nil {
		others = nil // a child in quiet hours can't send it either
	}
	return s.addr(me.Addr, fed), others, nil
}
