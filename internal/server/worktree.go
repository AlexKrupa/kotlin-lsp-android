package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/atomicfile"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/environment"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/lockfile"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/properties"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/sources"
)

// The records in the cache folder of a worktree.
const (
	// The root path, for the removal of stale caches.
	rootFileName = "root"
	// The key and the process ID of the server that the last client connected to.
	serverFileName = "server"
	// The key and the process ID of the last server that opened the index only to copy it for another
	// worktree.
	copyServerFileName = "copy-server"
	// The settings of the last client, which it sends in the initialize request.
	settingsFileName = "settings"
	// The index folder of kotlin-lsp for the root.
	indexFileName = "index"
	// The result of the last Gradle import of the server.
	importFileName = "import"
	// The init script sets its time at the end of each run.
	lastImportFileName = "last-import"
	// The lock of the clients. The first client sets its time.
	clientsFileName = "clients"
)

const (
	importSucceeded = "succeeded"
	importFailed    = "failed"
	// The import succeeded, but the init script did not.
	importWithoutScript = "without-script"
)

// Java takes the heap only when it needs it. The 2 GB of Homebrew are for the code of one worktree.
const sharedHeap = "4g"

// Worktree is the locked cache folder of a Gradle root. While it is open, no other process runs
// the separate Gradle tasks for the root, changes its variant, or connects a client of the root.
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
	lock, err := lockFolder(cacheDir, syscall.LOCK_EX)
	if err != nil {
		return nil, err
	}
	err = errors.Join(writeRecord(cacheDir, rootFileName, rootPath), migrateLegacy(cacheDir), useNewLibraries(cacheDir))
	if err != nil {
		lock.Close()
		return nil, err
	}
	return &Worktree{Root: rootPath, CacheDir: cacheDir, lock: lock}, nil
}

// useNewLibraries does nothing for a worktree with a client, because an import can run.
func useNewLibraries(cacheDir string) error {
	clients, err := lockClients(cacheDir, syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return nil
	}
	if err != nil {
		return err
	}
	defer clients.Close()
	return sources.UseNextWorkspace(cacheDir)
}

func (worktree *Worktree) Close() error {
	return worktree.lock.Close()
}

// pickServer returns the folder of the server for the next client of the root. It keeps a running
// server that opened the index of the root, also after a change of `shared-server`. Thus two servers
// never open the same index.
func pickServer(rootPath string, read properties.Properties) string {
	if serverDir, found := indexServer(root.CacheDir(rootPath)); found {
		return serverDir
	}
	if read.SharedServer {
		return root.SharedServerDir(rootPath)
	}
	return root.ServerDir(rootPath)
}

// lockServer locks the server that pickServer gives while the lock is held. A server can stop during
// the wait for its lock.
func (worktree *Worktree) lockServer(read properties.Properties) (serverDir string, lock *os.File, err error) {
	for {
		serverDir = pickServer(worktree.Root, read)
		if err := os.MkdirAll(serverDir, 0o755); err != nil {
			return "", nil, fmt.Errorf("create server folder %s: %w", serverDir, err)
		}
		lock, err := lockFolder(serverDir, syscall.LOCK_EX)
		if err != nil {
			return "", nil, err
		}
		if pickServer(worktree.Root, read) == serverDir {
			return serverDir, lock, nil
		}
		lock.Close()
	}
}

// Connect starts the server if it does not run.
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
	// Clients that start at the same time share one server. The watch process cannot stop the server
	// before the client has its locks.
	serverDir, lock, err := worktree.lockServer(read)
	if err != nil {
		return nil, err
	}
	defer lock.Close()
	conn, err := connect(serverDir)
	if err != nil {
		// A server that does not listen can still have an index open, for example during its stop.
		if _, err := stop(serverDir); err != nil {
			return nil, err
		}
		shared := serverDir != root.ServerDir(worktree.Root)
		if shared && read.Heap == "" && !strings.Contains(os.Getenv("IJ_JAVA_OPTIONS"), "-Xmx") {
			read.Heap = sharedHeap
		}
		conn, err = start(serverDir, read)
	}
	if err != nil {
		return nil, err
	}
	client := &Client{Conn: conn, cacheDir: worktree.CacheDir, serverDir: serverDir}
	if err := client.join(environment.Worktree(worktree.CacheDir, read.JavaHome)); err != nil {
		return nil, errors.Join(err, client.Close())
	}
	return client, nil
}

