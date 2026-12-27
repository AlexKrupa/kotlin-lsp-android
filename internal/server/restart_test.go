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
	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
)

func watchRuns(t *testing.T, serverDir string) bool {
	t.Helper()
	lock, err := lockfile.Lock(filepath.Join(serverDir, "watch.lock"), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true
	}
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
	return false
}

func startWatchProcess(t *testing.T, client *Client) {
	t.Helper()
	if err := client.StartWatch(); err != nil {
		t.Fatalf("StartWatch returned error: %v", err)
	}
	for deadline := time.Now().Add(5 * time.Second); runningPID(client.serverDir, watchLockName) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the watch process does not run")
		}
	}
}

func TestStopAllStopsServersAndWatchProcesses(t *testing.T) {
	firstRoot := newRoot(t)
	secondRoot := t.TempDir()
	startWatchProcess(t, connectClient(t, firstRoot))
	startWatchProcess(t, connectClient(t, secondRoot))

	stopped, err := StopAll(root.CacheRoot())

	if err != nil {
		t.Fatalf("StopAll returned error: %v", err)
	}
	got := slices.Sorted(slices.Values(slices.Concat(stopped...)))
	if want := []string{firstRoot, secondRoot}; len(stopped) != 2 || !slices.Equal(got, want) {
		t.Errorf("StopAll stopped %v, want two servers with the roots %v", stopped, want)
	}
	for _, rootPath := range []string{firstRoot, secondRoot} {
		if serverDir := root.ServerDir(rootPath); runs(serverDir) || watchRuns(t, serverDir) {
			t.Errorf("%s: server runs: %v, watch process runs: %v, want neither", rootPath, runs(serverDir), watchRuns(t, serverDir))
		}
	}
}

func TestStopAllClosesClientsAndNextClientStartsNewServer(t *testing.T) {
	rootPath := newRoot(t)
	client := connectClient(t, rootPath)
	pidPath := filepath.Join(root.ServerDir(rootPath), "pid")
	oldPID := readFile(t, pidPath)

	if _, err := StopAll(root.CacheRoot()); err != nil {
		t.Fatalf("StopAll returned error: %v", err)
	}

	if Opened(root.CacheDir(rootPath)) {
		t.Error("Opened = true after the stop")
	}
	if err := client.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Read(make([]byte, 1)); !errors.Is(err, io.EOF) && !errors.Is(err, syscall.ECONNRESET) {
		t.Errorf("read of the old client returned %v, want a closed connection", err)
	}
	connectClient(t, rootPath)
	if newPID := readFile(t, pidPath); newPID == oldPID {
		t.Errorf("the next client uses the old server %s", oldPID)
	}
}

func TestStopAllKeepsProcessOfStalePID(t *testing.T) {
	cacheRoot := t.TempDir()
	serverDir := filepath.Join(cacheRoot, "servers", "0123456789ab")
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
	for name, content := range map[string]string{"port": port, "pid": pid, "watch.lock": pid} {
		writeFile(t, filepath.Join(serverDir, name), content)
	}
	// A watch process holds the lock before it writes its ID.
	lock, err := lockWatch(serverDir, syscall.LOCK_EX)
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
