// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"encoding/json"
	"net/http"

	"homewren/internal/herr"
	"homewren/internal/store"
)

// cardOp is a change to a card (spec §6.5): POST /v1/messages/{id}/<path>
// here, and the action op at the conversation's host when that is another
// server (spec §12.6). Both carry the same JSON, args.
type cardOp struct {
	op  string
	run func(ctx context.Context, st *store.Store, me store.User, msgID string, args json.RawMessage) (*store.Message, int64, error)
}

// cardOps by path; each kind's file adds its own.
var cardOps = map[string]cardOp{}

const cardRoute = "POST /v1/messages/{id}/"

func cardOpOf(pattern string) (cardOp, bool) {
	if len(pattern) <= len(cardRoute) || pattern[:len(cardRoute)] != cardRoute {
		return cardOp{}, false
	}
	o, ok := cardOps[pattern[len(cardRoute):]]
	return o, ok
}

func cardOpNamed(op string) (cardOp, bool) {
	for _, o := range cardOps {
		if o.op == op {
			return o, true
		}
	}
	return cardOp{}, false
}

func (s *Server) cardRoutes(a func(http.HandlerFunc) http.HandlerFunc) {
	for path, o := range cardOps {
		s.mux.HandleFunc(cardRoute+path, a(func(w http.ResponseWriter, r *http.Request) {
			var args json.RawMessage
			if err := readJSON(w, r, &args); err != nil {
				herr.Write(w, err)
				return
			}
			m, seq, err := o.run(r.Context(), s.st, principal(r).User, r.PathValue("id"), args)
			if err != nil {
				herr.Write(w, err)
				return
			}
			if seq > 0 {
				s.notify(r.Context(), m.Conv)
			}
			writeJSON(w, 200, m)
		}))
	}
}

// cardArgs decodes a card op's JSON.
func cardArgs(args json.RawMessage, v any) error {
	if err := json.Unmarshal(args, v); err != nil {
		return herr.BadRequestf("malformed JSON: " + err.Error())
	}
	return nil
}
