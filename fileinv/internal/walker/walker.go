package walker

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"fileinv/internal/metadata"
	"fileinv/internal/model"
)

// Options configures directory traversal behavior.
type Options struct {
	RootDir        string
	FollowSymlinks bool
	Excludes       []string
}

// Walk traverses opts.RootDir and emits FileJobs onto jobs until finished or ctx is canceled.
// It closes nothing itself; the caller owns the jobs channel lifecycle.
func Walk(ctx context.Context, opts Options, jobs chan<- model.FileJob) error {
	absRoot, err := filepath.Abs(opts.RootDir)
	if err != nil {
		return err
	}
	absRoot = filepath.Clean(absRoot)

	visitedIDs := make(map[metadata.FileID]struct{})
	visitedRealPaths := make(map[string]struct{})

	return walkDirRecursive(ctx, absRoot, absRoot, "", opts, visitedIDs, visitedRealPaths, jobs)
}

func walkDirRecursive(
	ctx context.Context,
	rootAbs string,
	currentAbs string,
	currentRel string,
	opts Options,
	visitedIDs map[metadata.FileID]struct{},
	visitedRealPaths map[string]struct{},
	jobs chan<- model.FileJob,
) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}

	if opts.FollowSymlinks {
		if info, err := os.Stat(currentAbs); err == nil {
			if fid, ok := metadata.ExtractFileID(info); ok {
				if _, seen := visitedIDs[fid]; seen {
					return nil
				}
				visitedIDs[fid] = struct{}{}
			} else if realPath, err := filepath.EvalSymlinks(currentAbs); err == nil {
				if _, seen := visitedRealPaths[realPath]; seen {
					return nil
				}
				visitedRealPaths[realPath] = struct{}{}
			}
		}
	}

	return filepath.WalkDir(currentAbs, func(path string, d fs.DirEntry, walkErr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}

		if path == currentAbs {
			if walkErr != nil {
				return emitJob(ctx, jobs, model.FileJob{
					AbsPath:  path,
					RelPath:  relFor(rootAbs, currentRel, currentAbs, path),
					DirEntry: d,
					WalkErr:  walkErr,
				})
			}
			return nil
		}

		relPath := relFor(rootAbs, currentRel, currentAbs, path)
		relSlash := filepath.ToSlash(relPath)
		baseName := filepath.Base(path)

		if walkErr != nil {
			if isExcluded(baseName, relSlash, opts.Excludes) {
				if d != nil && d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			return emitJob(ctx, jobs, model.FileJob{
				AbsPath:  path,
				RelPath:  relSlash,
				DirEntry: d,
				WalkErr:  walkErr,
			})
		}

		if isExcluded(baseName, relSlash, opts.Excludes) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}

		if d.IsDir() {
			if opts.FollowSymlinks {
				if info, err := os.Stat(path); err == nil {
					if fid, ok := metadata.ExtractFileID(info); ok {
						if _, seen := visitedIDs[fid]; seen {
							return filepath.SkipDir
						}
						visitedIDs[fid] = struct{}{}
					}
				}
			}
			return nil
		}

		// Handle symlinks to directories when FollowSymlinks is enabled.
		if opts.FollowSymlinks && d.Type()&fs.ModeSymlink != 0 {
			targetInfo, err := os.Stat(path)
			if err == nil && targetInfo.IsDir() {
				return walkDirRecursive(ctx, rootAbs, path, relSlash, opts, visitedIDs, visitedRealPaths, jobs)
			}
		}

		return emitJob(ctx, jobs, model.FileJob{
			AbsPath:  path,
			RelPath:  relSlash,
			DirEntry: d,
		})
	})
}

func emitJob(ctx context.Context, jobs chan<- model.FileJob, job model.FileJob) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case jobs <- job:
		return nil
	}
}

func relFor(rootAbs, currentRel, currentAbs, fullPath string) string {
	if currentRel == "" {
		rel, err := filepath.Rel(rootAbs, fullPath)
		if err != nil {
			return fullPath
		}
		return filepath.ToSlash(rel)
	}
	subRel, err := filepath.Rel(currentAbs, fullPath)
	if err != nil || subRel == "." {
		return currentRel
	}
	return filepath.ToSlash(filepath.Join(currentRel, subRel))
}

func isExcluded(baseName, relSlash string, patterns []string) bool {
	for _, pat := range patterns {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		if matched, _ := filepath.Match(pat, baseName); matched {
			return true
		}
		if matched, _ := filepath.Match(pat, relSlash); matched {
			return true
		}
		// Match path segments so patterns like "node_modules" match nested directories cleanly.
		for _, seg := range strings.Split(relSlash, "/") {
			if matched, _ := filepath.Match(pat, seg); matched {
				return true
			}
		}
	}
	return false
}
