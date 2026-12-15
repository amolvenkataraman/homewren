// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

// Moving an external hcp-matrix gateway's bridge into hcpd (spec §10.10):
// the same Matrix device keeps running, without a new login. Its JSON
// state becomes rows in bridge_matrix; its crypto store's rows move with
// the account id changed to the HCP bridge id; its sealed access token is
// opened with the gateway's key and returned for hcpd to seal again with
// bridges.key, with the gateway's pickle key (the Olm state stays pickled
// with it). Nothing contacts Matrix.

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
)

// legacyState is the external gateway's state file.
type legacyState struct {
	Cursor       int64                      `json:"cursor"`
	Started      bool                       `json:"started"`
	BridgeDevice string                     `json:"bridge_device"`
	Accounts     map[string]*legacyAccount  `json:"accounts"`
	Portals      map[string]*Portal         `json:"portals"`
	Links        map[string]*Link           `json:"links"`
	Reactions    map[string]*Reaction       `json:"reactions"`
	Ghosts       map[string]*legacyGhost    `json:"ghosts"`
	Handled      map[string]int64           `json:"handled"`
	Echoes       map[string]int64           `json:"echoes"`
	Invites      map[string]json.RawMessage `json:"invites"`
}

type legacyAccount struct {
	Addr       string `json:"addr"`
	UserID     string `json:"user_id"`
	DeviceID   string `json:"device_id"`
	Homeserver string `json:"homeserver"`
	Token      string `json:"token"`
	NextBatch  string `json:"next_batch"`
	Problem    string `json:"problem"`
	Created    int64  `json:"created"` // Unix seconds
}

type legacyGhost struct {
	UserID      string `json:"user_id"`
	Addr        string `json:"username"`
	DisplayName string `json:"display_name"`
}

// ImportSource is an external gateway's data.
type ImportSource struct {
	StateFile string  // hcp-matrix-state.json
	SecretKey string  // the gateway's secret key (base64), from its key file
	CryptoDB  *sql.DB // its crypto database (mautrix's tables)
}

// Imported is what hcpd seals and records for the moved account.
type Imported struct {
	Account                Account
	AccessToken            string
	PickleKey              []byte
	IdentityKey            string
	Portals, Links, Ghosts int
	CryptoRows             map[string]int
}

// legacyBox opens the gateway's sealed values (its secret package).
type legacyBox struct {
	aead cipher.AEAD
	key  []byte
}

func newLegacyBox(s string) (*legacyBox, error) {
	s = strings.TrimSpace(s)
	var key []byte
	for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
		if k, err := enc.DecodeString(s); err == nil {
			key = k
			break
		}
	}
	if len(key) != 32 {
		return nil, errors.New("the gateway's secret key isn't 32 bytes of base64")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &legacyBox{aead: aead, key: key}, nil
}

func (b *legacyBox) open(label, sealed string) (string, error) {
	rest, ok := strings.CutPrefix(sealed, "v1:")
	if !ok {
		return "", errors.New("unknown sealed format")
	}
	raw, err := base64.RawURLEncoding.DecodeString(rest)
	if err != nil || len(raw) < b.aead.NonceSize() {
		return "", errors.New("damaged sealed value")
	}
	n := b.aead.NonceSize()
	plain, err := b.aead.Open(nil, raw[:n], raw[n:], []byte(label))
	if err != nil {
		return "", errors.New("the access token doesn't open with that secret key")
	}
	return string(plain), nil
}

func (b *legacyBox) derive(purpose string) []byte {
	m := hmac.New(sha256.New, b.key)
	m.Write([]byte("hcp-matrix-v1\n" + purpose))
	return m.Sum(nil)
}

// Tables of mautrix's crypto store keyed by account; the others are shared
// by every account in a store and are merged.
var cryptoOwned = []string{"crypto_account", "crypto_olm_session", "crypto_olm_message_hash",
	"crypto_megolm_inbound_session", "crypto_megolm_outbound_session", "crypto_secrets"}

var cryptoShared = []string{"crypto_device", "crypto_tracked_user", "crypto_cross_signing_keys",
	"crypto_cross_signing_signatures", "crypto_megolm_outbound_session_shared", "crypto_message_index",
	"mx_room_state", "mx_user_profile", "mx_registrations"}

