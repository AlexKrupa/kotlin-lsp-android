package lsp

import (
	"bufio"
	"bytes"
	"encoding/json"
	"testing"
)

func TestWriteErrorMessageWritesShowMessageNotification(t *testing.T) {
	var out bytes.Buffer

	err := WriteErrorMessage(&out, "no Gradle root")

	if err != nil {
		t.Fatalf("WriteErrorMessage returned error: %v", err)
	}
	body, err := ReadMessage(bufio.NewReader(&out))
	if err != nil {
		t.Fatalf("ReadMessage returned error: %v", err)
	}
	var message struct {
		JSONRPC string `json:"jsonrpc"`
		Method  string `json:"method"`
		Params  struct {
			Type    int    `json:"type"`
			Message string `json:"message"`
		} `json:"params"`
	}
	if err := json.Unmarshal(body, &message); err != nil {
		t.Fatalf("decode %s: %v", body, err)
	}
	if message.JSONRPC != "2.0" || message.Method != "window/showMessage" || message.Params.Type != 1 || message.Params.Message != "no Gradle root" {
		t.Fatalf("message = %s, want a window/showMessage error with %q", body, "no Gradle root")
	}
}

func TestImportEndGivesResultOfGradleImport(t *testing.T) {
	const jsonSuccess = `{"folderUri":"file:///cache/library-sources/","tool":"json","status":"SUCCESS"}`
	for _, test := range []struct {
		name, phase, folders string
		failed, found        bool
	}{
		{"failure", "FINISHED", jsonSuccess + `,{"tool":"gradle","status":"FAILED","message":"Gradle sync failed"}`, true, true},
		{"success", "FINISHED", `{"tool":"gradle","status":"SUCCESS"}`, false, true},
		{"failure of the json project", "FINISHED", `{"tool":"gradle","status":"SUCCESS"},{"tool":"json","status":"FAILED"}`, false, true},
		{"import of only the json project", "FINISHED", jsonSuccess, false, false},
		{"error of the whole import", "FAILED", "", true, true},
		{"start", "IN_PROGRESS", `{"tool":"gradle","status":"FAILED"}`, false, false},
		{"start of a newer import", "CANCELLED", `{"tool":"gradle","status":"FAILED"}`, false, false},
	} {
		body := `{"jsonrpc":"2.0","method":"intellij/workspaceImportState","params":{"phase":"` + test.phase + `","folders":[` + test.folders + `]}}`

		if got, want := ImportCancelled([]byte(body)), test.phase == "CANCELLED"; got != want {
			t.Errorf("%s: ImportCancelled(%s) = %v, want %v", test.name, body, got, want)
		}
		if failed, found := ImportEnd([]byte(body)); failed != test.failed || found != test.found {
			t.Errorf("%s: ImportEnd(%s) = %v, %v, want %v, %v", test.name, body, failed, found, test.failed, test.found)
		}
	}
}

func TestImportEndIgnoresOtherMessages(t *testing.T) {
	body := `{"jsonrpc":"2.0","id":4,"result":{"contents":"intellij/workspaceImportState FAILED"}}`

	if _, found := ImportEnd([]byte(body)); found {
		t.Errorf("ImportEnd(%s) found an import, want none", body)
	}
}
