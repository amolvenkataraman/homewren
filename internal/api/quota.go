// SPDX-License-Identifier: AGPL-3.0-or-later

package api

import (
	"context"
	"fmt"

	"homewren/internal/herr"
)

// checkQuota refuses an upload of size bytes that would take the account
// past HOMEWREN_UPLOAD_QUOTA. fileID is the file being stored, once saved: one the
// account already holds costs nothing more. Without it (before the body is
// read) only an account already at its quota is refused.
func (s *Server) checkQuota(ctx context.Context, userID string, size int64, fileID ...string) error {
	q := s.cfg.UploadQuota
	if q <= 0 {
		return nil
	}
	id := ""
	if len(fileID) > 0 {
		id = fileID[0]
	}
	used, have, err := s.st.UploadUsage(ctx, userID, id)
	if err != nil {
		return err
	}
	if id == "" {
		// Before the file is read its id is unknown: it may be one the
		// account already holds, so refuse only an account already full.
		size = min(size, 0)
	}
	if have || size < 0 {
		size = 0
	}
	if used+size > q || (id == "" && used >= q) {
		limit := fmt.Sprintf("%d MiB", q>>20)
		if q < 1<<20 {
			limit = fmt.Sprintf("%d bytes", q)
		}
		return herr.New(herr.UploadQuota, "your files would pass this server's limit of "+limit+" per account; delete some, or ask the admin")
	}
	return nil
}
