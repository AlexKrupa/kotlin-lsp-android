package server

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
)

// staleFolder makes a cache folder of rootPath whose server log names an index folder in
// indexParent. It returns the cache folder and the index folder.
func staleFolder(t *testing.T, cacheRoot, rootPath, indexParent string) (cacheDir, indexDir string) {
	t.Helper()
	cacheDir = filepath.Join(cacheRoot, filepath.Base(root.CacheDir(rootPath)))
	indexDir = filepath.Join(indexParent, "abc")
	if err := os.MkdirAll(filepath.Join(indexDir, "index", "kotlin-server"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeLog(t, cacheDir, "root", rootPath)
	writeLog(t, cacheDir, "server.log", "INFO - #c.i.l.s.w.LsWorkspaceKt - Index directory: "+indexDir+"/index/kotlin-server\n")
	return cacheDir, indexDir
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func TestRemoveStaleRemovesFolderOfMissingRoot(t *testing.T) {
	base := t.TempDir()
	if err := os.Mkdir(filepath.Join(base, "parent"), 0o755); err != nil {
		t.Fatal(err)
	}
	cacheRoot := filepath.Join(base, "cache")
	cacheDir, indexDir := staleFolder(t, cacheRoot, filepath.Join(base, "parent", "gone"), filepath.Join(base, "workspaces"))

	removeStale(cacheRoot)

	if exists(cacheDir) || exists(indexDir) {
		t.Fatalf("cache folder exists: %v, index folder exists: %v, want both removed", exists(cacheDir), exists(indexDir))
	}
}

func TestRemoveStaleKeepsExistingRoot(t *testing.T) {
	base := t.TempDir()
	cacheRoot := filepath.Join(base, "cache")
	cacheDir, indexDir := staleFolder(t, cacheRoot, base, filepath.Join(base, "workspaces"))

	removeStale(cacheRoot)

	if !exists(cacheDir) || !exists(indexDir) {
		t.Fatalf("cache folder exists: %v, index folder exists: %v, want both kept", exists(cacheDir), exists(indexDir))
	}
}

func TestRemoveStaleKeepsRootWithMissingParent(t *testing.T) {
	base := t.TempDir()
	cacheRoot := filepath.Join(base, "cache")
	cacheDir, indexDir := staleFolder(t, cacheRoot, filepath.Join(base, "unmounted", "root"), filepath.Join(base, "workspaces"))

	removeStale(cacheRoot)

	if !exists(cacheDir) || !exists(indexDir) {
		t.Fatalf("cache folder exists: %v, index folder exists: %v, want both kept", exists(cacheDir), exists(indexDir))
	}
}

func TestRemoveStaleKeepsRunningServer(t *testing.T) {
	base := t.TempDir()
	cacheRoot := filepath.Join(base, "cache")
	cacheDir, _ := staleFolder(t, cacheRoot, filepath.Join(base, "gone"), filepath.Join(base, "workspaces"))
	writeLog(t, cacheDir, "pid", strconv.Itoa(os.Getpid()))

	removeStale(cacheRoot)

	if !exists(cacheDir) {
		t.Fatal("cache folder of a running server is removed")
	}
}

func TestRemoveStaleKeepsLockedFolder(t *testing.T) {
	base := t.TempDir()
	cacheRoot := filepath.Join(base, "cache")
	cacheDir, _ := staleFolder(t, cacheRoot, filepath.Join(base, "gone"), filepath.Join(base, "workspaces"))
	lock, err := lockStart(cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()

	removeStale(cacheRoot)

	if !exists(cacheDir) {
		t.Fatal("cache folder with a held start lock is removed")
	}
}

func TestRemoveStaleKeepsIndexOutsideWorkspaces(t *testing.T) {
	base := t.TempDir()
	cacheRoot := filepath.Join(base, "cache")
	cacheDir, indexDir := staleFolder(t, cacheRoot, filepath.Join(base, "gone"), filepath.Join(base, "other"))

	removeStale(cacheRoot)

	if exists(cacheDir) || !exists(indexDir) {
		t.Fatalf("cache folder exists: %v, index folder exists: %v, want only the index folder", exists(cacheDir), exists(indexDir))
	}
}

func TestRemoveStaleKeepsFolderWithoutRootFile(t *testing.T) {
	base := t.TempDir()
	cacheRoot := filepath.Join(base, "cache")
	cacheDir, _ := staleFolder(t, cacheRoot, filepath.Join(base, "gone"), filepath.Join(base, "workspaces"))
	if err := os.Remove(filepath.Join(cacheDir, "root")); err != nil {
		t.Fatal(err)
	}

	removeStale(cacheRoot)

	if !exists(cacheDir) {
		t.Fatal("cache folder without a root file is removed")
	}
}

func TestRemoveStaleKeepsFolderWithEmptyRootFile(t *testing.T) {
	base := t.TempDir()
	cacheRoot := filepath.Join(base, "cache")
	cacheDir, _ := staleFolder(t, cacheRoot, "", filepath.Join(base, "workspaces"))

	removeStale(cacheRoot)

	if !exists(cacheDir) {
		t.Fatal("cache folder with an empty root file is removed")
	}
}

func TestRemoveStaleKeepsFolderOfOtherKey(t *testing.T) {
	base := t.TempDir()
	cacheRoot := filepath.Join(base, "cache")
	cacheDir, _ := staleFolder(t, cacheRoot, filepath.Join(base, "gone"), filepath.Join(base, "workspaces"))
	otherDir := filepath.Join(cacheRoot, "other-tool")
	if err := os.Rename(cacheDir, otherDir); err != nil {
		t.Fatal(err)
	}

	removeStale(cacheRoot)

	if !exists(otherDir) {
		t.Fatal("folder whose name is not the key of its root is removed")
	}
}
