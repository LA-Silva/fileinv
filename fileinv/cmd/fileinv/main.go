package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"fileinv/internal/hasher"
	"fileinv/internal/metadata"
	"fileinv/internal/model"
	"fileinv/internal/store"
	"fileinv/internal/walker"
)

var version = "1.0.0"

// multiFlag supports repeatable CLI flags like -exclude .git -exclude node_modules.
type multiFlag []string

func (m *multiFlag) String() string {
	return strings.Join(*m, ",")
}

func (m *multiFlag) Set(val string) error {
	*m = append(*m, val)
	return nil
}

type config struct {
	dir            string
	dbPath         string
	workers        int
	threshold      int64
	hashAlgo       string
	batchSize      int
	followSymlinks bool
	excludes       multiFlag
	prune          bool
	fts            bool
	quiet          bool
	showVersion    bool
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	var cfg config
	fsFlags := flag.NewFlagSet("fileinv", flag.ContinueOnError)
	fsFlags.StringVar(&cfg.dir, "dir", "", "Root directory path to inventory (required)")
	fsFlags.StringVar(&cfg.dbPath, "db", "./inventory.db", "Output path for the SQLite database file")
	fsFlags.IntVar(&cfg.workers, "workers", runtime.NumCPU(), "Number of concurrent worker goroutines")
	fsFlags.Int64Var(&cfg.threshold, "threshold", hasher.DefaultThreshold, "Byte size threshold above which partial 3-point checksumming is used (default 10 MiB)")
	fsFlags.StringVar(&cfg.hashAlgo, "hash", "xxh3", "Checksum algorithm: xxh3 or sha256")
	fsFlags.IntVar(&cfg.batchSize, "batch-size", 2000, "Number of records committed per SQLite transaction")
	fsFlags.BoolVar(&cfg.followSymlinks, "follow-symlinks", false, "Follow symbolic links (with cycle detection)")
	fsFlags.Var(&cfg.excludes, "exclude", "Glob pattern to exclude (repeatable, e.g. -exclude .git -exclude '*.tmp')")
	fsFlags.BoolVar(&cfg.prune, "prune", false, "Delete rows under -dir that no longer exist on disk")
	fsFlags.BoolVar(&cfg.fts, "fts", false, "Build/update an FTS5 virtual table for fast text search")
	fsFlags.BoolVar(&cfg.quiet, "quiet", false, "Suppress live progress output")
	fsFlags.BoolVar(&cfg.showVersion, "version", false, "Print version and exit")

	if err := fsFlags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	if cfg.showVersion {
		fmt.Printf("fileinv %s (%s/%s)\n", version, runtime.GOOS, runtime.GOARCH)
		return 0
	}

	if cfg.dir == "" {
		// Allow positional directory argument if -dir was omitted.
		if fsFlags.NArg() > 0 {
			cfg.dir = fsFlags.Arg(0)
		} else {
			fmt.Fprintln(os.Stderr, "error: -dir is required (or provide a directory as the first argument)")
			fsFlags.Usage()
			return 1
		}
	}

	if cfg.workers < 1 {
		cfg.workers = 1
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	stats, pruned, err := execute(ctx, cfg)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			fmt.Fprintf(os.Stderr, "\nscan interrupted: saved %d files (%d errors) to %s\n",
				stats.FilesScanned.Load(), stats.FilesErrored.Load(), cfg.dbPath)
			return 130
		}
		fmt.Fprintf(os.Stderr, "error: %v\n", err)
		return 1
	}

	if !cfg.quiet {
		fmt.Fprintf(os.Stderr, "\n")
	}
	fmt.Printf(
		"Inventory complete: %d files scanned (full: %d, partial: %d, empty: %d, skipped: %d, errors: %d",
		stats.FilesScanned.Load(),
		stats.FullHashed.Load(),
		stats.PartialHashed.Load(),
		stats.EmptyHashed.Load(),
		stats.Skipped.Load(),
		stats.FilesErrored.Load(),
	)
	if cfg.prune {
		fmt.Printf(", pruned: %d", pruned)
	}
	fmt.Printf(") -> %s\n", cfg.dbPath)
	return 0
}

