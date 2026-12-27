package server

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
)

func shortWatch(t *testing.T) {
	t.Helper()
	defaultInterval := watchInterval
	watchInterval = 20 * time.Millisecond
	t.Cleanup(func() { watchInterval = defaultInterval })
}

const testIdleStop = 200 * time.Millisecond

func watch(t *testing.T, rootPath string, idleStop time.Duration) chan error {
	t.Helper()
	return watchServer(t, root.ServerDir(rootPath), idleStop)
}

// watchServer starts Watch with another idle stop than the server start.
func watchServer(t *testing.T, serverDir string, idleStop time.Duration) chan error {
	t.Helper()
	writeFile(t, filepath.Join(serverDir, "idle-stop"), idleStop.String())
	done := make(chan error, 1)
	go func() { done <- Watch(serverDir) }()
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

func serverRuns(rootPath string) bool {
	conn, err := connect(root.ServerDir(rootPath))
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func TestWatchStopsServerWithNoClient(t *testing.T) {
	shortWatch(t)
	rootPath := newRoot(t)
	connectClient(t, rootPath).Close()

	waitDone(t, watch(t, rootPath, testIdleStop), 5*time.Second)

	if serverRuns(rootPath) {
		t.Fatal("server runs after the idle timeout")
	}
}

func TestWatchStopsServerAndRemovesFoldersOfRemovedRoot(t *testing.T) {
	shortWatch(t)
	rootPath := newRoot(t)
	client := connectClient(t, rootPath)
	if err := initialize(t, client, rootPath); err != nil {
		t.Fatal(err)
	}
	client.Close()
	done := watch(t, rootPath, time.Hour)

	if err := os.Remove(rootPath); err != nil {
		t.Fatal(err)
	}

	waitDone(t, done, 5*time.Second)
	for _, dir := range []string{root.CacheDir(rootPath), root.ServerDir(rootPath)} {
		if exists(dir) {
			t.Errorf("%s exists after the removal of its root", dir)
		}
	}
}

func TestWatchKeepsServerOfRemovedRootWhileClientIsConnected(t *testing.T) {
	shortWatch(t)
	rootPath := newRoot(t)
	client := connectClient(t, rootPath)
	done := watch(t, rootPath, time.Hour)

	if err := os.Remove(rootPath); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5 * watchInterval)

	if !serverRuns(rootPath) {
		t.Fatal("server stopped while a client was connected")
	}
	client.Close()
	waitDone(t, done, 5*time.Second)
}

func TestWatchKeepsServerWhileClientIsConnected(t *testing.T) {
	shortWatch(t)
	rootPath := newRoot(t)
	client := connectClient(t, rootPath)

	done := watch(t, rootPath, testIdleStop)
	time.Sleep(3 * testIdleStop)

	if !serverRuns(rootPath) {
		t.Fatal("server stopped while a client was connected")
	}
	client.Close()
	waitDone(t, done, 5*time.Second)
	if serverRuns(rootPath) {
		t.Fatal("server runs after the last client disconnected and the idle timeout")
	}
}

func TestWatchCountsIdleTimeFromLastClient(t *testing.T) {
	shortWatch(t)
	rootPath := newRoot(t)
	client := connectClient(t, rootPath)
	done := watch(t, rootPath, testIdleStop)
	time.Sleep(3 * testIdleStop)

	client.Close()
	time.Sleep(testIdleStop / 2)

	if !serverRuns(rootPath) {
		t.Fatal("server stopped before the idle timeout after the last client")
	}
	waitDone(t, done, 5*time.Second)
}

func TestWatchUsesIdleStopOfRestartedServer(t *testing.T) {
	shortWatch(t)
	rootPath := newRoot(t)
	connectClient(t, rootPath).Close()
	done := watch(t, rootPath, time.Hour)
	time.Sleep(5 * watchInterval)

	writeFile(t, filepath.Join(root.ServerDir(rootPath), "idle-stop"), testIdleStop.String())

	waitDone(t, done, 5*time.Second)
}

func TestWatchExitsWhenAnotherWatcherRuns(t *testing.T) {
	shortWatch(t)
	rootPath := newRoot(t)
	client := connectClient(t, rootPath)
	first := watch(t, rootPath, testIdleStop)

	time.Sleep(5 * watchInterval)
	waitDone(t, watch(t, rootPath, testIdleStop), time.Second)

	client.Close()
	waitDone(t, first, 5*time.Second)
}

func TestWatchRestoresInitScriptAtEachDelete(t *testing.T) {
	shortWatch(t)
	rootPath := newRoot(t)
	connectClient(t, rootPath).Close()
	serverDir := root.ServerDir(rootPath)
	scriptPath := filepath.Join(serverDir, "lsp-library-sources.gradle")
	want := readFile(t, scriptPath)
	// The start of Watch also restores a script that is already gone.
	if err := os.Remove(scriptPath); err != nil {
		t.Fatal(err)
	}
	done := watch(t, rootPath, time.Hour)
	const deleteCount = 100
	var slowest time.Duration

	for deleteIndex := range deleteCount {
		deletedTime := time.Now()
		for !exists(scriptPath) {
			if time.Since(deletedTime) > 5*time.Second {
				t.Fatalf("no init script 5 s after the delete %d", deleteIndex)
			}
			time.Sleep(100 * time.Microsecond)
		}
		if deleteIndex > 0 {
			slowest = max(slowest, time.Since(deletedTime))
		}
		if got := readFile(t, scriptPath); got != want {
			t.Fatalf("the script has %d bytes after the delete %d, want %d", len(got), deleteIndex, len(want))
		}
		if err := os.Remove(scriptPath); err != nil {
			t.Fatal(err)
		}
	}

	t.Logf("slowest restore: %s", slowest)
	if slowest > time.Second {
		t.Errorf("slowest restore = %s, want less than 1 s", slowest)
	}
	if _, err := stop(serverDir); err != nil {
		t.Fatal(err)
	}
	waitDone(t, done, 5*time.Second)
}

func TestWatchExitsWhenServerStops(t *testing.T) {
	shortWatch(t)
	rootPath := newRoot(t)
	connectClient(t, rootPath).Close()
	done := watch(t, rootPath, time.Hour)

	if _, err := stop(root.ServerDir(rootPath)); err != nil {
		t.Fatalf("stop returned error: %v", err)
	}

	waitDone(t, done, 5*time.Second)
}

func TestConnectStartsNewServerAfterIdleStop(t *testing.T) {
	shortWatch(t)
	rootPath := newRoot(t)
	connectClient(t, rootPath).Close()
	firstPid := readFile(t, filepath.Join(root.ServerDir(rootPath), "pid"))
	waitDone(t, watch(t, rootPath, testIdleStop), 5*time.Second)

	connectClient(t, rootPath)

	if secondPid := readFile(t, filepath.Join(root.ServerDir(rootPath), "pid")); secondPid == firstPid {
		t.Fatalf("pid = %s after the idle stop, want a new server", secondPid)
	}
}

func TestWatchRemovesStaleCache(t *testing.T) {
	shortWatch(t)
	rootPath := newRoot(t)
	connectClient(t, rootPath).Close()
	base := t.TempDir()
	staleDir, _ := staleFolder(t, root.CacheRoot(), filepath.Join(base, "gone"), filepath.Join(base, "workspaces"))

	done := watch(t, rootPath, time.Hour)

	for deadline := time.Now().Add(5 * time.Second); exists(staleDir); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("stale cache folder exists after the watch start")
		}
	}
	if _, err := stop(root.ServerDir(rootPath)); err != nil {
		t.Fatal(err)
	}
	waitDone(t, done, 5*time.Second)
}
