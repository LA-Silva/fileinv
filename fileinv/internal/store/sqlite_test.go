package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"fileinv/internal/model"
)

func TestStoreBatchUpsertFTSAndPrune(t *testing.T) {
	tmpDir := t.TempDir()
	dbPath := filepath.Join(tmpDir, "test.db")
	rootDir := filepath.Join(tmpDir, "data")

	s, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer s.Close()

	run1, err := s.StartScanRun(rootDir, 10*1024*1024, "xxh3-64")
	if err != nil {
		t.Fatalf("StartScanRun failed: %v", err)
	}

	c1 := "deadbeef00000001"
	c2 := "deadbeef00000002"
	now := time.Now().UTC().Unix()

	ch := make(chan model.FileRecord, 4)
	ch <- model.FileRecord{
		AbsPath:      filepath.Join(rootDir, "alpha.txt"),
		RelPath:      "alpha.txt",
		DirPath:      "",
		Name:         "alpha.txt",
		Extension:    "txt",
		SizeBytes:    128,
		ModTimeUnix:  now,
		Mode:         "0644",
		FileType:     "regular",
		Checksum:     &c1,
		ChecksumAlgo: "xxh3-64",
		ChecksumType: "full",
		ScanRunID:    run1,
		IndexedAt:    now,
	}
	ch <- model.FileRecord{
		AbsPath:      filepath.Join(rootDir, "sub", "stale.log"),
		RelPath:      "sub/stale.log",
		DirPath:      "sub",
		Name:         "stale.log",
		Extension:    "log",
		SizeBytes:    512,
		ModTimeUnix:  now,
		Mode:         "0644",
		FileType:     "regular",
		Checksum:     &c2,
		ChecksumAlgo: "xxh3-64",
		ChecksumType: "full",
		ScanRunID:    run1,
		IndexedAt:    now,
	}
	close(ch)

	if err := s.WriteLoop(ch, 10); err != nil {
		t.Fatalf("WriteLoop run1 failed: %v", err)
	}
	if err := s.EnsureIndexes(); err != nil {
		t.Fatalf("EnsureIndexes failed: %v", err)
	}
	if err := s.RebuildFTS(); err != nil {
		t.Fatalf("RebuildFTS failed: %v", err)
	}
	if err := s.FinishScanRun(run1, 2, 0); err != nil {
		t.Fatalf("FinishScanRun failed: %v", err)
	}

	// Second scan updates alpha.txt and drops stale.log -> prune should remove 1 row.
	run2, err := s.StartScanRun(rootDir, 10*1024*1024, "xxh3-64")
	if err != nil {
		t.Fatalf("StartScanRun run2 failed: %v", err)
	}
	ch2 := make(chan model.FileRecord, 1)
	ch2 <- model.FileRecord{
		AbsPath:      filepath.Join(rootDir, "alpha.txt"),
		RelPath:      "alpha.txt",
		DirPath:      "",
		Name:         "alpha.txt",
		Extension:    "txt",
		SizeBytes:    256,
		ModTimeUnix:  now + 10,
		Mode:         "0644",
		FileType:     "regular",
		Checksum:     &c1,
		ChecksumAlgo: "xxh3-64",
		ChecksumType: "full",
		ScanRunID:    run2,
		IndexedAt:    now + 10,
	}
	close(ch2)

	if err := s.WriteLoop(ch2, 10); err != nil {
		t.Fatalf("WriteLoop run2 failed: %v", err)
	}
	pruned, err := s.PruneStale(context.Background(), rootDir, run2)
	if err != nil {
		t.Fatalf("PruneStale failed: %v", err)
	}
	if pruned != 1 {
		t.Fatalf("expected 1 pruned row, got %d", pruned)
	}
	if err := s.RebuildFTS(); err != nil {
		t.Fatalf("RebuildFTS run2 failed: %v", err)
	}
	_ = s.Close()

	// Verify final DB contents via standard sql.Open.
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	var count int
	var size int64
	if err := db.QueryRow(`SELECT COUNT(*), MAX(size_bytes) FROM files`).Scan(&count, &size); err != nil {
		t.Fatal(err)
	}
	if count != 1 || size != 256 {
		t.Fatalf("expected 1 file of size 256, got count=%d size=%d", count, size)
	}

	var ftsHits int
	if err := db.QueryRow(`SELECT COUNT(*) FROM files_fts WHERE files_fts MATCH 'alpha'`).Scan(&ftsHits); err != nil {
		t.Fatal(err)
	}
	if ftsHits != 1 {
		t.Fatalf("expected 1 FTS hit for 'alpha', got %d", ftsHits)
	}
}
