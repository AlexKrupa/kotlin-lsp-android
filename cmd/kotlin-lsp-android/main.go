// Command kotlin-lsp-android connects an LSP client to one shared kotlin-lsp server per git repo. It
// ignores arguments such as --stdio, except the subcommands variant, restart, warmup, download, watch,
// and script-model.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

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
	return serve(rootPath, os.Stdin, os.Stdout)
}

func serve(rootPath string, clientIn io.Reader, clientOut io.Writer) error {
	client, workspace, err := connect(rootPath)
	if err != nil {
		// Without this message, an LSP client shows only the exit code.
		if writeErr := lsp.WriteErrorMessage(clientOut, fmt.Sprintf("kotlin-lsp-android: %v", err)); writeErr != nil {
			fmt.Fprintf(os.Stderr, "kotlin-lsp-android: %v\n", writeErr)
		}
		return err
	}
	failures := make(chan struct{}, 1)
	go reimport.Run(rootPath, sources.WorkspaceFile(root.CacheDir(rootPath)), failures)
	return proxy.Run(clientIn, clientOut, importingClient{client, rootPath, failures}, workspace)
}

type importingClient struct {
	*server.Client
	rootPath string
	failures chan<- struct{}
}

func (client importingClient) Imported(failed bool) {
	client.Client.Imported(failed)
	if !failed {
		go client.useNewFiles()
		return
	}
	select {
	case client.failures <- struct{}{}:
	default:
	}
}

func (client importingClient) useNewFiles() {
	if !client.WaitForIndexing() {
		return
	}
	if err := client.UseNewLibraries(); err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: use the new libraries: %v\n", err)
	}
	if err := variant.Refresh(client.rootPath); err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: select the variants: %v\n", err)
	}
}

// The clients start the new servers.
func runRestart() error {
	stoppedRoots, err := server.StopAll(root.CacheRoot())
	for _, roots := range stoppedRoots {
		if len(roots) == 0 {
			fmt.Println("stopped a server with no known worktree")
			continue
		}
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

// A warm-up of a new clone or of an open worktree only adds a full Gradle import. A new worktree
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
	// A client can open the worktree during the wait for the lock.
	if server.Opened(cacheDir) {
		return nil
	}
	client, workspace, err := connect(rootPath)
	if err != nil {
		return err
	}
	if err := warmup.Run(client, workspace); err != nil {
		return err
	}
	return variant.Refresh(rootPath)
}

func connect(rootPath string) (*server.Client, lsp.Workspace, error) {
	read, err := properties.Read(rootPath)
	if err != nil {
		return nil, lsp.Workspace{}, err
	}
	worktree, err := server.OpenWorktree(rootPath)
	if err != nil {
		return nil, lsp.Workspace{}, err
	}
	defer worktree.Close()
	cacheDir := worktree.CacheDir
	clonedIndex := ""
	if !server.Opened(cacheDir) {
		clonedIndex = prepare(worktree, read)
	} else if sources.AllVariantsChanged(cacheDir, read) {
		// After an import, variant.Refresh replaces a missing or old selection.
		if err := sources.Prepare(rootPath, cacheDir, read); err != nil {
			fmt.Fprintf(os.Stderr, "kotlin-lsp-android: library sources: %v\n", err)
		}
	}
	client, err := worktree.Connect(read)
	if err != nil && clonedIndex != "" {
		// A clone of a database in the middle of a compaction can miss a file, and then the server
		// exits at the open.
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: seed: start failed with the cloned index, starting with an empty index: %v\n", err)
		if removeErr := os.RemoveAll(clonedIndex); removeErr != nil {
			return nil, lsp.Workspace{}, errors.Join(err, removeErr)
		}
		client, err = worktree.Connect(read)
	}
	if err != nil {
		return nil, lsp.Workspace{}, err
	}
	if err := client.StartWatch(); err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: idle stop: %v\n", err)
	}
	if err := download.Start(cacheDir); err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: download sources: %v\n", err)
	}
	return client, lsp.Workspace{
		Root: rootPath,
		// Under the lock of the worktree: a later variant has no R classes yet.
		Projects:    sources.Projects(rootPath, cacheDir, read),
		IndexSource: seed.IndexSource(rootPath, cacheDir, client),
	}, nil
}

// prepare makes the files that the first import of the worktree reads. It returns the index folder
// that it filled with a clone, or "".
func prepare(worktree *server.Worktree, read properties.Properties) (clonedIndex string) {
	copied := !sources.Exists(worktree.CacheDir) && seed.CopyCache(worktree.Root, worktree.CacheDir)
	// If this run fails, the server starts without library sources.
	if err := sources.PrepareMissing(worktree.Root, worktree.CacheDir, read); err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: library sources: %v\n", err)
	}
	// A shared server copies the index itself, see lsp.Workspace.
	if !copied || read.SharedServer {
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
