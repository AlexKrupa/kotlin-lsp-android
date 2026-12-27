package seed

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/properties"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/server"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/sources"
)

// CloneIndex fills the index folder of the worktree with a clone of the index of the main worktree. It
// returns the folder, or "" if it cloned no index.
func CloneIndex(worktree *server.Worktree, read properties.Properties) string {
	indexDir, err := cloneIndex(worktree, read)
	if err != nil {
		logError(err)
	}
	return indexDir
}

func cloneIndex(worktree *server.Worktree, read properties.Properties) (string, error) {
	mainCache, found := MainCache(worktree.Root)
	if !found {
		return "", nil
	}
	mainIndex, found := server.RecordedIndexDir(mainCache)
	if !found {
		return "", nil
	}
	if _, err := os.Stat(mainIndex); err != nil {
		return "", nil
	}
	initialize, err := lsp.InitializeRequest(1, worktree.Root, sources.Projects(worktree.Root, worktree.CacheDir, read.JavaHome))
	if err != nil {
		return "", err
	}
	indexDir, err := worktree.IndexDir(read, initialize)
	if err != nil {
		return "", err
	}
	if indexDir == mainIndex {
		return "", fmt.Errorf("%s has the index folder %s of the main worktree", worktree.Root, mainIndex)
	}
	if err := clone(mainIndex, indexDir); err != nil {
		// A part of a database can fail at its open after the server listens.
		return "", errors.Join(err, os.RemoveAll(indexDir))
	}
	locks, _ := filepath.Glob(filepath.Join(indexDir, "index", "kotlin-server", "rocks", "*", "LOCK"))
	for _, lock := range locks {
		if err := os.Remove(lock); err != nil {
			return indexDir, fmt.Errorf("remove the lock of the index clone: %w", err)
		}
	}
	return indexDir, nil
}
