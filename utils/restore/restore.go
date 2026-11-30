package restore

import (
	"log/slog"
	"os"
	"path/filepath"

	"nighttroop.t1d.nz/data/sql/sitedb"
	"nighttroop.t1d.nz/utils"
	"nighttroop.t1d.nz/utils/config"
)

// RemoveStaging removes what a start, archive or backup killed part way leaves beside the DBs: a download's
// `.<folder>-restore-*` staging folder (see s3utils.DownloadFilesFromS3), an archive's `.archive-*` folder (see
// ControlDB.ArchiveSite) and a backup's `.<site>.sqlite.lz4-*` temp file (see backup.CompressedBackup). It is run
// before any restore, archive or backup, so none of them is still in use.
func RemoveStaging(serverConfig *config.ServerConfig) {
	// Each site downloads to its letter's folder; an archive and a backup's temp file are beside its backup
	restored := []string{}
	folders := []string{}
	files := []string{}
	for _, char := range utils.SITE_CHAR_SET {
		restored = append(restored, sitedb.GetSitesFolder(string(char), serverConfig))
		backups := filepath.Dir(sitedb.GetBackupPath(string(char), serverConfig))
		folders = append(folders, filepath.Join(backups, ".archive-*"))
		files = append(files, filepath.Join(backups, ".*.sqlite.lz4-*"))
	}
	for _, outpath := range restored {
		folders = append(folders, filepath.Join(filepath.Dir(outpath), "."+filepath.Base(outpath)+"-restore-*"))
	}
	removeLeftovers(folders, true)
	removeLeftovers(files, false)
}

// removeLeftovers removes what matches the patterns: folders only, or files only, as each is only ever made as one,
// so anything else of the same name is left
func removeLeftovers(patterns []string, folders bool) {
	for _, pattern := range patterns {
		matches, _ := filepath.Glob(pattern)
		for _, match := range matches {
			info, err := os.Lstat(match)
			if err != nil || (folders && !info.IsDir()) || (!folders && !info.Mode().IsRegular()) {
				continue
			}
			if err := os.RemoveAll(match); err != nil {
				slog.Error("Cannot remove a leftover of a restore, archive or backup", "path", match, "error", err)
			} else {
				slog.Info("Removed a leftover of a restore, archive or backup", "path", match)
			}
		}
	}
}
