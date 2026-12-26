// SPDX-License-Identifier: AGPL-3.0-or-later

package main

// Built-in bridges (spec §10.10): starting them with the server, and the
// hidden subcommands of the same binary.
//
//	homewren bridge-worker matrix     the worker homewren starts and supervises (not for people)
//	homewren bridge-import matrix …   move an external hcp-matrix gateway's bridge in
//	homewren bridge matrix …          run the Matrix bridge as an external bridge
//	homewren new-history              after restoring a disk snapshot (internal/store/history.go)

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"runtime/metrics"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"

	"homewren/internal/api"
	"homewren/internal/bridgehost"
	"homewren/internal/bridges/matrix"
	"homewren/internal/config"
	"homewren/internal/speech"
	"homewren/internal/store"
	"homewren/migrations"
)

func startBuiltinBridges(ctx context.Context, cfg config.Config, apiSrv *api.Server) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("built-in bridges: %w", err)
	}
	return apiSrv.StartBuiltin(ctx, api.BuiltinOptions{Exe: exe, DSN: cfg.DatabaseURL, Log: slog.Default()})
}

func subcommand(name string, args []string) error {
	switch name {
	case "bridge-worker":
		return bridgeWorker(args)
	case "bridge-import":
		return bridgeImport(args)
	case "speech-worker": // homewren starts it itself (internal/speech/worker.go)
		if len(args) != 1 {
			return errors.New("usage: homewren speech-worker <folder>")
		}
		bridgehost.LimitWorker()
		// If memory runs out, this is what may go: not homewren or the database.
		_ = os.WriteFile("/proc/self/oom_score_adj", []byte("1000"), 0)
		return speech.Work(args[0], os.Stdin, os.Stdout)
	case "bridge":
		return bridgeExternal(args)
	case "new-history":
		return newHistory(args)
	}
	return fmt.Errorf("unknown command %q (homewren takes flags; see -help)", name)
}

// newHistory is for a restore homewren can't see by itself (a disk snapshot or a
// copied Postgres folder; a pg_dump it notices at start): apps and other
// servers that were ahead of the backup then notice too (spec §8).
func newHistory(args []string) error {
	if len(args) != 0 {
		return errors.New("usage: homewren new-history (once, after restoring a disk snapshot or a copy of the Postgres folder, with homewren stopped)")
	}
	cfg, err := config.FromEnv(true)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := store.Migrate(ctx, pool, migrations.FS); err != nil {
		return err
	}
	if err := store.NewHistory(ctx, pool); err != nil {
		return err
	}
	fmt.Println("done: apps and other servers will notice that this server was restored, and catch up")
	return nil
}

// bridgeWorker is the worker process: control messages on stdin and
// stdout, logs on stderr (homewren forwards them to its log).
func bridgeWorker(args []string) error {
	if len(args) != 1 || args[0] != "matrix" {
		return errors.New("usage: homewren bridge-worker matrix (homewren starts this itself)")
	}
	if os.Getenv("HOMEWREN_BRIDGE_WORKER") != "1" {
		return errors.New("homewren starts its bridge worker itself; to run the Matrix bridge on its own, use: homewren bridge matrix")
	}
	bridgehost.LimitWorker()
	go memoryGuard(1 << 30)
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return matrix.RunWorker(ctx, os.Stdin, os.Stdout, logger)
}

// memoryGuard ends the worker if its heap passes limit: homewren restarts it,
// and its crash-loop rule pauses it if that keeps happening.
func memoryGuard(limit uint64) {
	s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	for range time.Tick(5 * time.Second) {
		metrics.Read(s)
		if s[0].Value.Kind() == metrics.KindUint64 && s[0].Value.Uint64() > limit {
			fmt.Fprintf(os.Stderr, "bridge worker: heap over %d MiB; exiting so homewren restarts it\n", limit>>20)
			os.Exit(3)
		}
	}
}

