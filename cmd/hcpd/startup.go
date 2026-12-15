// SPDX-License-Identifier: AGPL-3.0-or-later

package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"

	"hcpd/internal/config"
	"hcpd/internal/store"
)

// checkRegistration enforces the sign-up rules for a server others can
// reach (finding 6). Open registration on a public URL needs
// HCP_ALLOW_REGISTER=true in the environment; a setting stored open without
// it refuses to start, unless HCP_ALLOW_REGISTER=false closes it. On a
// public server the first account to sign up is not made admin
// (store.FirstUserAdmin), so say how to make one.
func checkRegistration(ctx context.Context, cfg config.Config, st *store.Store) error {
	public := !store.LoopbackURL(cfg.PublicURL)
	if public && st.Settings().Registration == "open" {
		switch {
		case cfg.AllowRegister:
			log.Printf("WARNING: registration is OPEN on %s (HCP_ALLOW_REGISTER=true): anyone who can reach this server can make an account. Close it in Admin › Settings once your people have signed up.", cfg.PublicURL)
		case strings.EqualFold(strings.TrimSpace(os.Getenv("HCP_ALLOW_REGISTER")), "false") || os.Getenv("HCP_ALLOW_REGISTER") == "0":
			closed := "closed"
			if _, err := st.UpdateSettings(ctx, store.SettingsUpdate{Registration: &closed}); err != nil {
				return err
			}
			log.Print("registration was open in Admin › Settings; closed it (HCP_ALLOW_REGISTER=false)")
		case cfg.Insecure:
			log.Printf("WARNING: registration is open (Admin › Settings) on %s in test mode: anyone who can reach it can make an account", cfg.PublicURL)
		default:
			return fmt.Errorf("registration is open (saved in Admin › Settings) on %s, which others can reach: anyone could make an account. Start once with HCP_ALLOW_REGISTER=false to close it, or set HCP_ALLOW_REGISTER=true to keep it open on purpose", cfg.PublicURL)
		}
	}
	if public {
		if ok, err := st.HasAdmin(ctx); err != nil {
			return err
		} else if !ok {
			log.Print("no admin account yet: create one with `hcpd -create-admin <username>` (on a public server the first sign-up is not made admin)")
		}
	}
	return nil
}
