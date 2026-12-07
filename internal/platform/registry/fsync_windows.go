//go:build windows

package registry

// Windows has no portable way to fsync a directory handle (CreateFile on
// a directory requires FILE_FLAG_BACKUP_SEMANTICS and FlushFileBuffers on
// it is not guaranteed to flush directory metadata), and NTFS commits the
// rename's metadata through its own log.
func fsyncDir(string) error { return nil }
