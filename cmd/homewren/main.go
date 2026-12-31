// SPDX-License-Identifier: AGPL-3.0-or-later

// Command homewren is the HFCP reference server: one process, one Postgres database,
// files on disk.
package main

import (
	"bufio"
	"context"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	"homewren/internal/api"
	"homewren/internal/auth"
	"homewren/internal/config"
	"homewren/internal/hub"
	"homewren/internal/ids"
	"homewren/internal/localaccess"
	"homewren/internal/media"
	"homewren/internal/push"
	"homewren/internal/safe"
	"homewren/internal/sfu"
	"homewren/internal/store"
	"homewren/internal/thirdparty"
	"homewren/internal/tlscert"
	"homewren/internal/xmpp"
	"homewren/migrations"
)

func main() {
	if len(os.Args) > 1 && !strings.HasPrefix(os.Args[1], "-") { // bridge subcommands (bridges.go)
		err := config.OldEnv()
		if err == nil {
			err = subcommand(os.Args[1], os.Args[2:])
		}
		if err != nil {
			log.Fatal(err)
		}
		return
	}
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	insecure := flag.Bool("insecure-plaintext-for-testing", false,
		"serve plain HTTP without TLS. For local testing ONLY: anyone on the network can read and change the traffic")
	createAdmin := flag.String("create-admin", "",
		"create an admin account with this username, or make an existing account an admin, then exit. Reads a password from the first line of stdin (optional for an existing account)")
	showVersion := flag.Bool("version", false, "print the version (release and build commit) and exit")
	flag.Parse()
	api.Version = buildVersion()
	if *showVersion {
		fmt.Println("homewren", api.Version)
		return nil
	}
	if err := config.OldEnv(); err != nil {
		return err
	}
	warnUnknownEnv()
	// -create-admin serves nothing, so it needs no TLS settings.
	cfg, err := config.FromEnv(*insecure || *createAdmin != "")
	if err != nil {
		return err
	}
	var certs *tlscert.Loader
	if cfg.TLSCert != "" {
		if certs, err = tlscert.New(cfg.TLSCert, cfg.TLSKey); err != nil {
			return err
		}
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
	if restored, err := store.CheckRestored(ctx, pool); err != nil {
		return err
	} else if restored {
		log.Print("this database was restored from a backup: event numbers jumped ahead, so apps and other servers notice and catch up (spec §8)")
	}
	st := store.New(pool, cfg.Domain, cfg.GroupLimit)
	if cfg.AllowRegister {
		st.Defaults.Registration = "open" // the default is closed (finding 6)
	}
	st.FirstUserAdmin = cfg.OnlyThisMachine()
	if err := st.Init(ctx, cfg.PublicURL); err != nil {
		return err
	}
	if *createAdmin != "" {
		return makeAdmin(ctx, st, *createAdmin)
	}
	if err := checkRegistration(ctx, cfg, st); err != nil {
		return err
	}
	// Spec §5.4: never run on a refused third party (a big-tech service);
	// a warned one (cloud, tunnel, hosting) is the operator's choice, logged
	// and shown to clients. Call media goes through homewren itself (§6.9).
	for _, u := range []struct{ name, url, what string }{
		{"HOMEWREN_PUBLIC_URL", cfg.PublicURL, "serve HFCP from"},
	} {
		if u.url == "" {
			continue
		}
		if err := thirdparty.CheckURL(u.url, u.what); errors.Is(err, thirdparty.ErrThirdParty) {
			return fmt.Errorf("%s: %w", u.name, err)
		}
		if e, ok := thirdparty.WarningURL(u.url); ok {
			lock := "amber: it sees who connects and when"
			if e.Decrypts() {
				lock = "red: it terminates TLS and can read every message"
			}
			log.Printf("WARNING %s is on %s (%s, %s): %s Clients show this warning.", u.name, e.Host, e.Category, lock, thirdparty.Categories()[e.Category].Why)
		}
	}
	log.Printf("third parties: refused (list %s, %d hosts)", thirdparty.Version(), len(thirdparty.All()))

	disk, err := media.NewDisk(cfg.DataDir)
	if err != nil {
		return err
	}
	go safe.Loop(ctx, "media gc", func(ctx context.Context) { collectGarbage(ctx, st, disk) })

	events := hub.New()
	apiSrv := api.New(cfg, st, events, disk)
	checkProxyPins(apiSrv, cfg)
	// Push only to the operator's own distributor (HOMEWREN_PUSH_HOSTS); never a
	// vendor's push service. Unset: the Push profile is off.
	pushHosts, err := push.ParseHosts(cfg.PushHosts)
	if err != nil {
		return fmt.Errorf("HOMEWREN_PUSH_HOSTS: %w", err)
	}
	if len(pushHosts) > 0 {
		vb, err := st.Secret(ctx, "vapid_key", func() ([]byte, error) {
			v, err := push.NewVAPID()
			if err != nil {
				return nil, err
			}
			return v.Bytes(), nil
		})
		if err != nil {
			return err
		}
		vapid, err := push.LoadVAPID(vb)
		if err != nil {
			return err
		}
		apiSrv.EnablePush(ctx, push.NewSender(vapid, cfg.PushSubject, cfg.PushAllowPrivate, pushHosts), vapid.PublicKey(), pushHosts)
		log.Printf("push: on, only to %s", cfg.PushHosts)
	}
	local, err := localaccess.New(localaccess.Config{Listen: cfg.LocalListen, URLs: cfg.LocalURLs, Cert: cfg.LocalCert, Key: cfg.LocalKey,
		Proxy: cfg.LocalProxy, OwnVPN: cfg.LocalVPNOwn, PublicURL: cfg.PublicURL, Dir: filepath.Join(cfg.DataDir, "local-tls")})
	if err != nil {
		return err
	}
	apiSrv.EnableLocal(local)
	closeMedia := func() {}
	if cfg.CallsEnabled() {
		// The media server is in this process (internal/sfu): one UDP port for
		// every call, optional ICE over TCP, no STUN or TURN (spec §6.9).
		m, err := sfu.New(sfu.Config{UDP: cfg.MediaUDP, TCP: cfg.MediaTCP, IPs: cfg.MediaIPs, Local: local.IPs,
			MaxPerCall: cfg.CallMaxParticipants, MaxSessions: cfg.MediaMaxSessions}, nil)
		if err != nil {
			return fmt.Errorf("calls: %w (HOMEWREN_CALLS=off turns calls off)", err)
		}
		defer m.Close()
		closeMedia = m.Close // at the start of shutdown: frees UDP/TCP media ports for the next start at once
		apiSrv.EnableCalls(m)
		go func() {
			defer safe.Recover("calls")
			apiSrv.RunCalls(ctx)
		}()
		log.Printf("calls: on, media in this process at %s", strings.Join(m.Candidates(), ", "))
		if miss := unheard(local, bound(cfg.MediaUDP, m.Candidates())); len(miss) > 0 {
			log.Printf("WARNING: calls won't work at the local address %s: the media server doesn't answer there. Let HOMEWREN_MEDIA_UDP listen on every address (\":7882\")", strings.Join(miss, ", "))
		}
	}
	if cfg.Federation != "off" {
		if err := startFederation(ctx, cfg, apiSrv); err != nil {
			return err
		}
	}
	if err := startBuiltinBridges(ctx, cfg, apiSrv); err != nil { // bridges.go
		// Everything else works without them: go on, and admins see the
		// reason in Settings › Bridges.
		log.Printf("ERROR: built-in bridges are off: %v", err)
	}

	if err := st.ConfigureSearchIndex(ctx, cfg.SearchIndex); err != nil {
		return fmt.Errorf("search index: %w", err)
	}
	if cfg.SearchIndex {
		log.Printf("search index: on (full word/trigram indexing)")
		go safe.Loop(ctx, "search index", st.RunSearchIndex)
	} else {
		log.Printf("search index: off (lean DB; set HOMEWREN_SEARCH_INDEX=on to enable)")
	}
	if cfg.SpeechModel != "" {
		exe, err := os.Executable()
		if err != nil {
			return fmt.Errorf("transcripts: %w", err)
		}
		log.Printf("transcripts: voicemails are written down here, with the speech model in %s", cfg.SpeechModel)
		go safe.Loop(ctx, "transcripts", func(ctx context.Context) { apiSrv.RunTranscripts(ctx, exe, cfg.SpeechModel) })
	}
	go safe.Loop(ctx, "status mirror", apiSrv.Mirror().Run) // people's status on other servers (spec §6.12)

	go safe.Loop(ctx, "send later", apiSrv.RunLater) // spec §7.1

	// Request contexts end with the drain deadline at the latest (BaseContext);
	// long-polls and WebSockets end at once when shutdown starts (BeginShutdown).
	reqCtx, endRequests := context.WithCancel(context.Background())
	defer endRequests()
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           apiSrv,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		BaseContext:       func(net.Listener) context.Context { return reqCtx },
	}
	errc := make(chan error, 3)
	if cfg.XMPP {
		if err := startXMPP(ctx, cfg, certs, st, events, disk, apiSrv, errc); err != nil {
			return err
		}
	}
	switch {
	case certs != nil:
		srv.TLSConfig = certs.Config()
		go func() { errc <- srv.ListenAndServeTLS("", "") }()
	case cfg.Insecure:
		log.Print("WARNING: -insecure-plaintext-for-testing: serving plain HTTP. Traffic and passwords are readable on the network. Never use this with real data.")
		go func() { errc <- srv.ListenAndServe() }()
	default:
		log.Printf("behind a reverse proxy: plain HTTP from %v only, and only for requests the proxy received over HTTPS. Keep the proxy-to-server hop local.", cfg.TrustedProxies)
		go func() { errc <- srv.ListenAndServe() }()
	}
	var localSrv *http.Server
	if local.Listens() {
		// The LAN and VPN side (spec §4.1): homewren's own TLS, beside whatever
		// serves the public address, so it works with the internet down.
		ln, err := net.Listen("tcp", cfg.LocalListen)
		if err != nil {
			return fmt.Errorf("HOMEWREN_LOCAL_LISTEN: %w", err)
		}
		localSrv = &http.Server{Handler: apiSrv.LocalHandler(), TLSConfig: local.TLSConfig(),
			ReadHeaderTimeout: srv.ReadHeaderTimeout, IdleTimeout: srv.IdleTimeout, BaseContext: srv.BaseContext}
		go func() {
			if err := localSrv.ServeTLS(local.Listener(ln), "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
				errc <- fmt.Errorf("HOMEWREN_LOCAL_LISTEN: %w", err)
			}
		}()
	}
	logLocal(ctx, apiSrv, local)
	domain := cfg.Domain
	if domain == "" {
		domain = "(none: local only)"
	}
	log.Printf("homewren %s listening on %s (%s), domain %s", api.Version, cfg.Listen, cfg.PublicURL, domain)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Print("shutting down")
	closeMedia()
	mctx, mcancel := context.WithTimeout(context.Background(), 3*time.Second)
	apiSrv.Mirror().Stop(mctx) // contacts elsewhere see people go offline
	mcancel()
	apiSrv.BeginShutdown() // long-polls answer, WebSockets close: clients reconnect to the next process
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	localDone := make(chan struct{})
	go func() {
		defer close(localDone)
		if localSrv != nil && localSrv.Shutdown(sctx) != nil {
			localSrv.Close()
		}
	}()
	err = srv.Shutdown(sctx)
	<-localDone
	endRequests()
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		// A request that outlived the drain is cut off; that's still a clean stop.
		log.Print("shutdown: some requests were still running after 10 s; closed them")
		srv.Close()
	case err != nil && !errors.Is(err, http.ErrServerClosed):
		return err
	}
	log.Print("stopped")
	return nil
}

