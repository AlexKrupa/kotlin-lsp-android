package proxy

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/rclass"
)

func writeRClass(t *testing.T) (javaPath, xmlPath string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	xmlPath = filepath.Join(dir, "with space", "values", "strings.xml")
	writeFile(t, xmlPath, "<resources>\n    <string name=\"title\">A</string>\n</resources>\n")
	listPath := filepath.Join(dir, "modules.json")
	writeFile(t, listPath, fmt.Sprintf(`{"modules": [{"path": ":app", "main": {"namespace": "app", "resourceFolders": [%q], `+
		`"extraNames": [{"type": "string", "name": "with_no_xml"}]}}]}`, filepath.Join(dir, "with space")))
	outputDir := filepath.Join(dir, "r-src")
	if err := rclass.NewWriter(listPath, outputDir).WriteAll(); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(outputDir, "~app", "main", "app", "R.java"), xmlPath
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func lineOf(t *testing.T, path, text string) int {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	before, _, found := strings.Cut(string(content), text)
	if !found {
		t.Fatalf("%s has no text %q", path, text)
	}
	return strings.Count(before, "\n")
}

func rangeAt(line, start, end int) string {
	return fmt.Sprintf(`{"start":{"line":%d,"character":%d},"end":{"line":%d,"character":%d}}`, line, start, line, end)
}

func TestProxyMovesLocationsInRClassToXML(t *testing.T) {
	conn, rootPath := connect(t)
	clientIn, toProxy := io.Pipe()
	defer toProxy.Close()
	fromProxy, clientOut := io.Pipe()
	go func() {
		_ = Run(clientIn, clientOut, conn, lsp.Workspace{Root: rootPath}, noCheck, noImport)
	}()
	replies := bufio.NewReader(fromProxy)
	// The fake server sends each client message back.
	exchange := func(message string) string {
		t.Helper()
		if err := lsp.WriteMessage(toProxy, []byte(message)); err != nil {
			t.Fatal(err)
		}
		reply, err := lsp.ReadMessage(replies)
		if err != nil {
			t.Fatal(err)
		}
		return string(reply)
	}
	exchange(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`)

	javaPath, xmlPath := writeRClass(t)
	java, xml := lsp.FileURI(javaPath), lsp.FileURI(xmlPath)
	title := rangeAt(lineOf(t, javaPath, " title "), 26, 31)
	xmlName := rangeAt(1, 18, 18)
	other := `{"uri":"file:///Main.kt","range":` + rangeAt(3, 0, 4) + `}`
	response := `{"jsonrpc":"2.0","id":9007199254740993,"result":%s}`

	tests := []struct{ name, result, want string }{
		{"Location", `{"uri":"` + java + `","range":` + title + `}`, `{"uri":"` + xml + `","range":` + xmlName + `}`},
		{"list of Location", `[` + other + `,{"uri":"` + java + `","range":` + title + `}]`,
			`[` + other + `,{"uri":"` + xml + `","range":` + xmlName + `}]`},
		{"LocationLink", `[{"originSelectionRange":` + rangeAt(5, 1, 2) + `,"targetUri":"` + java + `","targetRange":` + title + `,"targetSelectionRange":` + title + `}]`,
			`[{"originSelectionRange":` + rangeAt(5, 1, 2) + `,"targetUri":"` + xml + `","targetRange":` + xmlName + `,"targetSelectionRange":` + xmlName + `}]`},
	}
	for _, test := range tests {
		got := exchange(fmt.Sprintf(response, test.result))
		if want := fmt.Sprintf(response, test.want); !sameJSON(t, got, want) {
			t.Errorf("%s: client got %s, want %s", test.name, got, want)
		}
	}

	withNoXML := rangeAt(lineOf(t, javaPath, " with_no_xml "), 26, 37)
	for name, result := range map[string]string{
		"other file":     other,
		"name in no XML": `{"uri":"` + java + `", "range":` + withNoXML + `}`,
		"text":           `{"contents":"see app/R.java"}`,
		"hierarchy item": `[{"name":"title", "uri":"` + java + `","range":` + title + `,"selectionRange":` + title + `}]`,
	} {
		message := fmt.Sprintf(response, result)
		if got := exchange(message); got != message {
			t.Errorf("%s: client got %s, want the same message %s", name, got, message)
		}
	}
}

func sameJSON(t *testing.T, first, second string) bool {
	t.Helper()
	var values [2]any
	for index, text := range []string{first, second} {
		decoder := json.NewDecoder(strings.NewReader(text))
		decoder.UseNumber()
		if err := decoder.Decode(&values[index]); err != nil {
			t.Fatal(err)
		}
	}
	return reflect.DeepEqual(values[0], values[1])
}
