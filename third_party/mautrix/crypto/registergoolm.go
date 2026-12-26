// homewren patch (see third_party/mautrix/HOMEWREN-PATCHES.md): goolm, the pure Go
// Olm/Megolm, is always the implementation. Upstream selects it with the
// goolm build tag and otherwise links libolm through cgo; homewren builds
// without cgo and without tags, so the tag condition is removed here and
// registerlibolm.go is deleted.

package crypto

import (
	"maunium.net/go/mautrix/crypto/goolm"
)

func init() {
	goolm.Register()
}