// startXMPP runs the XMPP front door (spec §14) on its own ports, with the
// server's certificate, and mounts HTTP upload on the API.
func startXMPP(ctx context.Context, cfg config.Config, certs *tlscert.Loader, st *store.Store, events *hub.Hub, disk *media.Disk, apiSrv *api.Server, errc chan<- error) error {
	xc := xmpp.Config{Domain: cfg.XMPPDomain, Addr: cfg.XMPPAddr, TLSAddr: cfg.XMPPTLSAddr, Insecure: cfg.Insecure,
		PublicURL: cfg.PublicURL, UploadMax: cfg.UploadMax, AuthBurst: cfg.AuthBurst,
		S2S: cfg.XMPPS2S, S2SAddr: cfg.XMPPS2SAddr, S2STLSAddr: cfg.XMPPS2STLSAddr,
		ComponentAddr: cfg.XMPPComponentAddr, ComponentKeyFile: api.ComponentKeyFile(cfg), ComponentAnyAddress: cfg.XMPPComponentAnyAddress, ComponentLAN: cfg.XMPPComponentLAN,
		ComponentBurst: cfg.BridgeBurst, ComponentRate: cfg.BridgeRate,
		Backoff: apiSrv.LoginBackoff()} // wrong passwords count against an account over HTTP and XMPP alike
	if cfg.XMPPS2S && cfg.FedCA != "" {
		// Extra roots for peers' certificates, as for HFCP federation.
		pem, err := os.ReadFile(cfg.FedCA)
		if err != nil {
			return fmt.Errorf("HOMEWREN_FED_CA: %w", err)
		}
		if xc.S2SRoots, err = x509.SystemCertPool(); err != nil || xc.S2SRoots == nil {
			xc.S2SRoots = x509.NewCertPool()
		}
		xc.S2SRoots.AppendCertsFromPEM(pem)
	}
	if certs != nil {
		xc.TLS = certs.Config()
	} else {
		log.Print("WARNING: XMPP without a certificate (-insecure-plaintext-for-testing): passwords cross the network in plaintext")
	}
	xs, err := xmpp.New(ctx, xc, st, events, disk)
	if err != nil {
		return err
	}
	xs.OnMsg = apiSrv.QueueMessagePush
	if c := apiSrv.XMPPCalls(); c != nil {
		xs.UseCalls(c)
		apiSrv.OnCallLeft = xs.CallLeft
	}
	xs.UseMirror(apiSrv.Mirror())
	if cfg.XMPPS2S {
		// HFCP apps can start chats with XMPP addresses nobody here knows yet.
		apiSrv.SetFederationFallback(xs.EnsureContact)
		apiSrv.SetXMPPProbe(xs.Probe) // the XMPP option of GET /v1/lookup
	}
	apiSrv.Mount("PUT /v1/xmpp-upload/{slot}/{name}", xs.UploadHandler())
	apiSrv.Mount("GET /v1/xmpp-upload/{slot}/{name}", xs.UploadHandler())
	go func() {
		if err := xs.Serve(ctx); err != nil {
			errc <- fmt.Errorf("xmpp: %w", err)
		}
	}()
	log.Printf("xmpp: on, domain %s, groups at groups.%s, ports %q (STARTTLS) and %q (direct TLS)", cfg.XMPPDomain, cfg.XMPPDomain, cfg.XMPPAddr, cfg.XMPPTLSAddr)
	if cfg.XMPPS2S {
		log.Printf("xmpp: federating with other XMPP servers on %q (STARTTLS) and %q (direct TLS)", cfg.XMPPS2SAddr, cfg.XMPPS2STLSAddr)
	}
	if cfg.XMPPComponentAddr != "" {
		log.Printf("xmpp: component port (XEP-0114) on %q: only gateways registered as bridges can connect", cfg.XMPPComponentAddr)
		if h := cfg.XMPPComponentAddr[:strings.LastIndexByte(cfg.XMPPComponentAddr, ':')]; h != "127.0.0.1" && h != "[::1]" && h != "localhost" {
			log.Printf("WARNING: the component port is not on the loopback: component streams are plaintext, so household messages cross the network unencrypted to the gateway")
		}
	}
	return nil
}

