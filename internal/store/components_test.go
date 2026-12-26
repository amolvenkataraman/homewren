// SPDX-License-Identifier: AGPL-3.0-or-later

package store

import (
	"bytes"
	"testing"
)

// Gateways keep the secret they were given in their own settings: the same
// key and nonce must always give the same one.
func TestComponentSecretStays(t *testing.T) {
	got := componentSecret(bytes.Repeat([]byte{7}, 32), "b_00000000000000000000000000000001", bytes.Repeat([]byte{9}, 16))
	if want := "hcp_component_9_0N3GOqdHxKlt7hj9b0gqAWp8TH3bZz0F4sGCAcHL0"; got != want {
		t.Fatalf("componentSecret = %s, want %s", got, want)
	}
}
