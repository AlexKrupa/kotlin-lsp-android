// Command fakeserver is a stand-in for kotlin-lsp in tests. It accepts the server arguments of
// server.Ensure and echoes each LSP message back to its sender.
//
// In the --system-path folder, it adds one line to `starts` for each start and writes its
// environment to `env`. With FAKE_SERVER_SILENT set, it never listens. With
// FAKE_SERVER_WATCHER_FAILURE set, it prints the file watcher failure of kotlin-lsp to stdout at
// each initialize request, before the echo. At each initialize request, it also creates the index
// folder `workspaces/key/index/kotlin-server` in the --system-path folder and prints its index line,
// unless FAKE_SERVER_NO_INDEX is set.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strings"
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

	starts, err := os.OpenFile(filepath.Join(*systemPath, "starts"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		log.Fatal(err)
	}
	if _, err := starts.WriteString("start\n"); err != nil {
		log.Fatal(err)
	}
	starts.Close()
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
	for {
		conn, err := listener.Accept()
		if err != nil {
			log.Fatal(err)
		}
		go echo(conn, *systemPath)
	}
}

func echo(conn net.Conn, systemPath string) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	for {
		body, err := lsp.ReadMessage(reader)
		if err != nil {
			return
		}
		if strings.Contains(string(body), `"method":"initialize"`) {
			initialize(systemPath)
		}
		if err := lsp.WriteMessage(conn, body); err != nil {
			return
		}
	}
}

// The watcher failure comes first, so that a test sees it at the poll that finds the index line.
func initialize(systemPath string) {
	if os.Getenv("FAKE_SERVER_WATCHER_FAILURE") != "" {
		fmt.Println("com.jetbrains.analyzer.filewatcher.FileWatcherException: Ought to always succeed")
	}
	if os.Getenv("FAKE_SERVER_NO_INDEX") != "" {
		return
	}
	indexPath := filepath.Join(systemPath, "workspaces", "key", "index", "kotlin-server")
	if err := os.MkdirAll(indexPath, 0o755); err != nil {
		log.Fatal(err)
	}
	fmt.Println("2026-11-28 00:00:00,000 [    1]   INFO - #c.i.l.s.w.LsWorkspaceKt - Index directory: " + indexPath)
}
