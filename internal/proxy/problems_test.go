package proxy

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/properties"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/server"
)

const (
	gradleStarted = `{"jsonrpc":"2.0","method":"intellij/importLog","params":{"type":3,"message":"Importing with Gradle","tool":"Gradle","failed":false,"succeeded":false,"started":true}}`
	gradleOutput  = `{"jsonrpc":"2.0","method":"intellij/importLog","params":{"type":3,"message":"> Task","tool":"Gradle","failed":false,"succeeded":false,"started":false}}`
	jsonStarted   = `{"jsonrpc":"2.0","method":"intellij/importLog","params":{"type":3,"message":"Importing with Json","tool":"Json","failed":false,"succeeded":false,"started":true}}`
	succeeded     = `{"jsonrpc":"2.0","method":"intellij/workspaceImportState","params":{"phase":"FINISHED","folders":[{"tool":"gradle","status":"SUCCESS"},{"tool":"json","status":"SUCCESS"}]}}`
	cancelled     = `{"jsonrpc":"2.0","method":"intellij/workspaceImportState","params":{"phase":"CANCELLED","folders":[]}}`
	failed        = `{"jsonrpc":"2.0","method":"intellij/workspaceImportState","params":{"phase":"FINISHED","folders":[{"tool":"gradle","status":"FAILED"}]}}`

	agpProblem = `{"problems":[{"product":"AGP 9.6.0","lost":"a feature","api":"Class.function","error":"NoSuchMethodException"}]}`
	agpMessage = "kotlin-lsp-android: AGP 9.6.0 does not work with an internal API that this tool uses.\n" +
		"Lost: a feature.\nAPI: Class.function\nError: NoSuchMethodException"
)

type editor struct {
	cacheDir string
	input    io.Writer
	shown    chan string
}

func openEditor(t *testing.T, rootPath string) editor {
	t.Helper()
	worktree, err := server.OpenWorktree(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer worktree.Close()
	client, err := worktree.Connect(properties.Properties{})
	if err != nil {
		t.Fatal(err)
	}
	return edit(t, client, rootPath)
}

func edit(t *testing.T, client *server.Client, rootPath string) editor {
	t.Helper()
	clientIn, input := io.Pipe()
	output, clientOut := io.Pipe()
	ended := make(chan struct{})
	go func() {
		_ = Run(clientIn, clientOut, client, lsp.Workspace{Root: rootPath})
		clientOut.Close()
		close(ended)
	}()
	t.Cleanup(func() {
		input.Close()
		<-ended
	})
	opened := editor{cacheDir: root.CacheDir(rootPath), input: input, shown: make(chan string, 10)}
	go func() {
		reader := bufio.NewReader(output)
		for {
			body, err := lsp.ReadMessage(reader)
			if err != nil {
				return
			}
			var message struct {
				Method string `json:"method"`
				Params struct {
					Message string `json:"message"`
				} `json:"params"`
			}
			if json.Unmarshal(body, &message) == nil && message.Method == "window/showMessage" {
				opened.shown <- message.Params.Message
			}
		}
	}()
	opened.receive(t, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)
	return opened
}

// receive makes the fake server send the messages, because it sends each client message back.
func (editor editor) receive(t *testing.T, messages ...string) {
	t.Helper()
	for _, message := range messages {
		if err := lsp.WriteMessage(editor.input, []byte(message)); err != nil {
			t.Fatal(err)
		}
	}
}

func (editor editor) write(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(editor.cacheDir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (editor editor) expectMessage(t *testing.T, want string) {
	t.Helper()
	select {
	case got := <-editor.shown:
		if !strings.Contains(got, want) {
			t.Fatalf("message = %q, want %q", got, want)
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("no message %q", want)
	}
}

func (editor editor) expectNoMessage(t *testing.T) {
	t.Helper()
	select {
	case got := <-editor.shown:
		t.Fatalf("message = %q, want no message", got)
	case <-time.After(20 * problemsInterval):
	}
}

func TestProxyShowsProblemOnceForEachClient(t *testing.T) {
	client, rootPath := connect(t)
	first := edit(t, client, rootPath)
	first.write(t, "problems.json", agpProblem)

	first.expectNoMessage(t)
	first.receive(t, succeeded)
	first.expectMessage(t, agpMessage)
	first.receive(t, succeeded)
	first.expectNoMessage(t)

	second := openEditor(t, rootPath)
	second.expectMessage(t, agpMessage)

	first.write(t, "problems.json", strings.Replace(agpProblem, "AGP 9.6.0", "kotlin-lsp", 1))
	first.receive(t, succeeded)
	for _, editor := range []editor{first, second} {
		editor.expectMessage(t, "kotlin-lsp-android: kotlin-lsp 271.2085.0 does not work")
	}
}

func TestProxyShowsNoProblemOfEarlierSession(t *testing.T) {
	client, rootPath := connect(t)
	cacheDir := root.CacheDir(rootPath)
	client.Imported(false)
	client.Close()
	if err := os.WriteFile(filepath.Join(cacheDir, "problems.json"), []byte(agpProblem), 0o644); err != nil {
		t.Fatal(err)
	}

	first := openEditor(t, rootPath)
	second := openEditor(t, rootPath)

	first.expectNoMessage(t)
	second.expectNoMessage(t)
}

func TestProxyIgnoresMissingInitScriptOfOlderServer(t *testing.T) {
	first, rootPath := connect(t)
	first.Close()
	started := time.Now().AddDate(-1, 0, 0)
	if err := os.Chtimes(filepath.Join(root.ServerDir(rootPath), "pid"), started, started); err != nil {
		t.Fatal(err)
	}
	editor := openEditor(t, rootPath)

	editor.receive(t, gradleStarted, succeeded)

	editor.expectNoMessage(t)
}

func TestProxyReportsImportWithoutInitScript(t *testing.T) {
	client, rootPath := connect(t)
	first := edit(t, client, rootPath)
	second := openEditor(t, rootPath)

	first.receive(t, gradleStarted, gradleOutput, succeeded)

	for _, editor := range []editor{first, second} {
		editor.expectMessage(t, "the init script lsp-library-sources.gradle did not complete in the import of kotlin-lsp 271.2085.0")
	}
}

func TestProxyShowsNoMessage(t *testing.T) {
	tests := []struct {
		name     string
		messages []string
		problems string
		// The init script sets the time of last-import, also with an old Gradle. A suspended client reads
		// the start of the import after that.
		scriptRan bool
	}{
		{name: "after the init script ran", messages: []string{gradleStarted, succeeded}, scriptRan: true},
		{name: "after a failed import", messages: []string{gradleStarted, failed}, problems: agpProblem},
		{name: "after an import of only the json project", messages: []string{jsonStarted, succeeded}},
		{name: "after a cancelled import", messages: []string{gradleStarted, cancelled, jsonStarted, succeeded}},
		{name: "after an import with an unknown start", messages: []string{gradleOutput, succeeded}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client, rootPath := connect(t)
			editor := edit(t, client, rootPath)
			if test.scriptRan {
				editor.write(t, "last-import", "")
			}
			if test.problems != "" {
				editor.write(t, "problems.json", test.problems)
			}
			editor.receive(t, test.messages...)

			editor.expectNoMessage(t)
			if _, err := os.Stat(filepath.Join(editor.cacheDir, "import")); err != nil {
				t.Fatal(err)
			}
		})
	}
}