func execute(ctx context.Context, cfg config) (*model.ScanStats, int64, error) {
	startTime := time.Now()
	stats := &model.ScanStats{}

	absRoot, err := filepath.Abs(cfg.dir)
	if err != nil {
		return stats, 0, fmt.Errorf("resolve root dir: %w", err)
	}
	absRoot = filepath.Clean(absRoot)

	rootInfo, err := os.Stat(absRoot)
	if err != nil {
		return stats, 0, fmt.Errorf("access root dir %q: %w", absRoot, err)
	}
	if !rootInfo.IsDir() {
		return stats, 0, fmt.Errorf("root path %q is not a directory", absRoot)
	}

	algo, err := hasher.ParseAlgorithm(cfg.hashAlgo)
	if err != nil {
		return stats, 0, err
	}
	h := hasher.New(algo, cfg.threshold)

	if dbDir := filepath.Dir(cfg.dbPath); dbDir != "." && dbDir != "" {
		if err := os.MkdirAll(dbDir, 0o755); err != nil {
			return stats, 0, fmt.Errorf("create db directory: %w", err)
		}
	}

	dbStore, err := store.Open(cfg.dbPath)
	if err != nil {
		return stats, 0, err
	}
	defer dbStore.Close()

	scanRunID, err := dbStore.StartScanRun(absRoot, cfg.threshold, h.AlgorithmName())
	if err != nil {
		return stats, 0, err
	}

	jobs := make(chan model.FileJob, cfg.workers*8)
	results := make(chan model.FileRecord, cfg.batchSize*2)

	// Stage 3: Single dedicated SQLite writer goroutine.
	writerErrCh := make(chan error, 1)
	go func() {
		writerErrCh <- dbStore.WriteLoop(results, cfg.batchSize)
	}()

	// Optional live progress reporter.
	var progressStop, progressDone chan struct{}
	if !cfg.quiet {
		progressStop = make(chan struct{})
		progressDone = make(chan struct{})
		go func() {
			defer close(progressDone)
			ticker := time.NewTicker(500 * time.Millisecond)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-progressStop:
					return
				case <-ticker.C:
					scanned := stats.FilesScanned.Load()
					elapsed := time.Since(startTime).Seconds()
					rate := 0.0
					if elapsed > 0 {
						rate = float64(scanned) / elapsed
					}
					fmt.Fprintf(os.Stderr, "\rScanning... %d files (%.0f files/s, partial: %d, errors: %d)",
						scanned, rate, stats.PartialHashed.Load(), stats.FilesErrored.Load())
				}
			}
		}()
	}

	// Stage 2: Worker pool goroutines.
	var workersWG sync.WaitGroup
	workersWG.Add(cfg.workers)
	for i := 0; i < cfg.workers; i++ {
		go func() {
			defer workersWG.Done()
			for job := range jobs {
				rec := processJob(job, h, scanRunID, cfg.followSymlinks, stats)
				results <- rec
			}
		}()
	}

	// Stage 1: Directory walker producer.
	walkErr := walker.Walk(ctx, walker.Options{
		RootDir:        absRoot,
		FollowSymlinks: cfg.followSymlinks,
		Excludes:       cfg.excludes,
	}, jobs)
	close(jobs)

	// Wait for all workers to drain, then close results so writer commits final batch.
	workersWG.Wait()
	close(results)

	writerErr := <-writerErrCh

	if !cfg.quiet {
		close(progressStop)
		<-progressDone
	}

	// Finalize indexes and scan_runs row even on partial scan so DB stays queryable.
	if idxErr := dbStore.EnsureIndexes(); idxErr != nil && writerErr == nil {
		writerErr = idxErr
	}

	var pruned int64
	if cfg.prune && walkErr == nil && writerErr == nil && ctx.Err() == nil {
		pruned, err = dbStore.PruneStale(ctx, absRoot, scanRunID)
		if err != nil {
			writerErr = err
		}
	}

	if cfg.fts && writerErr == nil {
		if ftsErr := dbStore.RebuildFTS(); ftsErr != nil {
			writerErr = ftsErr
		}
	}

	_ = dbStore.FinishScanRun(scanRunID, stats.FilesScanned.Load(), stats.FilesErrored.Load())

	if writerErr != nil {
		return stats, pruned, writerErr
	}
	if walkErr != nil {
		return stats, pruned, walkErr
	}
	return stats, pruned, nil
}

