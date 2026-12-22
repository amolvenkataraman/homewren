// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/jackc/pgx/v5"

	"hcpd/internal/herr"
)

// Settings are the server settings an admin can change (§6.8). The
// environment gives the defaults; once an admin saves settings, the stored
// values win.
type Settings struct {
	Registration  string `json:"registration"` // open | closed
	GroupLimit    int    `json:"group_limit"`
	Bots          string `json:"bots"`           // who may make bots: everyone | admins | off (spec §11.1)
	CallRecording string `json:"call_recording"` // who may record a call: anyone (in it) | starter | off (spec §6.9)
}

// Settings returns the current settings.
func (s *Store) Settings() Settings { return *s.settings.Load() }

// loadSettings reads stored settings over the defaults. Called from Init.
func (s *Store) loadSettings(ctx context.Context) error {
	cur := s.Defaults
	var raw []byte
	err := s.Pool.QueryRow(ctx, `SELECT value FROM server_meta WHERE key='settings'`).Scan(&raw)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err == nil {
		if err := json.Unmarshal(raw, &cur); err != nil {
			return err
		}
	}
	s.settings.Store(&cur)
	return nil
}

// SettingsUpdate holds the fields PATCH /admin/settings may change.
type SettingsUpdate struct {
	Registration  *string `json:"registration"`
	GroupLimit    *int    `json:"group_limit"`
	Bots          *string `json:"bots"`
	CallRecording *string `json:"call_recording"`
}

// UpdateSettings validates, stores and applies new settings.
func (s *Store) UpdateSettings(ctx context.Context, u SettingsUpdate) (Settings, error) {
	cur := s.Settings()
	if u.Registration != nil {
		if *u.Registration != "open" && *u.Registration != "closed" {
			return cur, herr.BadRequestf(`registration is "open" or "closed"`)
		}
		cur.Registration = *u.Registration
	}
	if u.GroupLimit != nil {
		if *u.GroupLimit < 2 || *u.GroupLimit > 500 {
			return cur, herr.BadRequestf("group_limit is 2 to 500")
		}
		cur.GroupLimit = *u.GroupLimit
	}
	if u.Bots != nil {
		if *u.Bots != "everyone" && *u.Bots != "admins" && *u.Bots != "off" {
			return cur, herr.BadRequestf(`bots is "everyone", "admins" or "off"`)
		}
		cur.Bots = *u.Bots
	}
	if u.CallRecording != nil {
		if !slices.Contains([]string{RecordAnyone, RecordStarter, RecordOff}, *u.CallRecording) {
			return cur, herr.BadRequestf(`call_recording is "anyone", "starter" or "off"`)
		}
		cur.CallRecording = *u.CallRecording
	}
	raw, _ := json.Marshal(cur)
	if _, err := s.Pool.Exec(ctx, `INSERT INTO server_meta (key, value) VALUES ('settings', $1)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, string(raw)); err != nil {
		return cur, err
	}
	s.settings.Store(&cur)
	return cur, nil
}
