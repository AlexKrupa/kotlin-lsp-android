package server

import (
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lockfile"
)

// ensureIn starts the server of a root whose cache folder is in cacheRoot.
func ensureIn(t *testing.T, cacheRoot, name string) (rootPath, cacheDir string) {
	t.Helper()
	rootPath = t.TempDir()
	cacheDir = filepath.Join(cacheRoot, name)
	conn, err := Ensure(rootPath, cacheDir, os.Environ(), func() {})
	if err != nil {
		t.Fatalf("Ensure returned error: %v", err)
	}
	t.Cleanup(func() {
		conn.Close()
		_ = Stop(cacheDir)
	})
	return rootPath, cacheDir
}

func watchRuns(t *testing.T, cacheDir string) bool {
	t.Helper()
	lock, err := lockfile.Lock(filepath.Join(cacheDir, "watch.lock"), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true
	}
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
	return false
}

func startWatch(t *testing.T, cacheDir string) {
	t.Helper()
	if err := StartWatch(cacheDir, time.Hour); err != nil {
		t.Fatalf("StartWatch returned error: %v", err)
	}
	t.Cleanup(func() { _ = stopWatch(cacheDir) })
	for deadline := time.Now().Add(5 * time.Second); runningPID(cacheDir, watchLockName) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the watch process does not run")
		}
	}
}

func TestStopAllStopsServersAndWatchProcesses(t *testing.T) {
	cacheRoot := t.TempDir()
	firstRoot, firstCache := ensureIn(t, cacheRoot, "first")
	secondRoot, secondCache := ensureIn(t, cacheRoot, "second")
	startWatch(t, firstCache)
	startWatch(t, secondCache)

	stopped, err := StopAll(cacheRoot)

	if err != nil {
		t.Fatalf("StopAll returned error: %v", err)
	}
	if want := []string{firstRoot, secondRoot}; !slices.Equal(stopped, want) {
		t.Errorf("StopAll stopped %v, want %v", stopped, want)
	}
	for _, cacheDir := range []string{firstCache, secondCache} {
		if Runs(cacheDir) || watchRuns(t, cacheDir) {
			t.Errorf("%s: server runs: %v, watch process runs: %v, want neither", cacheDir, Runs(cacheDir), watchRuns(t, cacheDir))
		}
	}
}

func TestStopAllClosesClientsAndNextClientStartsNewServer(t *testing.T) {
	cacheRoot := t.TempDir()
	rootPath, cacheDir := ensureIn(t, cacheRoot, "root")
	client, err := Ensure(rootPath, cacheDir, os.Environ(), func() {})
	if err != nil {
		t.Fatalf("Ensure returned error: %v", err)
	}
	defer client.Close()
	oldPID := readFile(t, filepath.Join(cacheDir, "pid"))

	if _, err := StopAll(cacheRoot); err != nil {
		t.Fatalf("StopAll returned error: %v", err)
	}

	if err := client.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Read(make([]byte, 1)); !errors.Is(err, io.EOF) && !errors.Is(err, syscall.ECONNRESET) {
		t.Errorf("read of the old client returned %v, want a closed connection", err)
	}
	next, err := Ensure(rootPath, cacheDir, os.Environ(), func() {})
	if err != nil {
		t.Fatalf("Ensure returned error: %v", err)
	}
	defer next.Close()
	if newPID := readFile(t, filepath.Join(cacheDir, "pid")); newPID == oldPID {
		t.Errorf("the next client uses the old server %s", oldPID)
	}
}

func TestStopAllKeepsProcessOfStalePID(t *testing.T) {
	cacheRoot := t.TempDir()
	cacheDir := filepath.Join(cacheRoot, "0123456789ab")
	if err := os.Mkdir(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Another process can get the port of the old server.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	other := exec.Command("sleep", "60")
	if err := other.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	go func() { exited <- other.Wait() }()
	defer func() { _ = other.Process.Kill() }()
	pid := strconv.Itoa(other.Process.Pid)
	for name, content := range map[string]string{"root": "/root", "port": port, "pid": pid, "watch.lock": pid} {
		if err := os.WriteFile(filepath.Join(cacheDir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A watch process holds the lock before it writes its ID.
	lock, err := lockWatch(cacheDir, syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()

	stopped, err := StopAll(cacheRoot)

	if err != nil || len(stopped) != 0 {
		t.Errorf("StopAll returned %v, %v, want no root and no error", stopped, err)
	}
	select {
	case err := <-exited:
		t.Errorf("StopAll stopped a process that is not a server: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
}

func TestStopAllIgnoresOtherFolders(t *testing.T) {
	cacheRoot := t.TempDir()
	other := filepath.Join(cacheRoot, "gradle-sources")
	if err := os.Mkdir(other, 0o755); err != nil {
		t.Fatal(err)
	}

	stopped, err := StopAll(cacheRoot)

	if err != nil || len(stopped) != 0 {
		t.Errorf("StopAll returned %v, %v, want no root and no error", stopped, err)
	}
	entries, err := os.ReadDir(other)
	if err != nil || len(entries) != 0 {
		t.Errorf("the folder has %v, %v, want no file", entries, err)
	}
}

func TestStopAllWithoutCacheRoot(t *testing.T) {
	stopped, err := StopAll(filepath.Join(t.TempDir(), "missing"))

	if err != nil || len(stopped) != 0 {
		t.Errorf("StopAll returned %v, %v, want no root and no error", stopped, err)
	}
}
