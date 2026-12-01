package model

import (
	"io/fs"
	"sync/atomic"
)

// FileJob represents a discovered filesystem entry queued for worker processing.
type FileJob struct {
	AbsPath  string
	RelPath  string
	DirEntry fs.DirEntry
	WalkErr  error
}

// FileRecord holds all extracted metadata and checksum fields written to SQLite.
type FileRecord struct {
	AbsPath        string
	RelPath        string
	DirPath        string
	Name           string
	Extension      string
	SizeBytes      int64
	ModTimeUnix    int64
	CreateTimeUnix *int64
	Mode           string
	FileType       string // "regular", "symlink", "other"
	SymlinkTarget  *string
	Checksum       *string
	ChecksumAlgo   string // "xxh3-64", "sha256", "none"
	ChecksumType   string // "full", "partial", "empty", "skipped", "error"
	ScanError      *string
	ScanRunID      int64
	IndexedAt      int64
}

// ScanStats tracks live pipeline counters safely across goroutines.
type ScanStats struct {
	FilesScanned  atomic.Int64
	FilesErrored  atomic.Int64
	BytesIndexed  atomic.Int64
	FullHashed    atomic.Int64
	PartialHashed atomic.Int64
	EmptyHashed   atomic.Int64
	Skipped       atomic.Int64
}