// Client is a connection to a server. It holds a shared lock on the clients files of the server and of
// the worktree until it closes or the process ends, so that Watch sees each connected client.
type Client struct {
	net.Conn
	// StartsImport means that the settings are different from the settings of the last client of the
	// worktree. kotlin-lsp then starts an import.
	StartsImport  bool
	cacheDir      string
	serverDir     string
	pid           int
	serverVersion string
	// checksScript is false for a server of an older binary, because its init script can be older too.
	checksScript bool
	// gradleStarted means that the server reported the start of a Gradle import, but not its end.
	gradleStarted bool
	// The time of last-import before the next import.
	lastScriptEnd time.Time
	activity      activity
	// The end of the last import whose problems the client read, or the start of the first client.
	lastImportEnd   time.Time
	serverClients   *os.File
	worktreeClients *os.File
	starts          *os.File
}

func (client *Client) join(settings map[string]string) error {
	encoded, err := json.Marshal(settings)
	if err != nil {
		return err
	}
	settingsPath := filepath.Join(client.cacheDir, settingsFileName)
	last, err := os.ReadFile(settingsPath)
	client.StartsImport = err != nil || !bytes.Equal(last, encoded)
	if err := atomicfile.Write(settingsPath, encoded); err != nil {
		return err
	}
	if client.pid, err = readPID(client.serverDir); err != nil {
		return err
	}
	if err := client.recordServer(client.cacheDir, serverFileName); err != nil {
		return err
	}
	if err := atomicfile.Write(filepath.Join(client.serverDir, joinedFileName), nil); err != nil {
		return err
	}
	if client.serverClients, err = lockClients(client.serverDir, syscall.LOCK_SH); err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find own executable: %w", err)
	}
	client.checksScript = modifiedTime(executable).Before(modifiedTime(filepath.Join(client.serverDir, pidFileName)))
	client.lastScriptEnd = client.scriptEnd()
	if client.lastImportEnd, err = client.firstClientStart(); err != nil {
		return err
	}
	client.worktreeClients, err = lockClients(client.cacheDir, syscall.LOCK_SH)
	return err
}

// firstClientStart returns the time when the first of the connected clients of the worktree started.
// kotlin-lsp then starts an import, so an older result says nothing about the current state.
func (client *Client) firstClientStart() (time.Time, error) {
	path := filepath.Join(client.cacheDir, clientsFileName)
	clients, err := lockClients(client.cacheDir, syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return modifiedTime(path), nil
	}
	if err != nil {
		return time.Time{}, err
	}
	now := time.Now()
	return now, errors.Join(os.Chtimes(path, now, now), clients.Close())
}

func (client *Client) scriptEnd() time.Time {
	return modifiedTime(filepath.Join(client.cacheDir, lastImportFileName))
}

func (client *Client) recordServer(cacheDir, name string) error {
	return writeRecord(cacheDir, name, fmt.Sprintf("%s %d", filepath.Base(client.serverDir), client.pid))
}

// Initialized takes the initialize response of the server. If the server cannot watch files,
// Initialized stops it and returns an error.
func (client *Client) Initialized(response []byte) error {
	client.serverVersion = lsp.ServerVersion(response)
	if err := client.recordResponse(response); err != nil {
		return err
	}
	err := checkWatcher(client.serverDir)
	if errors.Is(err, errCannotWatch) {
		return errors.Join(err, client.stopServer())
	}
	return err
}

func (client *Client) recordResponse(response []byte) error {
	indexDir, found := lsp.IndexDir(response)
	if !found {
		// The starts lock stays, so that no process removes the index as unused.
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: no index folder in the initialize response: %.1000s\n", response)
		return nil
	}
	if err := writeRecord(client.cacheDir, indexFileName, indexDir); err != nil {
		return err
	}
	return client.starts.Close()
}

// stopServer does not stop a newer server that another client started in the same folder.
func (client *Client) stopServer() error {
	lock, err := lockFolder(client.serverDir, syscall.LOCK_EX)
	if err != nil {
		return err
	}
	defer lock.Close()
	if pid, err := readPID(client.serverDir); err != nil || pid != client.pid {
		return err
	}
	_, err = stop(client.serverDir)
	return err
}

// ImportStarted takes the start of a Gradle import, for Imported.
func (client *Client) ImportStarted() {
	client.gradleStarted = true
	client.activity.importChanged(false)
}

