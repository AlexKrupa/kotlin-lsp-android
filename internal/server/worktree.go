package server

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lockfile"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/properties"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
)

// The records in the cache folder of a worktree.
const (
	// The root path, for the removal of stale caches.
	rootFileName = "root"
	// The key and the process ID of the server that the last client connected to.
	serverFileName = "server"
	// The index folder of kotlin-lsp for the root.
	indexFileName = "index"
)

// Worktree is the locked cache folder of a Gradle root. While it is open, no other process runs
// Gradle for the root, changes its variant, or connects a client of the root.
type Worktree struct {
	Root     string
	CacheDir string
	lock     *os.File
}

// OpenWorktree waits for the lock of the root. It also stops a server of an older binary.
func OpenWorktree(rootPath string) (*Worktree, error) {
	cacheDir := root.CacheDir(rootPath)
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil, fmt.Errorf("create cache folder %s: %w", cacheDir, err)
	}
	lock, err := lockFolder(cacheDir)
	if err != nil {
		return nil, err
	}
	err = errors.Join(writeRecord(cacheDir, rootFileName, rootPath), migrateLegacy(cacheDir))
	if err != nil {
		lock.Close()
		return nil, err
	}
	return &Worktree{Root: rootPath, CacheDir: cacheDir, lock: lock}, nil
}

func (worktree *Worktree) Close() error {
	return worktree.lock.Close()
}

func (worktree *Worktree) serverDir() string {
	return root.ServerDir(worktree.Root)
}

// Connect connects a client to the server of the worktree. If the server does not run, Connect
// starts it.
func (worktree *Worktree) Connect(read properties.Properties) (*Client, error) {
	starts, err := lockServerStarts(root.CacheRoot(), syscall.LOCK_SH)
	if err != nil {
		return nil, err
	}
	client, err := worktree.connect(read)
	if err != nil {
		starts.Close()
		return nil, fmt.Errorf("server for %s: %w", worktree.Root, err)
	}
	client.starts = starts
	return client, nil
}

func (worktree *Worktree) connect(read properties.Properties) (*Client, error) {
	serverDir := worktree.serverDir()
	if err := os.MkdirAll(serverDir, 0o755); err != nil {
		return nil, fmt.Errorf("create server folder %s: %w", serverDir, err)
	}
	// Clients that start at the same time share one server. The watch process cannot stop the server
	// before the client has its lock.
	lock, err := lockFolder(serverDir)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	conn, err := connect(serverDir)
	if err != nil {
		conn, err = start(serverDir, read)
	}
	if err != nil {
		return nil, err
	}
	clients, err := worktree.join(serverDir)
	if err != nil {
		conn.Close()
		return nil, err
	}
	return &Client{Conn: conn, cacheDir: worktree.CacheDir, serverDir: serverDir, clients: clients}, nil
}

func (worktree *Worktree) join(serverDir string) (clients *os.File, err error) {
	pid, err := readPID(serverDir)
	if err != nil {
		return nil, err
	}
	if err := writeRecord(worktree.CacheDir, serverFileName, fmt.Sprintf("%s %d", filepath.Base(serverDir), pid)); err != nil {
		return nil, err
	}
	return lockClients(serverDir, syscall.LOCK_SH)
}

// StopServer stops the server of the worktree if it runs.
func (worktree *Worktree) StopServer() error {
	return stop(worktree.serverDir())
}

// Client is a connection to a server. It holds a shared lock on the clients file of the server until
// it closes or the process ends, so that Watch sees each connected client.
type Client struct {
	net.Conn
	cacheDir  string
	serverDir string
	clients   *os.File
	starts    *os.File
}

// Initialized takes the initialize response of the server. It returns an error if the server cannot
// watch files.
func (client *Client) Initialized(response []byte) error {
	indexDir, found := lsp.IndexDir(response)
	if !found {
		// The starts lock stays, so that no process removes the index as unused.
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: no index folder in the initialize response: %.1000s\n", response)
		return checkWatcher(client.serverDir)
	}
	if err := writeRecord(client.cacheDir, indexFileName, indexDir); err != nil {
		return err
	}
	client.starts.Close()
	return checkWatcher(client.serverDir)
}

func (client *Client) Close() error {
	// Initialized can have closed it.
	client.starts.Close()
	return errors.Join(client.Conn.Close(), client.clients.Close())
}

// StartWatch starts Watch for the server in a background process that outlives the client.
func (client *Client) StartWatch() error {
	return startWatch(client.serverDir)
}

// Opened reports whether a client of the worktree connected to the server that runs now.
func Opened(cacheDir string) bool {
	serverDir, pid, found := recordedServer(cacheDir)
	return found && runningPID(serverDir, pidFileName) == pid
}

func recordedServer(cacheDir string) (serverDir string, pid int, found bool) {
	content, err := os.ReadFile(filepath.Join(cacheDir, serverFileName))
	if err != nil {
		return "", 0, false
	}
	key, pidText, _ := strings.Cut(string(content), " ")
	pid, err = strconv.Atoi(pidText)
	if err != nil {
		return "", 0, false
	}
	return filepath.Join(filepath.Dir(cacheDir), root.ServersName, key), pid, true
}

// RecordedIndexDir returns the index folder of the worktree.
func RecordedIndexDir(cacheDir string) (string, bool) {
	content, err := os.ReadFile(filepath.Join(cacheDir, indexFileName))
	if err != nil || len(content) == 0 {
		return legacyIndexDir(cacheDir)
	}
	return string(content), true
}

// worktreesOf returns the cache folders of the worktrees whose last client used the server.
func worktreesOf(serverDir string) []string {
	cacheDirs, _ := filepath.Glob(filepath.Join(filepath.Dir(filepath.Dir(serverDir)), "*", serverFileName))
	var result []string
	for _, path := range cacheDirs {
		cacheDir := filepath.Dir(path)
		if recorded, _, found := recordedServer(cacheDir); found && recorded == serverDir {
			result = append(result, cacheDir)
		}
	}
	return result
}

// writeRecord keeps a file with the same content, so that a client start writes no file.
func writeRecord(cacheDir, name, content string) error {
	path := filepath.Join(cacheDir, name)
	if existing, err := os.ReadFile(path); err == nil && string(existing) == content {
		return nil
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// lockFolder waits for the lock of a worktree folder or of a server folder.
func lockFolder(dir string) (*os.File, error) {
	return lockfile.Lock(filepath.Join(dir, "lock"), syscall.LOCK_EX)
}

func lockClients(serverDir string, how int) (*os.File, error) {
	return lockfile.Lock(filepath.Join(serverDir, "clients"), how)
}

// lockServerStarts is the lock between the clients and the removal of unused folders. Each client
// holds it shared until the record of its index folder exists. The removal holds it exclusive.
func lockServerStarts(cacheRoot string, how int) (*os.File, error) {
	return lockfile.Lock(filepath.Join(cacheRoot, "starts.lock"), how)
}
