//go:build unix

package metadata

import (
	"io/fs"
	"syscall"
)

// FileID uniquely identifies a directory/file on Unix filesystems to guard against symlink cycles.
type FileID struct {
	Dev uint64
	Ino uint64
}

// ExtractFileID returns the (device, inode) pair for info if available.
func ExtractFileID(info fs.FileInfo) (FileID, bool) {
	if info == nil {
		return FileID{}, false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return FileID{}, false
	}
	return FileID{
		Dev: uint64(st.Dev),
		Ino: uint64(st.Ino),
	}, true
}
