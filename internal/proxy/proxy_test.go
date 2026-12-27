package proxy

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/properties"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/server"
)

func TestMain(m *testing.M) {
	binDir, err := os.MkdirTemp("", "fakeserver")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	binary := filepath.Join(binDir, "fakeserver")
	build := exec.Command("go", "build", "-o", binary, "../server/testdata/fakeserver")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "build fake server:", err)
		os.Exit(1)
	}
	os.Setenv("KOTLIN_LSP_SERVER", binary)
	code := m.Run()
	os.RemoveAll(binDir)
	os.Exit(code)
}

func noCheck([]byte) error { return nil }

func noImport(bool) {}

// connect returns a client of a fake server in a new cache root, and the root of the client.
func connect(t *testing.T) (client *server.Client, rootPath string) {
	t.Helper()
	cacheRoot := t.TempDir()
	t.Setenv("KOTLIN_LSP_CACHE", cacheRoot)
	t.Cleanup(func() {
		if _, err := server.StopAll(cacheRoot); err != nil {
			t.Error(err)
		}
	})
	rootPath = t.TempDir()
	worktree, err := server.OpenWorktree(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer worktree.Close()
	client, err = worktree.Connect(properties.Properties{})
	if err != nil {
		t.Fatal(err)
	}
	return client, rootPath
}

func TestProxyRewritesInitializeAndCopiesBothWays(t *testing.T) {
	conn, rootPath := connect(t)
	clientIn, toProxy := io.Pipe()
	fromProxy, clientOut := io.Pipe()
	projects := []lsp.Project{{Type: "gradle", Path: "file:///project", Env: map[string]string{"LSP_ANDROID_VARIANT": "debug"}}}
	result := make(chan error, 1)
	go func() {
		result <- Run(clientIn, clientOut, conn, lsp.Workspace{Root: rootPath, Projects: projects}, noCheck, noImport)
	}()
	replies := bufio.NewReader(fromProxy)

	initialize := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`
	if err := lsp.WriteMessage(toProxy, []byte(initialize)); err != nil {
		t.Fatalf("write initialize: %v", err)
	}
	if _, err := lsp.ReadMessage(replies); err != nil {
		t.Fatalf("read initialize reply: %v", err)
	}
	didOpen := `{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{}}`
	if err := lsp.WriteMessage(toProxy, []byte(didOpen)); err != nil {
		t.Fatalf("write didOpen: %v", err)
	}
	didOpenReply, err := lsp.ReadMessage(replies)
	if err != nil {
		t.Fatalf("read didOpen reply: %v", err)
	}
	toProxy.Close()

	received, err := os.ReadFile(filepath.Join(root.ServerDir(rootPath), "initializes"))
	if err != nil {
		t.Fatal(err)
	}
	var request struct {
		Params struct {
			RootPath              string `json:"rootPath"`
			InitializationOptions struct {
				Projects []lsp.Project `json:"projects"`
			} `json:"initializationOptions"`
		} `json:"params"`
	}
	if err := json.Unmarshal(received, &request); err != nil {
		t.Fatalf("invalid initialize request %s: %v", received, err)
	}
	if got := request.Params.InitializationOptions.Projects; !reflect.DeepEqual(got, projects) {
		t.Fatalf("projects = %v, want %v", got, projects)
	}
	if got := request.Params.RootPath; got != rootPath {
		t.Fatalf("rootPath = %q, want %s", got, rootPath)
	}
	if string(didOpenReply) != didOpen {
		t.Fatalf("didOpen reply = %s, want %s", didOpenReply, didOpen)
	}
	if err := <-result; err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
}

func TestProxyGivesInitializeResponseToClient(t *testing.T) {
	conn, rootPath := connect(t)
	clientIn, toProxy := io.Pipe()
	defer toProxy.Close()
	fromProxy, clientOut := io.Pipe()
	go func() {
		_ = Run(clientIn, clientOut, conn, lsp.Workspace{Root: rootPath}, conn.Initialized, noImport)
	}()

	if err := lsp.WriteMessage(toProxy, []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)); err != nil {
		t.Fatalf("write initialize: %v", err)
	}
	if _, err := lsp.ReadMessage(bufio.NewReader(fromProxy)); err != nil {
		t.Fatalf("read initialize reply: %v", err)
	}

	want := filepath.Join(root.ServerDir(rootPath), "workspaces", filepath.Base(rootPath))
	if got, _ := server.RecordedIndexDir(root.CacheDir(rootPath)); got != want {
		t.Fatalf("recorded index folder = %q, want %s", got, want)
	}
}

func TestProxyReportsServerClose(t *testing.T) {
	conn, rootPath := connect(t)
	clientIn, toProxy := io.Pipe()
	defer toProxy.Close()
	result := make(chan error, 1)
	go func() {
		result <- Run(clientIn, io.Discard, conn, lsp.Workspace{Root: rootPath}, noCheck, noImport)
	}()

	if _, err := server.StopAll(root.CacheRoot()); err != nil {
		t.Fatalf("StopAll returned error: %v", err)
	}

	if err := <-result; !errors.Is(err, ErrServerClosed) {
		t.Fatalf("Run returned %v, want ErrServerClosed", err)
	}
}

func TestProxyReportsServerCloseAfterCrashWithUnreadMessage(t *testing.T) {
	conn, rootPath := connect(t)
	clientIn, toProxy := io.Pipe()
	defer toProxy.Close()
	result := make(chan error, 1)
	go func() {
		result <- Run(clientIn, io.Discard, conn, lsp.Workspace{Root: rootPath}, noCheck, noImport)
	}()
	content, err := os.ReadFile(filepath.Join(root.ServerDir(rootPath), "pid"))
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(content))
	if err != nil {
		t.Fatal(err)
	}

	// The stopped process does not read the message.
	if err := syscall.Kill(pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := lsp.WriteMessage(toProxy, []byte(`{"jsonrpc":"2.0","method":"textDocument/didOpen","params":{}}`)); err != nil {
			t.Fatal(err)
		}
	}
	time.Sleep(100 * time.Millisecond)
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}

	if err := <-result; !errors.Is(err, ErrServerClosed) {
		t.Fatalf("Run returned %v, want ErrServerClosed", err)
	}
}

func TestProxyReportsFailedImportAndCopiesMessage(t *testing.T) {
	conn, rootPath := connect(t)
	clientIn, toProxy := io.Pipe()
	fromProxy, clientOut := io.Pipe()
	imports := make(chan bool, 1)
	go func() {
		_ = Run(clientIn, clientOut, conn, lsp.Workspace{Root: rootPath}, noCheck, func(failed bool) { imports <- failed })
	}()
	replies := bufio.NewReader(fromProxy)
	if err := lsp.WriteMessage(toProxy, []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)); err != nil {
		t.Fatalf("write initialize: %v", err)
	}
	if _, err := lsp.ReadMessage(replies); err != nil {
		t.Fatalf("read initialize reply: %v", err)
	}

	// The fake server sends each client message back.
	failure := `{"jsonrpc":"2.0","method":"intellij/workspaceImportState","params":{"phase":"FINISHED","folders":[{"tool":"gradle","status":"FAILED"}]}}`
	if err := lsp.WriteMessage(toProxy, []byte(failure)); err != nil {
		t.Fatalf("write failure: %v", err)
	}
	reply, err := lsp.ReadMessage(replies)

	if err != nil || string(reply) != failure {
		t.Fatalf("client got %s, %v, want %s", reply, err, failure)
	}
	select {
	case failed := <-imports:
		if !failed {
			t.Fatal("the failed import is reported as successful")
		}
	default:
		t.Fatal("no report after the import error message")
	}
}

func TestProxyStopsAfterFailedCheck(t *testing.T) {
	conn, rootPath := connect(t)
	clientIn, toProxy := io.Pipe()
	defer toProxy.Close()
	fromProxy, clientOut := io.Pipe()
	result := make(chan error, 1)
	check := func([]byte) error { return errors.New("watcher") }
	go func() {
		result <- Run(clientIn, clientOut, conn, lsp.Workspace{Root: rootPath}, check, noImport)
	}()

	if err := lsp.WriteMessage(toProxy, []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)); err != nil {
		t.Fatalf("write initialize: %v", err)
	}
	reply, err := lsp.ReadMessage(bufio.NewReader(fromProxy))

	if err != nil {
		t.Fatalf("read client message: %v", err)
	}
	var message struct {
		Method string `json:"method"`
		Params struct {
			Type    int    `json:"type"`
			Message string `json:"message"`
		} `json:"params"`
	}
	if err := json.Unmarshal(reply, &message); err != nil {
		t.Fatalf("invalid client message %s: %v", reply, err)
	}
	if message.Method != "window/showMessage" || message.Params.Type != 1 || message.Params.Message != "kotlin-lsp-android: watcher" {
		t.Fatalf("client message = %s, want a window/showMessage error with the text kotlin-lsp-android: watcher", reply)
	}
	if err := <-result; err == nil || !strings.Contains(err.Error(), "watcher") {
		t.Fatalf("Run returned %v, want the check error", err)
	}
}
