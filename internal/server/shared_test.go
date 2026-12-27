package server

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/properties"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
)

var (
	sharedProperties = properties.Properties{SharedServer: true, IdleStop: time.Hour}
	ownProperties    = properties.Properties{IdleStop: time.Hour}
)

// newWorktrees returns the two worktrees of a git repo in a new cache root whose servers stop at the
// end of the test.
func newWorktrees(t *testing.T) (mainRoot, linkedRoot string) {
	t.Helper()
	base := newRoot(t)
	// The user configuration can start an fsmonitor daemon for each repo.
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	mainRoot, linkedRoot = filepath.Join(base, "main"), filepath.Join(base, "linked")
	for _, args := range [][]string{
		{"init", "-q", mainRoot},
		{"-C", mainRoot, "-c", "user.name=test", "-c", "user.email=test@example.com", "commit", "-q", "--allow-empty", "-m", "init"},
		{"-C", mainRoot, "worktree", "add", "-q", linkedRoot},
	} {
		if output, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	return mainRoot, linkedRoot
}

// connectTo returns an initialized client with the settings of read.
func connectTo(t *testing.T, rootPath string, read properties.Properties) *Client {
	t.Helper()
	client, err := connectWith(rootPath, read)
	if err != nil {
		t.Fatalf("Connect returned error: %v", err)
	}
	t.Cleanup(func() { client.Close() })
	if err := initialize(t, client, rootPath); err != nil {
		t.Fatalf("Initialized returned error: %v", err)
	}
	return client
}

func assertClosed(t *testing.T, client *Client) {
	t.Helper()
	if err := client.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Read(make([]byte, 1)); !errors.Is(err, io.EOF) && !errors.Is(err, syscall.ECONNRESET) {
		t.Errorf("read of the client returned %v, want a closed connection", err)
	}
}

func waitForRemoval(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); exists(path); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%s still exists", path)
		}
	}
}

func TestWorktreesShareServer(t *testing.T) {
	mainRoot, linkedRoot := newWorktrees(t)

	mainClient := connectTo(t, mainRoot, sharedProperties)
	linkedClient := connectTo(t, linkedRoot, sharedProperties)

	if mainClient.serverDir != linkedClient.serverDir {
		t.Fatalf("servers = %s and %s, want one", mainClient.serverDir, linkedClient.serverDir)
	}
	if starts := readFile(t, filepath.Join(mainClient.serverDir, "starts")); starts != "start\n" {
		t.Errorf("server starts = %q, want one", starts)
	}
	mainIndex, _ := RecordedIndexDir(root.CacheDir(mainRoot))
	linkedIndex, _ := RecordedIndexDir(root.CacheDir(linkedRoot))
	if mainIndex == "" || linkedIndex == "" || mainIndex == linkedIndex {
		t.Errorf("index folders = %q and %q, want one for each worktree", mainIndex, linkedIndex)
	}
}

