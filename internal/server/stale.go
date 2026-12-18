package server

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lockfile"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
)

// The root path of a cache folder, for removeStale.
const rootFileName = "root"

// removeStale removes the cache folder and the kotlin-lsp index of each root that no longer exists.
// Then it removes each index folder in workspaces that no cache folder uses.
func removeStale(cacheRoot, workspaces string) {
	entries, err := os.ReadDir(cacheRoot)
	if err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: remove stale cache: read %s: %v\n", cacheRoot, err)
		return
	}
	for _, entry := range entries {
		if entry.IsDir() {
			removeIfStale(filepath.Join(cacheRoot, entry.Name()))
		}
	}
	if workspaces == "" {
		return
	}
	// A server that just started logs its index line only after its first initialize.
	deadline := time.Now().Add(indexFolderTimeout)
	for removeUnusedIndexes(cacheRoot, workspaces) == busy && time.Now().Before(deadline) {
		time.Sleep(pollInterval)
	}
}

type sweepResult int

const (
	swept sweepResult = iota
	busy
)

// removeUnusedIndexes removes each folder of workspaces that no cache folder refers to. It removes
// nothing and returns busy if a server can be about to create an index folder.
func removeUnusedIndexes(cacheRoot, workspaces string) sweepResult {
	lock, err := lockServerStarts(cacheRoot, syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return busy
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: remove unused index: %v\n", err)
		return swept
	}
	defer lock.Close()
	indexEntries, err := os.ReadDir(workspaces)
	if errors.Is(err, fs.ErrNotExist) {
		return swept
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: remove unused index: read %s: %v\n", workspaces, err)
		return swept
	}
	cacheEntries, err := os.ReadDir(cacheRoot)
	if err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: remove unused index: read %s: %v\n", cacheRoot, err)
		return swept
	}
	used := map[string]bool{}
	for _, entry := range cacheEntries {
		if !entry.IsDir() {
			continue
		}
		cacheDir := filepath.Join(cacheRoot, entry.Name())
		indexDir, found := LoggedIndexDir(cacheDir)
		// The server logs its index folder only at initialize, which comes after Ensure.
		if !found && Runs(cacheDir) {
			return busy
		}
		used[indexDir] = true
	}
	for _, entry := range indexEntries {
		indexDir := filepath.Join(workspaces, entry.Name())
		if !entry.IsDir() || used[indexDir] {
			continue
		}
		if err := os.RemoveAll(indexDir); err != nil {
			fmt.Fprintf(os.Stderr, "kotlin-lsp-android: remove unused index: %s: %v\n", indexDir, err)
			continue
		}
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: remove unused index: removed %s\n", indexDir)
	}
	return swept
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func removeIfStale(cacheDir string) {
	// A cache folder of an older version has no root file.
	content, err := os.ReadFile(filepath.Join(cacheDir, rootFileName))
	if err != nil {
		return
	}
	rootPath := string(content)
	// Keep a folder of another tool, and a folder with a partly written root file.
	if !filepath.IsAbs(rootPath) || filepath.Base(cacheDir) != filepath.Base(root.CacheDir(rootPath)) {
		return
	}
	if !rootGone(rootPath) {
		return
	}
	lock, err := lockfile.Lock(filepath.Join(cacheDir, "lock"), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: remove stale cache %s of %s: %v\n", cacheDir, rootPath, err)
		return
	}
	defer lock.Close()
	// Under the lock, so that no server starts after the check.
	if Runs(cacheDir) {
		return
	}

	// kotlin-lsp keeps the index of each workspace in its own folder of `workspaces`.
	if indexDir, found := LoggedIndexDir(cacheDir); found && filepath.Base(filepath.Dir(indexDir)) == "workspaces" {
		if err := os.RemoveAll(indexDir); err != nil {
			fmt.Fprintf(os.Stderr, "kotlin-lsp-android: remove stale cache: index %s of %s: %v\n", indexDir, rootPath, err)
			return
		}
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: remove stale cache: removed index %s of %s\n", indexDir, rootPath)
	}
	if err := removeRootFileLast(cacheDir); err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: remove stale cache %s of %s: %v\n", cacheDir, rootPath, err)
		return
	}
	fmt.Fprintf(os.Stderr, "kotlin-lsp-android: remove stale cache: removed %s of %s\n", cacheDir, rootPath)
}

// cacheRootGone reports whether the root of cacheDir no longer exists.
func cacheRootGone(cacheDir string) bool {
	content, err := os.ReadFile(filepath.Join(cacheDir, rootFileName))
	return err == nil && rootGone(string(content))
}

func rootGone(rootPath string) bool {
	if _, err := os.Stat(rootPath); !errors.Is(err, fs.ErrNotExist) {
		return false
	}
	// A root on an unmounted volume has no parent, or is the mount point.
	if _, err := os.Stat(filepath.Dir(rootPath)); err != nil || filepath.Dir(rootPath) == "/Volumes" {
		return false
	}
	return true
}

// removeRootFileLast keeps the root file until the end, so that the next run removes the rest of an
// interrupted removal.
func removeRootFileLast(cacheDir string) error {
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() != rootFileName {
			if err := os.RemoveAll(filepath.Join(cacheDir, entry.Name())); err != nil {
				return err
			}
		}
	}
	return os.RemoveAll(cacheDir)
}