const importUsage = `usage: homewren bridge-import matrix -bridge b_… -state FILE -secret-key-file FILE [-crypto-db-file FILE] [-homeserver URL]
       homewren bridge-import matrix -undo -bridge b_… -state FILE
The gateway's crypto database URL is read from HOMEWREN_IMPORT_CRYPTO_DB, or from
the file -crypto-db-file names: never give it as an argument, where every
user of this machine could read the password. See docs/11-MATRIX-CUTOVER.md.`

// bridgeImport moves an external hcp-matrix gateway's bridge into homewren, or
// takes that back (docs/11-MATRIX-CUTOVER.md). The gateway must be stopped.
// It reads DATABASE_URL and HOMEWREN_DATA_DIR like homewren, and never contacts Matrix.
func bridgeImport(args []string) error {
	fs := flag.NewFlagSet("bridge-import", flag.ExitOnError)
	bridgeID := fs.String("bridge", "", "the HFCP bridge id (b_…) the gateway ran as")
	stateFile := fs.String("state", "", "the gateway's state file (HCPM_STORE, hcp-matrix-state.json)")
	keyFile := fs.String("secret-key-file", "", "the gateway's secret key file (HCPM_SECRET_KEY_FILE)")
	cryptoFile := fs.String("crypto-db-file", "", "a file holding the gateway's crypto database URL (HCPM_CRYPTO_DB); default: the HOMEWREN_IMPORT_CRYPTO_DB environment variable")
	homeserver := fs.String("homeserver", "", "the homeserver's https address, if the gateway used another one")
	undo := fs.Bool("undo", false, "take an import back, while the built-in bridge hasn't run")
	insecure := fs.Bool("insecure-plaintext-for-testing", false, "allow an http:// homeserver on this machine (testing only; homewren must run in test mode too)")
	fs.Usage = func() { fmt.Fprintln(os.Stderr, importUsage); fs.PrintDefaults() }
	if len(args) == 0 || args[0] != "matrix" {
		return errors.New(importUsage)
	}
	_ = fs.Parse(args[1:])
	if *bridgeID == "" || *stateFile == "" || (!*undo && *keyFile == "") {
		return errors.New(importUsage)
	}
	cryptoDB := os.Getenv("HOMEWREN_IMPORT_CRYPTO_DB")
	if *cryptoFile != "" {
		b, err := os.ReadFile(*cryptoFile)
		if err != nil {
			return err
		}
		cryptoDB = strings.TrimSpace(string(b))
	}
	if cryptoDB == "" && !*undo {
		return errors.New("the gateway's crypto database URL is missing: set HOMEWREN_IMPORT_CRYPTO_DB or give -crypto-db-file")
	}
	cfg, err := config.FromEnv(true)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	pool, err := connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := store.Migrate(ctx, pool, migrations.FS); err != nil {
		return err
	}
	st := store.New(pool, cfg.Domain, cfg.GroupLimit)
	if err := st.Init(ctx, cfg.PublicURL); err != nil {
		return err
	}
	b := st.BridgeByID(*bridgeID)
	if b == nil || b.Deleted {
		return fmt.Errorf("no bridge %s", *bridgeID)
	}
	if b.Net != matrix.Net || b.Owner == nil {
		return fmt.Errorf("bridge %s is a %s bridge without the owner this needs", b.ID, b.Net)
	}
	if b.Component != nil {
		return errors.New("that bridge is an XMPP component")
	}
	// Off until the person switches it on: then the import can be checked,
	// and undone, before anything runs.
	modes, err := st.BuiltinModes(ctx)
	if err != nil {
		return err
	}
	if store.BuiltinModeOf(modes, matrix.Net).Allowed(b.OwnerID) {
		return fmt.Errorf("the built-in Matrix bridge is on for %s: turn it off for them first (Settings › Bridges › Built-in bridges, as an admin), so that homewren doesn't run the bridge while this command works on it", *b.Owner)
	}
	// homewren's own tables and the worker's, in one transaction, as homewren's user.
	var path string
	if err := pool.QueryRow(ctx, `SHOW search_path`).Scan(&path); err != nil {
		return err
	}
	ownDSN, err := bridgehost.OwnerDSN(cfg.DatabaseURL, "bridge_matrix")
	if err != nil {
		return err
	}
	dst, err := matrix.OpenDB(ownDSN)
	if err != nil {
		return err
	}
	defer dst.Close()
	inHomewren := func(ctx context.Context, tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `SELECT set_config('search_path', $1, true)`, path)
		return err
	}
	if *undo {
		err := matrix.Undo(ctx, *stateFile, dst, b.ID, func(ctx context.Context, tx *sql.Tx) error {
			if err := inHomewren(ctx, tx); err != nil {
				return err
			}
			_, err := tx.ExecContext(ctx, `DELETE FROM bridge_builtin WHERE bridge_id=$1`, b.ID)
			return err
		})
		if err != nil {
			return err
		}
		fmt.Printf("The import of bridge %s is undone, and the gateway's state file is back at %s.\nRestart homewren (it may still think the bridge is built in), then start the gateway.\n", b.ID, *stateFile)
		return nil
	}
	if b.Builtin != nil {
		return fmt.Errorf("bridge %s is a built-in bridge already: nothing was imported. If an import made it one, undo that first (-undo)", b.ID)
	}
	key, err := os.ReadFile(*keyFile)
	if err != nil {
		return err
	}
	src, err := sql.Open("pgx", cryptoDB)
	if err != nil {
		return errors.New("the gateway's crypto database URL can't be read")
	}
	defer src.Close()
	sealer, err := bridgehost.LoadSealer(api.BridgesKeyFile(cfg.DataDir))
	if err != nil {
		return err
	}
	acc, err := bridgehost.PrepareDB(ctx, pool, cfg.DatabaseURL, "bridge_matrix")
	if err != nil {
		return err
	}
	if err := bridgehost.PrepareAccount(ctx, pool, acc, "bridge_matrix", b.ID); err != nil {
		return err
	}
	scope := bridgehost.Scope{AllowRefused: b.AllowRefused}
	for _, r := range b.Reaches {
		scope.Hosts = append(scope.Hosts, r.Host)
	}
	res, err := matrix.Import(ctx, matrix.ImportSource{StateFile: *stateFile, SecretKey: string(key), CryptoDB: src,
		Homeserver: *homeserver, Scope: scope, TestMode: *insecure}, dst, b.ID, *b.Owner,
		func(ctx context.Context, tx *sql.Tx, im *matrix.Imported) error {
			if err := inHomewren(ctx, tx); err != nil {
				return err
			}
			sealed, _ := json.Marshal(map[string]string{
				"access_token": sealer.Seal(b.ID, "access_token", []byte(im.AccessToken)),
				"pickle_key":   sealer.Seal(b.ID, "pickle_key", im.PickleKey),
			})
			_, err := tx.ExecContext(ctx, `INSERT INTO bridge_builtin (bridge_id, module, account, server, device, secrets) VALUES ($1, 'matrix', $2, $3, $4, $5)`,
				b.ID, im.Account.UserID, im.Account.Homeserver, im.Account.DeviceID, string(sealed))
			return err
		})
	if err != nil {
		return err
	}
	fmt.Printf("Moved bridge %s (%s, device %s) into homewren: %d portals, %d links, %d bridged people; crypto rows %v; Olm identity %s.\n",
		b.ID, res.Account.UserID, res.Account.DeviceID, res.Portals, res.Links, res.Ghosts, res.CryptoRows, res.IdentityKey)
	if acc.Restricted {
		fmt.Println("The worker's database role is", acc.Role)
	}
	fmt.Println(`The gateway can't start any more: its state file moved to ` + *stateFile + `.moved-to-homewren.
To go back now: homewren bridge-import matrix -undo -bridge ` + b.ID + ` -state ` + *stateFile + `
To go on: start homewren (restart it if it is running), then turn the built-in Matrix bridge on for ` + *b.Owner + ` (Settings › Bridges › Built-in bridges, as an admin). From then on it can't be undone.`)
	return nil
}

