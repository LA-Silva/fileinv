package main

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"fileinv/internal/hasher"
	_ "modernc.org/sqlite"
)

func TestEndToEndPipelineMultithreaded(t *testing.T) {
	root := t.TempDir()
	dbPath := filepath.Join(t.TempDir(), "inventory.db")

	// Create sample tree: small files, empty file, >10 MiB file, excluded dir, symlink.
	if err := os.WriteFile(filepath.Join(root, "hello.txt"), []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "empty.dat"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "nested"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "nested", "dup.txt"), []byte("hello world"), 0o644); err != nil {
		t.Fatal(err)
	}
	largeBytes := bytes.Repeat([]byte("X"), int(hasher.DefaultThreshold)+4096)
	if err := os.WriteFile(filepath.Join(root, "nested", "big.bin"), largeBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink(filepath.Join(root, "hello.txt"), filepath.Join(root, "link_hello.txt"))

	cfg := config{
		dir:       root,
		dbPath:    dbPath,
		workers:   4,
		threshold: hasher.DefaultThreshold,
		hashAlgo:  "xxh3",
		batchSize: 2,
		excludes:  multiFlag{".git"},
		fts:       true,
		quiet:     true,
	}

	stats, _, err := execute(context.Background(), cfg)
	if err != nil {
		t.Fatalf("execute failed: %v", err)
	}

	if stats.FullHashed.Load() != 2 {
		t.Fatalf("expected 2 full-hashed files, got %d", stats.FullHashed.Load())
	}
	if stats.PartialHashed.Load() != 1 {
		t.Fatalf("expected 1 partial-hashed file, got %d", stats.PartialHashed.Load())
	}
	if stats.EmptyHashed.Load() != 1 {
		t.Fatalf("expected 1 empty-hashed file, got %d", stats.EmptyHashed.Load())
	}
	if stats.Skipped.Load() != 1 {
		t.Fatalf("expected 1 skipped symlink, got %d", stats.Skipped.Load())
	}

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	// Verify duplicate detection query returns hello.txt and nested/dup.txt with matching checksum.
	var dupGroups int
	err = db.QueryRow(`
		SELECT COUNT(*) FROM (
			SELECT size_bytes, checksum FROM files
			WHERE checksum IS NOT NULL
			GROUP BY size_bytes, checksum
			HAVING COUNT(*) > 1
		)
	`).Scan(&dupGroups)
	if err != nil {
		t.Fatal(err)
	}
	if dupGroups != 1 {
		t.Fatalf("expected 1 duplicate checksum group, got %d", dupGroups)
	}

	// Verify .git was excluded.
	var gitCount int
	if err := db.QueryRow(`SELECT COUNT(*) FROM files WHERE rel_path LIKE '.git%'`).Scan(&gitCount); err != nil {
		t.Fatal(err)
	}
	if gitCount != 0 {
		t.Fatalf("expected .git files to be excluded, found %d", gitCount)
	}
}
