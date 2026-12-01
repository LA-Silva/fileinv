package store

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"fileinv/internal/model"
	_ "modernc.org/sqlite"
)

const schemaTablesSQL = `
CREATE TABLE IF NOT EXISTS scan_runs (
    id              INTEGER PRIMARY KEY AUTOINCREMENT,
    root_dir        TEXT    NOT NULL,
    started_at      INTEGER NOT NULL,
    finished_at     INTEGER,
    files_scanned   INTEGER NOT NULL DEFAULT 0,
    files_errored   INTEGER NOT NULL DEFAULT 0,
    threshold_bytes INTEGER NOT NULL,
    checksum_algo   TEXT    NOT NULL
);

CREATE TABLE IF NOT EXISTS files (
    id               INTEGER PRIMARY KEY AUTOINCREMENT,
    abs_path         TEXT    NOT NULL UNIQUE,
    rel_path         TEXT    NOT NULL,
    dir_path         TEXT    NOT NULL,
    name             TEXT    NOT NULL,
    extension        TEXT    NOT NULL,
    size_bytes       INTEGER NOT NULL,
    mod_time_unix    INTEGER NOT NULL,
    create_time_unix INTEGER,
    mode             TEXT    NOT NULL,
    file_type        TEXT    NOT NULL,
    symlink_target   TEXT,
    checksum         TEXT,
    checksum_algo    TEXT    NOT NULL,
    checksum_type    TEXT    NOT NULL,
    scan_error       TEXT,
    scan_run_id      INTEGER NOT NULL,
    indexed_at       INTEGER NOT NULL
);
`

var secondaryIndexStatements = []string{
	`CREATE INDEX IF NOT EXISTS idx_files_name      ON files(name);`,
	`CREATE INDEX IF NOT EXISTS idx_files_extension ON files(extension);`,
	`CREATE INDEX IF NOT EXISTS idx_files_size      ON files(size_bytes);`,
	`CREATE INDEX IF NOT EXISTS idx_files_dir_path  ON files(dir_path);`,
	`CREATE INDEX IF NOT EXISTS idx_files_mod_time  ON files(mod_time_unix);`,
	`CREATE INDEX IF NOT EXISTS idx_files_dedup     ON files(size_bytes, checksum) WHERE checksum IS NOT NULL;`,
	`CREATE INDEX IF NOT EXISTS idx_files_scan_run  ON files(scan_run_id);`,
}

const upsertFileSQL = `
INSERT INTO files (
    abs_path, rel_path, dir_path, name, extension,
    size_bytes, mod_time_unix, create_time_unix, mode,
    file_type, symlink_target, checksum, checksum_algo,
    checksum_type, scan_error, scan_run_id, indexed_at
) VALUES (
    ?, ?, ?, ?, ?,
    ?, ?, ?, ?,
    ?, ?, ?, ?,
    ?, ?, ?, ?
)
ON CONFLICT(abs_path) DO UPDATE SET
    rel_path         = excluded.rel_path,
    dir_path         = excluded.dir_path,
    name             = excluded.name,
    extension        = excluded.extension,
    size_bytes       = excluded.size_bytes,
    mod_time_unix    = excluded.mod_time_unix,
    create_time_unix = excluded.create_time_unix,
    mode             = excluded.mode,
    file_type        = excluded.file_type,
    symlink_target   = excluded.symlink_target,
    checksum         = excluded.checksum,
    checksum_algo    = excluded.checksum_algo,
    checksum_type    = excluded.checksum_type,
    scan_error       = excluded.scan_error,
    scan_run_id      = excluded.scan_run_id,
    indexed_at       = excluded.indexed_at;
`

const ftsSetupSQL = `
CREATE VIRTUAL TABLE IF NOT EXISTS files_fts USING fts5(
    name,
    rel_path,
    content='files',
    content_rowid='id'
);
`

// Store wraps the SQLite database connection and single-writer batching logic.
type Store struct {
	db      *sql.DB
	isFresh bool
}

// Open initializes or opens the SQLite database file, applies performance pragmas,
// and ensures core tables exist.
func Open(dbPath string) (*Store, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %q: %w", dbPath, err)
	}
	// Single-writer discipline guarantees zero SQLITE_BUSY contention.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	pragmas := []string{
		`PRAGMA journal_mode = WAL;`,
		`PRAGMA synchronous = NORMAL;`,
		`PRAGMA temp_store = MEMORY;`,
		`PRAGMA cache_size = -64000;`,
		`PRAGMA foreign_keys = ON;`,
	}
	for _, p := range pragmas {
		if _, err := db.Exec(p); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("apply pragma %q: %w", p, err)
		}
	}

	if _, err := db.Exec(schemaTablesSQL); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("init schema: %w", err)
	}

	var existingRows int64
	if err := db.QueryRow(`SELECT COUNT(1) FROM files`).Scan(&existingRows); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("check existing rows: %w", err)
	}

	s := &Store{
		db:      db,
		isFresh: existingRows == 0,
	}

	// On existing databases, ensure indexes exist immediately.
	// On fresh databases, defer secondary index creation until after bulk insert for speed.
	if !s.isFresh {
		if err := s.EnsureIndexes(); err != nil {
			_ = db.Close()
			return nil, err
		}
	}

	return s, nil
}

