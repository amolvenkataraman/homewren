// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"encoding/json"

	"homewren/internal/herr"
	"homewren/internal/store"
)

// Shared lists (spec §6.5).
func init() {
	cardOps["items"] = cardOp{"list_put", func(ctx context.Context, st *store.Store, me store.User, msgID string, args json.RawMessage) (*store.Message, int64, error) {
		var in struct {
			Item string  `json:"item"`
			Text *string `json:"text"`
			Done *bool   `json:"done"`
		}
		if err := cardArgs(args, &in); err != nil {
			return nil, 0, err
		}
		if in.Text == nil && in.Done == nil {
			return nil, 0, herr.BadRequestf("text, done or both are required")
		}
		return st.PutItem(ctx, me, msgID, in.Item, in.Text, in.Done)
	}}
	cardOps["items/remove"] = cardOp{"list_remove", func(ctx context.Context, st *store.Store, me store.User, msgID string, args json.RawMessage) (*store.Message, int64, error) {
		var in struct {
			Items []string `json:"items"`
			Done  bool     `json:"done"`
		}
		if err := cardArgs(args, &in); err != nil {
			return nil, 0, err
		}
		if len(in.Items) == 0 {
			return nil, 0, herr.BadRequestf("items is required: the ids to remove")
		}
		return st.RemoveItems(ctx, me, msgID, in.Items, in.Done)
	}}
}
