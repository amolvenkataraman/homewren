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

	"homewren/internal/config"
	"homewren/internal/store"
	"homewren/migrations"
)

func testStore(t *testing.T, publicURL string, open bool) *store.Store {
	t.Helper()
	admin := os.Getenv("DATABASE_URL")
	if admin == "" {
		t.Skip("DATABASE_URL not set")
	}
	ctx := context.Background()
	name := fmt.Sprintf("homewren_test_main_%d_%s", os.Getpid(), strings.ToLower(strings.NewReplacer("/", "_").Replace(t.Name())))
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

// Finding 6: open registration on a public URL needs HOMEWREN_ALLOW_REGISTER=true;
// a stored "open" refuses to start without it, and =false closes it.
func TestCheckRegistration(t *testing.T) {
	ctx := context.Background()
	t.Setenv("HOMEWREN_ALLOW_REGISTER", "")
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
		t.Fatalf("HOMEWREN_ALLOW_REGISTER=true: %v", err)
	}
	t.Setenv("HOMEWREN_ALLOW_REGISTER", "false")
	if err := checkRegistration(ctx, pub, st); err != nil || st.Settings().Registration != "closed" {
		t.Fatalf("HOMEWREN_ALLOW_REGISTER=false should close it: %v, %s", err, st.Settings().Registration)
	}
	// Loopback test setups keep the old behaviour.
	lo := testStore(t, "http://127.0.0.1:8080", true)
	if err := checkRegistration(ctx, config.Config{PublicURL: "http://127.0.0.1:8080", Listen: "127.0.0.1:8080"}, lo); err != nil {
		t.Fatalf("loopback: %v", err)
	}
}

// Only a server nobody else can reach makes its first sign-up the admin: a
// server on the wifi with the default (localhost) public URL doesn't.
func TestOnlyThisMachine(t *testing.T) {
	for _, tc := range []struct {
		listen, url string
		want        bool
	}{
		{"127.0.0.1:8443", "http://localhost:8443", true}, {"[::1]:8080", "http://[::1]:8080", true}, {"localhost:1", "https://127.0.0.1:1", true},
		{":8443", "https://localhost:8443", false}, {"0.0.0.0:8443", "https://localhost:8443", false}, {"192.168.1.10:8443", "https://localhost:8443", false},
		{"127.0.0.1:8443", "https://chat.example.org", false},
	} {
		if got := (config.Config{Listen: tc.listen, PublicURL: tc.url}).OnlyThisMachine(); got != tc.want {
			t.Errorf("%s with %s: %v, want %v", tc.listen, tc.url, got, tc.want)
		}
	}
}

// The first sign-up becomes the admin only when main said so.
func TestFirstUserAdmin(t *testing.T) {
	ctx := context.Background()
	st := testStore(t, "http://localhost:8443", true)
	for _, want := range []bool{false, true} {
		st.FirstUserAdmin = want
		u, err := st.CreateUser(ctx, "alice", "Alice", "x")
		if err != nil {
			t.Fatal(err)
		}
		if ok, _ := st.IsAdmin(ctx, u.ID); ok != want {
			t.Errorf("first user admin = %v, want %v", ok, want)
		}
		st.Pool.Exec(ctx, `DELETE FROM users`)
	}
}
