// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

// Moving an external hcp-matrix gateway's bridge into homewren (spec §10.10):
// the same Matrix device keeps running, without a new login. Its JSON
// state becomes rows in bridge_matrix; its crypto store's rows move with
// the account id changed to the HFCP bridge id; its sealed access token is
// opened with the gateway's key and returned for homewren to seal again with
// bridges.key, with the gateway's pickle key (the Olm state stays pickled
// with it). Nothing contacts Matrix.
//
// The gateway and homewren must never both run that device: each would advance
// the Olm sessions without the other, and chats would break for good. So the
// import holds the gateway's own lock from start to end (a running gateway
// refuses it), and moves the state file away, leaving a note in its place
// that the gateway can't read as its state: it refuses to start until Undo,
// which works until the bridge has run in homewren. (An absent state file
// wouldn't do: the gateway then starts afresh.) Everything is written in one
// transaction, so an import that fails leaves nothing behind.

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
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"maunium.net/go/mautrix/crypto/olm"

	"homewren/internal/bridgehost"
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
	// Homeserver, if set, is the client API address to use from now on: the
	// gateway may have used http:// or this machine's loopback address, which
	// the built-in bridge refuses.
	Homeserver string
	Scope      bridgehost.Scope // the HFCP bridge's reaches
	TestMode   bool             // http:// to a loopback homeserver is allowed
}

// Imported is what homewren seals and records for the moved account.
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

// Tables of mautrix's crypto store keyed by account, and the others.
var cryptoOwned = []string{"crypto_account", "crypto_olm_session", "crypto_olm_message_hash",
	"crypto_megolm_inbound_session", "crypto_megolm_outbound_session", "crypto_secrets"}

var cryptoShared = []string{"crypto_device", "crypto_tracked_user", "crypto_cross_signing_keys",
	"crypto_cross_signing_signatures", "crypto_megolm_outbound_session_shared", "crypto_message_index",
	"mx_room_state", "mx_user_profile", "mx_registrations"}

// movedSuffix is added to a moved gateway's state file.
const movedSuffix = ".moved-to-homewren"

// movedFile is where a moved gateway's state file is: earlier releases used
// another ending.
func movedFile(path string) string {
	if old := path + ".moved-to-hcpd"; fileExists(old) {
		return old
	}
	return path + movedSuffix
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

const movedNote = `This Matrix gateway was moved into homewren's built-in Matrix bridge, so it must
not run any more: its Matrix device now belongs to homewren, and running both
would break its encrypted chats. (This note is deliberately not a state file,
so the gateway refuses to start.)

The gateway's state is beside this file, with the ending ` + movedSuffix + `.
To go back, before the built-in bridge has run:
  homewren bridge-import matrix -undo -bridge BRIDGE_ID -state THIS_FILE
See homewren's docs/11-MATRIX-CUTOVER.md.
`

// ErrGatewayRunning: the external gateway holds its state file's lock.
var ErrGatewayRunning = errors.New("the external gateway is still running (it holds its state file's lock): stop it, and keep it from being started again, then retry")

func isMovedNote(raw []byte) bool {
	return strings.HasPrefix(string(raw), "This Matrix gateway was moved")
}

// moveAside puts the note in place of the state file. There is no moment
// without a file, or with a state file the gateway could start from, after
// the rename: the lock is held.
func moveAside(path string) error {
	if old := movedFile(path); fileExists(old) {
		return fmt.Errorf("%s exists already: an earlier import was interrupted or not undone; move it away first", old)
	}
	if err := os.Rename(path, path+movedSuffix); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(movedNote), 0o600); err != nil {
		return errors.Join(err, os.Rename(path+movedSuffix, path))
	}
	syncDir(path)
	return nil
}

// moveBack undoes moveAside.
func moveBack(path string) error {
	err := os.Rename(movedFile(path), path)
	syncDir(path)
	return err
}

func syncDir(path string) {
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		d.Close()
	}
}

