// Command kotlin-lsp-android connects an LSP client to one shared kotlin-lsp server per Gradle
// root. It ignores arguments such as --stdio, except the subcommands variant, restart, warmup,
// download, watch, and script-model.
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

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
	if len(os.Args) == 3 && os.Args[1] == "watch" {
		return server.Watch(os.Args[2])
	}
	if len(os.Args) == 2 && os.Args[1] == "restart" {
		return runRestart()
	}
	if len(os.Args) > 1 && os.Args[1] == "variant" {
		rootPath, err := findRoot()
		if err != nil {
			return err
		}
		return runVariant(rootPath, os.Args[2:])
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
	client, projects, err := connect(rootPath)
	if err != nil {
		// Without this message, an LSP client shows only the exit code.
		if writeErr := lsp.WriteErrorMessage(os.Stdout, fmt.Sprintf("kotlin-lsp-android: %v", err)); writeErr != nil {
			fmt.Fprintf(os.Stderr, "kotlin-lsp-android: %v\n", writeErr)
		}
		return err
	}
	failures := make(chan struct{}, 1)
	go reimport.Run(rootPath, sources.WorkspaceFile(root.CacheDir(rootPath)), failures)
	return proxy.Run(os.Stdin, os.Stdout, client, rootPath, projects, failures, client.Initialized)
}

// The clients start the new servers.
func runRestart() error {
	stoppedRoots, err := server.StopAll(root.CacheRoot())
	for _, roots := range stoppedRoots {
		fmt.Printf("stopped the server of %s\n", strings.Join(roots, ", "))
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
	if server.Opened(cacheDir) {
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
	if server.Opened(cacheDir) {
		return nil
	}
	client, projects, err := connect(rootPath)
	if err != nil {
		return err
	}
	return warmup.Run(client, rootPath, projects, warmupReadyTimeout, client.Initialized)
}

// connect returns a client of the server and the projects for its initialize request.
func connect(rootPath string) (*server.Client, []lsp.Project, error) {
	read, err := properties.Read(rootPath)
	if err != nil {
		return nil, nil, err
	}
	worktree, err := server.OpenWorktree(rootPath)
	if err != nil {
		return nil, nil, err
	}
	defer worktree.Close()
	cacheDir := worktree.CacheDir
	clonedIndex := ""
	if !server.Opened(cacheDir) {
		clonedIndex = prepare(worktree, read)
	}
	client, err := worktree.Connect(read)
	if err != nil && clonedIndex != "" {
		// A clone of a database in the middle of a compaction can miss a file, and then the server
		// exits at the open.
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: seed: start failed with the cloned index, starting with an empty index: %v\n", err)
		if removeErr := os.RemoveAll(clonedIndex); removeErr != nil {
			return nil, nil, errors.Join(err, removeErr)
		}
		client, err = worktree.Connect(read)
	}
	if err != nil {
		return nil, nil, err
	}
	if err := client.StartWatch(); err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: idle stop: %v\n", err)
	}
	if err := download.Start(cacheDir); err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: download sources: %v\n", err)
	}
	// Under the lock of the worktree: a later variant has no R jars yet.
	return client, sources.Projects(rootPath, cacheDir, read.JavaHome), nil
}

// prepare makes the files that the first import of the worktree reads. It returns the index folder
// that it filled with a clone, or "".
func prepare(worktree *server.Worktree, read properties.Properties) (clonedIndex string) {
	copied := !sources.Exists(worktree.CacheDir) && seed.CopyCache(worktree.Root, worktree.CacheDir)
	// If this run fails, the server starts without library sources.
	if err := sources.PrepareMissing(worktree.Root, worktree.CacheDir, read.JavaHome); err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: library sources: %v\n", err)
	}
	if !copied {
		return ""
	}
	return seed.CloneIndex(worktree, read)
}

func runVariant(rootPath string, args []string) error {
	switch {
	case len(args) == 1 && args[0] == "list":
		names, err := variant.List(root.CacheDir(rootPath))
		if err != nil {
			return err
		}
		for _, name := range names {
			fmt.Println(name)
		}
		return nil
	case len(args) == 2 && args[0] == "set":
		return variant.Set(rootPath, args[1])
	default:
		return fmt.Errorf("usage: %s variant list | variant set <name>", filepath.Base(os.Args[0]))
	}
}
