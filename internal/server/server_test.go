package server

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/properties"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
)

func TestMain(m *testing.M) {
	// StartWatch starts its own executable, which is the test binary here.
	if len(os.Args) == 3 && os.Args[1] == "watch" {
		// This process must not remove the real kotlin-lsp indexes.
		workspacesDir = func() string { return "" }
		if err := Watch(os.Args[2]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	binDir, err := os.MkdirTemp("", "fakeserver")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	binary := filepath.Join(binDir, "fakeserver")
	build := exec.Command("go", "build", "-o", binary, "./testdata/fakeserver")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "build fake server:", err)
		os.Exit(1)
	}
	os.Setenv("KOTLIN_LSP_SERVER", binary)
	// Watch must not remove the real kotlin-lsp indexes.
	workspaces := filepath.Join(binDir, "workspaces")
	workspacesDir = func() string { return workspaces }
	code := m.Run()
	os.RemoveAll(binDir)
	os.Exit(code)
}

var testProperties = properties.Properties{IdleStop: time.Hour}

// newRoot returns a root in a new cache root whose servers stop at the end of the test.
func newRoot(t *testing.T) string {
	t.Helper()
	cacheRoot := t.TempDir()
	t.Setenv("KOTLIN_LSP_CACHE", cacheRoot)
	t.Cleanup(func() {
		if _, err := StopAll(cacheRoot); err != nil {
			t.Error(err)
		}
	})
	return t.TempDir()
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(content)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func connectWith(rootPath string, read properties.Properties) (*Client, error) {
	worktree, err := OpenWorktree(rootPath)
	if err != nil {
		return nil, err
	}
	defer worktree.Close()
	return worktree.Connect(read)
}

func connectClient(t *testing.T, rootPath string) *Client {
	t.Helper()
	client, err := connectWith(rootPath, testProperties)
	if err != nil {
		t.Fatalf("Connect returned error: %v", err)
	}
	t.Cleanup(func() { client.Close() })
	return client
}

// exchange sends a message to the server and returns the next message of the server.
func exchange(t *testing.T, client *Client, message string) string {
	t.Helper()
	if err := lsp.WriteMessage(client, []byte(message)); err != nil {
		t.Fatalf("write to server: %v", err)
	}
	body, err := lsp.ReadMessage(bufio.NewReader(client))
	if err != nil {
		t.Fatalf("read from server: %v", err)
	}
	return string(body)
}

func initializeRequest(rootPath string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"rootPath":%q}}`, rootPath)
}

func initialize(t *testing.T, client *Client, rootPath string) error {
	t.Helper()
	return client.Initialized([]byte(exchange(t, client, initializeRequest(rootPath))))
}

func TestConnectStartsServerForRoot(t *testing.T) {
	rootPath := newRoot(t)

	client := connectClient(t, rootPath)

	if got := exchange(t, client, "{}"); got != "{}" {
		t.Fatalf("echo = %q, want {}", got)
	}
	if !Opened(root.CacheDir(rootPath)) {
		t.Fatal("Opened = false with a connected client")
	}
	if got := readFile(t, filepath.Join(root.CacheDir(rootPath), "root")); got != rootPath {
		t.Fatalf("root file = %q, want %q", got, rootPath)
	}
}

func TestConnectReusesRunningServer(t *testing.T) {
	rootPath := newRoot(t)
	pidPath := filepath.Join(root.ServerDir(rootPath), "pid")

	connectClient(t, rootPath)
	firstPID := readFile(t, pidPath)
	connectClient(t, rootPath)

	if secondPID := readFile(t, pidPath); firstPID != secondPID {
		t.Fatalf("pid changed from %s to %s", firstPID, secondPID)
	}
}

func TestConnectStartsServerWithEmptyLog(t *testing.T) {
	rootPath := newRoot(t)
	logPath := filepath.Join(root.ServerDir(rootPath), "server.log")
	writeFile(t, logPath, "line of the previous server\n")

	connectClient(t, rootPath)

	if content := readFile(t, logPath); strings.Contains(content, "previous server") {
		t.Fatalf("server.log = %q, want no lines of the previous server", content)
	}
}

func TestConnectStartsOneServerForConcurrentClients(t *testing.T) {
	rootPath := newRoot(t)
	var wait sync.WaitGroup
	errs := make(chan error, 5)

	for range 5 {
		wait.Go(func() {
			client, err := connectWith(rootPath, testProperties)
			if err != nil {
				errs <- err
				return
			}
			client.Close()
		})
	}
	wait.Wait()

	close(errs)
	for err := range errs {
		t.Fatalf("Connect returned error: %v", err)
	}
	if starts := strings.Count(readFile(t, filepath.Join(root.ServerDir(rootPath), "starts")), "\n"); starts != 1 {
		t.Fatalf("server starts = %d, want 1", starts)
	}
}

func TestConnectStartsServerWithNoValueOfWorktree(t *testing.T) {
	rootPath := newRoot(t)
	cacheDir := root.CacheDir(rootPath)
	writeFile(t, filepath.Join(cacheDir, "variant"), "prodDebug\n")
	for _, name := range []string{"KOTLIN_LSP_ANDROID_OUTPUT", "LSP_ANDROID_VARIANT", "JAVA_HOME", "PWD"} {
		t.Setenv(name, rootPath)
	}

	client, err := connectWith(rootPath, properties.Properties{Heap: "6g", JavaHome: "/zulu-21", IdleStop: time.Hour})
	if err != nil {
		t.Fatalf("Connect returned error: %v", err)
	}
	client.Close()

	env := readFile(t, filepath.Join(root.ServerDir(rootPath), "env"))
	for _, value := range []string{rootPath, cacheDir, "prodDebug", "/zulu-21"} {
		if strings.Contains(env, value) {
			t.Errorf("the environment of the server has the value %s of the worktree: %s", value, env)
		}
	}
	if !strings.Contains(env, "-Xmx6g") {
		t.Errorf("the environment of the server has no -Xmx6g: %s", env)
	}
}

func TestConnectFailsAfterTimeout(t *testing.T) {
	rootPath := newRoot(t)
	defaultTimeout := startTimeout
	startTimeout = 2 * time.Second
	t.Cleanup(func() { startTimeout = defaultTimeout })
	t.Setenv("FAKE_SERVER_SILENT", "1")

	_, err := connectWith(rootPath, testProperties)

	if err == nil {
		t.Fatal("Connect returned no error")
	}
	for _, want := range []string{rootPath, filepath.Join(root.ServerDir(rootPath), "server.log")} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not contain %s", err, want)
		}
	}
}

func TestOpenWorktreeWaitsForOtherProcess(t *testing.T) {
	rootPath := newRoot(t)
	first, err := OpenWorktree(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	connected := make(chan error, 1)
	go func() {
		client, err := connectWith(rootPath, testProperties)
		if err == nil {
			client.Close()
		}
		connected <- err
	}()

	select {
	case err := <-connected:
		t.Fatalf("a client connected during the work of another process, error: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	first.Close()

	if err := <-connected; err != nil {
		t.Fatalf("Connect returned error: %v", err)
	}
}

func TestStopServerEndsServer(t *testing.T) {
	rootPath := newRoot(t)
	connectClient(t, rootPath).Close()
	worktree, err := OpenWorktree(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer worktree.Close()

	err = worktree.StopServer(testProperties)

	if err != nil {
		t.Fatalf("StopServer returned error: %v", err)
	}
	if serverRuns(rootPath) {
		t.Fatal("server still listens")
	}
}

func startsLocked(t *testing.T) bool {
	t.Helper()
	lock, err := lockServerStarts(root.CacheRoot(), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return true
	}
	if err != nil {
		t.Fatal(err)
	}
	lock.Close()
	return false
}

func TestInitializedRecordsIndexFolderAndReleasesStarts(t *testing.T) {
	rootPath := newRoot(t)
	client := connectClient(t, rootPath)
	lockedBefore := startsLocked(t)

	if err := initialize(t, client, rootPath); err != nil {
		t.Fatalf("Initialized returned error: %v", err)
	}

	want := filepath.Join(root.ServerDir(rootPath), "workspaces", filepath.Base(rootPath))
	if got, _ := RecordedIndexDir(root.CacheDir(rootPath)); got != want {
		t.Fatalf("index folder = %q, want %q", got, want)
	}
	if !lockedBefore || startsLocked(t) {
		t.Fatalf("starts lock before the record: %v, after it: %v, want only before", lockedBefore, startsLocked(t))
	}
}

func TestInitializedKeepsStartsLockWithoutIndexFolder(t *testing.T) {
	rootPath := newRoot(t)
	t.Setenv("FAKE_SERVER_NO_INDEX", "1")
	client := connectClient(t, rootPath)

	if err := initialize(t, client, rootPath); err != nil {
		t.Fatalf("Initialized returned error: %v", err)
	}

	if !startsLocked(t) {
		t.Fatal("the starts lock is free, so the removal of unused indexes can remove the index")
	}
	client.Close()
	if startsLocked(t) {
		t.Fatal("the starts lock is held after the client closed")
	}
}

func TestInitializedStopsServerAfterWatcherFailure(t *testing.T) {
	rootPath := newRoot(t)
	t.Setenv("FAKE_SERVER_WATCHER_FAILURE", "1")
	client := connectClient(t, rootPath)

	err := initialize(t, client, rootPath)

	if err == nil {
		t.Fatal("Initialized returned no error")
	}
	for _, want := range []string{"macOS allows 1024 file event (FSEvents) clients", filepath.Join(root.ServerDir(rootPath), "server.log")} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not contain %q", err, want)
		}
	}
	if serverRuns(rootPath) {
		t.Fatal("server still runs after the failure")
	}
}

func TestInitializedFindsWatcherFailureOfNextServer(t *testing.T) {
	rootPath := newRoot(t)
	client := connectClient(t, rootPath)
	if err := initialize(t, client, rootPath); err != nil {
		t.Fatalf("Initialized of the normal server returned error: %v", err)
	}
	if _, err := StopAll(root.CacheRoot()); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_SERVER_WATCHER_FAILURE", "1")

	if err := initialize(t, connectClient(t, rootPath), rootPath); err == nil {
		t.Fatal("Initialized of the failed server returned no error")
	}
}

func TestCheckWatcherFindsFailureAcrossReadParts(t *testing.T) {
	serverDir := t.TempDir()
	content := strings.Repeat("x", 1<<20-5) + "FileWatcherException\n"
	writeFile(t, filepath.Join(serverDir, "server.log"), content)

	if err := checkWatcher(serverDir); err == nil {
		t.Fatal("checkWatcher returned no error")
	}
}

func TestCheckWatcherSkipsCheckedPart(t *testing.T) {
	serverDir := t.TempDir()
	writeFile(t, filepath.Join(serverDir, "server.log"), "FileWatcherException\n"+strings.Repeat("x", 100))
	writeFile(t, filepath.Join(serverDir, "watcher-checked"), "25")

	if err := checkWatcher(serverDir); err != nil {
		t.Fatalf("checkWatcher returned error: %v", err)
	}
}

func TestCheckWatcherFindsFailureSplitOverChecks(t *testing.T) {
	serverDir := t.TempDir()
	logPath := filepath.Join(serverDir, "server.log")
	writeFile(t, filepath.Join(serverDir, "server.log"), "xxFileWatcher")
	if err := checkWatcher(serverDir); err != nil {
		t.Fatalf("first checkWatcher returned error: %v", err)
	}
	file, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("Exception\n"); err != nil {
		t.Fatal(err)
	}
	file.Close()

	if err := checkWatcher(serverDir); err == nil {
		t.Fatal("second checkWatcher returned no error")
	}
}

func TestCheckWatcherStartsAtZeroAfterOffsetPastEnd(t *testing.T) {
	serverDir := t.TempDir()
	writeFile(t, filepath.Join(serverDir, "server.log"), "FileWatcherException\n")
	writeFile(t, filepath.Join(serverDir, "watcher-checked"), "999999")

	if err := checkWatcher(serverDir); err == nil {
		t.Fatal("checkWatcher returned no error")
	}
}

func shortIndexFolderTimeout(t *testing.T) {
	defaultTimeout := indexFolderTimeout
	indexFolderTimeout = time.Second
	t.Cleanup(func() { indexFolderTimeout = defaultTimeout })
}

func indexDirOf(t *testing.T, rootPath string) (string, error) {
	t.Helper()
	worktree, err := OpenWorktree(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer worktree.Close()
	return worktree.IndexDir(testProperties, []byte(initializeRequest(rootPath)))
}

func TestIndexDirRecordsFolderAndStopsServer(t *testing.T) {
	rootPath := newRoot(t)

	indexDir, err := indexDirOf(t, rootPath)

	if err != nil {
		t.Fatalf("IndexDir returned error: %v", err)
	}
	if want := filepath.Join(root.ServerDir(rootPath), "workspaces", filepath.Base(rootPath)); indexDir != want {
		t.Fatalf("IndexDir = %s, want %s", indexDir, want)
	}
	if recorded, _ := RecordedIndexDir(root.CacheDir(rootPath)); recorded != indexDir {
		t.Fatalf("recorded index folder = %q, want %s", recorded, indexDir)
	}
	if runs(root.ServerDir(rootPath)) {
		t.Fatal("server process still runs after IndexDir")
	}
}

func TestIndexDirFailsWithoutFolder(t *testing.T) {
	shortIndexFolderTimeout(t)
	rootPath := newRoot(t)
	t.Setenv("FAKE_SERVER_NO_INDEX", "1")

	_, err := indexDirOf(t, rootPath)

	if err == nil {
		t.Fatal("IndexDir returned no error")
	}
	if serverRuns(rootPath) {
		t.Fatal("server still runs after IndexDir")
	}
}

func TestIndexDirFailsAfterWatcherFailure(t *testing.T) {
	rootPath := newRoot(t)
	t.Setenv("FAKE_SERVER_WATCHER_FAILURE", "1")

	_, err := indexDirOf(t, rootPath)

	if err == nil || !strings.Contains(err.Error(), "macOS allows 1024 file event (FSEvents) clients") {
		t.Fatalf("IndexDir error = %v, want the error of the watcher check", err)
	}
	if serverRuns(rootPath) {
		t.Fatal("server still runs after IndexDir")
	}
}
