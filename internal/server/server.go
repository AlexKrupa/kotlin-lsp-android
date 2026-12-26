package server

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lockfile"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/properties"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
)

const (
	defaultServer = "/opt/homebrew/bin/kotlin-lsp"
	pollInterval  = 100 * time.Millisecond
	stopTimeout   = 30 * time.Second
)

// The log category of the Gradle import of kotlin-lsp 271.
const importLogCategory = "com.intellij.ls.server.importing.ImportExecutionKt"

// The text of kotlin-lsp 271. A server with this failure answers initialize, but no later request.
const watcherFailure = "FileWatcherException"

// The timeouts are variables so that tests can make them shorter.
var (
	startTimeout       = 300 * time.Second
	indexFolderTimeout = 30 * time.Second
)

// kotlin-lsp logs the index folder of a workspace in the format of build 271:
// `Index directory: <index folder>/index/kotlin-server`.
const (
	indexLinePrefix = "Index directory: "
	indexLineSuffix = "/index/kotlin-server"
)

// Env gives the environment of the server and of Gradle. The heap applies only to the server.
func Env(cacheDir, scriptPath string, read properties.Properties) []string {
	serverOptions := []string{"-Dcom.jetbrains.ls.imports.gradle.init.scripts=" + scriptPath}
	if read.Heap != "" {
		serverOptions = append(serverOptions, "-Xmx"+read.Heap)
	}
	set := map[string]string{
		"ORG_GRADLE_PROJECT_android.onlyEnableUnitTestForTheTestedBuildType": "false",
		"KOTLIN_LSP_ANDROID_OUTPUT": cacheDir,
		"KOTLIN_LSP_GRADLE_SOURCES": filepath.Join(root.CacheRoot(), "gradle-sources"),
		"JAVA_TOOL_OPTIONS":         appendOptions(os.Getenv("JAVA_TOOL_OPTIONS"), "-Dorg.gradle.isolated-projects=false"),
	}
	if read.JavaHome != "" {
		serverOptions = append(serverOptions, "-Dcom.jetbrains.ls.imports.gradle.java.home="+read.JavaHome)
		set["JAVA_HOME"] = read.JavaHome
	}
	set["IJ_JAVA_OPTIONS"] = appendOptions(os.Getenv("IJ_JAVA_OPTIONS"), serverOptions...)

	var env []string
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if _, replaced := set[name]; replaced {
			continue
		}
		env = append(env, entry)
	}
	for _, name := range slices.Sorted(maps.Keys(set)) {
		env = append(env, name+"="+set[name])
	}
	return withVariant(env, cacheDir)
}

// withVariant sets the variant of the variant file. The file is the only source: an inherited value
// must not stay.
func withVariant(env []string, cacheDir string) []string {
	result := slices.DeleteFunc(slices.Clone(env), func(entry string) bool {
		return strings.HasPrefix(entry, "LSP_ANDROID_VARIANT=")
	})
	content, err := os.ReadFile(filepath.Join(cacheDir, "variant"))
	if err != nil {
		return result
	}
	return append(result, "LSP_ANDROID_VARIANT="+strings.TrimSpace(string(content)))
}

func appendOptions(inherited string, options ...string) string {
	if inherited == "" {
		return strings.Join(options, " ")
	}
	return strings.Join(append([]string{inherited}, options...), " ")
}

// The lock of Ensure makes clients that start at the same time share one server and one prepare.
func Ensure(root, cacheDir string, env []string, prepare func()) (net.Conn, error) {
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return nil, fmt.Errorf("create cache folder %s: %w", cacheDir, err)
	}
	starts, err := lockServerStarts(filepath.Dir(cacheDir), syscall.LOCK_SH)
	if err != nil {
		return nil, err
	}
	defer starts.Close()
	if err := writeRoot(cacheDir, root); err != nil {
		return nil, err
	}
	lock, err := lockStart(cacheDir)
	if err != nil {
		return nil, err
	}
	// Closing the file releases the lock.
	defer lock.Close()

	conn, err := connect(cacheDir)
	if err != nil {
		prepare()
		conn, err = start(root, cacheDir, env)
	}
	if err != nil {
		return nil, err
	}
	// Under the start lock, so that Watch cannot stop the server between the connect and this lock.
	clients, err := lockClients(cacheDir, syscall.LOCK_SH)
	if err != nil {
		conn.Close()
		return nil, err
	}
	return &clientConn{Conn: conn, clients: clients}, nil
}

// writeRoot keeps a file with the same content, so that a client start writes no file.
func writeRoot(cacheDir, root string) error {
	path := filepath.Join(cacheDir, rootFileName)
	if content, err := os.ReadFile(path); err == nil && string(content) == root {
		return nil
	}
	if err := os.WriteFile(path, []byte(root), 0o644); err != nil {
		return fmt.Errorf("write root file %s: %w", path, err)
	}
	return nil
}

// clientConn holds a shared lock on the clients file until it closes or the process ends, so that
// Watch sees each connected client.
type clientConn struct {
	net.Conn
	clients *os.File
}

