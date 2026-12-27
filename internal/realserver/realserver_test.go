// Package realserver tests the parts of kotlin-lsp that this repo relies on and that are no stable
// API. A new kotlin-lsp version can change them with no error.
package realserver

import (
	"archive/zip"
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lockfile"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/server"
)

const (
	// The first run downloads Gradle and the dependencies of the fixture.
	warmupTimeout  = 15 * time.Minute
	messageTimeout = 3 * time.Minute
)

const (
	mainPath     = "app/src/main/kotlin/com/example/app/Main.kt"
	mainTestPath = "app/src/test/kotlin/com/example/app/MainTest.kt"
	libPath      = "lib/src/main/kotlin/com/example/lib/Lib.kt"
)

var projectFiles = map[string]string{
	mainPath: `package com.example.app

import androidx.core.net.toUri
import com.example.lib.guarded

fun title() = R.string.title
fun uri() = "https://example.com".toUri()
fun flavor() = flavorName()
fun withoutOptIn() = guarded()
`,
	mainTestPath: `package com.example.app

fun libTitle() = com.example.lib.R.string.lib_title
`,
	"app/src/demo/kotlin/com/example/app/Flavor.kt": `package com.example.app

fun flavorName() = "demo"
`,
	"app/src/prod/kotlin/com/example/app/Flavor.kt": `package com.example.app

fun flavorName() = "prod"
`,
	libPath: `package com.example.lib

@RequiresOptIn
annotation class Guarded

@Guarded
fun guarded() = 1
fun withOptIn() = guarded()
`,
	"lib/src/main/res/values/strings.xml": `<resources>
    <string name="lib_title">Title</string>
</resources>
`,
}

const libOptIn = `
kotlin {
    compilerOptions {
        optIn.add("com.example.lib.Guarded")
    }
}
`

