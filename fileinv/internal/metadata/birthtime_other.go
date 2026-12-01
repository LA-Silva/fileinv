//go:build !linux && !darwin && !windows

package metadata

import "io/fs"

// BirthTimeUnix returns nil on platforms without a known creation-time syscall.
func BirthTimeUnix(_ string, _ fs.FileInfo) *int64 {
	return nil
}
