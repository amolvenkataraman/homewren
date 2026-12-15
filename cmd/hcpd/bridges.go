// SPDX-License-Identifier: AGPL-3.0-or-later

package main

// Built-in bridges (spec §10.10): starting them with the server, and the
// hidden subcommands of the same binary.
//
//	hcpd bridge-worker matrix     the worker hcpd starts and supervises (not for people)
//	hcpd bridge-import matrix …   move an external hcp-matrix gateway's bridge in
//	hcpd bridge matrix …          run the Matrix bridge as an external bridge

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"os/signal"
	"runtime/metrics"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"

	"hcpd/internal/api"
	"hcpd/internal/bridgehost"
	"hcpd/internal/bridges/matrix"
	"hcpd/internal/config"
	"hcpd/internal/store"
	"hcpd/migrations"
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
	case "bridge":
		return bridgeExternal(args)
	}
	return fmt.Errorf("unknown command %q (hcpd takes flags; see -help)", name)
}

// bridgeWorker is the worker process: control messages on stdin and
// stdout, logs on stderr (hcpd forwards them to its log).
func bridgeWorker(args []string) error {
	if len(args) != 1 || args[0] != "matrix" {
		return errors.New("usage: hcpd bridge-worker matrix (hcpd starts this itself)")
	}
	if os.Getenv("HCPD_BRIDGE_WORKER") != "1" {
		return errors.New("hcpd starts its bridge worker itself; to run the Matrix bridge on its own, use: hcpd bridge matrix")
	}
	bridgehost.LimitWorker()
	go memoryGuard(1 << 30)
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return matrix.RunWorker(ctx, os.Stdin, os.Stdout, logger)
}

// memoryGuard ends the worker if its heap passes limit: hcpd restarts it,
// and its crash-loop rule pauses it if that keeps happening.
func memoryGuard(limit uint64) {
	s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
	for range time.Tick(5 * time.Second) {
		metrics.Read(s)
		if s[0].Value.Kind() == metrics.KindUint64 && s[0].Value.Uint64() > limit {
			fmt.Fprintf(os.Stderr, "bridge worker: heap over %d MiB; exiting so hcpd restarts it\n", limit>>20)
			os.Exit(3)
		}
	}
}

// bridgeImport moves an external hcp-matrix gateway's bridge into hcpd.
// Stop the gateway first. It reads DATABASE_URL and HCP_DATA_DIR like
// hcpd, and never contacts Matrix.
func bridgeImport(args []string) error {
	fs := flag.NewFlagSet("bridge-import", flag.ExitOnError)
	bridgeID := fs.String("bridge", "", "the HCP bridge id (b_…) the gateway ran as")
	stateFile := fs.String("state", "", "the gateway's state file (hcp-matrix-state.json)")
	keyFile := fs.String("secret-key-file", "", "the gateway's secret key file")
	cryptoDB := fs.String("crypto-db", "", "the gateway's crypto database URL (HCPM_CRYPTO_DB)")
	if len(args) == 0 || args[0] != "matrix" {
		return errors.New("usage: hcpd bridge-import matrix -bridge b_… -state FILE -secret-key-file FILE -crypto-db URL")
	}
	_ = fs.Parse(args[1:])
	if *bridgeID == "" || *stateFile == "" || *keyFile == "" || *cryptoDB == "" {
		fs.Usage()
		return errors.New("all four flags are required")
	}
	cfg, err := config.FromEnv(true)
	if err != nil {
		return err
	}
	ctx := context.Background()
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
	key, err := os.ReadFile(*keyFile)
	if err != nil {
		return err
	}
	src, err := sql.Open("pgx", *cryptoDB)
	if err != nil {
		return err
	}
	defer src.Close()
	acc, err := bridgehost.PrepareDB(ctx, pool, cfg.DatabaseURL, "bridge_matrix")
	if err != nil {
		return err
	}
	dst, err := sql.Open("pgx", acc.DSN)
	if err != nil {
		return err
	}
	defer dst.Close()
	res, err := matrix.Import(ctx, matrix.ImportSource{StateFile: *stateFile, SecretKey: string(key), CryptoDB: src}, dst, b.ID, *b.Owner)
	if err != nil {
		return err
	}
	sealer, err := bridgehost.LoadSealer(api.BridgesKeyFile(cfg.DataDir))
	if err != nil {
		return err
	}
	sealed := map[string]string{
		"access_token": sealer.Seal(b.ID, "access_token", []byte(res.AccessToken)),
		"pickle_key":   sealer.Seal(b.ID, "pickle_key", res.PickleKey),
	}
	res.AccessToken = ""
	if _, err := pool.Exec(ctx, `INSERT INTO bridge_builtin (bridge_id, module, account) VALUES ($1, 'matrix', $2) ON CONFLICT (bridge_id) DO NOTHING`, b.ID, res.Account.UserID); err != nil {
		return err
	}
	if err := st.SetBuiltinAccount(ctx, b.ID, &store.BuiltinAccount{Account: res.Account.UserID, Server: res.Account.Homeserver,
		Device: res.Account.DeviceID, Secrets: sealed}); err != nil {
		return err
	}
	fmt.Printf("Moved bridge %s (%s, device %s) into hcpd: %d portals, %d links, %d bridged people; crypto rows %v; Olm identity %s.\n",
		b.ID, res.Account.UserID, res.Account.DeviceID, res.Portals, res.Links, res.Ghosts, res.CryptoRows, res.IdentityKey)
	if acc.Restricted {
		fmt.Println("The worker's database role is", acc.Role)
	}
	fmt.Println("Turn the built-in Matrix bridge on for its owner (Admin › Bridges › Built-in bridges, or PATCH /v1/admin/bridges/builtin/matrix), then restart hcpd or wait a minute.")
	return nil
}