func TestRealServer(t *testing.T) {
	if os.Getenv("KOTLIN_LSP_TEST_REAL_SERVER") == "" {
		t.Skip("needs an installed kotlin-lsp, run `make test-server`")
	}
	project := newProject(t)
	project.warmUp(t)

	editor := project.connect(t)
	for _, path := range []string{mainPath, mainTestPath, libPath} {
		editor.open(t, path)
	}
	// The import of the server start can change the answers until this message.
	editor.waitFor(t, "intellij/ready-for-test", func(message message) bool {
		return message.Method == "intellij/ready-for-test"
	})

	t.Run("finds library sources", func(t *testing.T) {
		assertContains(t, editor.definition(t, mainPath, "toUri()"), "-sources.jar!/androidx/core/net/Uri.kt")
	})
	t.Run("uses the selected variant", func(t *testing.T) {
		assertContains(t, editor.definition(t, mainPath, "flavorName"), "/app/src/prod/")
	})
	t.Run("resolves the R class of an app", func(t *testing.T) {
		assertContains(t, editor.definition(t, mainPath, "R.string"), "/prodDebug/processProdDebugResources/R.jar!/")
	})
	t.Run("runs the init script in its import", func(t *testing.T) {
		assertContains(t, editor.definition(t, mainTestPath, "R.string"), project.cacheDir+"/r-jars/debug/lib/R.jar!/")
	})
	t.Run("reads the compiler options of an Android module", func(t *testing.T) {
		assertContains(t, editor.diagnostics(t, mainPath), "OPT_IN_USAGE_ERROR")
		if got := editor.diagnostics(t, libPath); strings.Contains(got, "OPT_IN_USAGE_ERROR") {
			t.Errorf("the module with the opt-in has an opt-in error: %s", got)
		}
	})
	t.Run("decompiles a class file", func(t *testing.T) {
		uri := editor.definition(t, mainPath, "R.string")
		result := editor.request(t, "workspace/executeCommand", map[string]any{"command": "decompile", "arguments": []string{uri}})
		var decompiled struct{ Code, Language string }
		if err := json.Unmarshal(result, &decompiled); err != nil {
			t.Fatalf("decode %s: %v", result, err)
		}
		assertContains(t, decompiled.Code, "class R")
		if decompiled.Language != "java" {
			t.Errorf("language = %q, want java", decompiled.Language)
		}
	})
	t.Run("gives its index folder", func(t *testing.T) {
		indexDir, found := server.RecordedIndexDir(project.cacheDir)
		if !found {
			t.Fatal("the cache folder has no record of the index folder")
		}
		if _, err := os.Stat(filepath.Join(indexDir, "index", "kotlin-server")); err != nil {
			t.Error(err)
		}
		if filepath.Base(filepath.Dir(indexDir)) != "workspaces" {
			t.Errorf("index folder %s is not in a folder `workspaces`", indexDir)
		}
	})
	t.Run("keeps the Gradle output out of the log", func(t *testing.T) {
		log, err := os.ReadFile(filepath.Join(root.ServerDir(project.root), "server.log"))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(log, []byte("> Task :")) {
			t.Error("server.log has the Gradle output of the import")
		}
	})
	t.Run("has the exception of a file watcher failure", func(t *testing.T) {
		if !serverHasClass(t, "FileWatcherException") {
			t.Error("no jar of the server has the class FileWatcherException")
		}
	})
	// An editor of the main worktree is connected, so its server has the main index open.
	t.Run("copies the index of the main worktree into a linked worktree", func(t *testing.T) {
		linked := project.addWorktree(t)
		// Only the linked worktree has the function in this file.
		linked.write(t, "app/src/prod/kotlin/com/example/app/Flavor.kt", "package com.example.app\n")
		linked.write(t, "app/src/prod/kotlin/com/example/app/Moved.kt", "package com.example.app\n\nfun flavorName() = \"moved\"\n")

		linked.warmUp(t)

		log, err := os.ReadFile(filepath.Join(root.ServerDir(linked.root), "server.log"))
		check(t, err)
		// A server with an empty index does not log this.
		if want := "Workspace model restored from the database cache"; !bytes.Contains(log, []byte(want)) {
			t.Errorf("server.log of the linked worktree has no text %q", want)
		}
		client := linked.connect(t)
		client.open(t, mainPath)
		assertContains(t, client.definition(t, mainPath, "flavorName"), linked.root+"/app/src/prod/kotlin/com/example/app/Moved.kt")
		assertContains(t, client.definition(t, mainPath, "guarded()"), linked.root+"/"+libPath)
	})
	t.Run("ends its clients at a restart", func(t *testing.T) {
		project.restart(t)
		// The Neovim plugin reconnects only after this exit code.
		if got := editor.waitForExit(); got != 3 {
			t.Errorf("exit code = %d, want 3", got)
		}
	})
	t.Run("imports again after the fix of a failed import", func(t *testing.T) {
		build, err := os.ReadFile(filepath.Join(project.root, "app", "build.gradle.kts"))
		check(t, err)
		project.write(t, "app/build.gradle.kts", `error("broken build")`)
		editor := project.connect(t)
		editor.waitFor(t, "failed import", func(message message) bool { return lsp.ImportFailed(message.body) })
		// The proxy compares the working tree with its state just after the failure.
		time.Sleep(3 * time.Second)

		project.write(t, "app/build.gradle.kts", string(build))

		editor.waitFor(t, "successful Gradle import after the fix", func(message message) bool {
			return message.Method == "intellij/workspaceImportState" && !lsp.ImportFailed(message.body) &&
				bytes.Contains(message.body, []byte(`"gradle"`))
		})
		editor.open(t, mainPath)
		assertContains(t, editor.definition(t, mainPath, "flavorName"), "/app/src/prod/")
	})
}

type project struct {
	root     string
	cacheDir string
	binary   string
}

func newProject(t *testing.T) project {
	t.Helper()
	// kotlin-lsp resolves the link /var of macOS in the paths of its answers.
	tempDir, err := filepath.EvalSymlinks(t.TempDir())
	check(t, err)
	keepIndex(t)
	cacheRoot := filepath.Join(tempDir, "cache")
	t.Setenv("KOTLIN_LSP_CACHE", cacheRoot)
	projectRoot := filepath.Join(tempDir, "android")
	project := project{root: projectRoot, cacheDir: root.CacheDir(projectRoot), binary: filepath.Join(tempDir, "kotlin-lsp")}

	gradleTest := filepath.Join("..", "..", "gradle-test")
	check(t, os.CopyFS(project.root, os.DirFS(filepath.Join(gradleTest, "fixtures", "android"))))
	check(t, os.CopyFS(filepath.Join(project.root, "gradle"), os.DirFS(filepath.Join(gradleTest, "gradle"))))
	gradlew, err := os.ReadFile(filepath.Join(gradleTest, "gradlew"))
	check(t, err)
	check(t, os.WriteFile(filepath.Join(project.root, "gradlew"), gradlew, 0o755))
	for path, content := range projectFiles {
		project.write(t, path, content)
	}
	libBuild, err := os.ReadFile(filepath.Join(project.root, "lib", "build.gradle.kts"))
	check(t, err)
	project.write(t, "lib/build.gradle.kts", string(libBuild)+libOptIn)
	// The import after a failed import waits for a change of the git working tree.
	project.write(t, ".gitignore", ".gradle/\nbuild/\n.kotlin/\n")
	// The watch process stops the server of an interrupted test.
	project.write(t, ".kotlin-lsp.properties", "idle-stop=5m\n")
	project.git(t, "init", "-q")
	project.git(t, "add", "-A")
	project.git(t, "-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "Fixture")

	// An existing folder prevents the download of the Gradle sources.
	check(t, os.MkdirAll(filepath.Join(cacheRoot, "gradle-sources", "gradle-"+gradleVersion(t, project.root)), 0o755))
	// `warmup` does nothing for a root with no cache folder.
	check(t, os.MkdirAll(project.cacheDir, 0o755))
	// Not the default variant, which is demoDebug.
	check(t, os.WriteFile(filepath.Join(project.cacheDir, "variant"), []byte("prodDebug\n"), 0o644))

	build := exec.Command("go", "build", "-o", project.binary, "../../cmd/kotlin-lsp-android")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the binary: %v\n%s", err, output)
	}
	t.Cleanup(func() {
		// kotlin-lsp keeps the index outside of the temp folder.
		project.restart(t)
		records, err := filepath.Glob(filepath.Join(cacheRoot, "*", "index"))
		check(t, err)
		for _, record := range records {
			indexDir, found := server.RecordedIndexDir(filepath.Dir(record))
			if found && filepath.Base(filepath.Dir(indexDir)) == "workspaces" {
				check(t, os.RemoveAll(indexDir))
			}
		}
	})
	return project
}

