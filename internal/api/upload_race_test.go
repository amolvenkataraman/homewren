// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"bytes"
	"os"
	"sync"
	"testing"

	"homewren/internal/config"
	"homewren/internal/media"
)

// Two people upload the same bytes at once, and one of them is over their
// quota. Refusing that one must not delete the file the other was just told
// is stored; when nobody may keep it, it goes.
func TestRefusedUploadLeavesOthersFile(t *testing.T) {
	const quota = 4 << 20
	e := newEnv(t, func(c *config.Config) { c.UploadQuota = quota })
	alice, bob, carol := e.user("alice"), e.user("bob"), e.user("carol")
	for _, c := range []*client{bob, carol} {
		c.upload(bytes.Repeat([]byte("z"), quota-100), "text/plain")
	}
	lost, left, refused := 0, 0, 0
	const rounds = 150
	for i := range rounds {
		body := bytes.Repeat([]byte{byte(i), byte(i >> 8), 7}, 4000)
		id := media.IDOf(body)
		who := []*client{alice, bob}
		if i%5 == 0 {
			who = []*client{bob, carol} // both over
		}
		codes := make([]int, 2)
		var wg sync.WaitGroup
		for k, c := range who {
			wg.Go(func() {
				res, _ := e.raw("POST", "/v1/media", c.token, bytes.NewReader(body), "application/octet-stream")
				codes[k] = res.StatusCode
			})
		}
		wg.Wait()
		if codes[1] == 413 {
			refused++
		}
		if i%5 == 0 {
			if _, err := os.Stat(e.disk.Path(id)); err == nil {
				left++
			}
			continue
		}
		if codes[0] != 200 {
			t.Fatalf("alice's upload: %d", codes[0])
		}
		if res, _ := e.raw("GET", "/v1/media/"+id, alice.token, nil, ""); res.StatusCode != 200 {
			lost++
		}
	}
	if refused != rounds {
		t.Errorf("%d of %d uploads over the quota were refused", refused, rounds)
	}
	if lost > 0 {
		t.Errorf("%d of %d accepted uploads lost their bytes", lost, rounds*4/5)
	}
	if left > 0 {
		t.Errorf("%d of %d files nobody may keep are still on the disk", left, rounds/5)
	}
}
