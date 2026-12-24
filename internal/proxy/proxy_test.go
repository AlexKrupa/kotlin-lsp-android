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
	"strings"
	"testing"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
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

func noCheck() error { return nil }

func TestProxyRewritesInitializeAndCopiesBothWays(t *testing.T) {
	cacheDir := t.TempDir()
	conn, err := server.Ensure(os.TempDir(), cacheDir, os.Environ(), func() {})
	if err != nil {
		t.Fatalf("Ensure returned error: %v", err)
	}
	t.Cleanup(func() {
		if err := server.Stop(cacheDir); err != nil {
			t.Error(err)
		}
	})
	clientIn, toProxy := io.Pipe()
	fromProxy, clientOut := io.Pipe()
	projects := []lsp.Project{{Type: "gradle", Path: "file:///project"}}
	result := make(chan error, 1)
	go func() {
		result <- Run(clientIn, clientOut, conn, "/project", projects, make(chan struct{}, 1), noCheck)
	}()
	replies := bufio.NewReader(fromProxy)

	initialize := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`
	if err := lsp.WriteMessage(toProxy, []byte(initialize)); err != nil {
		t.Fatalf("write initialize: %v", err)
	}
	initializeReply, err := lsp.ReadMessage(replies)
	if err != nil {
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

	var reply struct {
		Params struct {
			RootPath              string `json:"rootPath"`
			InitializationOptions struct {
				Projects []lsp.Project `json:"projects"`
			} `json:"initializationOptions"`
		} `json:"params"`
	}
	if err := json.Unmarshal(initializeReply, &reply); err != nil {
		t.Fatalf("invalid initialize reply %s: %v", initializeReply, err)
	}
	if got := reply.Params.InitializationOptions.Projects; len(got) != 1 || got[0] != projects[0] {
		t.Fatalf("projects = %v, want %v", got, projects)
	}
	if got := reply.Params.RootPath; got != "/project" {
		t.Fatalf("rootPath = %q, want /project", got)
	}
	if string(didOpenReply) != didOpen {
		t.Fatalf("didOpen reply = %s, want %s", didOpenReply, didOpen)
	}
	if err := <-result; err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
}

func TestProxyReportsServerClose(t *testing.T) {
	cacheDir := t.TempDir()
	conn, err := server.Ensure(os.TempDir(), cacheDir, os.Environ(), func() {})
	if err != nil {
		t.Fatalf("Ensure returned error: %v", err)
	}
	clientIn, toProxy := io.Pipe()
	defer toProxy.Close()
	result := make(chan error, 1)
	go func() { result <- Run(clientIn, io.Discard, conn, "/project", nil, make(chan struct{}, 1), noCheck) }()

	if err := server.Stop(cacheDir); err != nil {
		t.Fatalf("Stop returned error: %v", err)
	}

	if err := <-result; !errors.Is(err, ErrServerClosed) {
		t.Fatalf("Run returned %v, want ErrServerClosed", err)
	}
}

func TestProxySignalsFailedImportAndCopiesMessage(t *testing.T) {
	cacheDir := t.TempDir()
	conn, err := server.Ensure(os.TempDir(), cacheDir, os.Environ(), func() {})
	if err != nil {
		t.Fatalf("Ensure returned error: %v", err)
	}
	t.Cleanup(func() {
		if err := server.Stop(cacheDir); err != nil {
			t.Error(err)
		}
	})
	clientIn, toProxy := io.Pipe()
	fromProxy, clientOut := io.Pipe()
	failures := make(chan struct{}, 1)
	go func() { _ = Run(clientIn, clientOut, conn, "/project", nil, failures, noCheck) }()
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
	case <-failures:
	default:
		t.Fatal("no failure signal after the import error message")
	}
}

func TestProxyStopsAfterFailedCheck(t *testing.T) {
	cacheDir := t.TempDir()
	conn, err := server.Ensure(os.TempDir(), cacheDir, os.Environ(), func() {})
	if err != nil {
		t.Fatalf("Ensure returned error: %v", err)
	}
	t.Cleanup(func() {
		if err := server.Stop(cacheDir); err != nil {
			t.Error(err)
		}
	})
	clientIn, toProxy := io.Pipe()
	defer toProxy.Close()
	fromProxy, clientOut := io.Pipe()
	result := make(chan error, 1)
	check := func() error { return errors.New("watcher") }
	go func() { result <- Run(clientIn, clientOut, conn, "/project", nil, make(chan struct{}, 1), check) }()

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
