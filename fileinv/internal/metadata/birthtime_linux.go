//go:build linux

package metadata

import (
	"io/fs"

	"golang.org/x/sys/unix"
)

// BirthTimeUnix returns the file's creation (birth) time in Unix seconds on Linux
// using statx(2) when supported by the underlying filesystem, or nil otherwise.
func BirthTimeUnix(absPath string, _ fs.FileInfo) *int64 {
	var stx unix.Statx_t
	err := unix.Statx(unix.AT_FDCWD, absPath, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_BTIME, &stx)
	if err != nil {
		return nil
	}
	if stx.Mask&unix.STATX_BTIME == 0 || (stx.Btime.Sec == 0 && stx.Btime.Nsec == 0) {
		return nil
	}
	sec := stx.Btime.Sec
	return &sec
}