// connect retries for up to 30 seconds, so the server can start alongside
// the database, saying so every few seconds.
func connect(ctx context.Context, url string) (*pgxpool.Pool, error) {
	var lastErr error
	for i := 0; i < 30; i++ {
		if i > 0 && i%5 == 1 {
			log.Printf("waiting for the database (%d s): %v", i, lastErr)
		}
		pcfg, err := pgxpool.ParseConfig(url)
		if err != nil {
			return nil, err
		}
		if !strings.Contains(url, "pool_max_conns") {
			pcfg.MaxConns = 16 // pgx defaults to max(4, cores): too few for many sockets plus writers
		}
		pool, err := pgxpool.NewWithConfig(ctx, pcfg)
		if err == nil {
			if err = pool.Ping(ctx); err == nil {
				return pool, nil
			}
			pool.Close()
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return nil, lastErr
}

// collectGarbage removes unreferenced uploads and bots' interactions older
// than 24 hours, hourly.
func collectGarbage(ctx context.Context, st *store.Store, disk *media.Disk) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		ids, err := st.CollectGarbage(ctx, 24*time.Hour)
		if err != nil && ctx.Err() == nil {
			log.Printf("media gc: %v", err)
		}
		for _, id := range ids {
			if err := disk.RemoveOld(id, 24*time.Hour); err != nil {
				log.Printf("media gc: remove %s: %v", id, err)
			}
		}
		if err := st.PurgeInteractions(ctx); err != nil && ctx.Err() == nil {
			log.Printf("old bot interactions: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// makeAdmin implements -create-admin.
func makeAdmin(ctx context.Context, st *store.Store, name string) error {
	lp := strings.ToLower(strings.TrimSpace(name))
	if !ids.ValidLocalpart(lp) {
		return fmt.Errorf("usernames are 1-64 characters: a-z, 0-9, dot, underscore, hyphen")
	}
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	pw := strings.TrimRight(line, "\r\n")
	hash := ""
	if pw != "" {
		if utf8.RuneCountInString(pw) < 8 {
			return fmt.Errorf("passwords need at least 8 characters")
		}
		if hash, err = auth.HashPassword(pw); err != nil {
			return err
		}
	}
	created, err := st.MakeAdmin(ctx, lp, hash)
	if err != nil {
		return err
	}
	if created {
		log.Printf("created admin account %q", lp)
	} else {
		log.Printf("%q is now an admin", lp)
	}
	return nil
}

// startFederation turns on the Federation profile (spec §12): paired servers
// (closed), any HFCP server by its domain (open), or both.
func startFederation(ctx context.Context, cfg config.Config, apiSrv *api.Server) error {
	var roots *x509.CertPool
	if cfg.FedCA != "" {
		pem, err := os.ReadFile(cfg.FedCA)
		if err != nil {
			return fmt.Errorf("HOMEWREN_FED_CA: %w", err)
		}
		if roots, err = x509.SystemCertPool(); err != nil || roots == nil {
			roots = x509.NewCertPool()
		}
		if !roots.AppendCertsFromPEM(pem) {
			return fmt.Errorf("HOMEWREN_FED_CA: no certificates in %s", cfg.FedCA)
		}
	}
	if err := apiSrv.EnableFederation(ctx, api.FedOptions{Mode: cfg.Federation, URL: cfg.FedURL, RootCAs: roots, VerifyDomain: cfg.FedVerifyDomain}); err != nil {
		return fmt.Errorf("federation: %w", err)
	}
	log.Printf("federation: %s, domain %s", cfg.Federation, cfg.Domain)
	return nil
}