func (conn *clientConn) Close() error {
	return errors.Join(conn.Conn.Close(), conn.clients.Close())
}

func lockClients(cacheDir string, how int) (*os.File, error) {
	return lockfile.Lock(filepath.Join(cacheDir, "clients"), how)
}

// lockServerStarts locks the server starts of all roots. Each start holds the lock shared until the
// server listens. The removal of unused indexes holds it exclusive, because a starting server can
// open an index folder that no cache folder refers to yet.
func lockServerStarts(cacheRoot string, how int) (*os.File, error) {
	return lockfile.Lock(filepath.Join(cacheRoot, "starts.lock"), how)
}

func lockStart(cacheDir string) (*os.File, error) {
	return lockfile.Lock(filepath.Join(cacheDir, "lock"), syscall.LOCK_EX)
}

func start(root, cacheDir string, env []string) (net.Conn, error) {
	portPath := filepath.Join(cacheDir, "port")
	// The server can leave the file behind when it stops.
	if err := os.Remove(portPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("remove old port file %s: %w", portPath, err)
	}
	logPath := filepath.Join(cacheDir, "server.log")
	// Each server starts with an empty log, because the import log grows to gigabytes.
	logFile, err := os.OpenFile(logPath, os.O_TRUNC|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open server log %s: %w", logPath, err)
	}
	defer logFile.Close()
	checkedPath := filepath.Join(cacheDir, checkedFileName)
	if err := os.Remove(checkedPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("remove checked offset of the old log %s: %w", checkedPath, err)
	}

	command := exec.Command(serverPath(),
		"--socket", "127.0.0.1:0",
		"--multi-client",
		"--system-path", cacheDir,
		"--port-file", portPath,
		// The INFO lines of the import add hundreds of MB per hour, and the proxy reads none of them.
		"--log-category", importLogCategory+":WARNING")
	command.Dir = root
	// The prepare of Ensure can write the variant file after the caller made env.
	// macOS keeps freed large blocks for reuse, which adds more than 1 GB to a server. `man malloc`
	// does not describe the variable.
	command.Env = append(withVariant(env, cacheDir), "MallocLargeCache=0")
	command.Stdout = logFile
	command.Stderr = logFile
	// The server outlives the client, so it must not get the signals of the terminal of the client.
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("start server %s for %s: %w", command.Path, root, err)
	}
	exited := make(chan error, 1)
	go func() { exited <- command.Wait() }()
	pidPath := filepath.Join(cacheDir, "pid")
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(command.Process.Pid)), 0o644); err != nil {
		return nil, fmt.Errorf("write pid file %s: %w", pidPath, err)
	}

	deadline := time.Now().Add(startTimeout)
	for {
		if conn, err := connect(cacheDir); err == nil {
			return conn, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("server for %s does not listen after %s, see %s", root, startTimeout, logPath)
		}
		select {
		case <-exited: //nolint:errcheck // ProcessState has the exit status, also for a nil error.
			return nil, fmt.Errorf("server for %s exited before it listened (%s), see %s", root, command.ProcessState, logPath)
		case <-time.After(pollInterval):
		}
	}
}

func Stop(cacheDir string) error {
	port, err := readPort(cacheDir)
	if err != nil {
		return nil
	}
	conn, err := dial(port)
	if err != nil {
		return nil
	}
	conn.Close()

	pidPath := filepath.Join(cacheDir, "pid")
	content, err := os.ReadFile(pidPath)
	if err != nil {
		return fmt.Errorf("read pid file %s: %w", pidPath, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(content)))
	if err != nil {
		return fmt.Errorf("invalid pid in %s: %w", pidPath, err)
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		return fmt.Errorf("stop server %d of %s: %w", pid, cacheDir, err)
	}

	deadline := time.Now().Add(stopTimeout)
	for {
		conn, err := dial(port)
		if err != nil {
			return nil
		}
		conn.Close()
		if time.Now().After(deadline) {
			return fmt.Errorf("server %d of %s still listens on port %s after %s", pid, cacheDir, port, stopTimeout)
		}
		time.Sleep(pollInterval)
	}
}

// IndexDir starts a server of root, sends initialize, and returns the index folder from server.log.
// It stops the server before it returns. The caller holds the start lock.
func IndexDir(root, cacheDir string, env []string, initialize []byte) (indexDir string, err error) {
	conn, err := start(root, cacheDir, env)
	if err != nil {
		return "", err
	}
	defer func() { err = errors.Join(err, conn.Close(), Stop(cacheDir), waitForExit(cacheDir)) }()
	if err := lsp.WriteMessage(conn, initialize); err != nil {
		return "", fmt.Errorf("send initialize for %s: %w", root, err)
	}

	deadline := time.Now().Add(indexFolderTimeout)
	for {
		indexDir, found := LoggedIndexDir(cacheDir)
		// The check comes after the read, so that it sees a failure that the server logged before
		// the index line.
		if err := CheckWatcher(cacheDir); err != nil {
			return "", err
		}
		if found {
			return indexDir, nil
		}
		if time.Now().After(deadline) {
			return "", fmt.Errorf("server for %s logs no index folder after %s, see %s", root, indexFolderTimeout, filepath.Join(cacheDir, "server.log"))
		}
		time.Sleep(pollInterval)
	}
}

