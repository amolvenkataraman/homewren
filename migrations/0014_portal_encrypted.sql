-- SPDX-License-Identifier: AGPL-3.0-or-later
-- Whether a portal's remote chat is end-to-end encrypted, as its bridge
-- reported with PUT /bridge/conversations/{id}/servers (spec §10.4, §10.7).
-- NULL means the bridge hasn't said. A one-company host (platforms-e2ee,
-- such as matrix.org) is amber only while the chat is encrypted; in a portal
-- reported unencrypted, or a federated portal that hasn't said, it is red.
ALTER TABLE conversations ADD COLUMN bridge_encrypted BOOLEAN;
