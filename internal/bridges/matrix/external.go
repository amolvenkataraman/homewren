// SPDX-License-Identifier: AGPL-3.0-or-later

package matrix

// External mode (`homewren bridge matrix`): the same bridge, run on its own as
// an ordinary §10 bridge against any HFCP server, with its own database,
// key file and token. homewren's built-in worker is the usual way; this keeps
// the bridge usable where it isn't.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"homewren/internal/bridgehost"
	"homewren/internal/bridges/hfcp"
	"homewren/internal/bridges/matrix/mxid"
	"homewren/internal/thirdparty"
)

// ExternalConfig configures RunExternal.
type ExternalConfig struct {
	HFCPURL     string // the HFCP server, without /v1
	Token       string // the bridge token
	DB          *DB
	Sealer      *bridgehost.Sealer
	AccountFile string
	TestMode    bool
	Login       bool // log in (password from PasswordIn) instead of running
	User        string
	Homeserver  string
	PasswordIn  io.Reader
	Log         *slog.Logger
}

type externalAccount struct {
	Bridge     string `json:"bridge"`
	UserID     string `json:"user_id"`
	DeviceID   string `json:"device_id"`
	Homeserver string `json:"homeserver"`
	Token      string `json:"access_token"` // sealed
	Pickle     string `json:"pickle_key"`   // sealed
}

// RunExternal logs in or runs the external bridge.
func RunExternal(ctx context.Context, cfg ExternalConfig) error {
	h := hfcp.New(cfg.HFCPURL+"/v1", cfg.Token, &http.Client{Transport: thirdparty.Transport(&http.Transport{Proxy: nil}), Timeout: 2 * time.Minute})
	self, err := h.Self(ctx)
	if err != nil {
		return fmt.Errorf("hfcp: %w", err)
	}
	scope := bridgehost.Scope{AllowRefused: self.AllowRefused}
	for _, r := range self.Reaches {
		scope.Hosts = append(scope.Hosts, r.Host)
	}
	tr := bridgehost.NewTransport(&bridgehost.Dialer{AllowLoopback: cfg.TestMode})
	if err := cfg.DB.CreateAccount(ctx, self.ID); err != nil {
		return err
	}
	st, err := OpenStore(ctx, cfg.DB.Main, self.ID, hfcp.Bare(self.Owner))
	if err != nil {
		return err
	}
	g := New(Config{BridgeID: self.ID, HTTPClient: bridgehost.ScopedClient(tr, scope, 2*time.Minute),
		TestMode: cfg.TestMode, Log: cfg.Log}, h, st)
	if _, err := g.Hello(ctx); err != nil {
		return err
	}
	if err := g.LoadRefused(ctx); err != nil {
		return err
	}
	if cfg.Login {
		return externalLogin(ctx, cfg, g, self.ID, scope)
	}
	raw, err := os.ReadFile(cfg.AccountFile)
	if err != nil {
		return fmt.Errorf("not logged in (%w): run homewren bridge matrix login first", err)
	}
	var ea externalAccount
	if err := json.Unmarshal(raw, &ea); err != nil {
		return err
	}
	if ea.Bridge != self.ID {
		return errors.New("the account file belongs to another bridge")
	}
	tok, err := cfg.Sealer.Open(ea.Bridge, "access_token", ea.Token)
	if err != nil {
		return err
	}
	pk, err := cfg.Sealer.Open(ea.Bridge, "pickle_key", ea.Pickle)
	if err != nil {
		return err
	}
	if sa := st.Account(); sa == nil || sa.DeviceID != ea.DeviceID {
		if err := st.SaveAccount(ctx, &Account{UserID: ea.UserID, DeviceID: ea.DeviceID, Homeserver: ea.Homeserver, Created: time.Now().UnixMilli()}); err != nil {
			return err
		}
	}
	cr, err := cfg.DB.CryptoFor(ctx, self.ID, ea.DeviceID)
	if err != nil {
		return err
	}
	defer cr.Close()
	g.cfg.Crypto = cr
	if err := g.Start(ctx, Creds{AccessToken: string(tok), PickleKey: pk}); err != nil {
		return err
	}
	defer g.Close()
	return g.Run(ctx)
}

func externalLogin(ctx context.Context, cfg ExternalConfig, g *Gateway, bridgeID string, scope bridgehost.Scope) error {
	kind, user, err := mxid.ParseTarget(cfg.User)
	if err != nil || kind != mxid.TargetUser {
		return errors.New("-user is your Matrix ID, such as @alice:example.org")
	}
	fmt.Fprint(os.Stderr, "Matrix password: ")
	line, err := bufio.NewReader(cfg.PasswordIn).ReadString('\n')
	if err != nil && line == "" {
		return err
	}
	password := strings.TrimRight(line, "\r\n")
	hs := cfg.Homeserver
	if hs == "" {
		if hs, err = g.Discover(ctx, mxid.Server(user)); err != nil {
			return err
		}
	}
	res, err := g.Login(ctx, hs, user, password)
	password = ""
	if err != nil {
		return err
	}
	// The keys of the device used until now stay until the new one works.
	keep := ""
	if sa := g.st.Account(); sa != nil {
		keep = sa.DeviceID
	}
	cr, err := cfg.DB.SpareCrypto(ctx, bridgeID, keep)
	if err != nil {
		return err
	}
	defer cr.Close()
	g.cfg.Crypto = cr
	pk := NewPickleKey()
	acct := &Account{UserID: res.UserID, DeviceID: res.DeviceID, Homeserver: res.Homeserver, Created: time.Now().UnixMilli()}
	if err := g.StartAs(ctx, acct, Creds{AccessToken: res.AccessToken, PickleKey: pk}); err != nil {
		return err
	}
	g.Close()
	ea := externalAccount{Bridge: bridgeID, UserID: res.UserID, DeviceID: res.DeviceID, Homeserver: res.Homeserver,
		Token: cfg.Sealer.Seal(bridgeID, "access_token", []byte(res.AccessToken)), Pickle: cfg.Sealer.Seal(bridgeID, "pickle_key", pk)}
	b, _ := json.MarshalIndent(ea, "", "  ")
	if err := os.WriteFile(cfg.AccountFile, b, 0o600); err != nil {
		return err
	}
	if err := g.st.SaveAccount(ctx, acct); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "Logged in as %s (new device %s).\n", res.UserID, res.DeviceID)
	return nil
}