// importHomeserver checks that the built-in bridge will be able to run
// against the account's homeserver (review 2026-12-21, finding 12).
func (src ImportSource) importHomeserver(ctx context.Context, la *legacyAccount) (string, error) {
	hs := la.Homeserver
	if src.Homeserver != "" {
		hs = src.Homeserver
	}
	hs = strings.TrimRight(strings.TrimSpace(hs), "/")
	const hint = "; give the homeserver's https address with -homeserver https://…"
	u, err := CheckHomeserverURL(hs, src.TestMode)
	if err != nil {
		return "", fmt.Errorf("the built-in bridge can't use the gateway's homeserver address: %w%s", err, hint)
	}
	if !src.TestMode {
		d := &bridgehost.Dialer{}
		if err := d.CheckHost(ctx, u.Hostname()); err != nil {
			return "", fmt.Errorf("the built-in bridge can't use the homeserver address %s: %w (it never connects to this machine's own loopback address)%s", hs, err, hint)
		}
	}
	if !src.Scope.InScope(u.Hostname()) {
		return "", fmt.Errorf("the HFCP bridge doesn't list %s among the hosts it reaches, so the built-in bridge couldn't connect to it: add it to the bridge's hosts (reaches) in Settings › Bridges first", u.Hostname())
	}
	return hs, nil
}