// Import moves an external gateway's bridge into the worker's schema (dst,
// whose search_path is bridge_matrix; its mautrix tables are created
// first). bridgeID is the HCP bridge, owner its owner's address. It
// refuses if the bridge already has state there.
func Import(ctx context.Context, src ImportSource, dst *sql.DB, bridgeID, owner string) (*Imported, error) {
	raw, err := os.ReadFile(src.StateFile)
	if err != nil {
		return nil, err
	}
	var ls legacyState
	if err := json.Unmarshal(raw, &ls); err != nil {
		return nil, fmt.Errorf("reading the state file: %w", err)
	}
	la := ls.Accounts[owner]
	if la == nil {
		return nil, fmt.Errorf("the state file has no Matrix account for %s (it has %d)", owner, len(ls.Accounts))
	}
	box, err := newLegacyBox(src.SecretKey)
	if err != nil {
		return nil, err
	}
	token, err := box.open("token:"+la.Addr, la.Token)
	if err != nil {
		return nil, err
	}
	pickle := box.derive("crypto-pickle")
	var exists bool
	if err := dst.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM accounts WHERE bridge_id=$1) OR EXISTS (SELECT 1 FROM portals WHERE bridge_id=$1)`, bridgeID).Scan(&exists); err != nil {
		return nil, err
	}
	if exists {
		return nil, errors.New("this bridge already has built-in state; delete it first (or use another bridge)")
	}
	cr, err := NewCrypto(ctx, dst) // creates or upgrades mautrix's tables in bridge_matrix
	if err != nil {
		return nil, err
	}
	// The crypto rows: the account's own, renamed; the shared ones merged.
	var srcAccount string
	if err := src.CryptoDB.QueryRowContext(ctx, `SELECT account_id FROM crypto_account WHERE device_id=$1`, la.DeviceID).Scan(&srcAccount); err != nil {
		return nil, fmt.Errorf("the crypto database has no account for device %s: %w", la.DeviceID, err)
	}
	var srcVer, dstVer int
	_ = src.CryptoDB.QueryRowContext(ctx, `SELECT version FROM crypto_version`).Scan(&srcVer)
	_ = dst.QueryRowContext(ctx, `SELECT version FROM crypto_version`).Scan(&dstVer)
	if srcVer > dstVer {
		return nil, fmt.Errorf("the gateway's crypto store (version %d) is newer than hcpd's (%d)", srcVer, dstVer)
	}
	counts := map[string]int{}
	tx, err := dst.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	for _, t := range append(append([]string{}, cryptoOwned...), cryptoShared...) {
		n, err := copyTable(ctx, src.CryptoDB, tx, t, srcAccount, bridgeID)
		if err != nil {
			return nil, fmt.Errorf("copying %s: %w", t, err)
		}
		counts[t] = n
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	dev, ik, err := cr.Identity(ctx, bridgeID, pickle)
	if err != nil {
		return nil, fmt.Errorf("the moved Olm account doesn't open with the gateway's pickle key: %w", err)
	}
	if dev != la.DeviceID {
		return nil, fmt.Errorf("the moved Olm account is for device %s, not %s", dev, la.DeviceID)
	}
	// The bridge's state.
	st, err := OpenStore(ctx, dst, bridgeID, owner)
	if err != nil {
		return nil, err
	}
	acct := Account{UserID: la.UserID, DeviceID: la.DeviceID, Homeserver: la.Homeserver, NextBatch: la.NextBatch,
		Problem: la.Problem, Created: la.Created * 1000}
	if err := st.SaveAccount(ctx, &acct); err != nil {
		return nil, err
	}
	if ls.BridgeDevice != "" {
		if err := st.SetBridgeDevice(ctx, ls.BridgeDevice); err != nil {
			return nil, err
		}
	}
	for _, p := range ls.Portals {
		if p.Owner != "" && p.Owner != owner {
			continue
		}
		if p.Members == nil {
			p.Members = map[string]bool{}
		}
		if err := st.SavePortal(ctx, p); err != nil {
			return nil, err
		}
	}
	for _, g := range ls.Ghosts {
		if err := st.SaveGhost(ctx, &Ghost{UserID: g.UserID, Addr: g.Addr, DisplayName: g.DisplayName}); err != nil {
			return nil, err
		}
	}
	links := make([]*Link, 0, len(ls.Links))
	for _, l := range ls.Links {
		if st.Portal(l.RoomID) != nil {
			links = append(links, l)
		}
	}
	sort.Slice(links, func(i, j int) bool { return links[i].N < links[j].N })
	for _, l := range links {
		if err := st.PutLink(ctx, l); err != nil {
			return nil, err
		}
	}
	for _, r := range ls.Reactions {
		if err := st.PutReaction(ctx, r); err != nil {
			return nil, err
		}
	}
	for ev := range ls.Handled {
		kind, key := markEvent, ev
		if k, ok := strings.CutPrefix(ev, "cmd:"); ok {
			kind, key = markCmd, k
		}
		if err := st.MarkNow(ctx, kind, key); err != nil {
			return nil, err
		}
	}
	for k := range ls.Echoes {
		if err := st.MarkNow(ctx, markEcho, k); err != nil {
			return nil, err
		}
	}
	if ls.Started {
		if err := st.SaveFeed(ctx, ls.Cursor); err != nil {
			return nil, err
		}
	}
	return &Imported{Account: acct, AccessToken: token, PickleKey: pickle, IdentityKey: ik,
		Portals: len(st.Portals()), Links: len(links), Ghosts: len(ls.Ghosts), CryptoRows: counts}, nil
}

// copyTable copies a table's rows from the gateway's database, renaming the
// account in account-keyed tables. Columns are the destination's; rows go
// through JSON so every type survives.
func copyTable(ctx context.Context, src *sql.DB, tx *sql.Tx, table, fromAccount, toAccount string) (int, error) {
	var exists bool
	if err := src.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = current_schema() AND table_name=$1)`, table).Scan(&exists); err != nil {
		return 0, err
	}
	if !exists {
		return 0, nil
	}
	q := `SELECT row_to_json(t)::text FROM ` + table + ` t`
	owned := false
	for _, o := range cryptoOwned {
		if o == table {
			owned = true
		}
	}
	var rows *sql.Rows
	var err error
	if owned {
		rows, err = src.QueryContext(ctx, q+` WHERE account_id=$1`, fromAccount)
	} else {
		rows, err = src.QueryContext(ctx, q)
	}
	if err != nil {
		return 0, err
	}
	var all []string
	for rows.Next() {
		var j string
		if err := rows.Scan(&j); err != nil {
			rows.Close()
			return 0, err
		}
		all = append(all, j)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, j := range all {
		if owned {
			var m map[string]any
			if err := json.Unmarshal([]byte(j), &m); err != nil {
				return 0, err
			}
			m["account_id"] = toAccount
			b, _ := json.Marshal(m)
			j = string(b)
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO `+table+` SELECT * FROM json_populate_record(NULL::`+table+`, $1::json) ON CONFLICT DO NOTHING`, j)
		if err != nil {
			return 0, err
		}
		if c, _ := res.RowsAffected(); c > 0 {
			n++
		}
	}
	return n, nil
}
