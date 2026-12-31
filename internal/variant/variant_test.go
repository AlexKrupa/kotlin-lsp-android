package variant

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/properties"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/proxy"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/server"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/sources"
)

func TestMain(m *testing.M) {
	// Set starts the watch process with its own executable, which is the test binary here.
	if len(os.Args) == 3 && os.Args[1] == "watch" {
		if err := server.Watch(os.Args[2]); err != nil {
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
	build := exec.Command("go", "build", "-o", binary, "../server/testdata/fakeserver")
	build.Stderr = os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "build fake server:", err)
		os.Exit(1)
	}
	os.Setenv("KOTLIN_LSP_SERVER", binary)
	code := m.Run()
	os.RemoveAll(binDir)
	os.Exit(code)
}

func writeVariants(t *testing.T, cacheDir, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(cacheDir, "variants.json"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

const twoModules = `{"modules": {":app": ["prodDebug", "demoDebug"], ":lib": ["debug"]}, "selected": {}}`

func TestListMergesModules(t *testing.T) {
	cacheDir := t.TempDir()
	writeVariants(t, cacheDir, twoModules)

	names, err := List(cacheDir)

	if err != nil {
		t.Fatal(err)
	}
	want := []string{"debug", "demoDebug", "prodDebug"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("names = %v, want %v", names, want)
	}
}

func TestListWithoutFileFails(t *testing.T) {
	cacheDir := t.TempDir()

	_, err := List(cacheDir)

	if err == nil || !strings.Contains(err.Error(), "init script has not run") {
		t.Fatalf("error = %v, want an error that says the init script has not run", err)
	}
}

func fakeGradlew(t *testing.T, root, body string) {
	t.Helper()
	script := "#!/bin/sh\n" + body + "\n"
	if err := os.WriteFile(filepath.Join(root, "gradlew"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
}

// newRoot returns a root in a new cache root and its cache folder with the variants of twoModules. Its
// server stops at the end of the test.
func newRoot(t *testing.T) (rootPath, cacheDir string) {
	t.Helper()
	cacheRoot := t.TempDir()
	t.Setenv("KOTLIN_LSP_CACHE", cacheRoot)
	t.Cleanup(func() {
		if _, err := server.StopAll(cacheRoot); err != nil {
			t.Error(err)
		}
	})
	rootPath = t.TempDir()
	cacheDir = root.CacheDir(rootPath)
	if err := os.Mkdir(cacheDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeVariants(t, cacheDir, twoModules)
	return rootPath, cacheDir
}

// editor is a connected LSP client of a root, behind the proxy.
type editor struct {
	cacheDir string
	ended    chan error
}

type importObserver struct {
	*server.Client
	imported chan<- bool
}

func (client importObserver) Imported(failed bool) {
	client.Client.Imported(failed)
	client.imported <- failed
}

// openEditor returns an editor after the first import of the root.
func openEditor(t *testing.T, rootPath string) editor {
	t.Helper()
	worktree, err := server.OpenWorktree(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer worktree.Close()
	client, err := worktree.Connect(properties.Properties{IdleStop: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	clientIn, input := io.Pipe()
	t.Cleanup(func() { input.Close() })
	imported := make(chan bool, 10)
	editor := editor{cacheDir: worktree.CacheDir, ended: make(chan error, 1)}
	workspace := lsp.Workspace{Root: rootPath, Projects: sources.Projects(rootPath, worktree.CacheDir, properties.Properties{})}
	go func() {
		editor.ended <- proxy.Run(clientIn, io.Discard, importObserver{client, imported}, workspace)
	}()
	for _, message := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"initialized","params":{}}`,
	} {
		if err := lsp.WriteMessage(input, []byte(message)); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case <-imported:
	case <-time.After(5 * time.Second):
		t.Fatal("no first import")
	}
	return editor
}

// serverPID returns the process ID of the running server of the last client.
func (editor editor) serverPID(t *testing.T) string {
	t.Helper()
	if !server.Opened(editor.cacheDir) {
		t.Fatal("the server does not run")
	}
	_, pid, _ := strings.Cut(readFile(t, filepath.Join(editor.cacheDir, "server")), " ")
	return pid
}

func (editor editor) assertConnected(t *testing.T) {
	t.Helper()
	select {
	case err := <-editor.ended:
		t.Fatalf("the editor lost its connection: %v", err)
	default:
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

// initializedVariants returns the variant of each initialize request that the server of the root got.
func initializedVariants(t *testing.T, rootPath string) []string {
	t.Helper()
	var variants []string
	for line := range strings.Lines(readFile(t, filepath.Join(root.ServerDir(rootPath), "initializes"))) {
		var request struct {
			Params struct {
				InitializationOptions struct {
					Projects []lsp.Project `json:"projects"`
				} `json:"initializationOptions"`
			} `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &request); err != nil {
			t.Fatal(err)
		}
		variants = append(variants, request.Params.InitializationOptions.Projects[0].Env["LSP_ANDROID_VARIANT"])
	}
	return variants
}

func TestSetRejectsUnknownName(t *testing.T) {
	rootPath, cacheDir := newRoot(t)
	marker := filepath.Join(rootPath, "marker")
	fakeGradlew(t, rootPath, "touch "+marker)

	err := Set(rootPath, "prodBeta")

	if err == nil {
		t.Fatal("Set accepted an unknown name")
	}
	for _, known := range []string{"prodBeta", "debug", "demoDebug", "prodDebug"} {
		if !strings.Contains(err.Error(), known) {
			t.Errorf("error %q does not contain %q", err, known)
		}
	}
	if _, err := os.Stat(filepath.Join(cacheDir, "variant")); err == nil {
		t.Error("variant file exists after a rejected name")
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("gradlew ran after a rejected name")
	}
}

func TestSetOnlySavesVariantAndRunsGradleWithNoServer(t *testing.T) {
	rootPath, cacheDir := newRoot(t)
	report := filepath.Join(rootPath, "report")
	fakeGradlew(t, rootPath, `echo "$LSP_ANDROID_VARIANT" > `+report)

	if err := Set(rootPath, "demoDebug"); err != nil {
		t.Fatal(err)
	}

	if variant := readFile(t, filepath.Join(cacheDir, "variant")); variant != "demoDebug\n" {
		t.Errorf("variant file = %q, want %q", variant, "demoDebug\n")
	}
	if recorded := readFile(t, report); recorded != "demoDebug\n" {
		t.Errorf("gradlew saw LSP_ANDROID_VARIANT = %q, want demoDebug", recorded)
	}
	if _, err := os.Stat(root.ServerDir(rootPath)); err == nil {
		t.Error("Set started a server")
	}
}

func TestSetGivesVariantToRunningServerAndKeepsClients(t *testing.T) {
	rootPath, cacheDir := newRoot(t)
	fakeGradlew(t, rootPath, "")
	editor := openEditor(t, rootPath)
	pid := editor.serverPID(t)

	// The second change has the same variant, so it starts no import.
	for range 2 {
		if err := Set(rootPath, "demoDebug"); err != nil {
			t.Fatal(err)
		}
	}

	if got := editor.serverPID(t); got != pid {
		t.Errorf("process ID of the server = %s after the change, want %s", got, pid)
	}
	editor.assertConnected(t)
	if got, want := initializedVariants(t, rootPath), []string{"", "demoDebug", "demoDebug"}; !slices.Equal(got, want) {
		t.Errorf("variants of the clients = %q, want %q", got, want)
	}
	if got := readFile(t, filepath.Join(cacheDir, "import")); got != "succeeded" {
		t.Errorf("import record = %q, want succeeded", got)
	}
	if _, err := os.Stat(filepath.Join(root.ServerDir(rootPath), "watch.log")); err != nil {
		t.Errorf("Set started no watch process: %v", err)
	}
}

func TestSetWaitsForNoImportAfterInterruptedSet(t *testing.T) {
	rootPath, cacheDir := newRoot(t)
	fakeGradlew(t, rootPath, "")
	variantPath := filepath.Join(cacheDir, "variant")
	if err := os.WriteFile(variantPath, []byte("demoDebug\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	openEditor(t, rootPath)
	// An interrupted Set saved another variant, but the server did not get it.
	if err := os.WriteFile(variantPath, []byte("prodDebug\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	set := make(chan error, 1)

	go func() { set <- Set(rootPath, "demoDebug") }()

	select {
	case err := <-set:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Set waits for an import that the server does not start")
	}
}

func TestSetWithNoConnectedClientOpensRootAgain(t *testing.T) {
	rootPath, _ := newRoot(t)
	fakeGradlew(t, rootPath, "")
	worktree, err := server.OpenWorktree(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	client, err := worktree.Connect(properties.Properties{IdleStop: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	client.Close()
	worktree.Close()

	if err := Set(rootPath, "demoDebug"); err != nil {
		t.Fatal(err)
	}

	if got := initializedVariants(t, rootPath); !slices.Equal(got, []string{"demoDebug"}) {
		t.Errorf("variants of the clients = %q, want only demoDebug", got)
	}
}

func TestSetGivesVariantToServerAfterFailedGradleRun(t *testing.T) {
	rootPath, _ := newRoot(t)
	fakeGradlew(t, rootPath, "exit 3")
	editor := openEditor(t, rootPath)

	err := Set(rootPath, "debug")

	if err == nil || !strings.Contains(err.Error(), rootPath) {
		t.Fatalf("error = %v, want the Prepare error that names %s", err, rootPath)
	}
	editor.assertConnected(t)
	if got, want := initializedVariants(t, rootPath), []string{"", "debug"}; !slices.Equal(got, want) {
		t.Errorf("variants of the clients = %q, want %q", got, want)
	}
}

func TestSetFailsAfterFailedImport(t *testing.T) {
	rootPath, _ := newRoot(t)
	fakeGradlew(t, rootPath, "")
	editor := openEditor(t, rootPath)
	if err := os.WriteFile(filepath.Join(rootPath, "fail-import"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	err := Set(rootPath, "debug")

	if err == nil || !strings.Contains(err.Error(), "server.log") {
		t.Fatalf("error = %v, want the import error with the path of server.log", err)
	}
	editor.assertConnected(t)
	if err := Set(rootPath, "debug"); err == nil {
		t.Fatal("Set with the same variant returned no error after the failed import")
	}
}

func TestSetKeepsNewClientsOutUntilPrepareEnds(t *testing.T) {
	rootPath, _ := newRoot(t)
	started, finish := filepath.Join(rootPath, "started"), filepath.Join(rootPath, "finish")
	fakeGradlew(t, rootPath, "touch "+started+"; while [ ! -e "+finish+" ]; do sleep 0.05; done")
	set := make(chan error, 1)
	go func() { set <- Set(rootPath, "demoDebug") }()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("gradlew did not start")
		}
	}

	opened := make(chan error, 1)
	go func() {
		worktree, err := server.OpenWorktree(rootPath)
		if err == nil {
			worktree.Close()
		}
		opened <- err
	}()

	select {
	case err := <-opened:
		t.Errorf("the worktree opened during the Gradle run, error: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := os.WriteFile(finish, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := <-set; err != nil {
		t.Errorf("Set returned error: %v", err)
	}
	if err := <-opened; err != nil {
		t.Errorf("OpenWorktree returned error: %v", err)
	}
}

func TestRefreshImportsNewSelectionOnce(t *testing.T) {
	rootPath, cacheDir := newRoot(t)
	oldMark, report := filepath.Join(cacheDir, "variant-selection-old"), filepath.Join(rootPath, "report")
	fakeGradlew(t, rootPath, "echo run >> "+report+"; echo new > "+filepath.Join(cacheDir, "variant-selection.json")+"; rm "+oldMark)
	editor := openEditor(t, rootPath)
	if err := os.WriteFile(oldMark, nil, 0o644); err != nil {
		t.Fatal(err)
	}

	for range 2 {
		if err := Refresh(rootPath); err != nil {
			t.Fatal(err)
		}
	}

	if got := readFile(t, report); got != "run\n" {
		t.Errorf("Gradle runs = %q, want one", got)
	}
	editor.assertConnected(t)
	if got := initializedVariants(t, rootPath); len(got) != 2 {
		t.Errorf("the server got %d clients, want the editor and one short client", len(got))
	}
}
