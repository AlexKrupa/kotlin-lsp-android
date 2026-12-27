package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
)

const legacyLog = "2026-11-27 23:39:06,324 [   37]   INFO - #c.i.l.s.w.ServerClasspathRootsKt - Server class path roots: 445\n" +
	"2026-11-27 23:39:06,390 [  242]   INFO - #c.i.l.s.w.LsWorkspaceKt - Index directory: /caches/workspaces/d35e/index/kotlin-server\n"

// legacyFolder makes the cache folder of rootPath as an older binary left it.
func legacyFolder(t *testing.T, rootPath string) string {
	t.Helper()
	cacheDir := root.CacheDir(rootPath)
	writeFile(t, filepath.Join(cacheDir, "root"), rootPath)
	writeFile(t, filepath.Join(cacheDir, "server.log"), legacyLog)
	writeFile(t, filepath.Join(cacheDir, "variant"), "prodDebug\n")
	writeFile(t, filepath.Join(cacheDir, "library-sources", "workspace.json"), "{}")
	writeFile(t, filepath.Join(cacheDir, "r-jars", "lib", "R.jar"), "")
	return cacheDir
}

// startLegacyServer starts a server with its files in cacheDir. The returned channel closes when the
// server ends.
func startLegacyServer(t *testing.T, cacheDir string) <-chan struct{} {
	t.Helper()
	portPath := filepath.Join(cacheDir, "port")
	command := exec.Command(serverPath(), "--socket", "127.0.0.1:0", "--system-path", cacheDir, "--port-file", portPath)
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = command.Process.Kill() })
	ended := make(chan struct{})
	go func() {
		_ = command.Wait()
		close(ended)
	}()
	writeFile(t, filepath.Join(cacheDir, "pid"), strconv.Itoa(command.Process.Pid))
	for deadline := time.Now().Add(5 * time.Second); !exists(portPath); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the old server does not listen")
		}
	}
	return ended
}

func assertEnded(t *testing.T, ended <-chan struct{}) {
	t.Helper()
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the old server still runs")
	}
}

func TestOpenWorktreeStopsOldServerAndKeepsIndex(t *testing.T) {
	rootPath := newRoot(t)
	cacheDir := legacyFolder(t, rootPath)
	ended := startLegacyServer(t, cacheDir)

	worktree, err := OpenWorktree(rootPath)
	if err != nil {
		t.Fatalf("OpenWorktree returned error: %v", err)
	}
	defer worktree.Close()

	assertEnded(t, ended)
	if indexDir, _ := RecordedIndexDir(cacheDir); indexDir != "/caches/workspaces/d35e" {
		t.Errorf("index folder = %q, want the folder of the old log", indexDir)
	}
	for _, name := range []string{"server.log", "r-jars", "port", "pid"} {
		if exists(filepath.Join(cacheDir, name)) {
			t.Errorf("the old %s still exists", name)
		}
	}
	for _, name := range []string{"variant", "library-sources/workspace.json"} {
		if !exists(filepath.Join(cacheDir, name)) {
			t.Errorf("%s is gone", name)
		}
	}
}

func TestStopAllStopsOldServer(t *testing.T) {
	rootPath := newRoot(t)
	ended := startLegacyServer(t, legacyFolder(t, rootPath))

	stopped, err := StopAll(root.CacheRoot())

	if err != nil || len(stopped) != 1 || len(stopped[0]) != 1 || stopped[0][0] != rootPath {
		t.Fatalf("StopAll returned %v, %v, want %s", stopped, err, rootPath)
	}
	assertEnded(t, ended)
}

func TestRemoveStaleKeepsIndexOfOldFolder(t *testing.T) {
	rootPath := newRoot(t)
	workspaces := t.TempDir()
	usedDir, unusedDir := filepath.Join(workspaces, "used"), filepath.Join(workspaces, "unused")
	for _, dir := range []string{usedDir, unusedDir} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, filepath.Join(legacyFolder(t, rootPath), "server.log"), "Index directory: "+usedDir+"/index/kotlin-server\n")

	removeStale(root.CacheRoot(), workspaces)

	if !exists(usedDir) || exists(unusedDir) {
		t.Fatalf("used index folder exists: %v, unused index folder exists: %v, want only the used one", exists(usedDir), exists(unusedDir))
	}
}

func TestRemoveStaleKeepsIndexesWhileOldServerHasNoIndexLine(t *testing.T) {
	shortIndexFolderTimeout(t)
	rootPath := newRoot(t)
	workspaces := t.TempDir()
	newDir := filepath.Join(workspaces, "new")
	if err := os.Mkdir(newDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cacheDir := legacyFolder(t, rootPath)
	writeFile(t, filepath.Join(cacheDir, "server.log"), "")
	startLegacyServer(t, cacheDir)

	removeStale(root.CacheRoot(), workspaces)

	if !exists(newDir) {
		t.Fatal("the index folder of a starting old server is removed")
	}
}
