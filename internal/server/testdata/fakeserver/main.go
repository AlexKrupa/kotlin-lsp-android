// Command fakeserver is a stand-in for kotlin-lsp in tests. It accepts the server arguments of
// Worktree.Connect, answers an initialize request, and echoes each other LSP message back to its
// sender.
//
// It answers the initialized notification like kotlin-lsp. The first client of a root, and a client
// with other projects than the last one, start an import. The end of the import goes only to the
// client of the root that is connected for the longest time. The import fails if the root has a file
// `fail-import`. Each client gets the ready notification: the first client of a root after its import,
// each other client at once.
//
// In the --system-path folder, it adds one line to `starts` for each start, writes its environment to
// `env`, and adds each initialize request as one line to `initializes`. With FAKE_SERVER_SILENT set,
// it never listens. With FAKE_SERVER_SLOW_STOP set, it closes its connections at SIGTERM and ends 1 s
// later. With FAKE_SERVER_WATCHER_FAILURE set, it prints the file watcher failure of
// kotlin-lsp to stdout before each initialize response. The response has the index folder
// `workspaces/<name of the root>` in the --system-path folder, unless FAKE_SERVER_NO_INDEX is set.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
)

func main() {
	socket := flag.String("socket", "", "address to listen on")
	portFile := flag.String("port-file", "", "file for the bound port")
	systemPath := flag.String("system-path", "", "folder for the test records")
	flag.Bool("multi-client", false, "ignored")
	flag.String("log-category", "", "ignored")
	flag.Parse()

	appendLine(filepath.Join(*systemPath, "starts"), "start")
	if err := os.WriteFile(filepath.Join(*systemPath, "env"), []byte(strings.Join(os.Environ(), "\n")), 0o644); err != nil {
		log.Fatal(err)
	}

	if os.Getenv("FAKE_SERVER_SILENT") != "" {
		time.Sleep(time.Hour)
		return
	}
	listener, err := net.Listen("tcp", *socket)
	if err != nil {
		log.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	// The format of kotlin-lsp 271: the port, the process ID, and the build.
	content := fmt.Sprintf("%s\n%d\nILS-271.2085.0\n", port, os.Getpid())
	if err := os.WriteFile(*portFile, []byte(content), 0o644); err != nil {
		log.Fatal(err)
	}
	if os.Getenv("FAKE_SERVER_SLOW_STOP") != "" {
		go stopSlowly(listener)
	}
	for {
		conn, err := listener.Accept()
		if errors.Is(err, net.ErrClosed) {
			select {}
		}
		if err != nil {
			log.Fatal(err)
		}
		go echo(conn, *systemPath)
	}
}

func stopSlowly(listener net.Listener) {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM)
	<-stop
	listener.Close()
	workspacesLock.Lock()
	for _, conn := range connections {
		conn.Close()
	}
	workspacesLock.Unlock()
	time.Sleep(time.Second)
	os.Exit(0)
}

const importTime = 200 * time.Millisecond

type workspace struct {
	clients  []net.Conn
	projects string
}

var (
	workspacesLock sync.Mutex
	workspaces     = map[string]*workspace{}
	connections    []net.Conn
)

// join returns whether conn is the only client of the root, and whether its projects are new.
func join(conn net.Conn, rootPath, projects string) (first, changed bool) {
	workspacesLock.Lock()
	defer workspacesLock.Unlock()
	if workspaces[rootPath] == nil {
		workspaces[rootPath] = &workspace{}
	}
	opened := workspaces[rootPath]
	first, changed = len(opened.clients) == 0, opened.projects != projects
	opened.clients, opened.projects = append(opened.clients, conn), projects
	return first, changed
}

func leave(conn net.Conn) {
	workspacesLock.Lock()
	defer workspacesLock.Unlock()
	for _, opened := range workspaces {
		opened.clients = slices.DeleteFunc(opened.clients, func(client net.Conn) bool { return client == conn })
	}
}

func importRoot(rootPath string) {
	time.Sleep(importTime)
	status := "SUCCESS"
	if _, err := os.Stat(filepath.Join(rootPath, "fail-import")); err == nil {
		status = "FAILED"
	}
	workspacesLock.Lock()
	defer workspacesLock.Unlock()
	if clients := workspaces[rootPath].clients; len(clients) > 0 {
		_ = lsp.WriteMessage(clients[0], fmt.Appendf(nil,
			`{"jsonrpc":"2.0","method":"intellij/workspaceImportState","params":{"phase":"FINISHED","folders":[{"tool":"gradle","status":%q}]}}`, status))
	}
}

func echo(conn net.Conn, systemPath string) {
	defer conn.Close()
	defer leave(conn)
	workspacesLock.Lock()
	connections = append(connections, conn)
	workspacesLock.Unlock()
	reader := bufio.NewReader(conn)
	var request initializeRequest
	for {
		body, err := lsp.ReadMessage(reader)
		if err != nil {
			return
		}
		if strings.Contains(string(body), `"method":"initialized"`) {
			first, changed := join(conn, request.Params.RootPath, string(request.Params.InitializationOptions.Projects))
			if first {
				importRoot(request.Params.RootPath)
			} else if changed {
				go importRoot(request.Params.RootPath)
			}
			body = []byte(`{"jsonrpc":"2.0","method":"intellij/ready-for-test","params":{}}`)
		}
		if strings.Contains(string(body), `"method":"initialize"`) {
			if err := json.Unmarshal(body, &request); err != nil {
				log.Fatal(err)
			}
			body = initialize(systemPath, body, request)
		}
		if err := lsp.WriteMessage(conn, body); err != nil {
			return
		}
	}
}

type initializeRequest struct {
	ID     json.RawMessage `json:"id"`
	Params struct {
		RootPath              string `json:"rootPath"`
		InitializationOptions struct {
			Projects json.RawMessage `json:"projects"`
		} `json:"initializationOptions"`
	} `json:"params"`
}

func initialize(systemPath string, body []byte, request initializeRequest) []byte {
	appendLine(filepath.Join(systemPath, "initializes"), string(body))
	if os.Getenv("FAKE_SERVER_WATCHER_FAILURE") != "" {
		fmt.Println("com.jetbrains.analyzer.filewatcher.FileWatcherException: Ought to always succeed")
	}
	experimental := map[string]string{}
	if os.Getenv("FAKE_SERVER_NO_INDEX") == "" {
		indexPath := filepath.Join(systemPath, "workspaces", filepath.Base(request.Params.RootPath), "index", "kotlin-server")
		if err := os.MkdirAll(indexPath, 0o755); err != nil {
			log.Fatal(err)
		}
		experimental["indexDir"] = indexPath
	}
	response, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      request.ID,
		"result": map[string]any{
			"capabilities": map[string]any{"experimental": experimental},
			"serverInfo":   map[string]any{"version": "ILS-271.2085.0"},
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	return response
}

func appendLine(path, line string) {
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		log.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString(line + "\n"); err != nil {
		log.Fatal(err)
	}
}
