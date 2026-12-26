# mautrix-go v0.33.0, trimmed and patched for homewren

This is [mautrix-go](https://github.com/mautrix/go) v0.33.0 (MPL-2.0, see `LICENSE`), used by homewren's built-in Matrix bridge (`internal/bridges/matrix`) through a `replace` in homewren's `go.mod`. It is a copy, not a fork: only these changes were made.

1. **goolm always.** `crypto/registergoolm.go` no longer needs the `goolm` build tag, and `crypto/registerlibolm.go` and `crypto/libolm/` are deleted. Upstream links libolm through cgo unless built with `-tags goolm`; homewren is built with `CGO_ENABLED=0` and no tags, and its Matrix bridge must always have encryption.
2. **Trimmed.** Only the packages homewren imports are kept (the root package, `event`, `id`, `oauth`, `pushrules`, `sqlstatestore`, `crypto` and its subpackages except `libolm` and `verificationhelper`). Tests, examples, `bridgev2`, `appservice`, `federation`, `format` and the rest are left out, and `go.mod` lists only what these packages need.

To update: copy the same directories from the new release's module (`go mod download maunium.net/go/mautrix@vX`), drop `_test.go` files, reapply change 1, and check `go.mod`. Audit the new code for built-in hosts and for `http.DefaultClient` (CLAUDE.md, third parties).

## 2. No SQLite in the crypto helper

`crypto/cryptohelper/cryptohelper.go` imported `go.mau.fi/util/dbutil/litestream`
for its side effect (registering a cgo SQLite driver). homewren keeps the crypto
store in Postgres and builds with `CGO_ENABLED=0`, so the import is replaced
by a comment. Passing a file name (string) to `NewCryptoHelper` therefore
fails with "unknown driver"; homewren never does.

## 3. Key-wait timeouts are variables

`crypto/cryptohelper/cryptohelper.go`: the two constants for how long the
helper waits for a late room key (3 s, then 22 s) became exported variables
`InitialSessionWaitTimeout` and `ExtendedSessionWaitTimeout`, so homewren's tests
can shorten them. Their values are unchanged.

## 4. A panic in a goroutine stays there

mautrix starts goroutines of its own for key sharing, key requests and
decryption. A panic in one would end homewren's bridge worker, which serves every
account. `homewren_recover.go` (new) adds `RecoverPanic`, deferred at the start of
those goroutines in `crypto/sharing.go`, `crypto/decryptolm.go`,
`crypto/keysharing.go`, `crypto/machine.go` and
`crypto/cryptohelper/cryptohelper.go` (each marked "homewren patch 4"), and
`OnPanic`, which homewren sets to log it. When updating, look for new `go`
statements.
