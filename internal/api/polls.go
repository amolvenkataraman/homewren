// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"encoding/json"

	"homewren/internal/herr"
	"homewren/internal/store"
)

// Polls (spec §6.5).
func init() {
	cardOps["vote"] = cardOp{"poll_vote", func(ctx context.Context, st *store.Store, me store.User, msgID string, args json.RawMessage) (*store.Message, int64, error) {
		var in struct {
			Options *[]int `json:"options"`
		}
		if err := cardArgs(args, &in); err != nil {
			return nil, 0, err
		}
		if in.Options == nil {
			return nil, 0, herr.BadRequestf("options is required: the places of your choices, from 0, or [] for none")
		}
		return st.Vote(ctx, me, msgID, *in.Options)
	}}
	cardOps["close"] = cardOp{"poll_close", func(ctx context.Context, st *store.Store, me store.User, msgID string, _ json.RawMessage) (*store.Message, int64, error) {
		return st.ClosePoll(ctx, me, msgID)
	}}
}