// keepIndex prevents the removal of the test index by the watch process of another server. That
// process sees only the default cache root and skips the removal while a server start holds the lock.
func keepIndex(t *testing.T) {
	t.Helper()
	cacheRoot := root.CacheRoot()
	check(t, os.MkdirAll(cacheRoot, 0o755))
	starts, err := lockfile.Lock(filepath.Join(cacheRoot, "starts.lock"), syscall.LOCK_SH)
	check(t, err)
	t.Cleanup(func() { starts.Close() })
}

func gradleVersion(t *testing.T, projectRoot string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(projectRoot, "gradle", "wrapper", "gradle-wrapper.properties"))
	check(t, err)
	_, after, _ := strings.Cut(string(content), "/gradle-")
	version, _, found := strings.Cut(after, "-bin.zip")
	if !found {
		t.Fatalf("no Gradle version in %s", content)
	}
	return version
}

func (project project) write(t *testing.T, path, content string) {
	t.Helper()
	target := filepath.Join(project.root, path)
	check(t, os.MkdirAll(filepath.Dir(target), 0o755))
	check(t, os.WriteFile(target, []byte(content), 0o644))
}

func (project project) git(t *testing.T, args ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-C", project.root}, args...)...)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, output)
	}
}

// addWorktree returns a new linked worktree with the committed files of the project.
func (project project) addWorktree(t *testing.T) project {
	t.Helper()
	linked := project
	linked.root = filepath.Join(filepath.Dir(project.root), "linked")
	linked.cacheDir = root.CacheDir(linked.root)
	project.git(t, "worktree", "add", "-q", "-b", "linked", linked.root)
	return linked
}

func (project project) warmUp(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), warmupTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, project.binary, "warmup")
	command.Dir = project.root
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("warmup: %v\n%s", err, output)
	}
	if !server.Opened(project.cacheDir) {
		t.Fatal("no server runs after the warm-up")
	}
}

func (project project) restart(t *testing.T) {
	t.Helper()
	if output, err := exec.Command(project.binary, "restart").CombinedOutput(); err != nil {
		t.Fatalf("restart: %v\n%s", err, output)
	}
	if server.Opened(project.cacheDir) {
		t.Fatalf("the server of %s runs after the restart", project.cacheDir)
	}
}

// client is an LSP client that talks to the binary, as an editor does.
type client struct {
	project  project
	stdin    io.WriteCloser
	messages chan message
	lastID   int
	// waitForExit returns the exit code of the binary.
	waitForExit func() int
}

type message struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
	body   []byte
}