func processJob(job model.FileJob, h *hasher.Hasher, scanRunID int64, followSymlinks bool, stats *model.ScanStats) model.FileRecord {
	now := time.Now().UTC().Unix()
	name := filepath.Base(job.AbsPath)
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(name), "."))
	dirPath := filepath.ToSlash(filepath.Dir(job.RelPath))
	if dirPath == "." {
		dirPath = ""
	}

	rec := model.FileRecord{
		AbsPath:      job.AbsPath,
		RelPath:      job.RelPath,
		DirPath:      dirPath,
		Name:         name,
		Extension:    ext,
		Mode:         "0000",
		FileType:     "other",
		ChecksumAlgo: h.AlgorithmName(),
		ChecksumType: "skipped",
		ScanRunID:    scanRunID,
		IndexedAt:    now,
	}

	if job.WalkErr != nil {
		errMsg := job.WalkErr.Error()
		rec.ScanError = &errMsg
		rec.ChecksumType = "error"
		stats.FilesScanned.Add(1)
		stats.FilesErrored.Add(1)
		return rec
	}

	var info fs.FileInfo
	var err error
	if followSymlinks {
		info, err = os.Stat(job.AbsPath)
	} else if job.DirEntry != nil {
		info, err = job.DirEntry.Info()
	} else {
		info, err = os.Lstat(job.AbsPath)
	}
	if err != nil {
		errMsg := err.Error()
		rec.ScanError = &errMsg
		rec.ChecksumType = "error"
		stats.FilesScanned.Add(1)
		stats.FilesErrored.Add(1)
		return rec
	}

	mode := info.Mode()
	rec.SizeBytes = info.Size()
	rec.ModTimeUnix = info.ModTime().UTC().Unix()
	rec.CreateTimeUnix = metadata.BirthTimeUnix(job.AbsPath, info)
	rec.Mode = fmt.Sprintf("%04o", mode.Perm())

	switch {
	case mode&fs.ModeSymlink != 0:
		rec.FileType = "symlink"
		rec.ChecksumAlgo = "none"
		rec.ChecksumType = "skipped"
		if target, err := os.Readlink(job.AbsPath); err == nil {
			rec.SymlinkTarget = &target
		}
		stats.FilesScanned.Add(1)
		stats.Skipped.Add(1)
		return rec

	case !mode.IsRegular():
		// Guard against blocking on named pipes (FIFOs), sockets, and device nodes.
		rec.FileType = "other"
		rec.ChecksumAlgo = "none"
		rec.ChecksumType = "skipped"
		stats.FilesScanned.Add(1)
		stats.Skipped.Add(1)
		return rec
	}

	rec.FileType = "regular"
	stats.BytesIndexed.Add(rec.SizeBytes)

	res, err := h.HashFile(job.AbsPath, rec.SizeBytes)
	if err != nil {
		errMsg := err.Error()
		rec.ScanError = &errMsg
		rec.ChecksumType = "error"
		stats.FilesScanned.Add(1)
		stats.FilesErrored.Add(1)
		return rec
	}

	rec.Checksum = &res.Digest
	rec.ChecksumAlgo = res.Algo
	rec.ChecksumType = res.Type
	stats.FilesScanned.Add(1)

	switch res.Type {
	case "full":
		stats.FullHashed.Add(1)
	case "partial":
		stats.PartialHashed.Add(1)
	case "empty":
		stats.EmptyHashed.Add(1)
	}

	return rec
}