// A server can still write its index after its port closes.
func waitForExit(cacheDir string) error {
	deadline := time.Now().Add(stopTimeout)
	for Runs(cacheDir) {
		if time.Now().After(deadline) {
			return fmt.Errorf("server of %s still runs %s after its stop", cacheDir, stopTimeout)
		}
		time.Sleep(pollInterval)
	}
	return nil
}

// LoggedIndexDir returns the index folder of the first index line of server.log.
func LoggedIndexDir(cacheDir string) (string, bool) {
	file, err := os.Open(filepath.Join(cacheDir, "server.log"))
	if err != nil {
		return "", false
	}
	defer file.Close()
	reader := bufio.NewReader(file)
	for {
		line, err := reader.ReadString('\n')
		if _, path, found := strings.Cut(line, indexLinePrefix); found {
			// A line that the server still writes has no suffix yet.
			if indexDir, found := strings.CutSuffix(strings.TrimSpace(path), indexLineSuffix); found {
				return indexDir, true
			}
		}
		if err != nil {
			return "", false
		}
	}
}

// CheckWatcher stops a server that logged a file watcher failure, because such a server stays up
// and answers no request of the next clients. It reads only the part of the log after the last
// check.
func CheckWatcher(cacheDir string) error {
	logPath := filepath.Join(cacheDir, "server.log")
	checkedPath := filepath.Join(cacheDir, checkedFileName)
	failed, end, err := logContains(logPath, readOffset(checkedPath), watcherFailure)
	if err != nil {
		return err
	}
	if failed {
		failure := fmt.Errorf("the server cannot watch files. macOS allows 1024 file event (FSEvents) clients, and all are in use. "+
			"Stop unused watchers, for example `git fsmonitor--daemon` (`pgrep -fl fsmonitor--daemon`), then start the client again. See %s", logPath)
		return errors.Join(failure, Stop(cacheDir))
	}
	// The next check reads the end again, because a write can split the text over two checks.
	return writeOffset(checkedPath, max(0, end-int64(len(watcherFailure)-1)))
}

// The size of server.log that CheckWatcher read.
const checkedFileName = "watcher-checked"

func readOffset(path string) int64 {
	content, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	offset, err := strconv.ParseInt(strings.TrimSpace(string(content)), 10, 64)
	if err != nil || offset < 0 {
		return 0
	}
	return offset
}

// writeOffset uses a temp file with a unique name, because two clients can check at the same time.
func writeOffset(path string, offset int64) error {
	temp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+"-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file for %s: %w", path, err)
	}
	_, writeErr := temp.WriteString(strconv.FormatInt(offset, 10))
	if err := errors.Join(writeErr, temp.Close()); err != nil {
		os.Remove(temp.Name())
		return fmt.Errorf("write checked offset %s: %w", temp.Name(), err)
	}
	if err := os.Rename(temp.Name(), path); err != nil {
		os.Remove(temp.Name())
		return fmt.Errorf("rename %s to %s: %w", temp.Name(), path, err)
	}
	return nil
}

// end is the log size that logContains read up to.
func logContains(path string, offset int64, text string) (found bool, end int64, err error) {
	file, err := os.Open(path)
	if err != nil {
		return false, 0, fmt.Errorf("open server log %s: %w", path, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return false, 0, fmt.Errorf("read size of server log %s: %w", path, err)
	}
	// The log of a new server can be shorter than the offset of an older server.
	if offset > info.Size() {
		offset = 0
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return false, 0, fmt.Errorf("seek server log %s to %d: %w", path, offset, err)
	}
	end = offset
	// The search reads the log in parts, because the log of an import grows to gigabytes.
	buffer := make([]byte, 1<<20)
	keptSize := 0
	for {
		readSize, err := file.Read(buffer[keptSize:])
		end += int64(readSize)
		window := buffer[:keptSize+readSize]
		if bytes.Contains(window, []byte(text)) {
			return true, end, nil
		}
		if err == io.EOF {
			return false, end, nil
		}
		if err != nil {
			return false, end, fmt.Errorf("read server log %s: %w", path, err)
		}
		// The text can start in one part and end in the next.
		keptSize = copy(buffer, window[len(window)-min(len(window), len(text)-1):])
	}
}

func serverPath() string {
	if override := os.Getenv("KOTLIN_LSP_SERVER"); override != "" {
		return override
	}
	return defaultServer
}

func connect(cacheDir string) (net.Conn, error) {
	port, err := readPort(cacheDir)
	if err != nil {
		return nil, err
	}
	return dial(port)
}

func readPort(cacheDir string) (string, error) {
	content, err := os.ReadFile(filepath.Join(cacheDir, "port"))
	if err != nil {
		return "", err
	}
	// Since build 271, the port is the first of several lines.
	port, _, _ := strings.Cut(strings.TrimSpace(string(content)), "\n")
	return port, nil
}

func dial(port string) (net.Conn, error) {
	return net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", port), time.Second)
}
