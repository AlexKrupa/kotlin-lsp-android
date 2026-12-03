package server

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lockfile"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
)

// The root path of a cache folder, for removeStale.
const rootFileName = "root"

// removeStale removes the cache folder and the kotlin-lsp index of each root that no longer exists.
func removeStale(cacheRoot string) {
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
