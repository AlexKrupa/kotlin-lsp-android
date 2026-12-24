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

func TestImportFailedFindsFailedGradleImport(t *testing.T) {
	failure := `{"jsonrpc":"2.0","method":"intellij/workspaceImportState","params":{"phase":"FINISHED","folders":[{"folderUri":"file:///cache/library-sources/","tool":"json","status":"SUCCESS"},{"folderUri":"file:///project/","tool":"gradle","status":"FAILED","message":"Gradle sync failed"}]}}`

	if !ImportFailed([]byte(failure)) {
		t.Fatalf("ImportFailed(%s) = false, want true", failure)
	}
}

func TestImportFailedIgnoresOtherMessages(t *testing.T) {
	for _, body := range []string{
		`{"jsonrpc":"2.0","method":"intellij/workspaceImportState","params":{"phase":"FINISHED","folders":[{"tool":"gradle","status":"SUCCESS"}]}}`,
		`{"jsonrpc":"2.0","method":"intellij/workspaceImportState","params":{"phase":"FINISHED","folders":[{"tool":"gradle","status":"SUCCESS"},{"tool":"json","status":"FAILED"}]}}`,
		`{"jsonrpc":"2.0","method":"intellij/workspaceImportState","params":{"phase":"STARTED","folders":[{"tool":"gradle","status":"FAILED"}]}}`,
		`{"jsonrpc":"2.0","id":4,"result":{"contents":"intellij/workspaceImportState FAILED"}}`,
	} {
		if ImportFailed([]byte(body)) {
			t.Errorf("ImportFailed(%s) = true, want false", body)
		}
	}
}
