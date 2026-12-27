package server

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	initscript "github.com/AlexKrupa/kotlin-lsp-android/gradle"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/environment"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/properties"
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

// The files in the folder of a server.
const (
	portFileName = "port"
	pidFileName  = "pid"
	logFileName  = "server.log"
	// The size of server.log that checkWatcher read.
	checkedFileName = "watcher-checked"
	// The idle-stop value of the worktree that started the server.
	idleStopFileName = "idle-stop"
)

func start(serverDir string, read properties.Properties) (net.Conn, error) {
	scriptPath, err := initscript.Write(serverDir)
	if err != nil {
		return nil, err
	}
	if err := writeRecord(serverDir, idleStopFileName, read.IdleStop.String()); err != nil {
		return nil, err
	}
	portPath := filepath.Join(serverDir, portFileName)
	// The server can leave the file behind when it stops.
	if err := os.Remove(portPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("remove old port file %s: %w", portPath, err)
	}
	logPath := filepath.Join(serverDir, logFileName)
	// Each server starts with an empty log, because the import log grows to gigabytes.
	logFile, err := os.OpenFile(logPath, os.O_TRUNC|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open server log %s: %w", logPath, err)
	}
	defer logFile.Close()
	checkedPath := filepath.Join(serverDir, checkedFileName)
	if err := os.Remove(checkedPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("remove checked offset of the old log %s: %w", checkedPath, err)
	}

	command := exec.Command(serverPath(),
		"--socket", "127.0.0.1:0",
		"--multi-client",
		"--system-path", serverDir,
		"--port-file", portPath,
		// The INFO lines of the import add hundreds of MB per hour, and the proxy reads none of them.
		"--log-category", importLogCategory+":WARNING")
	// Not a worktree, because the user can delete it while the server runs.
	command.Dir = serverDir
	command.Env = environment.Server(scriptPath, read.Heap)
	command.Stdout = logFile
	command.Stderr = logFile
	// The server outlives the client, so it must not get the signals of the terminal of the client.
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := command.Start(); err != nil {
		return nil, fmt.Errorf("start %s: %w", command.Path, err)
	}
	exited := make(chan error, 1)
	go func() { exited <- command.Wait() }()
	pidPath := filepath.Join(serverDir, pidFileName)
	if err := os.WriteFile(pidPath, []byte(strconv.Itoa(command.Process.Pid)), 0o644); err != nil {
		return nil, fmt.Errorf("write pid file %s: %w", pidPath, err)
	}

	deadline := time.Now().Add(startTimeout)
	for {
		if conn, err := connect(serverDir); err == nil {
			return conn, nil
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("it does not listen after %s, see %s", startTimeout, logPath)
		}
		select {
		case <-exited: //nolint:errcheck // ProcessState has the exit status, also for a nil error.
			return nil, fmt.Errorf("it exited before it listened (%s), see %s", command.ProcessState, logPath)
		case <-time.After(pollInterval):
		}
	}
}

func stop(serverDir string) error {
	port, err := readPort(serverDir)
	if err != nil {
		return nil
	}
	conn, err := dial(port)
	if err != nil {
		return nil
	}
	conn.Close()

	pid, err := readPID(serverDir)
	if err != nil {
		return err
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		return fmt.Errorf("stop server %d of %s: %w", pid, serverDir, err)
	}

	deadline := time.Now().Add(stopTimeout)
	for {
		conn, err := dial(port)
		if err != nil {
			return nil
		}
		conn.Close()
		if time.Now().After(deadline) {
			return fmt.Errorf("server %d of %s still listens on port %s after %s", pid, serverDir, port, stopTimeout)
		}
		time.Sleep(pollInterval)
	}
}

// A server can still write its index after its port closes.
func waitForExit(serverDir string) error {
	deadline := time.Now().Add(stopTimeout)
	for runs(serverDir) {
		if time.Now().After(deadline) {
			return fmt.Errorf("server of %s still runs %s after its stop", serverDir, stopTimeout)
		}
		time.Sleep(pollInterval)
	}
	return nil
}

// checkWatcher stops a server that logged a file watcher failure, because such a server stays up
// and answers no request of the next clients. It reads only the part of the log after the last
// check.
func checkWatcher(serverDir string) error {
	logPath := filepath.Join(serverDir, logFileName)
	checkedPath := filepath.Join(serverDir, checkedFileName)
	failed, end, err := logContains(logPath, readOffset(checkedPath), watcherFailure)
	if err != nil {
		return err
	}
	if failed {
		failure := fmt.Errorf("the server cannot watch files. macOS allows 1024 file event (FSEvents) clients, and all are in use. "+
			"Stop unused watchers, for example `git fsmonitor--daemon` (`pgrep -fl fsmonitor--daemon`), then start the client again. See %s", logPath)
		return errors.Join(failure, stop(serverDir))
	}
	// The next check reads the end again, because a write can split the text over two checks.
	return writeOffset(checkedPath, max(0, end-int64(len(watcherFailure)-1)))
}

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

func connect(serverDir string) (net.Conn, error) {
	port, err := readPort(serverDir)
	if err != nil {
		return nil, err
	}
	return dial(port)
}

func readPort(serverDir string) (string, error) {
	content, err := os.ReadFile(filepath.Join(serverDir, portFileName))
	if err != nil {
		return "", err
	}
	// Since build 271, the port is the first of several lines.
	port, _, _ := strings.Cut(strings.TrimSpace(string(content)), "\n")
	return port, nil
}

func readPID(serverDir string) (int, error) {
	path := filepath.Join(serverDir, pidFileName)
	content, err := os.ReadFile(path)
	if err != nil {
		return 0, fmt.Errorf("read pid file %s: %w", path, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(content)))
	if err != nil {
		return 0, fmt.Errorf("invalid pid in %s: %w", path, err)
	}
	return pid, nil
}

// runs reports whether the server process of serverDir runs.
func runs(serverDir string) bool {
	pid, err := readPID(serverDir)
	return err == nil && syscall.Kill(pid, 0) == nil
}

func dial(port string) (net.Conn, error) {
	return net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", port), time.Second)
}
