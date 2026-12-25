// Command kotlin-lsp-android connects an LSP client to one shared kotlin-lsp server per Gradle
// root. It ignores arguments such as --stdio, except the subcommands variant, restart, warmup,
// download, watch, and script-model.
package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	initscript "github.com/AlexKrupa/kotlin-lsp-android/gradle"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/download"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/properties"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/proxy"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/reimport"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/scriptmodel"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/seed"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/server"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/sources"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/variant"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/warmup"
)

// serverClosedExitCode tells the Neovim plugin to start the client again.
const serverClosedExitCode = 3

// The first import after a kotlin-lsp update builds the index again, which takes minutes.
const warmupReadyTimeout = 30 * time.Minute

func main() {
	err := run()
	if err == nil {
		return
	}
	fmt.Fprintf(os.Stderr, "kotlin-lsp-android: %v\n", err)
	if errors.Is(err, proxy.ErrServerClosed) {
		os.Exit(serverClosedExitCode)
	}
	os.Exit(1)
}

func run() error {
	if len(os.Args) == 3 && os.Args[1] == "download" {
		return download.Run(os.Args[2])
	}
	if len(os.Args) == 4 && os.Args[1] == "watch" {
		idleStop, err := time.ParseDuration(os.Args[3])
		if err != nil {
			return fmt.Errorf("watch idle stop: %w", err)
		}
		return server.Watch(os.Args[2], idleStop)
	}
	if len(os.Args) == 2 && os.Args[1] == "restart" {
		return runRestart()
	}
	if len(os.Args) > 1 && os.Args[1] == "variant" {
		rootPath, err := findRoot()
		if err != nil {
			return err
		}
		return runVariant(rootPath, root.CacheDir(rootPath), os.Args[2:])
	}
	if len(os.Args) == 2 && os.Args[1] == "script-model" {
		rootPath, err := findRoot()
		if err != nil {
			return err
		}
		return scriptmodel.Run(rootPath, root.CacheDir(rootPath))
	}
	if len(os.Args) == 2 && os.Args[1] == "warmup" {
		return runWarmup()
	}
	rootPath, err := findRoot()
	if err != nil {
		return err
	}
	conn, projects, err := startServer(rootPath)
	if err != nil {
		// Without this message, an LSP client shows only the exit code.
		if writeErr := lsp.WriteErrorMessage(os.Stdout, fmt.Sprintf("kotlin-lsp-android: %v", err)); writeErr != nil {
			fmt.Fprintf(os.Stderr, "kotlin-lsp-android: %v\n", writeErr)
		}
		return err
	}
	cacheDir := root.CacheDir(rootPath)
	failures := make(chan struct{}, 1)
	go reimport.Run(rootPath, sources.WorkspaceFile(cacheDir), failures)
	return proxy.Run(os.Stdin, os.Stdout, conn, rootPath, projects, failures, func() error { return server.CheckWatcher(cacheDir) })
}

// The clients start the new servers.
func runRestart() error {
	stoppedRoots, err := server.StopAll(root.CacheRoot())
	for _, rootPath := range stoppedRoots {
		fmt.Printf("stopped the server of %s\n", rootPath)
	}
	if len(stoppedRoots) == 0 && err == nil {
		fmt.Println("no server runs")
	}
	return err
}

func findRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("get working directory: %w", err)
	}
	return root.Find(dir)
}

// A warm-up of a new clone or of a running server only adds a full Gradle import. A new worktree
// gets the caches of its main worktree, so its warm-up needs no full import.
func runWarmup() error {
	rootPath, err := findRoot()
	if err != nil {
		return err
	}
	cacheDir := root.CacheDir(rootPath)
	if server.Runs(cacheDir) {
		return nil
	}
	if _, err := os.Stat(cacheDir); err != nil {
		if _, found := seed.MainCache(rootPath); !found {
			return nil
		}
	}
	lock, err := warmup.Lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	// A client can start the server during the wait for the lock.
	if server.Runs(cacheDir) {
		return nil
	}
	conn, projects, err := startServer(rootPath)
	if err != nil {
		return err
	}
	return warmup.Run(conn, rootPath, projects, warmupReadyTimeout, func() error { return server.CheckWatcher(cacheDir) })
}

func startServer(rootPath string) (net.Conn, []lsp.Project, error) {
	cacheDir := root.CacheDir(rootPath)
	scriptPath, err := initscript.Write(cacheDir)
	if err != nil {
		return nil, nil, err
	}
	read, err := properties.Read(rootPath)
	if err != nil {
		return nil, nil, err
	}
	env := server.Env(cacheDir, scriptPath, read)
	var seeded seed.Result
	prepare := func() {
		if sources.Exists(cacheDir) {
			return
		}
		seeded = seed.Run(rootPath, cacheDir, env)
		if seeded.CacheComplete {
			return
		}
		// If this run fails, the server starts without library sources.
		if err := sources.Prepare(rootPath, scriptPath, env); err != nil {
			fmt.Fprintf(os.Stderr, "kotlin-lsp-android: library sources: %v\n", err)
		}
	}
	conn, err := server.Ensure(rootPath, cacheDir, env, prepare)
	if err != nil && seeded.ClonedIndex != "" {
		// A clone of a database in the middle of a compaction can miss a file, and then the server
		// exits at the open.
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: seed: start failed with the cloned index, starting with an empty index: %v\n", err)
		if removeErr := os.RemoveAll(seeded.ClonedIndex); removeErr != nil {
			return nil, nil, errors.Join(err, removeErr)
		}
		conn, err = server.Ensure(rootPath, cacheDir, env, prepare)
	}
	if err != nil {
		return nil, nil, err
	}
	if err := server.StartWatch(cacheDir, read.IdleStop); err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: idle stop: %v\n", err)
	}
	if err := download.Start(cacheDir); err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: download sources: %v\n", err)
	}
	return conn, sources.Projects(rootPath, cacheDir), nil
}

func runVariant(rootPath, cacheDir string, args []string) error {
	switch {
	case len(args) == 1 && args[0] == "list":
		names, err := variant.List(cacheDir)
		if err != nil {
			return err
		}
		for _, name := range names {
			fmt.Println(name)
		}
		return nil
	case len(args) == 2 && args[0] == "set":
		return variant.Set(rootPath, cacheDir, args[1])
	default:
		return fmt.Errorf("usage: %s variant list | variant set <name>", filepath.Base(os.Args[0]))
	}
}
