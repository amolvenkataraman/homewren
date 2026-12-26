# Moving an external Matrix gateway into homewren

For a household that runs the old `hcp-matrix` gateway next to homewren and wants the built-in Matrix bridge (spec §10.10) instead. The Matrix account, its device ("HFCP gateway"), its encryption keys, the chats and their history all stay. Nobody logs in again, and people on Matrix notice nothing.

Matrix is away from step 2 to step 7, a few minutes. Messages sent meanwhile arrive afterwards. HFCP itself is away from step 3 to step 6.

**The one rule: the old gateway and homewren must never both run this device.** Each message moves the encryption state on, and two programs doing that separately breaks encrypted chats for good. The import guards against it: it refuses while the gateway runs, and afterwards the old program can't read its state file and won't start. Never get around that by copying the state file back by hand. Use the rollback below.

## What you need
- homewren and `hcp-matrix` on the same machine, and the user account homewren runs as. That account must be able to read and rename the gateway's files.
- From the gateway's settings: the state file (`HCPM_STORE`, usually `hcp-matrix-state.json`), the secret key file (`HCPM_SECRET_KEY_FILE`) and the crypto database URL (`HCPM_CRYPTO_DB`). If the key is only in `HCPM_SECRET_KEY`, put it in a file with mode 0600 first.
- The bridge's id, `b_…`: from an admin's `GET /v1/admin/bridges`, or the gateway's log line `bridge id=b_…`.
- homewren's own settings (`DATABASE_URL`, `HOMEWREN_DATA_DIR`) in the shell that runs the import, exactly as homewren gets them.
- One Matrix account in the gateway, on a homeserver with an `https://` address. The built-in bridge never uses `http://` or this machine's loopback address. If the gateway used `http://127.0.0.1:8008`, find the homeserver's https address, and make sure its host is in the bridge's list of hosts (Settings › Bridges).

In the commands below, replace `b_…`, and `GATEWAY` with the gateway's folder. Run them in a folder of your own that only you can read.

## Steps
1. **Leave the built-in bridge off** for this person (Settings › Bridges › Built-in bridges, as an admin; off is the default). The import refuses while it is on.
2. **Stop the gateway, and keep it stopped.** Disable whatever starts it as well.
3. **Stop homewren.**
4. **Back up** both databases, the gateway's two files, and homewren's data directory (it holds `bridges.key`, which seals the moved login).
   ```sh
   umask 077; mkdir backup
   pg_dump -Fc -f backup/homewren.dump "$DATABASE_URL"
   pg_dump -Fc -f backup/matrix-crypto.dump "$HCPM_CRYPTO_DB"
   cp -p GATEWAY/hcp-matrix-state.json GATEWAY/secret-key backup/
   cp -a "$HOMEWREN_DATA_DIR" backup/data
   ```
   If Postgres runs in a container, run its own `pg_dump` there (`podman exec DB pg_dump -U hfcp -Fc NAME > backup/homewren.dump`). `pg_dump` shows its URL to other users of this machine while it runs: if there are any, keep the password in `~/.pgpass` and out of the URL.
5. **Import.** The crypto database URL goes in the environment, or in a file named with `-crypto-db-file`, never on the command line.
   ```sh
   export HOMEWREN_IMPORT_CRYPTO_DB="$HCPM_CRYPTO_DB"
   homewren bridge-import matrix -bridge b_… \
     -state GATEWAY/hcp-matrix-state.json \
     -secret-key-file GATEWAY/secret-key
   ```
   Add `-homeserver https://matrix.home.example` if the gateway used another address. It prints the account, the device, and how many chats and keys moved. It never contacts Matrix; it only looks up the homeserver's name. If it reports an error, nothing was imported and the gateway can still run, unless the message says otherwise.
6. **Start homewren** and check that people can use it. The Matrix bridge shows as off. **This is the last moment to go back freely** (see Rollback).
7. **Switch it on**: Settings › Bridges › Built-in bridges › Matrix, for everyone or for chosen people. The bridge should show "running" within a minute, with the same device and no login.
8. **Check**: send a message each way in an encrypted chat.
9. **Later**, once a week or so has gone well, delete the gateway's program, its state files, its crypto database and the backups. They hold keys to the Matrix account.

## Rollback

### Before step 7 (the built-in bridge has not run)
Nothing is lost: the gateway's own crypto database was only read. Stop homewren, then:
```sh
homewren bridge-import matrix -undo -bridge b_… -state GATEWAY/hcp-matrix-state.json
```
Start homewren, then the gateway. It continues where it stopped, with the same bridge token. You can import again whenever you like.

### After step 7 (the built-in bridge has run)
`-undo` refuses, because the gateway's copy of the encryption state is now out of date. **Don't restore the backup of the gateway's state or crypto database and start it.** That would reuse old encryption state, and chats would break.

Turning the built-in bridge off is always safe, and it can be turned on again later without a login. To really go back to an external gateway, give it a new device:
1. With the built-in bridge on, log out (Settings › Bridges › Matrix › Log out), then delete the bridge.
2. Create an external Matrix bridge and give its new token to the gateway.
3. Start the gateway with no state file and an empty crypto database, and log in with the password. Its rooms become new HFCP chats.

### Restoring homewren's database backup
Only for a disaster, and only the database and the data directory together. If the built-in bridge ran after the backup was made, its encryption state in the backup is old too: keep the bridge off, and log in again before using it.

## If it says…
| Message | What to do |
|---|---|
| the external gateway is still running | Stop it (step 2). Something may be restarting it. |
| the built-in Matrix bridge is on for … | Step 1. |
| the built-in bridge can't use the gateway's homeserver address | Give the https address with `-homeserver`. |
| the HFCP bridge doesn't list … among the hosts it reaches | Add the host to the bridge in Settings › Bridges, then import again. |
| the state file has N Matrix accounts | Only a gateway with one account can be moved. |
| this gateway was moved already | It worked the first time. To repeat it, undo first. |
| already has built-in state, or is a built-in bridge already | Undo the earlier import. **Don't delete the bridge** to clear it: that logs out the Matrix device the gateway uses. |
| crypto store has another version | The gateway and homewren come from different releases. Use matching ones. |
| The old gateway reports an error reading its state file | Intended: it was moved. The file itself says so. |