func (project project) connect(t *testing.T) *client {
	t.Helper()
	command := exec.Command(project.binary)
	command.Dir = project.root
	command.Stderr = os.Stderr
	stdin, err := command.StdinPipe()
	check(t, err)
	stdout, err := command.StdoutPipe()
	check(t, err)
	check(t, command.Start())
	client := &client{project: project, stdin: stdin, messages: make(chan message, 1000)}
	client.waitForExit = sync.OnceValue(func() int {
		for range client.messages {
		}
		_ = command.Wait()
		return command.ProcessState.ExitCode()
	})
	t.Cleanup(func() {
		stdin.Close()
		client.waitForExit()
	})
	go func() {
		defer close(client.messages)
		reader := bufio.NewReader(stdout)
		for {
			body, err := lsp.ReadMessage(reader)
			if err != nil {
				return
			}
			received := message{body: body}
			if err := json.Unmarshal(body, &received); err != nil {
				return
			}
			client.messages <- received
		}
	}()

	client.request(t, "initialize", map[string]any{
		"processId":    os.Getpid(),
		"capabilities": map[string]any{"textDocument": map[string]any{"diagnostic": map[string]any{}}},
	})
	client.send(t, map[string]any{"method": "initialized", "params": map[string]any{}})
	return client
}

func (client *client) send(t *testing.T, content map[string]any) {
	t.Helper()
	content["jsonrpc"] = "2.0"
	body, err := json.Marshal(content)
	check(t, err)
	check(t, lsp.WriteMessage(client.stdin, body))
}

// waitFor drops the messages before the match and answers the requests of the server.
func (client *client) waitFor(t *testing.T, description string, matches func(message) bool) message {
	t.Helper()
	timeout := time.After(messageTimeout)
	for {
		select {
		case received, open := <-client.messages:
			if !open {
				t.Fatalf("the connection closed before %s", description)
			}
			if received.Method != "" && received.ID != nil {
				client.send(t, map[string]any{"id": received.ID, "result": nil})
			}
			if matches(received) {
				return received
			}
		case <-timeout:
			t.Fatalf("no %s after %s", description, messageTimeout)
		}
	}
}

func (client *client) request(t *testing.T, method string, params map[string]any) json.RawMessage {
	t.Helper()
	client.lastID++
	id := strconv.Itoa(client.lastID)
	client.send(t, map[string]any{"id": client.lastID, "method": method, "params": params})
	response := client.waitFor(t, "response to "+method, func(message message) bool {
		return message.Method == "" && string(message.ID) == id
	})
	if response.Error != nil {
		t.Fatalf("%s returned an error: %s", method, response.Error)
	}
	return response.Result
}

func (client *client) uri(path string) string {
	return (&url.URL{Scheme: "file", Path: filepath.Join(client.project.root, path)}).String()
}

func (client *client) open(t *testing.T, path string) {
	t.Helper()
	client.send(t, map[string]any{"method": "textDocument/didOpen", "params": map[string]any{
		"textDocument": map[string]any{"uri": client.uri(path), "languageId": "kotlin", "version": 1, "text": projectFiles[path]},
	}})
}

// definition returns the URI of the only definition of the name at the start of the last match of
// text.
func (client *client) definition(t *testing.T, path, text string) string {
	t.Helper()
	content := projectFiles[path]
	offset := strings.LastIndex(content, text)
	if offset < 0 {
		t.Fatalf("%s has no text %q", path, text)
	}
	before := content[:offset]
	result := client.request(t, "textDocument/definition", map[string]any{
		"textDocument": map[string]any{"uri": client.uri(path)},
		"position": map[string]any{
			"line":      strings.Count(before, "\n"),
			"character": offset - strings.LastIndex(before, "\n") - 1,
		},
	})
	var locations []struct {
		URI string `json:"uri"`
	}
	if err := json.Unmarshal(result, &locations); err != nil || len(locations) != 1 {
		t.Fatalf("definition of %q in %s = %s, want one location", text, path, result)
	}
	return locations[0].URI
}

func (client *client) diagnostics(t *testing.T, path string) string {
	t.Helper()
	return string(client.request(t, "textDocument/diagnostic", map[string]any{
		"textDocument": map[string]any{"uri": client.uri(path)},
	}))
}

func serverHasClass(t *testing.T, name string) bool {
	t.Helper()
	executable, err := filepath.EvalSymlinks(cmp.Or(os.Getenv("KOTLIN_LSP_SERVER"), "/opt/homebrew/bin/kotlin-lsp"))
	check(t, err)
	jars, err := filepath.Glob(filepath.Join(filepath.Dir(executable), "..", "lib", "*.jar"))
	check(t, err)
	for _, jar := range jars {
		if jarHasClass(t, jar, name) {
			return true
		}
	}
	return false
}

func jarHasClass(t *testing.T, jar, name string) bool {
	t.Helper()
	reader, err := zip.OpenReader(jar)
	check(t, err)
	defer reader.Close()
	for _, entry := range reader.File {
		if strings.HasSuffix(entry.Name, "/"+name+".class") {
			return true
		}
	}
	return false
}

func assertContains(t *testing.T, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Errorf("got %s, want a text with %s", got, want)
	}
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