func TestSharedServerHasLargerDefaultHeap(t *testing.T) {
	mainRoot, linkedRoot := newWorktrees(t)
	largeHeap := sharedProperties
	largeHeap.Heap = "6g"
	t.Setenv("IJ_JAVA_OPTIONS", "")
	for _, test := range []struct {
		name     string
		rootPath string
		read     properties.Properties
		want     string
	}{
		{"shared", mainRoot, sharedProperties, "-Xmx4g"},
		{"shared with the heap key", mainRoot, largeHeap, "-Xmx6g"},
		{"own", linkedRoot, ownProperties, ""},
	} {
		client := connectTo(t, test.rootPath, test.read)

		env := readFile(t, filepath.Join(client.serverDir, "env"))
		if !strings.Contains(env, test.want) || (test.want == "" && strings.Contains(env, "-Xmx")) {
			t.Errorf("%s: environment = %s, want the heap option %q", test.name, env, test.want)
		}
		if _, err := StopAll(root.CacheRoot()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSharedServerKeepsInheritedHeap(t *testing.T) {
	mainRoot, _ := newWorktrees(t)
	t.Setenv("IJ_JAVA_OPTIONS", "-Xmx8g")

	client := connectTo(t, mainRoot, sharedProperties)

	if env := readFile(t, filepath.Join(client.serverDir, "env")); strings.Contains(env, "-Xmx4g") {
		t.Fatalf("environment = %s, want only the inherited heap option", env)
	}
}

func TestConnectWaitsForEndOfStoppingServer(t *testing.T) {
	mainRoot, linkedRoot := newWorktrees(t)
	t.Setenv("FAKE_SERVER_SLOW_STOP", "1")
	client := connectTo(t, mainRoot, sharedProperties)
	if err := syscall.Kill(client.pid, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	assertClosed(t, client)
	if runningPID(client.serverDir, pidFileName) != client.pid {
		t.Fatal("the process ended with its connections, want a slow stop")
	}

	connectTo(t, linkedRoot, sharedProperties)

	if err := syscall.Kill(client.pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("the old server still runs next to the new one: %v", err)
	}
}

func TestStopServerKeepsNewerServer(t *testing.T) {
	mainRoot, linkedRoot := newWorktrees(t)
	old := connectTo(t, mainRoot, sharedProperties)
	if _, err := StopAll(root.CacheRoot()); err != nil {
		t.Fatal(err)
	}
	newer := connectTo(t, linkedRoot, sharedProperties)

	if err := old.stopServer(); err != nil {
		t.Fatal(err)
	}

	if !runs(newer.serverDir) {
		t.Fatal("a client of the old server stopped the newer one")
	}
}

func TestOwnServerIsSeparateFromSharedServer(t *testing.T) {
	mainRoot, linkedRoot := newWorktrees(t)
	mainClient := connectTo(t, mainRoot, sharedProperties)

	linkedClient := connectTo(t, linkedRoot, ownProperties)

	if linkedClient.serverDir != root.ServerDir(linkedRoot) || linkedClient.serverDir == mainClient.serverDir {
		t.Fatalf("servers = %s and %s, want an own server of the linked worktree", mainClient.serverDir, linkedClient.serverDir)
	}
}

func TestWorktreeKeepsRunningServerAfterChangeOfFlag(t *testing.T) {
	for _, change := range []struct {
		name     string
		old, new properties.Properties
	}{
		{"to an own server", sharedProperties, ownProperties},
		{"to the shared server", ownProperties, sharedProperties},
	} {
		t.Run(change.name, func(t *testing.T) {
			_, linkedRoot := newWorktrees(t)
			old := connectTo(t, linkedRoot, change.old)

			beforeStop := connectTo(t, linkedRoot, change.new)
			if beforeStop.serverDir != old.serverDir {
				t.Fatalf("the new client uses %s while %s runs", beforeStop.serverDir, old.serverDir)
			}
			// A client reconnects while `kotlin-lsp restart` still waits for the end of the old server.
			lock, err := lockFolder(old.serverDir, syscall.LOCK_EX)
			if err != nil {
				t.Fatal(err)
			}
			reconnected := make(chan *Client, 1)
			go func() {
				client, err := connectWith(linkedRoot, change.new)
				if err != nil {
					t.Error(err)
				}
				reconnected <- client
			}()
			time.Sleep(300 * time.Millisecond)
			if _, err := stopWithWatch(old.serverDir); err != nil {
				t.Fatal(err)
			}
			lock.Close()

			client := <-reconnected
			if client == nil {
				t.FailNow()
			}
			defer client.Close()
			if client.serverDir == old.serverDir {
				t.Fatalf("the client still uses %s after the stop", old.serverDir)
			}
		})
	}
}

func TestLongWorkInWorktreeDoesNotBlockOtherWorktree(t *testing.T) {
	mainRoot, linkedRoot := newWorktrees(t)
	// The Gradle run of a worktree holds only its lock.
	linked, err := OpenWorktree(linkedRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer linked.Close()
	connected := make(chan error, 1)

	go func() {
		client, err := connectWith(mainRoot, sharedProperties)
		if err == nil {
			client.Close()
		}
		connected <- err
	}()

	select {
	case err := <-connected:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a client of the main worktree waits for the linked worktree")
	}
}

func TestCrashOfSharedServerEndsAllClientsAndStartsOneServer(t *testing.T) {
	mainRoot, linkedRoot := newWorktrees(t)
	clients := []*Client{connectTo(t, mainRoot, sharedProperties), connectTo(t, linkedRoot, sharedProperties)}
	serverDir := clients[0].serverDir
	pid, err := readPID(serverDir)
	if err != nil {
		t.Fatal(err)
	}

	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}

	var wait sync.WaitGroup
	for clientIndex, rootPath := range []string{mainRoot, linkedRoot} {
		assertClosed(t, clients[clientIndex])
		wait.Go(func() {
			client, err := connectWith(rootPath, sharedProperties)
			if err != nil {
				t.Error(err)
				return
			}
			client.Close()
		})
	}
	wait.Wait()
	if starts := readFile(t, filepath.Join(serverDir, "starts")); starts != "start\nstart\n" {
		t.Fatalf("server starts = %q, want two", starts)
	}
}

func TestStopAllReturnsWorktreesOfSharedServer(t *testing.T) {
	mainRoot, linkedRoot := newWorktrees(t)
	connectTo(t, mainRoot, sharedProperties)
	connectTo(t, linkedRoot, sharedProperties)

	stopped, err := StopAll(root.CacheRoot())

	if err != nil || len(stopped) != 1 {
		t.Fatalf("StopAll returned %v, %v, want one server", stopped, err)
	}
	if got, want := slices.Sorted(slices.Values(stopped[0])), []string{linkedRoot, mainRoot}; !slices.Equal(got, want) {
		t.Fatalf("worktrees of the stopped server = %v, want %v", got, want)
	}
}

func TestWatchCountsClientsOfAllWorktrees(t *testing.T) {
	shortWatch(t)
	mainRoot, linkedRoot := newWorktrees(t)
	connectTo(t, mainRoot, sharedProperties).Close()
	client := connectTo(t, linkedRoot, sharedProperties)
	done := watchServer(t, client.serverDir, testIdleStop)

	time.Sleep(3 * testIdleStop)
	if !runs(client.serverDir) {
		t.Fatal("the server stopped while a client of one worktree was connected")
	}
	client.Close()

	waitDone(t, done, 5*time.Second)
	if runs(client.serverDir) {
		t.Fatal("the server runs after the idle stop")
	}
}

func TestWatchRemovesDeletedWorktreeOfRunningServer(t *testing.T) {
	shortWatch(t)
	mainRoot, linkedRoot := newWorktrees(t)
	mainClient := connectTo(t, mainRoot, sharedProperties)
	linkedClient := connectTo(t, linkedRoot, sharedProperties)
	mainCache, linkedCache := root.CacheDir(mainRoot), root.CacheDir(linkedRoot)
	mainIndex, _ := RecordedIndexDir(mainCache)
	linkedIndex, _ := RecordedIndexDir(linkedCache)
	done := watchServer(t, mainClient.serverDir, time.Hour)
	if err := os.RemoveAll(linkedRoot); err != nil {
		t.Fatal(err)
	}

	time.Sleep(5 * watchInterval)
	if !exists(linkedCache) || !exists(linkedIndex) {
		t.Fatal("the folders of a worktree with a connected client are removed")
	}
	linkedClient.Close()
	waitForRemoval(t, linkedCache)

	if exists(linkedIndex) {
		t.Error("the index of the deleted worktree exists")
	}
	if !exists(mainCache) || !exists(mainIndex) {
		t.Error("the folders of the main worktree are removed")
	}
	if got := exchange(t, mainClient, "{}"); got != "{}" {
		t.Errorf("answer to the main worktree = %q, want {}", got)
	}
	// The other worktree is also deleted, so the server has no root.
	if err := os.RemoveAll(mainRoot); err != nil {
		t.Fatal(err)
	}
	mainClient.Close()
	waitDone(t, done, 5*time.Second)
	if runs(mainClient.serverDir) || exists(mainClient.serverDir) || exists(mainCache) {
		t.Error("the server or its folders exist with no worktree")
	}
}

func TestRemoveClosedWaitsForSecondCheckWithNoClient(t *testing.T) {
	mainRoot, linkedRoot := newWorktrees(t)
	serverDir := connectTo(t, mainRoot, sharedProperties).serverDir
	client := connectTo(t, linkedRoot, sharedProperties)
	linkedCache := root.CacheDir(linkedRoot)
	if err := os.RemoveAll(linkedRoot); err != nil {
		t.Fatal(err)
	}

	closed := removeClosed(serverDir, nil)
	closed = removeClosed(serverDir, closed)
	if len(closed) != 0 || !exists(linkedCache) {
		t.Fatalf("closed = %v with a connected client, cache folder exists: %v", closed, exists(linkedCache))
	}
	client.Close()
	closed = removeClosed(serverDir, closed)
	if !slices.Equal(closed, []string{linkedCache}) || !exists(linkedCache) {
		t.Fatalf("closed = %v at the first check with no client, cache folder exists: %v", closed, exists(linkedCache))
	}
	removeClosed(serverDir, closed)

	if exists(linkedCache) {
		t.Fatal("the cache folder exists after the second check with no client")
	}
}

func TestWatchStopsServerWithNoRecordedWorktree(t *testing.T) {
	shortWatch(t)
	mainRoot, _ := newWorktrees(t)
	client := connectTo(t, mainRoot, sharedProperties)
	client.Close()
	if err := os.RemoveAll(root.CacheDir(mainRoot)); err != nil {
		t.Fatal(err)
	}

	waitDone(t, watchServer(t, client.serverDir, time.Hour), 5*time.Second)

	if runs(client.serverDir) {
		t.Fatal("the server runs with no worktree")
	}
}