// Import moves an external gateway's bridge into the worker's schemas. dst
// is the database as homewren's own user, with bridge_matrix first on the search
// path, and the bridge's account schemas exist (bridgehost.PrepareAccount).
// bridgeID is the HFCP bridge, owner its owner's address. record writes
// homewren's own part (the sealed secrets) in the same transaction.
func Import(ctx context.Context, src ImportSource, dst *DB, bridgeID, owner string, record func(ctx context.Context, tx *sql.Tx, im *Imported) error) (*Imported, error) {
	unlock, err := lockGateway(src.StateFile)
	if err != nil {
		return nil, err
	}
	defer unlock()
	raw, err := os.ReadFile(src.StateFile)
	if err != nil {
		return nil, err
	}
	if isMovedNote(raw) {
		return nil, fmt.Errorf("this gateway was moved already (its state is in %s). To import it again, undo the first import (-undo)", movedFile(src.StateFile))
	}
	var ls legacyState
	if err := json.Unmarshal(raw, &ls); err != nil {
		return nil, fmt.Errorf("reading the state file: %w", err)
	}
	la := ls.Accounts[owner]
	if la == nil {
		return nil, fmt.Errorf("the state file has no Matrix account for %s (it has %d)", owner, len(ls.Accounts))
	}
	if len(ls.Accounts) > 1 {
		return nil, fmt.Errorf("the state file has %d Matrix accounts: only a gateway with one can be moved, because it can't run on without the moved one", len(ls.Accounts))
	}
	hs, err := src.importHomeserver(ctx, la)
	if err != nil {
		return nil, err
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

	// One consistent view of the gateway's crypto store.
	from, err := src.CryptoDB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, fmt.Errorf("the gateway's crypto database: %w", err)
	}
	defer from.Rollback()
	var srcAccount string
	var pickled []byte
	if err := from.QueryRowContext(ctx, `SELECT account_id, account FROM crypto_account WHERE device_id=$1`, la.DeviceID).Scan(&srcAccount, &pickled); err != nil {
		return nil, fmt.Errorf("the crypto database has no account for device %s: %w", la.DeviceID, err)
	}
	olmAcc, err := olm.AccountFromPickled(pickled, pickle)
	if err != nil {
		return nil, fmt.Errorf("the gateway's Olm account doesn't open with its secret key: %w", err)
	}
	_, ik, err := olmAcc.IdentityKeys()
	if err != nil {
		return nil, err
	}

	// Nothing may be there yet; what an earlier version's or a logged out
	// device's tables hold is empty.
	schema := bridgehost.AccountSchemas(dst.schema, bridgeID)
	unused := func(q querier) error {
		var exists bool
		if err := q.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM accounts WHERE bridge_id=$1) OR EXISTS (SELECT 1 FROM portals WHERE bridge_id=$1)`, bridgeID).Scan(&exists); err != nil {
			return err
		}
		for _, s := range schema {
			dev, err := deviceIn(ctx, q, s, bridgeID)
			if err != nil {
				return err
			}
			exists = exists || dev != ""
		}
		if exists {
			return errors.New("this bridge already has built-in state, so nothing was imported. If that is an earlier import that hasn't run yet, undo it (-undo) and import again. Don't delete the bridge to clear it: that logs its Matrix device out, which is the one the gateway uses")
		}
		return nil
	}
	if err := unused(dst.Main); err != nil {
		return nil, err
	}
	cr, err := dst.SpareCrypto(ctx, bridgeID, "") // mautrix's tables, empty
	if err != nil {
		return nil, err
	}
	cr.Close()

	tx, err := dst.Main.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, schema[0]); err != nil {
		return nil, err
	}
	if err := unused(tx); err != nil {
		return nil, err
	}
	for _, v := range []string{"crypto_version", "mx_version"} {
		var have, want int
		if err := from.QueryRowContext(ctx, `SELECT version FROM `+v).Scan(&have); err != nil {
			return nil, fmt.Errorf("the gateway's %s: %w", v, err)
		}
		if err := tx.QueryRowContext(ctx, `SELECT version FROM `+quote(schema[0])+`.`+v).Scan(&want); err != nil {
			return nil, err
		}
		if have != want {
			return nil, fmt.Errorf("the gateway's crypto store has another version (%s %d) than homewren's (%d): use a gateway and a homewren of the same release", v, have, want)
		}
	}
	im := &Imported{AccessToken: token, PickleKey: pickle, IdentityKey: ik.String(), CryptoRows: map[string]int{}, Ghosts: len(ls.Ghosts),
		Account: Account{UserID: la.UserID, DeviceID: la.DeviceID, Homeserver: hs, NextBatch: la.NextBatch, Problem: la.Problem, Created: la.Created * 1000}}
	for _, t := range append(append([]string{}, cryptoOwned...), cryptoShared...) {
		n, err := copyTable(ctx, from, tx, schema[0], t, srcAccount, bridgeID)
		if err != nil {
			return nil, fmt.Errorf("copying %s: %w", t, err)
		}
		im.CryptoRows[t] = n
	}
	st, err := loadStore(ctx, &Store{tx: tx}, bridgeID, owner)
	if err != nil {
		return nil, err
	}
	if err := ls.write(ctx, st, tx, owner, im); err != nil {
		return nil, err
	}
	if err := record(ctx, tx, im); err != nil {
		return nil, err
	}
	// The gateway's state file goes before the commit: whatever happens in
	// between, there is never a moment when both could run.
	if err := moveAside(src.StateFile); err != nil {
		return nil, fmt.Errorf("moving the gateway's state file away: %w", err)
	}
	if err := tx.Commit(); err != nil {
		// Did it commit? Only a clear no gives the gateway its state back.
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if unused(dst.Main) == nil && dst.Main.PingContext(cctx) == nil {
			return nil, errors.Join(fmt.Errorf("saving the import failed; nothing was imported and the gateway can run again: %w", err), moveBack(src.StateFile))
		}
		return nil, fmt.Errorf("saving the import failed, and it isn't clear whether it was saved: %w. The gateway can't start for now. Undo (-undo) and import again", err)
	}
	return im, nil
}

// write puts the state file's contents into the bridge's tables.
func (ls *legacyState) write(ctx context.Context, st *Store, tx *sql.Tx, owner string, im *Imported) error {
	if err := st.SaveAccount(ctx, &im.Account); err != nil {
		return err
	}
	if ls.BridgeDevice != "" {
		if err := st.SetBridgeDevice(ctx, ls.BridgeDevice); err != nil {
			return err
		}
	}
	for _, p := range ls.Portals {
		if p == nil || p.Owner != "" && p.Owner != owner {
			continue
		}
		if err := st.SavePortal(ctx, p); err != nil {
			return err
		}
	}
	for _, g := range ls.Ghosts {
		if err := st.SaveGhost(ctx, &Ghost{UserID: g.UserID, Addr: g.Addr, DisplayName: g.DisplayName}); err != nil {
			return err
		}
	}
	links := make([]*Link, 0, len(ls.Links))
	for _, l := range ls.Links {
		if l != nil && st.Portal(l.RoomID) != nil {
			links = append(links, l)
		}
	}
	sort.Slice(links, func(i, j int) bool { return links[i].N < links[j].N })
	for _, l := range links {
		if err := st.PutLink(ctx, l); err != nil {
			return err
		}
	}
	for _, r := range ls.Reactions {
		if err := st.PutReaction(ctx, r); err != nil {
			return err
		}
	}
	for ev := range ls.Handled {
		kind, key := markEvent, ev
		if k, ok := strings.CutPrefix(ev, "cmd:"); ok {
			kind, key = markCmd, k
		}
		if err := st.MarkNow(ctx, kind, key); err != nil {
			return err
		}
	}
	for k := range ls.Echoes {
		if err := st.MarkNow(ctx, markEcho, k); err != nil {
			return err
		}
	}
	if ls.Started {
		if _, err := tx.ExecContext(ctx, `UPDATE bridges SET cursor=$2, started=true WHERE bridge_id=$1`, st.bridge, ls.Cursor); err != nil {
			return err
		}
	}
	im.Portals, im.Links = len(st.Portals()), len(links)
	return nil
}

// Undo takes an import back while the bridge hasn't run in homewren: what was
// imported goes, and the gateway gets its state file back and can start. It
// never touched its own crypto database, so it goes on where it stopped.
// Once homewren has run the device this is refused: the gateway's copy of the
// Olm sessions is out of date for good. forget removes homewren's own part.
func Undo(ctx context.Context, stateFile string, dst *DB, bridgeID string, forget func(ctx context.Context, tx *sql.Tx) error) error {
	unlock, err := lockGateway(stateFile)
	if err != nil {
		return err
	}
	defer unlock()
	raw, err := os.ReadFile(stateFile)
	if err != nil {
		return err
	}
	moved := movedFile(stateFile)
	if !fileExists(moved) || !isMovedNote(raw) {
		return fmt.Errorf("%s isn't a moved gateway's: there is nothing to undo here", stateFile)
	}
	tx, err := dst.Main.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	schema := bridgehost.AccountSchemas(dst.schema, bridgeID)
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, schema[0]); err != nil {
		return err
	}
	var ran bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM marks WHERE bridge_id=$1 AND kind=$2) OR EXISTS (SELECT 1 FROM accounts WHERE bridge_id=$1 AND synced_at > 0)`,
		bridgeID, markRan).Scan(&ran); err != nil {
		return err
	}
	if ran {
		return errors.New("the built-in bridge has already run as this Matrix device, so the gateway's copy of its encryption state is out of date: starting the gateway from it would break encrypted chats. Keep the built-in bridge, or go back with a new login on the gateway (docs/11-MATRIX-CUTOVER.md)")
	}
	if err := forgetRows(ctx, tx, bridgeID); err != nil {
		return err
	}
	for _, s := range schema {
		if _, err := tx.ExecContext(ctx, `DROP SCHEMA IF EXISTS `+quote(s)+` CASCADE`); err != nil {
			return err
		}
	}
	if err := forget(ctx, tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("undoing the import failed; run it again: %w", err)
	}
	if err := moveBack(stateFile); err != nil {
		return fmt.Errorf("the import is undone, but the gateway's state file couldn't be put back: rename %s to %s yourself: %w", moved, stateFile, err)
	}
	return nil
}

// copyTable copies a table's rows from the gateway's database into the
// account's schema, renaming the account in account-keyed tables. Columns
// are the destination's; rows go through JSON so every type survives.
func copyTable(ctx context.Context, src querier, tx *sql.Tx, schema, table, fromAccount, toAccount string) (int, error) {
	q, args := `SELECT row_to_json(t)::text FROM `+table+` t`, []any{}
	owned := slices.Contains(cryptoOwned, table)
	if owned {
		q, args = q+` WHERE account_id=$1`, append(args, fromAccount)
	}
	rows, err := src.QueryContext(ctx, q, args...)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	to := quote(schema) + `.` + quote(table)
	n := 0
	for rows.Next() {
		var j string
		if err := rows.Scan(&j); err != nil {
			return 0, err
		}
		if owned {
			m := map[string]json.RawMessage{} // raw: large numbers stay exact
			if err := json.Unmarshal([]byte(j), &m); err != nil {
				return 0, err
			}
			m["account_id"], _ = json.Marshal(toAccount)
			b, _ := json.Marshal(m)
			j = string(b)
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO `+to+` SELECT * FROM json_populate_record(NULL::`+to+`, $1::json)`, j); err != nil {
			return 0, err
		}
		n++
	}
	return n, rows.Err()
}
