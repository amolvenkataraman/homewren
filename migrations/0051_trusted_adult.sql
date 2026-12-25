-- SPDX-License-Identifier: AGPL-3.0-or-later
-- A child asks for someone as their trusted adult (spec §6.13). The person
-- may be approved, or household, already: this is a question of its own.
CREATE TABLE child_trust_asks (
  child_id   TEXT NOT NULL REFERENCES children(user_id) ON DELETE CASCADE,
  addr       TEXT NOT NULL,
  name       TEXT NOT NULL DEFAULT '',
  network    TEXT NOT NULL DEFAULT 'hcp',
  asked_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  refused_at TIMESTAMPTZ,               -- "not now": it can be asked again a day later
  PRIMARY KEY (child_id, addr)
);
