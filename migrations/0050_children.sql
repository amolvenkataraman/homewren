-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Children's accounts (spec §6.13): who a child may talk to, quiet hours,
-- and the guardians who decide.

-- An account an admin marked as a child's. While it is one, these settings
-- replace users.reach, which prior_reach keeps for the day it stops.
CREATE TABLE children (
  user_id      TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  stage        TEXT NOT NULL CHECK (stage IN ('family','approved','groups','near_adult')),
  -- Someone new: nobody may ask, the guardians are asked, or the child
  -- decides (their own Requests, §6.10).
  new_people   TEXT NOT NULL CHECK (new_people IN ('nobody','guardians','child')),
  group_people BOOLEAN NOT NULL,        -- people in approved groups count as approved
  paired       BOOLEAN NOT NULL,        -- people on paired servers count as approved
  links        BOOLEAN NOT NULL,        -- may link other networks and make bots
  -- Quiet hours, in minutes after midnight in the household's time zone.
  -- NULL: none. The weekend pair is for Friday and Saturday nights.
  quiet_from   SMALLINT CHECK (quiet_from BETWEEN 0 AND 1439),
  quiet_to     SMALLINT CHECK (quiet_to BETWEEN 0 AND 1439),
  weekend_from SMALLINT CHECK (weekend_from BETWEEN 0 AND 1439),
  weekend_to   SMALLINT CHECK (weekend_to BETWEEN 0 AND 1439),
  quiet_off_until TIMESTAMPTZ,          -- a guardian lifted them until then
  prior_reach  TEXT NOT NULL,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  CHECK ((quiet_from IS NULL) = (quiet_to IS NULL)),
  CHECK ((weekend_from IS NULL) = (weekend_to IS NULL))
);

CREATE TABLE guardians (
  child_id    TEXT NOT NULL REFERENCES children(user_id) ON DELETE CASCADE,
  guardian_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  PRIMARY KEY (child_id, guardian_id)
);
CREATE INDEX guardians_of ON guardians(guardian_id);

-- What the guardians said about each person outside the household (or a
-- bot), by address without its hcp: or xmpp: scheme. The rows outlive the
-- children row: a trusted adult can't be dropped by unmarking the account
-- and marking it again.
CREATE TABLE child_people (
  child_id   TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  addr       TEXT NOT NULL,
  state      TEXT NOT NULL CHECK (state IN ('asked','approved','later','blocked')),
  name       TEXT NOT NULL DEFAULT '',        -- as known when asked
  network    TEXT NOT NULL DEFAULT 'hcp',
  always     BOOLEAN NOT NULL DEFAULT false,  -- also in quiet hours
  trusted    BOOLEAN NOT NULL DEFAULT false,  -- quiet hours, stages and blocks don't touch them
  asked_by   TEXT REFERENCES users(id) ON DELETE SET NULL,
  asked_at   TIMESTAMPTZ,
  decided_by TEXT REFERENCES users(id) ON DELETE SET NULL,
  decided_at TIMESTAMPTZ,
  PRIMARY KEY (child_id, addr)
);

-- What the guardians said about a group with people from outside (a group a
-- guardian put the child in is approved).
CREATE TABLE child_groups (
  child_id   TEXT NOT NULL REFERENCES children(user_id) ON DELETE CASCADE,
  conv_id    TEXT NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
  state      TEXT NOT NULL CHECK (state IN ('approved','later','blocked')),
  decided_by TEXT REFERENCES users(id) ON DELETE SET NULL,
  decided_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (child_id, conv_id)
);

-- What changed, by whom: the child reads the same list as the guardians.
CREATE TABLE child_log (
  id       BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  child_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  by_user  TEXT REFERENCES users(id) ON DELETE SET NULL,
  at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  what     TEXT NOT NULL,
  data     JSONB NOT NULL DEFAULT '{}'
);
CREATE INDEX child_log_child ON child_log(child_id, id DESC);

-- A hold (0010) that waits for the guardians, not for the person:
--   first    someone's first contact
--   paused   a conversation the child was in, until its new people are approved
ALTER TABLE members ADD COLUMN guarded TEXT CHECK (guarded IN ('first','paused'));

-- People a call doesn't ring: a child in quiet hours.
ALTER TABLE calls ADD COLUMN hushed TEXT[] NOT NULL DEFAULT '{}';
