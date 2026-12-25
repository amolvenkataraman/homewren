// SPDX-License-Identifier: AGPL-3.0-or-later

package api_test

import (
	"context"
	"net/http/httptest"
	"testing"
)

// The server's key is made or loaded by the first request that needs it. That
// caller hanging up (a phone losing signal) must not break it for everyone,
// and neither may a database that was away for a moment.
func TestServerKeyOutlivesItsFirstCaller(t *testing.T) {
	e := newEnv(t)
	alice := e.user("alice")
	ask := func(ctx context.Context) int {
		w := httptest.NewRecorder()
		e.api.ServeHTTP(w, httptest.NewRequest("GET", "/v1/tls-binding", nil).WithContext(ctx))
		return w.Code
	}
	gone, hangUp := context.WithCancel(context.Background())
	hangUp()
	ask(gone)
	if code := ask(context.Background()); code != 200 {
		t.Errorf("tls-binding after the first caller hung up: %d", code)
	}
	alice.must("GET", "/v1/addresses", nil, nil)

	e = newEnv(t)
	if _, err := e.pool.Exec(context.Background(), `ALTER TABLE server_meta RENAME TO away`); err != nil {
		t.Fatal(err)
	}
	if code := ask(context.Background()); code != 500 {
		t.Errorf("tls-binding without a database: %d", code)
	}
	if _, err := e.pool.Exec(context.Background(), `ALTER TABLE away RENAME TO server_meta`); err != nil {
		t.Fatal(err)
	}
	if code := ask(context.Background()); code != 200 {
		t.Errorf("tls-binding once the database is back: %d", code)
	}
}
