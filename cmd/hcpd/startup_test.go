// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"hcpd/internal/config"
	"hcpd/internal/store"
	"hcpd/migrations"
)

func testStore(t *testing.T, publicURL string, open bool) *store.Store {
	t.Helper()
	admin := os.Getenv("DATABASE_URL")
	if admin == "" {
		t.Skip("DATABASE_URL not set")
	}
	ctx := context.Background()
	name := fmt.Sprintf("hcp_test_main_%d_%s", os.Getpid(), strings.ToLower(strings.NewReplacer("/", "_").Replace(t.Name())))
	ap, err := pgxpool.New(ctx, admin)
	if err != nil {
		t.Fatal(err)
	}
	ap.Exec(ctx, `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
	if _, err := ap.Exec(ctx, `CREATE DATABASE `+name); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(admin)
	u.Path = "/" + name
	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		ap.Exec(context.Background(), `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
		ap.Close()
	})
	if err := store.Migrate(ctx, pool, migrations.FS); err != nil {
		t.Fatal(err)
	}
	st := store.New(pool, "", 50)
	if open {
		st.Defaults.Registration = "open"
	}
	if err := st.Init(ctx, publicURL); err != nil {
		t.Fatal(err)
	}
	return st
}

// Finding 6: open registration on a public URL needs HCP_ALLOW_REGISTER=true;
// a stored "open" refuses to start without it, and =false closes it.
func TestCheckRegistration(t *testing.T) {
	ctx := context.Background()
	t.Setenv("HCP_ALLOW_REGISTER", "")
	pub := config.Config{PublicURL: "https://chat.example.org"}

	st := testStore(t, pub.PublicURL, false)
	if err := checkRegistration(ctx, pub, st); err != nil {
		t.Fatalf("closed: %v", err)
	}
	open := "open"
	st.UpdateSettings(ctx, store.SettingsUpdate{Registration: &open})
	if err := checkRegistration(ctx, pub, st); err == nil {
		t.Fatal("stored open on a public URL must refuse to start")
	}
	allow := pub
	allow.AllowRegister = true
	if err := checkRegistration(ctx, allow, st); err != nil {
		t.Fatalf("HCP_ALLOW_REGISTER=true: %v", err)
	}
	t.Setenv("HCP_ALLOW_REGISTER", "false")
	if err := checkRegistration(ctx, pub, st); err != nil || st.Settings().Registration != "closed" {
		t.Fatalf("HCP_ALLOW_REGISTER=false should close it: %v, %s", err, st.Settings().Registration)
	}
	// Loopback test setups keep the old behaviour.
	lo := testStore(t, "http://127.0.0.1:8080", true)
	if err := checkRegistration(ctx, config.Config{PublicURL: "http://127.0.0.1:8080"}, lo); err != nil {
		t.Fatalf("loopback: %v", err)
	}
}

// Finding 6: on a public server the first sign-up is not made admin; on a
// loopback test setup it still is.
func TestFirstUserAdminOnlyOnLoopback(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		url   string
		admin bool
	}{{"https://chat.example.org", false}, {"http://localhost:8443", true}, {"http://[::1]:8080", true}, {"http://192.168.1.10:8080", false}} {
		st := testStore(t, tc.url, true)
		u, err := st.CreateUser(ctx, "alice", "Alice", "x")
		if err != nil {
			t.Fatal(err)
		}
		if ok, _ := st.IsAdmin(ctx, u.ID); ok != tc.admin {
			t.Errorf("%s: first user admin = %v, want %v", tc.url, ok, tc.admin)
		}
		st.Pool.Exec(ctx, `DELETE FROM users`)
	}
}
