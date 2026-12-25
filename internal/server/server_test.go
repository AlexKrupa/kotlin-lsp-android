package server

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/properties"
)

func TestMain(m *testing.M) {
	// StartWatch starts its own executable, which is the test binary here.
	if len(os.Args) == 4 && os.Args[1] == "watch" {
		// This process must not remove the real kotlin-lsp indexes.
		workspacesDir = func() string { return "" }
		if err := Watch(os.Args[2], time.Hour); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	binDir, err := os.MkdirTemp("", "fakeserver")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	binary := filepath.Join(binDir, "fakeserver")
	build := exec.Command("go", "build", "-o", binary, "./testdata/fakeserver")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "build fake server:", err)
		os.Exit(1)
	}
	os.Setenv("KOTLIN_LSP_SERVER", binary)
	// Watch must not remove the real kotlin-lsp indexes.
	workspaces := filepath.Join(binDir, "workspaces")
	workspacesDir = func() string { return workspaces }
	code := m.Run()
	os.RemoveAll(binDir)
	os.Exit(code)
}

// newCacheDir returns a cache folder whose server is killed at the end of the test.
func newCacheDir(t *testing.T) string {
	t.Helper()
	cacheDir := t.TempDir()
	t.Cleanup(func() {
		content, err := os.ReadFile(filepath.Join(cacheDir, "pid"))
		if err != nil {
			return
		}
		if pid, err := strconv.Atoi(string(content)); err == nil {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	return cacheDir
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(content)
}

func ensure(t *testing.T, cacheDir string) net.Conn {
	t.Helper()
	conn, err := Ensure(os.TempDir(), cacheDir, os.Environ(), func() {})
	if err != nil {
		t.Fatalf("Ensure returned error: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func TestEnsureStartsServerAndConnects(t *testing.T) {
	cacheDir := newCacheDir(t)

	conn := ensure(t, cacheDir)

	if err := lsp.WriteMessage(conn, []byte("{}")); err != nil {
		t.Fatalf("write to server: %v", err)
	}
	if body, err := lsp.ReadMessage(bufio.NewReader(conn)); err != nil || string(body) != "{}" {
		t.Fatalf("echo = %q, %v, want {}", body, err)
	}
	for _, name := range []string{"pid", "port"} {
		if _, err := os.Stat(filepath.Join(cacheDir, name)); err != nil {
			t.Fatalf("%s missing: %v", name, err)
		}
	}
}

func TestEnsureWritesRootFile(t *testing.T) {
	cacheDir := newCacheDir(t)

	ensure(t, cacheDir)

	if content := readFile(t, filepath.Join(cacheDir, "root")); content != os.TempDir() {
		t.Fatalf("root file = %q, want %q", content, os.TempDir())
	}
}

func TestEnsureReusesRunningServer(t *testing.T) {
	cacheDir := newCacheDir(t)

	ensure(t, cacheDir)
	firstPid := readFile(t, filepath.Join(cacheDir, "pid"))
	ensure(t, cacheDir)
	secondPid := readFile(t, filepath.Join(cacheDir, "pid"))

	if firstPid != secondPid {
		t.Fatalf("pid changed from %s to %s", firstPid, secondPid)
	}
}

func TestEnsureStartsServerWithEmptyLog(t *testing.T) {
	cacheDir := newCacheDir(t)
	logPath := filepath.Join(cacheDir, "server.log")
	if err := os.WriteFile(logPath, []byte("line of the previous server\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	ensure(t, cacheDir)

	if content := readFile(t, logPath); strings.Contains(content, "previous server") {
		t.Fatalf("server.log = %q, want no lines of the previous server", content)
	}
}

func TestEnsureStartsOneServerForConcurrentClients(t *testing.T) {
	cacheDir := newCacheDir(t)
	var wait sync.WaitGroup
	var prepareCount atomic.Int32
	errs := make(chan error, 5)

	for range 5 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			conn, err := Ensure(os.TempDir(), cacheDir, os.Environ(), func() { prepareCount.Add(1) })
			if err != nil {
				errs <- err
				return
			}
			conn.Close()
		}()
	}
	wait.Wait()

	close(errs)
	for err := range errs {
		t.Fatalf("Ensure returned error: %v", err)
	}
	if starts := strings.Count(readFile(t, filepath.Join(cacheDir, "starts")), "\n"); starts != 1 {
		t.Fatalf("server starts = %d, want 1", starts)
	}
	if got := prepareCount.Load(); got != 1 {
		t.Fatalf("prepare calls = %d, want 1", got)
	}
}

func TestEnsurePassesEnvironment(t *testing.T) {
	cacheDir := newCacheDir(t)
	t.Setenv("KOTLIN_LSP_TEST_PARENT", "1")

	conn, err := Ensure(os.TempDir(), cacheDir, []string{"KOTLIN_LSP_TEST_VALUE=a b"}, func() {})
	if err != nil {
		t.Fatalf("Ensure returned error: %v", err)
	}
	conn.Close()

	lines := strings.Split(readFile(t, filepath.Join(cacheDir, "env")), "\n")
	var hasValue bool
	for _, line := range lines {
		if line == "KOTLIN_LSP_TEST_VALUE=a b" {
			hasValue = true
		}
		if strings.HasPrefix(line, "KOTLIN_LSP_TEST_PARENT=") {
			t.Fatalf("server env has a variable of the parent: %s", line)
		}
	}
	if !hasValue {
		t.Fatalf("server env %v has no KOTLIN_LSP_TEST_VALUE=a b", lines)
	}
}

func TestEnsureStartsServerWithVariantOfPrepare(t *testing.T) {
	cacheDir := newCacheDir(t)
	env := Env(cacheDir, "/cache/script.gradle", properties.Properties{})
	writeVariant := func() {
		if err := os.WriteFile(filepath.Join(cacheDir, "variant"), []byte("prodDebug\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	conn, err := Ensure(os.TempDir(), cacheDir, env, writeVariant)
	if err != nil {
		t.Fatalf("Ensure returned error: %v", err)
	}
	conn.Close()

	serverEnv := strings.Split(readFile(t, filepath.Join(cacheDir, "env")), "\n")
	if got, _ := envValue(serverEnv, "LSP_ANDROID_VARIANT"); got != "prodDebug" {
		t.Fatalf("LSP_ANDROID_VARIANT of the server = %q, want prodDebug", got)
	}
	if count := countEntries(serverEnv, "LSP_ANDROID_VARIANT"); count != 1 {
		t.Fatalf("LSP_ANDROID_VARIANT appears %d times, want 1", count)
	}
}

func TestEnsureFailsAfterTimeout(t *testing.T) {
	cacheDir := newCacheDir(t)
	defaultTimeout := startTimeout
	startTimeout = 2 * time.Second
	t.Cleanup(func() { startTimeout = defaultTimeout })

	_, err := Ensure(os.TempDir(), cacheDir, append(os.Environ(), "FAKE_SERVER_SILENT=1"), func() {})

	if err == nil {
		t.Fatal("Ensure returned no error")
	}
	if !strings.Contains(err.Error(), filepath.Join(cacheDir, "server.log")) {
		t.Fatalf("error %q does not name server.log", err)
	}
}

func TestStopEndsServer(t *testing.T) {
	cacheDir := newCacheDir(t)
	ensure(t, cacheDir).Close()
	port, _, _ := strings.Cut(readFile(t, filepath.Join(cacheDir, "port")), "\n")

	err := Stop(cacheDir)

	if err != nil {
		t.Fatalf("Stop returned error: %v", err)
	}
	if conn, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", port)); err == nil {
		conn.Close()
		t.Fatalf("port %s is still open", port)
	}
}

func initialize(t *testing.T, cacheDir string, env []string) {
	t.Helper()
	conn, err := Ensure(os.TempDir(), cacheDir, env, func() {})
	if err != nil {
		t.Fatalf("Ensure returned error: %v", err)
	}
	defer conn.Close()
	if err := lsp.WriteMessage(conn, []byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)); err != nil {
		t.Fatalf("write initialize: %v", err)
	}
	if _, err := lsp.ReadMessage(bufio.NewReader(conn)); err != nil {
		t.Fatalf("read initialize echo: %v", err)
	}
}

func TestCheckWatcherStopsServerAfterFailure(t *testing.T) {
	cacheDir := newCacheDir(t)
	initialize(t, cacheDir, append(os.Environ(), "FAKE_SERVER_WATCHER_FAILURE=1"))

	err := CheckWatcher(cacheDir)

	if err == nil {
		t.Fatal("CheckWatcher returned no error")
	}
	for _, want := range []string{"macOS allows 1024 file event (FSEvents) clients", filepath.Join(cacheDir, "server.log")} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error %q does not contain %q", err, want)
		}
	}
	if serverRuns(cacheDir) {
		t.Fatal("server still runs after the failed check")
	}
}

func TestCheckWatcherAcceptsNormalStart(t *testing.T) {
	cacheDir := newCacheDir(t)
	initialize(t, cacheDir, os.Environ())

	err := CheckWatcher(cacheDir)

	if err != nil {
		t.Fatalf("CheckWatcher returned error: %v", err)
	}
	if !serverRuns(cacheDir) {
		t.Fatal("server does not run after the check")
	}
}

func TestCheckWatcherFindsFailureAcrossReadParts(t *testing.T) {
	cacheDir := newCacheDir(t)
	content := strings.Repeat("x", 1<<20-5) + "FileWatcherException\n"
	if err := os.WriteFile(filepath.Join(cacheDir, "server.log"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := CheckWatcher(cacheDir); err == nil {
		t.Fatal("CheckWatcher returned no error")
	}
}

func writeLog(t *testing.T, cacheDir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(cacheDir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCheckWatcherSkipsCheckedPart(t *testing.T) {
	cacheDir := newCacheDir(t)
	writeLog(t, cacheDir, "server.log", "FileWatcherException\n"+strings.Repeat("x", 100))
	writeLog(t, cacheDir, "watcher-checked", "25")

	if err := CheckWatcher(cacheDir); err != nil {
		t.Fatalf("CheckWatcher returned error: %v", err)
	}
}

func TestCheckWatcherFindsFailureSplitOverChecks(t *testing.T) {
	cacheDir := newCacheDir(t)
	logPath := filepath.Join(cacheDir, "server.log")
	writeLog(t, cacheDir, "server.log", "xxFileWatcher")
	if err := CheckWatcher(cacheDir); err != nil {
		t.Fatalf("first CheckWatcher returned error: %v", err)
	}
	file, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.WriteString("Exception\n"); err != nil {
		t.Fatal(err)
	}
	file.Close()

	if err := CheckWatcher(cacheDir); err == nil {
		t.Fatal("second CheckWatcher returned no error")
	}
}

func TestCheckWatcherResetsOffsetAtStart(t *testing.T) {
	cacheDir := newCacheDir(t)
	initialize(t, cacheDir, os.Environ())
	if err := CheckWatcher(cacheDir); err != nil {
		t.Fatalf("CheckWatcher of the normal server returned error: %v", err)
	}
	if err := Stop(cacheDir); err != nil {
		t.Fatalf("Stop returned error: %v", err)
	}
	initialize(t, cacheDir, append(os.Environ(), "FAKE_SERVER_WATCHER_FAILURE=1"))

	if err := CheckWatcher(cacheDir); err == nil {
		t.Fatal("CheckWatcher of the failed server returned no error")
	}
}

func TestCheckWatcherStartsAtZeroAfterOffsetPastEnd(t *testing.T) {
	cacheDir := newCacheDir(t)
	writeLog(t, cacheDir, "server.log", "FileWatcherException\n")
	writeLog(t, cacheDir, "watcher-checked", "999999")

	if err := CheckWatcher(cacheDir); err == nil {
		t.Fatal("CheckWatcher returned no error")
	}
}

const initializeRequest = `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`

func shortIndexFolderTimeout(t *testing.T) {
	defaultTimeout := indexFolderTimeout
	indexFolderTimeout = time.Second
	t.Cleanup(func() { indexFolderTimeout = defaultTimeout })
}

func TestIndexDirReturnsFolderAndStopsServer(t *testing.T) {
	cacheDir := newCacheDir(t)

	indexDir, err := IndexDir(os.TempDir(), cacheDir, os.Environ(), []byte(initializeRequest))

	if err != nil {
		t.Fatalf("IndexDir returned error: %v", err)
	}
	if want := filepath.Join(cacheDir, "workspaces", "key"); indexDir != want {
		t.Fatalf("IndexDir = %s, want %s", indexDir, want)
	}
	if Runs(cacheDir) {
		t.Fatal("server process still runs after IndexDir")
	}
}

func TestIndexDirFailsWithoutLine(t *testing.T) {
	shortIndexFolderTimeout(t)
	cacheDir := newCacheDir(t)

	_, err := IndexDir(os.TempDir(), cacheDir, append(os.Environ(), "FAKE_SERVER_NO_INDEX=1"), []byte(initializeRequest))

	if err == nil {
		t.Fatal("IndexDir returned no error")
	}
	if serverRuns(cacheDir) {
		t.Fatal("server still runs after IndexDir")
	}
}

func TestIndexDirFailsAfterWatcherFailure(t *testing.T) {
	cacheDir := newCacheDir(t)

	_, err := IndexDir(os.TempDir(), cacheDir, append(os.Environ(), "FAKE_SERVER_WATCHER_FAILURE=1"), []byte(initializeRequest))

	if err == nil || !strings.Contains(err.Error(), "macOS allows 1024 file event (FSEvents) clients") {
		t.Fatalf("IndexDir error = %v, want the error of CheckWatcher", err)
	}
	if serverRuns(cacheDir) {
		t.Fatal("server still runs after IndexDir")
	}
}

func TestLoggedIndexDirReadsLine(t *testing.T) {
	cacheDir := t.TempDir()
	content := "2026-11-27 23:39:06,324 [   37]   INFO - #c.i.l.s.w.ServerClasspathRootsKt - Server class path roots: 445\n" +
		"2026-11-27 23:39:06,390 [  242]   INFO - #c.i.l.s.w.LsWorkspaceKt - Index directory: /caches/workspaces/d35e/index/kotlin-server\n"
	if err := os.WriteFile(filepath.Join(cacheDir, "server.log"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	indexDir, found := LoggedIndexDir(cacheDir)

	if !found || indexDir != "/caches/workspaces/d35e" {
		t.Fatalf("LoggedIndexDir = %q, %v, want /caches/workspaces/d35e, true", indexDir, found)
	}
}

func TestLoggedIndexDirWithoutLog(t *testing.T) {
	if indexDir, found := LoggedIndexDir(t.TempDir()); found {
		t.Fatalf("LoggedIndexDir = %q, true, want false", indexDir)
	}
}

// envValue returns the value of the last entry for name, and whether one exists.
func envValue(env []string, name string) (string, bool) {
	value, found := "", false
	for _, entry := range env {
		if rest, ok := strings.CutPrefix(entry, name+"="); ok {
			value, found = rest, true
		}
	}
	return value, found
}

func countEntries(env []string, name string) int {
	count := 0
	for _, entry := range env {
		if strings.HasPrefix(entry, name+"=") {
			count++
		}
	}
	return count
}

const gradleOptions = "-Dorg.gradle.isolated-projects=false"

func TestEnvAppendsToExistingOptions(t *testing.T) {
	t.Setenv("JAVA_TOOL_OPTIONS", "-Xmx1g")
	t.Setenv("IJ_JAVA_OPTIONS", "-Da=b")

	env := Env(t.TempDir(), "/cache/script.gradle", properties.Properties{})

	if got, _ := envValue(env, "JAVA_TOOL_OPTIONS"); got != "-Xmx1g "+gradleOptions {
		t.Errorf("JAVA_TOOL_OPTIONS = %q", got)
	}
	if got, _ := envValue(env, "IJ_JAVA_OPTIONS"); got != "-Da=b -Dcom.jetbrains.ls.imports.gradle.init.scripts=/cache/script.gradle" {
		t.Errorf("IJ_JAVA_OPTIONS = %q", got)
	}
	for _, name := range []string{"JAVA_TOOL_OPTIONS", "IJ_JAVA_OPTIONS"} {
		if count := countEntries(env, name); count != 1 {
			t.Errorf("%s appears %d times, want 1", name, count)
		}
	}
}

func TestEnvSetsOptionsWithoutParentValues(t *testing.T) {
	t.Setenv("JAVA_TOOL_OPTIONS", "")
	t.Setenv("IJ_JAVA_OPTIONS", "")

	env := Env(t.TempDir(), "/cache/script.gradle", properties.Properties{})

	if got, _ := envValue(env, "JAVA_TOOL_OPTIONS"); got != gradleOptions {
		t.Errorf("JAVA_TOOL_OPTIONS = %q", got)
	}
	if got, _ := envValue(env, "IJ_JAVA_OPTIONS"); got != "-Dcom.jetbrains.ls.imports.gradle.init.scripts=/cache/script.gradle" {
		t.Errorf("IJ_JAVA_OPTIONS = %q", got)
	}
}

func TestEnvAddsServerOptions(t *testing.T) {
	t.Setenv("IJ_JAVA_OPTIONS", "-Da=b")

	env := Env(t.TempDir(), "/cache/script.gradle", properties.Properties{Heap: "6g"})

	if got, _ := envValue(env, "IJ_JAVA_OPTIONS"); got != "-Da=b -Dcom.jetbrains.ls.imports.gradle.init.scripts=/cache/script.gradle -Xmx6g" {
		t.Fatalf("IJ_JAVA_OPTIONS = %q", got)
	}
}

func TestEnvSetsJavaHome(t *testing.T) {
	t.Setenv("JAVA_HOME", "/inherited/jdk")
	t.Setenv("IJ_JAVA_OPTIONS", "")

	env := Env(t.TempDir(), "/cache/script.gradle", properties.Properties{JavaHome: "/zulu-21"})

	if got, _ := envValue(env, "IJ_JAVA_OPTIONS"); got != "-Dcom.jetbrains.ls.imports.gradle.init.scripts=/cache/script.gradle -Dcom.jetbrains.ls.imports.gradle.java.home=/zulu-21" {
		t.Errorf("IJ_JAVA_OPTIONS = %q", got)
	}
	if got, _ := envValue(env, "JAVA_HOME"); got != "/zulu-21" {
		t.Errorf("JAVA_HOME = %q, want /zulu-21", got)
	}
	if count := countEntries(env, "JAVA_HOME"); count != 1 {
		t.Errorf("JAVA_HOME appears %d times, want 1", count)
	}
}

func TestEnvSetsPathsAndFlags(t *testing.T) {
	cacheRoot := t.TempDir()
	t.Setenv("KOTLIN_LSP_CACHE", cacheRoot)
	t.Setenv("KOTLIN_LSP_ANDROID_OUTPUT", "/stale")
	cacheDir := filepath.Join(cacheRoot, "abc")

	env := Env(cacheDir, "/cache/script.gradle", properties.Properties{})

	want := map[string]string{
		"ORG_GRADLE_PROJECT_android.onlyEnableUnitTestForTheTestedBuildType": "false",
		"KOTLIN_LSP_ANDROID_OUTPUT": cacheDir,
		"KOTLIN_LSP_GRADLE_SOURCES": filepath.Join(cacheRoot, "gradle-sources"),
	}
	for name, value := range want {
		if got, _ := envValue(env, name); got != value {
			t.Errorf("%s = %q, want %q", name, got, value)
		}
		if count := countEntries(env, name); count != 1 {
			t.Errorf("%s appears %d times, want 1", name, count)
		}
	}
}

func TestEnvSetsVariantFromFile(t *testing.T) {
	t.Setenv("LSP_ANDROID_VARIANT", "inherited")
	cacheDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(cacheDir, "variant"), []byte("prodDebug\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	env := Env(cacheDir, "/cache/script.gradle", properties.Properties{})

	if got, _ := envValue(env, "LSP_ANDROID_VARIANT"); got != "prodDebug" {
		t.Errorf("LSP_ANDROID_VARIANT = %q, want prodDebug", got)
	}
	if count := countEntries(env, "LSP_ANDROID_VARIANT"); count != 1 {
		t.Errorf("LSP_ANDROID_VARIANT appears %d times, want 1", count)
	}
}

func TestEnvOmitsVariantWithoutFile(t *testing.T) {
	t.Setenv("LSP_ANDROID_VARIANT", "inherited")

	env := Env(t.TempDir(), "/cache/script.gradle", properties.Properties{})

	if got, found := envValue(env, "LSP_ANDROID_VARIANT"); found {
		t.Errorf("LSP_ANDROID_VARIANT = %q, want it not set", got)
	}
}
