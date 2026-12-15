-- Spec §5.4: the operator's additions to the built-in third-party list
-- (spec/third-party-hosts.json). Entries can only add to it: the built-in
-- list can't be weakened, the way plaintext can't be turned on in config.
CREATE TABLE blocked_hosts (
    host       TEXT PRIMARY KEY,
    category   TEXT NOT NULL,
    note       TEXT NOT NULL DEFAULT '',
    added_by   TEXT REFERENCES users(id) ON DELETE SET NULL,
    added_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
