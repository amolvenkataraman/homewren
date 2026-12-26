// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/rs/zerolog"
	"go.mau.fi/util/dbutil"
	"maunium.net/go/mautrix"
	"maunium.net/go/mautrix/crypto"
	"maunium.net/go/mautrix/crypto/cryptohelper"
	"maunium.net/go/mautrix/crypto/olm"
	"maunium.net/go/mautrix/sqlstatestore"
)

// Crypto is one account's end-to-end encryption: mautrix-go's Olm machine
// with goolm, its pure Go Olm and Megolm (no cgo; see
// third_party/mautrix/HOMEWREN-PATCHES.md). The account is one device with its
// own Olm account, pickled with its own key. The crypto and room-state
// stores are tables in the account's own schema (db.go) that mautrix creates
// and upgrades itself (the documented exception to "numbered SQL only").
type Crypto struct {
	DB    *dbutil.Database
	State *sqlstatestore.SQLStateStore
	close func() error
}

// Close closes the account's connections.
func (c *Crypto) Close() {
	if c != nil && c.close != nil {
		_ = c.close()
	}
}

// NewCrypto prepares an account's stores on db, whose search_path is the
// account's schema, and creates or upgrades their tables. Built in,
// encryption is always on: a build without goolm fails here.
func NewCrypto(ctx context.Context, db *sql.DB) (*Crypto, error) {
	if olm.Driver != "goolm" {
		return nil, fmt.Errorf("no Olm implementation (driver %q): the built-in Matrix bridge needs goolm", olm.Driver)
	}
	// dbutil asks information_schema whether its version tables exist
	// without naming a schema, so another account's (or a homeserver's)
	// tables in the same database would hide that ours are missing: make
	// them first (review 2026-12-21, finding 14).
	for _, t := range []string{"mx_version", "crypto_version"} {
		if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS `+t+` (version INTEGER, compat INTEGER)`); err != nil {
			return nil, err
		}
	}
	d, err := dbutil.NewWithDB(db, "postgres")
	if err != nil {
		return nil, err
	}
	st := sqlstatestore.NewSQLStateStore(d, dbutil.ZeroLogger(zerolog.Nop()), false)
	if err := st.Upgrade(ctx); err != nil {
		return nil, fmt.Errorf("room state store: %w", err)
	}
	cs := crypto.NewSQLCryptoStore(d, dbutil.ZeroLogger(zerolog.Nop()), "", "", []byte("upgrade"))
	if err := cs.DB.Upgrade(ctx); err != nil {
		return nil, fmt.Errorf("crypto store: %w", err)
	}
	return &Crypto{DB: d, State: st}, nil
}

// Attach gives an account's client its Olm machine. accountID is the HFCP
// bridge id; pickleKey is the account's own key (sealed by homewren).
func (c *Crypto) Attach(ctx context.Context, cli *mautrix.Client, accountID string, pickleKey []byte) (*cryptohelper.CryptoHelper, error) {
	if len(pickleKey) < 16 {
		return nil, errors.New("no pickle key for the account's Olm state")
	}
	cs := crypto.NewSQLCryptoStore(c.DB, dbutil.ZeroLogger(zerolog.Nop()), accountID, cli.DeviceID, pickleKey)
	helper, err := cryptohelper.NewCryptoHelper(cli, pickleKey, cs)
	if err != nil {
		return nil, err
	}
	if err := helper.Init(ctx); err != nil {
		return nil, err
	}
	cli.Crypto = helper
	return helper, nil
}

// SetUpRecovery creates cross-signing keys and secret storage for the
// owner's device and returns the recovery key, to be shown once.
func (g *Gateway) SetUpRecovery(ctx context.Context) (string, error) {
	a := g.account()
	if a == nil || a.helper == nil {
		return "", errNoAccount
	}
	return a.helper.Machine().GenerateAndVerifyWithRecoveryKey(ctx)
}

// Verify cross-signs the bridge's device with the account's recovery key or
// passphrase (secret storage), so the person's other Matrix apps trust it.
func (g *Gateway) Verify(ctx context.Context, recovery string) error {
	a := g.account()
	if a == nil || a.helper == nil {
		return errNoAccount
	}
	mach := a.helper.Machine()
	if err := mach.VerifyWithRecoveryKey(ctx, recovery); err == nil {
		return nil
	} else if keyID, kd, kerr := mach.SSSS.GetDefaultKeyData(ctx); kerr == nil && kd.Passphrase != nil {
		key, perr := kd.VerifyPassphrase(keyID, recovery)
		if perr != nil {
			return fmt.Errorf("neither a recovery key nor the passphrase: %w", err)
		}
		if err := mach.FetchCrossSigningKeysFromSSSS(ctx, key); err != nil {
			return err
		}
		if err := mach.SignOwnDevice(ctx, mach.OwnIdentity()); err != nil {
			return err
		}
		return mach.SignOwnMasterKey(ctx)
	} else {
		return err
	}
}
