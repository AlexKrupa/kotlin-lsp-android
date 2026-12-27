// Package seed copies the caches of the main worktree into the caches of a new linked worktree, so
// that the first import of the new worktree needs no Gradle run and no new index.
package seed

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/server"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/sources"
)

// CopyCache copies library-sources after these items, because its workspace.json marks a complete cache.
var sharedItems = []string{"variants.json", "variant", "r-jars", "missing-sources.json"}

// The files of library-sources with absolute paths of the root and of the cache folder.
var pathFiles = []string{"workspace.json", "gradle-scripts.json"}

// MainCache returns the cache folder of the same Gradle root in the main worktree.
func MainCache(rootPath string) (string, bool) {
	_, mainCache, found := findMain(rootPath)
	return mainCache, found
}

// CopyCache copies the cache folder of the main worktree into cacheDir, the cache folder of rootPath.
// It returns false if there is no copy. The worktree then starts as with no main worktree.
func CopyCache(rootPath, cacheDir string) bool {
	mainRoot, mainCache, found := findMain(rootPath)
	if !found {
		return false
	}
	if err := copyCache(mainRoot, mainCache, rootPath, cacheDir); err != nil {
		logError(err)
		return false
	}
	return true
}

// IndexSource returns the main root if the server of client can copy its index for a worktree with no
// index, or "". The server keeps the main index open until the last client of the worktree
// disconnects. kotlin-lsp never answers an initialize request that needs an index of another server.
func IndexSource(rootPath, cacheDir string, client *server.Client) string {
	if _, found := server.RecordedIndexDir(cacheDir); found {
		return ""
	}
	mainRoot, mainCache, found := findMain(rootPath)
	if !found {
		return ""
	}
	if _, found := mainIndex(mainCache); !found || !client.CanCopyIndex(mainRoot) {
		return ""
	}
	return mainRoot
}

func mainIndex(mainCache string) (indexDir string, found bool) {
	indexDir, found = server.RecordedIndexDir(mainCache)
	if !found {
		return "", false
	}
	_, err := os.Stat(indexDir)
	return indexDir, err == nil
}

// findMain returns the same subfolder of the main worktree as rootPath, if it is a different
// worktree and has a complete cache.
func findMain(rootPath string) (mainRoot, mainCache string, found bool) {
	output, err := exec.Command("git", "-C", rootPath, "rev-parse", "--show-toplevel", "--show-prefix").Output()
	if err != nil {
		return "", "", false
	}
	worktree, prefix, _ := strings.Cut(strings.TrimSuffix(string(output), "\n"), "\n")
	output, err = exec.Command("git", "-C", rootPath, "worktree", "list", "--porcelain").Output()
	if err != nil {
		return "", "", false
	}
	firstLine, _, _ := strings.Cut(string(output), "\n")
	mainWorktree, found := strings.CutPrefix(firstLine, "worktree ")
	if !found || mainWorktree == worktree {
		return "", "", false
	}
	mainRoot = filepath.Join(mainWorktree, prefix)
	mainCache = root.CacheDir(mainRoot)
	if !sources.Exists(mainCache) {
		return "", "", false
	}
	return mainRoot, mainCache, true
}

func copyCache(mainRoot, mainCache, rootPath, cacheDir string) error {
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return fmt.Errorf("create cache folder %s: %w", cacheDir, err)
	}
	for _, name := range sharedItems {
		// An older binary had one path for the jars of all variants.
		if name == "r-jars" && server.IsLegacy(mainCache) {
			continue
		}
		source := filepath.Join(mainCache, name)
		if _, err := os.Stat(source); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err := clone(source, filepath.Join(cacheDir, name)); err != nil {
			return err
		}
	}

	temp, err := os.MkdirTemp(cacheDir, "seed-")
	if err != nil {
		return fmt.Errorf("create temp folder in %s: %w", cacheDir, err)
	}
	defer os.RemoveAll(temp)
	copied := filepath.Join(temp, "library-sources")
	if err := clone(filepath.Join(mainCache, "library-sources"), copied); err != nil {
		return err
	}
	for _, name := range pathFiles {
		if err := replacePaths(filepath.Join(copied, name), mainRoot, mainCache, rootPath, cacheDir); err != nil {
			return err
		}
	}
	target := filepath.Join(cacheDir, "library-sources")
	if err := os.RemoveAll(target); err != nil {
		return fmt.Errorf("remove %s: %w", target, err)
	}
	// One rename, so that a stop in the middle of the copy leaves no workspace.json.
	if err := os.Rename(copied, target); err != nil {
		return fmt.Errorf("move %s to %s: %w", copied, target, err)
	}
	return nil
}

// replacePaths replaces the cache folder first, because the cache folder can be inside the root.
func replacePaths(path, mainRoot, mainCache, rootPath, cacheDir string) error {
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", path, err)
	}
	replaced := strings.ReplaceAll(string(content), mainCache, cacheDir)
	replaced = strings.ReplaceAll(replaced, mainRoot, rootPath)
	if err := os.WriteFile(path, []byte(replaced), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// clone replaces target with an APFS clone of source, which takes no space and little time.
func clone(source, target string) error {
	if err := os.RemoveAll(target); err != nil {
		return fmt.Errorf("remove %s: %w", target, err)
	}
	if output, err := exec.Command("cp", "-c", "-R", source, target).CombinedOutput(); err != nil {
		return fmt.Errorf("clone %s to %s: %w: %s", source, target, err, strings.TrimSpace(string(output)))
	}
	return nil
}

func logError(err error) {
	fmt.Fprintf(os.Stderr, "kotlin-lsp-android: seed: %v\n", err)
}
