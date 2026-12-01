//go:build windows

package metadata

import (
	"io/fs"
	"syscall"
)

// BirthTimeUnix returns the file's creation time in Unix seconds on Windows.
func BirthTimeUnix(_ string, info fs.FileInfo) *int64 {
	if info == nil {
		return nil
	}
	d, ok := info.Sys().(*syscall.Win32FileAttributeData)
	if !ok {
		return nil
	}
	nsec := d.CreationTime.Nanoseconds()
	if nsec <= 0 {
		return nil
	}
	sec := nsec / 1e9
	return &sec
}
