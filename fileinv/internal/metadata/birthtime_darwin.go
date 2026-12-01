//go:build darwin

package metadata

import (
	"io/fs"
	"syscall"
)

// BirthTimeUnix returns the file's creation (birth) time in Unix seconds on macOS.
func BirthTimeUnix(_ string, info fs.FileInfo) *int64 {
	if info == nil {
		return nil
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || (st.Birthtimespec.Sec == 0 && st.Birthtimespec.Nsec == 0) {
		return nil
	}
	sec := st.Birthtimespec.Sec
	return &sec
}