// Close flushes WAL checkpoints cleanly and closes the database handle.
func (s *Store) Close() error {
	if s.db == nil {
		return nil
	}
	_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
	return s.db.Close()
}

// StartScanRun inserts a new scan_runs row and returns its ID.
func (s *Store) StartScanRun(rootDir string, thresholdBytes int64, algo string) (int64, error) {
	res, err := s.db.Exec(
		`INSERT INTO scan_runs (root_dir, started_at, threshold_bytes, checksum_algo) VALUES (?, ?, ?, ?)`,
		rootDir, time.Now().UTC().Unix(), thresholdBytes, algo,
	)
	if err != nil {
		return 0, fmt.Errorf("start scan run: %w", err)
	}
	return res.LastInsertId()
}

// WriteLoop runs on a single dedicated goroutine, consuming FileRecords from records
// and committing them in batches of batchSize (or every 1s).
func (s *Store) WriteLoop(records <-chan model.FileRecord, batchSize int) error {
	if batchSize <= 0 {
		batchSize = 2000
	}

	batch := make([]model.FileRecord, 0, batchSize)
	ticker := time.NewTicker(1 * time.Second)
	defer ticker.Stop()

	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		if err := s.insertBatch(batch); err != nil {
			return err
		}
		batch = batch[:0]
		return nil
	}

	for {
		select {
		case rec, ok := <-records:
			if !ok {
				return flush()
			}
			batch = append(batch, rec)
			if len(batch) >= batchSize {
				if err := flush(); err != nil {
					return err
				}
			}
		case <-ticker.C:
			if err := flush(); err != nil {
				return err
			}
		}
	}
}

func (s *Store) insertBatch(batch []model.FileRecord) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}

	stmt, err := tx.Prepare(upsertFileSQL)
	if err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("prepare upsert: %w", err)
	}

	for i := range batch {
		r := &batch[i]
		_, err := stmt.Exec(
			r.AbsPath, r.RelPath, r.DirPath, r.Name, r.Extension,
			r.SizeBytes, r.ModTimeUnix, r.CreateTimeUnix, r.Mode,
			r.FileType, r.SymlinkTarget, r.Checksum, r.ChecksumAlgo,
			r.ChecksumType, r.ScanError, r.ScanRunID, r.IndexedAt,
		)
		if err != nil {
			_ = stmt.Close()
			_ = tx.Rollback()
			return fmt.Errorf("upsert %q: %w", r.AbsPath, err)
		}
	}

	if err := stmt.Close(); err != nil {
		_ = tx.Rollback()
		return fmt.Errorf("close stmt: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit tx: %w", err)
	}
	return nil
}

// EnsureIndexes creates all secondary B-tree indexes used for quick search and deduplication.
func (s *Store) EnsureIndexes() error {
	for _, stmt := range secondaryIndexStatements {
		if _, err := s.db.Exec(stmt); err != nil {
			return fmt.Errorf("create index: %w", err)
		}
	}
	return nil
}

// RebuildFTS creates (if needed) and rebuilds the FTS5 index over files(name, rel_path).
func (s *Store) RebuildFTS() error {
	if _, err := s.db.Exec(ftsSetupSQL); err != nil {
		return fmt.Errorf("create fts5 table: %w", err)
	}
	if _, err := s.db.Exec(`INSERT INTO files_fts(files_fts) VALUES('rebuild');`); err != nil {
		return fmt.Errorf("rebuild fts5 index: %w", err)
	}
	return nil
}

// PruneStale removes file records under rootAbs that were not touched in scanRunID.
func (s *Store) PruneStale(ctx context.Context, rootAbs string, scanRunID int64) (int64, error) {
	prefix := filepath.Clean(rootAbs)
	if !strings.HasSuffix(prefix, string(filepath.Separator)) {
		prefix += string(filepath.Separator)
	}
	// Escape SQL LIKE wildcards inside prefix.
	escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(prefix)
	res, err := s.db.ExecContext(
		ctx,
		`DELETE FROM files WHERE scan_run_id != ? AND (abs_path = ? OR abs_path LIKE ? ESCAPE '\')`,
		scanRunID, filepath.Clean(rootAbs), escaped+"%",
	)
	if err != nil {
		return 0, fmt.Errorf("prune stale files: %w", err)
	}
	return res.RowsAffected()
}

// FinishScanRun updates scan_runs statistics and completion timestamp.
func (s *Store) FinishScanRun(scanRunID, filesScanned, filesErrored int64) error {
	_, err := s.db.Exec(
		`UPDATE scan_runs SET finished_at = ?, files_scanned = ?, files_errored = ? WHERE id = ?`,
		time.Now().UTC().Unix(), filesScanned, filesErrored, scanRunID,
	)
	if err != nil {
		return fmt.Errorf("finish scan run: %w", err)
	}
	return nil
}
