# fileinv

A fast, multithreaded Go CLI tool that recursively inventories all files in a directory and writes searchable metadata and checksums into a local SQLite database.

## Features

- **Multithreaded 3-Stage Pipeline**: Uses a `filepath.WalkDir` producer, a configurable pool of worker goroutines for metadata extraction and hashing, and a single dedicated SQLite writer committing batched transactions (eliminating `SQLITE_BUSY` contention).
- **Minimal-I/O Large-File Checksums**:
  - `0 B`: Computes the canonical empty digest without opening a file descriptor (`checksum_type = 'empty'`).
  - `<= 10 MiB` *(configurable)*: Streams the entire file with pooled 64 KiB buffers (`checksum_type = 'full'`).
  - `> 10 MiB`: Performs constant-time **3-point bounded `ReadAt` sampling** — 64 KiB from the start, 64 KiB from the middle, and 64 KiB from the end (192 KiB total I/O regardless of file size) combined with the 8-byte little-endian file size (`checksum_type = 'partial'`).
- **Fast Search & Deduplication**: Indexed SQLite schema (`name`, `extension`, `size_bytes`, `dir_path`, `mod_time_unix`, `(size_bytes, checksum)`) plus optional **FTS5** full-text search (`-fts`).
- **Zero-CGO Cross-Compilation**: Built on pure-Go `modernc.org/sqlite` and `github.com/zeebo/xxh3`, producing static binaries for Linux, macOS, and Windows `x86_64`.

---

## Project Structure

```text
fileinv/
├── cmd/fileinv/
│   ├── main.go                  # CLI flags, signal handling, 3-stage pipeline orchestration
│   └── main_test.go             # End-to-end multithreaded integration test
├── internal/
│   ├── model/record.go          # FileJob, FileRecord, and atomic ScanStats
│   ├── walker/walker.go         # Recursive WalkDir producer, glob excludes, symlink cycle guard
│   ├── hasher/
│   │   ├── hasher.go            # Full vs. 3-point partial checksum engine + sync.Pool buffers
│   │   └── hasher_test.go       # Threshold boundary and partial mutation tests
│   ├── metadata/                # OS-specific birth-time and device/inode helpers
│   │   ├── birthtime_linux.go
│   │   ├── birthtime_darwin.go
│   │   ├── birthtime_windows.go
│   │   ├── birthtime_other.go
│   │   ├── fileid_unix.go
│   │   └── fileid_other.go
│   └── store/
│       ├── sqlite.go            # WAL pragmas, schema, batched upsert writer, indexes, FTS5, prune
│       └── sqlite_test.go       # Batch upsert, FTS5, and prune unit tests
├── Makefile
├── README.md
├── go.mod
└── go.sum
```

---

## How to Build

### Prerequisites
- **Go 1.23+** (no C compiler / CGO required).

### Build for Current Platform
```bash
cd fileinv
go build -ldflags="-s -w" -o dist/fileinv ./cmd/fileinv
```

### Build Static `x86_64` (`amd64`) Binaries
```bash
# Linux x86_64
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o dist/fileinv-linux-x86_64 ./cmd/fileinv

# macOS x86_64 (Intel)
CGO_ENABLED=0 GOOS=darwin GOARCH=amd64 go build -ldflags="-s -w" -o dist/fileinv-darwin-x86_64 ./cmd/fileinv

# Windows x86_64
CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -ldflags="-s -w" -o dist/fileinv-windows-x86_64.exe ./cmd/fileinv
```

Or using `make`:
```bash
make build-x86_64      # Builds dist/fileinv-linux-x86_64
make build-all-x86_64  # Builds Linux, macOS, and Windows x86_64 binaries
make test              # Runs unit & integration tests with -race
```

---

## Example Usage

### 1. Basic Directory Inventory
```bash
./dist/fileinv-linux-x86_64 -dir /path/to/archive -db ./archive.db
```

### 2. High-Throughput Scan with Exclusions, SHA-256, and FTS5 Search
```bash
./dist/fileinv-linux-x86_64 \
  -dir /srv/media \
  -db /var/lib/inventory/media.db \
  -workers 8 \
  -hash sha256 \
  -exclude .git \
  -exclude node_modules \
  -exclude '*.tmp' \
  -fts
```

### 3. Re-Scan an Existing Inventory & Prune Deleted Files
```bash
./dist/fileinv-linux-x86_64 \
  -dir /srv/media \
  -db /var/lib/inventory/media.db \
  -prune \
  -fts
```

### 4. Tuning for Spinning HDDs & Custom Partial-Hash Threshold (e.g., 5 MiB)
```bash
./dist/fileinv-linux-x86_64 \
  -dir /mnt/hdd-backup \
  -db ./hdd.db \
  -workers 2 \
  -threshold 5242880
```

### CLI Flags Reference
| Flag | Default | Description |
| :--- | :--- | :--- |
| `-dir` | *(required)* | Root directory path to inventory (can also be passed as the first positional arg). |
| `-db` | `./inventory.db` | SQLite database file path. |
| `-workers` | `runtime.NumCPU()` | Concurrent metadata & hashing goroutines (use `2–4` for spinning HDDs). |
| `-threshold` | `10485760` (10 MiB) | Files strictly larger than this use 3-point partial checksumming. |
| `-hash` | `xxh3` | Checksum algorithm: `xxh3` (fastest, 64-bit hex) or `sha256`. |
| `-batch-size` | `2000` | Rows committed per SQLite transaction. |
| `-follow-symlinks` | `false` | Follow symbolic links (guarded against directory cycles). |
| `-exclude` | *(none)* | Repeatable glob pattern to skip files or directories. |
| `-prune` | `false` | Remove rows under `-dir` no longer present on disk after a full scan. |
| `-fts` | `false` | Build/rebuild an FTS5 virtual table (`files_fts`) for fast text search. |
| `-quiet` | `false` | Suppress live progress updates on stderr. |
| `-version` | `false` | Print version and target OS/architecture. |

---

## Example SQLite Queries

Open the generated database with `sqlite3 inventory.db`:

### Find All Files by Extension (Sorted Largest First)
```sql
SELECT rel_path, size_bytes, checksum_type, checksum
FROM files
WHERE extension = 'mp4'
ORDER BY size_bytes DESC
LIMIT 25;
```

### Find Potential Duplicate Files Instantly (Uses `idx_files_dedup`)
```sql
SELECT size_bytes, checksum, checksum_type, COUNT(*) AS copies, GROUP_CONCAT(rel_path, ' | ') AS paths
FROM files
WHERE checksum IS NOT NULL AND size_bytes > 0
GROUP BY size_bytes, checksum
HAVING COUNT(*) > 1
ORDER BY size_bytes DESC;
```

### Full-Text Search by Filename or Path (When Scanned with `-fts`)
```sql
SELECT f.rel_path, f.size_bytes, datetime(f.mod_time_unix, 'unixepoch') AS modified
FROM files_fts
JOIN files f ON f.id = files_fts.rowid
WHERE files_fts MATCH 'invoice OR report'
LIMIT 50;
```

### Storage Breakdown by File Extension
```sql
SELECT
  CASE WHEN extension = '' THEN '(none)' ELSE extension END AS ext,
  COUNT(*) AS file_count,
  ROUND(SUM(size_bytes) / 1048576.0, 2) AS total_mib
FROM files
WHERE file_type = 'regular'
GROUP BY ext
ORDER BY total_mib DESC
LIMIT 20;
```

### Check Non-Fatal Scan Errors
```sql
SELECT rel_path, scan_error
FROM files
WHERE scan_error IS NOT NULL;
```