// bridgeExternal runs the Matrix bridge as an external bridge: an ordinary
// §10 bridge against any HCP server, with its own database and key file.
//
//	hcpd bridge matrix -hcp-url https://hcp.example.org -data DIR            run (token in HCP_BRIDGE_TOKEN)
//	hcpd bridge matrix login -hcp-url … -data DIR -user @alice:example.org   log in (password on stdin)
func bridgeExternal(args []string) error {
	if len(args) == 0 || args[0] != "matrix" {
		return errors.New("usage: hcpd bridge matrix [login] -hcp-url URL -data DIR")
	}
	args = args[1:]
	login := len(args) > 0 && args[0] == "login"
	if login {
		args = args[1:]
	}
	fs := flag.NewFlagSet("bridge", flag.ExitOnError)
	hcpURL := fs.String("hcp-url", "", "the HCP server's address, such as https://hcp.example.org")
	dataDir := fs.String("data", "./hcp-matrix-data", "where the bridge keeps its key file and account")
	dbURL := fs.String("db", os.Getenv("DATABASE_URL"), "the bridge's own Postgres database (DATABASE_URL)")
	user := fs.String("user", "", "login: your Matrix ID")
	hs := fs.String("homeserver", "", "login: your homeserver's client API (discovered when empty)")
	insecure := fs.Bool("insecure-plaintext-for-testing", false, "allow http:// for the HCP server and a loopback homeserver (testing only)")
	_ = fs.Parse(args)
	token := os.Getenv("HCP_BRIDGE_TOKEN")
	if *hcpURL == "" || token == "" || *dbURL == "" {
		return errors.New("-hcp-url, HCP_BRIDGE_TOKEN and -db (or DATABASE_URL) are required")
	}
	if !strings.HasPrefix(*hcpURL, "https://") && !*insecure {
		return errors.New("the HCP server's address must start with https://")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	db, err := externalDB(ctx, *dbURL)
	if err != nil {
		return err
	}
	defer db.Close()
	sealer, err := bridgehost.LoadSealer(*dataDir + "/" + bridgehost.KeyFileName)
	if err != nil {
		return err
	}
	return matrix.RunExternal(ctx, matrix.ExternalConfig{
		HCPURL: strings.TrimRight(*hcpURL, "/"), Token: token, DB: db, Sealer: sealer, AccountFile: *dataDir + "/account.json",
		TestMode: *insecure, Login: login, User: *user, Homeserver: *hs, PasswordIn: os.Stdin,
		Log: slog.New(slog.NewTextHandler(os.Stderr, nil)),
	})
}

// externalDB opens the external bridge's own database and applies its
// schema (the same SQL as hcpd's migration) once.
func externalDB(ctx context.Context, dsn string) (*sql.DB, error) {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, err
	}
	var has bool
	if err := conn.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema='bridge_matrix' AND table_name='bridges')`).Scan(&has); err != nil {
		conn.Close(ctx)
		return nil, err
	}
	if !has {
		f, err := migrations.FS.Open("0018_bridge_matrix.sql")
		if err != nil {
			conn.Close(ctx)
			return nil, err
		}
		sqlText, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			conn.Close(ctx)
			return nil, err
		}
		if _, err := conn.Exec(ctx, string(sqlText)); err != nil {
			conn.Close(ctx)
			return nil, err
		}
		log.Print("created the bridge_matrix schema")
	}
	conn.Close(ctx)
	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}
	return sql.Open("pgx", dsn+sep+"search_path=bridge_matrix")
}
