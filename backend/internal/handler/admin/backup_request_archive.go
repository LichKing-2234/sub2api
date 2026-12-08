package admin

import "github.com/Wei-Shaw/sub2api/internal/service"

// RequestArchiveService (fork-only, LichKing-2234/sub2api) exposes the request
// archive that hangs off the backup service, so the archive needs no wiring of
// its own. Nil-safe.
func (h *BackupHandler) RequestArchiveService() *service.RequestArchiveService {
	if h == nil || h.backupService == nil {
		return nil
	}
	return h.backupService.RequestArchive()
}
