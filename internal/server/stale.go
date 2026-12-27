package server

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
)

// removeStale removes the cache folder and the kotlin-lsp index of each root that no longer exists.
// Then it removes each server folder and each index folder in workspaces that no cache folder uses.
// It removes no unused index folder if workspaces is "".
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
	deadline := time.Now().Add(indexFolderTimeout)
	for removeUnused(cacheRoot, workspaces) == busy && time.Now().Before(deadline) {
		time.Sleep(pollInterval)
	}
}

type sweepResult int

const (
	swept sweepResult = iota
	busy
)

// removeUnused removes nothing and returns busy if a client can be about to use a folder that no cache
// folder refers to.
func removeUnused(cacheRoot, workspaces string) sweepResult {
	lock, err := lockServerStarts(cacheRoot, syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return busy
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: remove unused folders: %v\n", err)
		return swept
	}
	defer lock.Close()
	for _, serverDir := range serverDirs(cacheRoot) {
		if len(worktreesOf(serverDir)) > 0 || runs(serverDir) {
			continue
		}
		if err := os.RemoveAll(serverDir); err != nil {
			fmt.Fprintf(os.Stderr, "kotlin-lsp-android: remove unused server folder: %v\n", err)
		}
	}
	if workspaces == "" {
		return swept
	}
	return removeUnusedIndexes(cacheRoot, workspaces)
}

func removeUnusedIndexes(cacheRoot, workspaces string) sweepResult {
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
		cacheDir := filepath.Join(cacheRoot, entry.Name())
		indexDir, found := RecordedIndexDir(cacheDir)
		// A client can end before the record of its index folder, and the server keeps the folder. An older
		// binary releases the lock before its server logs the index folder.
		if !found && (Opened(cacheDir) || legacyRuns(cacheDir)) {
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

// removeIfStale keeps a worktree of a running server. removeClosed removes it.
func removeIfStale(cacheDir string) {
	removeIfUnused(cacheDir, func() bool {
		_, opened := indexServer(cacheDir)
		return !opened && !legacyRuns(cacheDir)
	})
}

// removeClosed removes the deleted worktrees of a running server. The server closes the files of an
// index only after the last client of the worktree disconnects. Thus a worktree goes away at its
// second check in a row with no client. closedBefore is the result of the last check.
func removeClosed(serverDir string, closedBefore []string) (closed []string) {
	for _, cacheDir := range worktreesOf(serverDir) {
		removeIfUnused(cacheDir, func() bool {
			clients, err := lockClients(cacheDir, syscall.LOCK_EX|syscall.LOCK_NB)
			if err != nil {
				return false
			}
			clients.Close()
			closed = append(closed, cacheDir)
			return slices.Contains(closedBefore, cacheDir)
		})
	}
	return closed
}

// removeIfUnused removes the cache folder and the index of a root that no longer exists. It calls
// unused under the lock of the worktree, so that no client connects after the check.
func removeIfUnused(cacheDir string, unused func() bool) {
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
	lock, err := lockFolder(cacheDir, syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: remove stale cache %s of %s: %v\n", cacheDir, rootPath, err)
		return
	}
	defer lock.Close()
	if !unused() {
		return
	}

	// kotlin-lsp keeps the index of each workspace in its own folder of `workspaces`.
	if indexDir, found := RecordedIndexDir(cacheDir); found && filepath.Base(filepath.Dir(indexDir)) == "workspaces" {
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

func rootsOf(serverDir string) []string {
	var roots []string
	for _, cacheDir := range worktreesOf(serverDir) {
		if rootPath, err := os.ReadFile(filepath.Join(cacheDir, rootFileName)); err == nil {
			roots = append(roots, string(rootPath))
		}
	}
	return roots
}

// rootsGone reports whether no root of the server exists. removeClosed can have removed the records of
// all roots.
func rootsGone(serverDir string) bool {
	return !slices.ContainsFunc(rootsOf(serverDir), func(rootPath string) bool { return !rootGone(rootPath) })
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