// bridgeExternal runs the Matrix bridge as an external bridge: an ordinary
// §10 bridge against any HFCP server, with its own database and key file.
//
//	homewren bridge matrix -hfcp-url https://homewren.example.org -data DIR            run (token in HOMEWREN_BRIDGE_TOKEN)
//	homewren bridge matrix login -hfcp-url … -data DIR -user @alice:example.org   log in (password on stdin)
func bridgeExternal(args []string) error {
	if len(args) == 0 || args[0] != "matrix" {
		return errors.New("usage: homewren bridge matrix [login] -hfcp-url URL -data DIR")
	}
	args = args[1:]
	login := len(args) > 0 && args[0] == "login"
	if login {
		args = args[1:]
	}
	fs := flag.NewFlagSet("bridge", flag.ExitOnError)
	hfcpURL := fs.String("hfcp-url", "", "the HFCP server's address, such as https://homewren.example.org")
	dataDir := fs.String("data", "./hcp-matrix-data", "where the bridge keeps its key file and account")
	user := fs.String("user", "", "login: your Matrix ID")
	hs := fs.String("homeserver", "", "login: your homeserver's client API (discovered when empty)")
	insecure := fs.Bool("insecure-plaintext-for-testing", false, "allow http:// for the HFCP server and a loopback homeserver (testing only)")
	_ = fs.Parse(args)
	// The token and the database URL (its password) come from the
	// environment only: arguments are readable by every user of the machine.
	token, dbURL := os.Getenv("HOMEWREN_BRIDGE_TOKEN"), os.Getenv("DATABASE_URL")
	if *hfcpURL == "" || token == "" || dbURL == "" {
		return errors.New("-hfcp-url, and HOMEWREN_BRIDGE_TOKEN and DATABASE_URL (the bridge's own Postgres database) in the environment, are required")
	}
	if !strings.HasPrefix(*hfcpURL, "https://") && !*insecure {
		return errors.New("the HFCP server's address must start with https://")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, err := externalDB(ctx, dbURL)
	if err != nil {
		return err
	}
	defer db.Close()
	sealer, err := bridgehost.LoadSealer(*dataDir + "/" + bridgehost.KeyFileName)
	if err != nil {
		return err
	}
	return matrix.RunExternal(ctx, matrix.ExternalConfig{
		HFCPURL: strings.TrimRight(*hfcpURL, "/"), Token: token, DB: db, Sealer: sealer, AccountFile: *dataDir + "/account.json",
		TestMode: *insecure, Login: login, User: *user, Homeserver: *hs, PasswordIn: os.Stdin,
		Log: slog.New(slog.NewTextHandler(os.Stderr, nil)),
	})
}

// externalDB opens the external bridge's own database and applies its
// schema (the same SQL as homewren's migrations) once.
func externalDB(ctx context.Context, dsn string) (*matrix.DB, error) {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, err
	}
	defer conn.Close(ctx)
	var has bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema='bridge_matrix' AND table_name='bridges')`).Scan(&has); err != nil {
		return nil, err
	}
	files := []string{"0018_bridge_matrix.sql", "0019_bridge_matrix_accounts.sql"}
	if has {
		files = files[1:] // safe to repeat
	}
	for _, f := range files {
		raw, err := migrations.FS.ReadFile(f)
		if err != nil {
			return nil, err
		}
		if _, err := conn.Exec(ctx, string(raw)); err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
	}
	own, err := bridgehost.OwnerDSN(dsn, "bridge_matrix")
	if err != nil {
		return nil, err
	}
	return matrix.OpenDB(own)
}
