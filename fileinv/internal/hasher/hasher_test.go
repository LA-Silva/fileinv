package hasher

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestHasherThresholdsAndPartialSensitivity(t *testing.T) {
	tmpDir := t.TempDir()

	// Test both supported algorithms.
	for _, algo := range []Algorithm{AlgoXXH3, AlgoSHA256} {
		t.Run(string(algo), func(t *testing.T) {
			h := New(algo, DefaultThreshold)

			// 1. Zero-byte file: empty checksum without opening file.
			emptyPath := filepath.Join(tmpDir, "empty.bin")
			if err := os.WriteFile(emptyPath, nil, 0o644); err != nil {
				t.Fatal(err)
			}
			res, err := h.HashFile(emptyPath, 0)
			if err != nil {
				t.Fatalf("empty file error: %v", err)
			}
			if res.Type != "empty" || res.Digest == "" {
				t.Fatalf("expected empty digest, got %+v", res)
			}

			// 2. Exactly 10 MiB: must use full checksum.
			exactPath := filepath.Join(tmpDir, "exact_10mb.bin")
			exactData := bytes.Repeat([]byte("A"), int(DefaultThreshold))
			if err := os.WriteFile(exactPath, exactData, 0o644); err != nil {
				t.Fatal(err)
			}
			res, err = h.HashFile(exactPath, DefaultThreshold)
			if err != nil {
				t.Fatalf("exact 10 MiB error: %v", err)
			}
			if res.Type != "full" {
				t.Fatalf("expected full checksum at exact threshold, got %q", res.Type)
			}

			// 3. 10 MiB + 1 byte: must use 3-point partial checksum.
			largeSize := DefaultThreshold + 1
			largePath := filepath.Join(tmpDir, "large.bin")
			largeData := bytes.Repeat([]byte("B"), int(largeSize))
			if err := os.WriteFile(largePath, largeData, 0o644); err != nil {
				t.Fatal(err)
			}
			baseRes, err := h.HashFile(largePath, largeSize)
			if err != nil {
				t.Fatalf("large file error: %v", err)
			}
			if baseRes.Type != "partial" {
				t.Fatalf("expected partial checksum above threshold, got %q", baseRes.Type)
			}

			// Mutate 1 byte in header, middle, and trailer: each must alter the partial digest.
			offsets := map[string]int64{
				"header":  10,
				"middle":  largeSize / 2,
				"trailer": largeSize - 10,
			}
			for label, off := range offsets {
				mutated := append([]byte(nil), largeData...)
				mutated[off] = 'Z'
				p := filepath.Join(tmpDir, "large_"+label+".bin")
				if err := os.WriteFile(p, mutated, 0o644); err != nil {
					t.Fatal(err)
				}
				mutRes, err := h.HashFile(p, largeSize)
				if err != nil {
					t.Fatalf("%s mutated hash error: %v", label, err)
				}
				if mutRes.Digest == baseRes.Digest {
					t.Fatalf("mutating %s byte did not change partial digest", label)
				}
			}

			// Appending 1 byte must also alter digest because file size is hashed into the digest.
			longerData := append(append([]byte(nil), largeData...), 'B')
			longerPath := filepath.Join(tmpDir, "large_longer.bin")
			if err := os.WriteFile(longerPath, longerData, 0o644); err != nil {
				t.Fatal(err)
			}
			longerRes, err := h.HashFile(longerPath, int64(len(longerData)))
			if err != nil {
				t.Fatalf("longer hash error: %v", err)
			}
			if longerRes.Digest == baseRes.Digest {
				t.Fatalf("changing file size did not change partial digest")
			}
		})
	}
}
