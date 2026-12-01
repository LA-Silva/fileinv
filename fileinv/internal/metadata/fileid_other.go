//go:build !unix

package metadata

import "io/fs"

// FileID is a placeholder on non-Unix platforms; symlink cycle checks fall back to canonical paths.
type FileID struct {
	Dev uint64
	Ino uint64
}

// ExtractFileID returns false on non-Unix platforms.
func ExtractFileID(_ fs.FileInfo) (FileID, bool) {
	return FileID{}, false
}
