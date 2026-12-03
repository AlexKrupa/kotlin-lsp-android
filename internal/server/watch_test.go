package server

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	initscript "github.com/AlexKrupa/kotlin-lsp-android/gradle"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
)

func shortWatch(t *testing.T) {
	t.Helper()
	defaultInterval, defaultRestore := watchInterval, restoreInterval
	watchInterval, restoreInterval = 20*time.Millisecond, 10*time.Millisecond
	t.Cleanup(func() { watchInterval, restoreInterval = defaultInterval, defaultRestore })
}

const testIdleStop = 200 * time.Millisecond

func watch(cacheDir string, idleStop time.Duration) chan error {
	done := make(chan error, 1)
	go func() { done <- Watch(cacheDir, idleStop) }()
	return done
}

func waitDone(t *testing.T, done chan error, timeout time.Duration) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Watch returned error: %v", err)
		}
	case <-time.After(timeout):
		t.Fatalf("Watch still runs after %s", timeout)
	}
}

func serverRuns(cacheDir string) bool {
	conn, err := connect(cacheDir)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func TestWatchStopsServerWithNoClient(t *testing.T) {
	shortWatch(t)
	cacheDir := newCacheDir(t)
	ensure(t, cacheDir).Close()

	waitDone(t, watch(cacheDir, testIdleStop), 5*time.Second)

	if serverRuns(cacheDir) {
		t.Fatal("server runs after the idle timeout")
	}
}

func TestWatchStopsServerAndRemovesCacheOfRemovedRoot(t *testing.T) {
	shortWatch(t)
	rootPath := filepath.Join(t.TempDir(), "root")
	if err := os.Mkdir(rootPath, 0o755); err != nil {
		t.Fatal(err)
	}
	cacheDir := filepath.Join(newCacheDir(t), filepath.Base(root.CacheDir(rootPath)))
	conn, err := Ensure(rootPath, cacheDir, os.Environ(), func() {})
	if err != nil {
		t.Fatalf("Ensure returned error: %v", err)
	}
	t.Cleanup(func() { _ = Stop(cacheDir) })
	conn.Close()
	done := watch(cacheDir, time.Hour)

	if err := os.Remove(rootPath); err != nil {
		t.Fatal(err)
	}

	waitDone(t, done, 5*time.Second)
	if serverRuns(cacheDir) || exists(cacheDir) {
		t.Fatalf("server runs: %v, cache folder exists: %v, want neither", serverRuns(cacheDir), exists(cacheDir))
	}
}

func TestWatchKeepsServerOfRemovedRootWhileClientIsConnected(t *testing.T) {
	shortWatch(t)
	rootPath := filepath.Join(t.TempDir(), "root")
	if err := os.Mkdir(rootPath, 0o755); err != nil {
		t.Fatal(err)
	}
	cacheDir := newCacheDir(t)
	conn, err := Ensure(rootPath, cacheDir, os.Environ(), func() {})
	if err != nil {
		t.Fatalf("Ensure returned error: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	done := watch(cacheDir, time.Hour)

	if err := os.Remove(rootPath); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * watchInterval)

	if !serverRuns(cacheDir) {
		t.Fatal("server stopped while a client was connected")
	}
	conn.Close()
	waitDone(t, done, 5*time.Second)
}

func TestWatchKeepsServerWhileClientIsConnected(t *testing.T) {
	shortWatch(t)
	cacheDir := newCacheDir(t)
	conn := ensure(t, cacheDir)

	done := watch(cacheDir, testIdleStop)
	time.Sleep(3 * testIdleStop)

	if !serverRuns(cacheDir) {
		t.Fatal("server stopped while a client was connected")
	}
	conn.Close()
	waitDone(t, done, 5*time.Second)
	if serverRuns(cacheDir) {
		t.Fatal("server runs after the last client disconnected and the idle timeout")
	}
}

func TestWatchCountsIdleTimeFromLastClient(t *testing.T) {
	shortWatch(t)
	cacheDir := newCacheDir(t)
	conn := ensure(t, cacheDir)
	done := watch(cacheDir, testIdleStop)
	time.Sleep(3 * testIdleStop)

	conn.Close()
	time.Sleep(testIdleStop / 2)

	if !serverRuns(cacheDir) {
		t.Fatal("server stopped before the idle timeout after the last client")
	}
	waitDone(t, done, 5*time.Second)
}

func TestWatchExitsWhenAnotherWatcherRuns(t *testing.T) {
	shortWatch(t)
	cacheDir := newCacheDir(t)
	conn := ensure(t, cacheDir)
	first := watch(cacheDir, testIdleStop)

	time.Sleep(5 * watchInterval)
	waitDone(t, watch(cacheDir, testIdleStop), time.Second)

	conn.Close()
	waitDone(t, first, 5*time.Second)
}

func TestWatchRestoresDeletedInitScript(t *testing.T) {
	shortWatch(t)
	cacheDir := newCacheDir(t)
	conn := ensure(t, cacheDir)
	scriptPath, err := initscript.Write(cacheDir)
	if err != nil {
		t.Fatal(err)
	}
	done := watch(cacheDir, time.Hour)

	if err := os.Remove(scriptPath); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * restoreInterval)

	if _, err := os.Stat(scriptPath); err != nil {
		t.Fatalf("init script after the deletion: %v", err)
	}
	conn.Close()
	if err := Stop(cacheDir); err != nil {
		t.Fatalf("Stop returned error: %v", err)
	}
	waitDone(t, done, 5*time.Second)
}

func TestWatchExitsWhenServerStops(t *testing.T) {
	shortWatch(t)
	cacheDir := newCacheDir(t)
	ensure(t, cacheDir).Close()
	done := watch(cacheDir, time.Hour)

	if err := Stop(cacheDir); err != nil {
		t.Fatalf("Stop returned error: %v", err)
	}

	waitDone(t, done, 5*time.Second)
}

func TestEnsureStartsNewServerAfterIdleStop(t *testing.T) {
	shortWatch(t)
	cacheDir := newCacheDir(t)
	ensure(t, cacheDir).Close()
	firstPid := readFile(t, filepath.Join(cacheDir, "pid"))
	waitDone(t, watch(cacheDir, testIdleStop), 5*time.Second)

	ensure(t, cacheDir)

	if secondPid := readFile(t, filepath.Join(cacheDir, "pid")); secondPid == firstPid {
		t.Fatalf("pid = %s after the idle stop, want a new server", secondPid)
	}
}

func TestWatchRemovesStaleCache(t *testing.T) {
	shortWatch(t)
	cacheDir := newCacheDir(t)
	base := t.TempDir()
	staleDir, _ := staleFolder(t, filepath.Dir(cacheDir), filepath.Join(base, "gone"), filepath.Join(base, "workspaces"))

	done := watch(cacheDir, time.Hour)
	deadline := time.Now().Add(5 * time.Second)
	for exists(staleDir) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	if exists(staleDir) {
		t.Fatal("stale cache folder exists after the watch start")
	}
	waitDone(t, done, 5*time.Second)
}
