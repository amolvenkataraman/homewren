-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Each Matrix account's encryption in schemas of its own (spec §10.10;
-- review 2026-12-21, finding 2). mautrix-go's crypto_* and mx_* tables used
-- to be in bridge_matrix, where some of them (room members, devices, trust)
-- were shared by every account. hcpd now makes two schemas per bridge,
-- bridge_matrix_<hash of the bridge id>_a and _b
-- (internal/bridgehost/account.go), and mautrix creates its tables there.
--
-- No release used the shared tables: what a development database has in them
-- goes, and its built-in bridges ask for a new login. This file is safe to
-- run again (external mode does).
DO $$
DECLARE t TEXT;
BEGIN
  FOR t IN SELECT tablename FROM pg_tables WHERE schemaname = 'bridge_matrix'
      AND (tablename LIKE 'crypto\_%' OR tablename LIKE 'mx\_%' OR tablename = 'database_owner') LOOP
    EXECUTE format('DROP TABLE IF EXISTS bridge_matrix.%I CASCADE', t);
  END LOOP;
  DROP TYPE IF EXISTS bridge_matrix.membership;
EXCEPTION WHEN insufficient_privilege THEN
  RAISE NOTICE 'old shared Matrix encryption tables stay in bridge_matrix, unused: %', SQLERRM;
END $$;