func (client *Client) ImportCancelled() {
	client.gradleStarted = false
	client.activity.importChanged(false)
}

// Imported saves the result of a Gradle import, because the server tells it to only one client of the
// worktree.
func (client *Client) Imported(failed bool) {
	client.activity.importChanged(!failed)
	// A time from before the import, because a suspended client can read the start after the end.
	scriptEnd := client.scriptEnd()
	result := importSucceeded
	switch {
	case failed:
		result = importFailed
	case client.checksScript && client.gradleStarted && scriptEnd.Equal(client.lastScriptEnd):
		result = importWithoutScript
	}
	client.gradleStarted = false
	client.lastScriptEnd = scriptEnd
	if err := atomicfile.Write(filepath.Join(client.cacheDir, importFileName), []byte(result)); err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: save the result of the import: %v\n", err)
	}
}

// ImportEnded reports whether a Gradle import of the worktree ended after start. err is the failure of
// the import.
func (client *Client) ImportEnded(start time.Time) (ended bool, err error) {
	path := filepath.Join(client.cacheDir, importFileName)
	info, err := os.Stat(path)
	if err != nil || info.ModTime().Before(start) {
		return false, nil
	}
	result, err := os.ReadFile(path)
	if err != nil {
		return false, nil
	}
	if string(result) == importFailed {
		return true, fmt.Errorf("the Gradle import of the server failed, see %s", filepath.Join(client.serverDir, logFileName))
	}
	return true, nil
}

func (client *Client) Close() error {
	client.activity.importChanged(false)
	// Initialized can have closed it. A Close of a nil file does nothing.
	client.starts.Close()
	client.serverClients.Close()
	client.worktreeClients.Close()
	return client.Conn.Close()
}

// CanCopyIndex reports whether the server of the client can open the index of another root, because no
// other server has it open. The next clients of that root then use the server of the client.
func (client *Client) CanCopyIndex(rootPath string) bool {
	cacheDir := root.CacheDir(rootPath)
	read, err := properties.Read(rootPath)
	if err != nil || legacyRuns(cacheDir) || pickServer(rootPath, read) != client.serverDir {
		return false
	}
	if err := client.recordServer(cacheDir, copyServerFileName); err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: no copy of the index of %s: %v\n", rootPath, err)
		return false
	}
	return true
}

// StartWatch starts Watch for the server in a background process that outlives the client.
func (client *Client) StartWatch() error {
	return startWatch(client.serverDir)
}

// Opened reports whether a client of the worktree connected to the server that runs now.
func Opened(cacheDir string) bool {
	_, found := runningServer(cacheDir, serverFileName)
	return found
}

// indexServer returns the running server that opened the index of the worktree.
func indexServer(cacheDir string) (serverDir string, found bool) {
	if serverDir, found := runningServer(cacheDir, serverFileName); found {
		return serverDir, true
	}
	return runningServer(cacheDir, copyServerFileName)
}

func runningServer(cacheDir, name string) (serverDir string, found bool) {
	serverDir, pid, found := recordedServer(cacheDir, name)
	return serverDir, found && runningPID(serverDir, pidFileName) == pid
}

func recordedServer(cacheDir, name string) (serverDir string, pid int, found bool) {
	content, err := os.ReadFile(filepath.Join(cacheDir, name))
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
		if recorded, _, found := recordedServer(cacheDir, serverFileName); found && recorded == serverDir {
			result = append(result, cacheDir)
		}
	}
	return result
}

// modifiedTime returns the zero time for a missing file.
func modifiedTime(path string) time.Time {
	info, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return info.ModTime()
}

func writeRecord(cacheDir, name, content string) error {
	return atomicfile.WriteChanged(filepath.Join(cacheDir, name), []byte(content))
}

func lockFolder(dir string, how int) (*os.File, error) {
	return lockfile.Lock(filepath.Join(dir, "lock"), how)
}

// lockClients takes the lock that each client of a server or of a worktree holds shared.
func lockClients(dir string, how int) (*os.File, error) {
	return lockfile.Lock(filepath.Join(dir, clientsFileName), how)
}

// lockServerStarts is the lock between the clients and the removal of unused folders. Each client
// holds it shared until the record of its index folder exists. The removal holds it exclusive.
func lockServerStarts(cacheRoot string, how int) (*os.File, error) {
	return lockfile.Lock(filepath.Join(cacheRoot, "starts.lock"), how)
}
