package lsp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// messageTypeError is the MessageType.Error of the LSP specification.
const messageTypeError = 1

// WriteErrorMessage writes a window/showMessage notification. A server can send it before its
// initialize response.
func WriteErrorMessage(w io.Writer, text string) error {
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"method":  "window/showMessage",
		"params":  map[string]any{"type": messageTypeError, "message": text},
	})
	if err != nil {
		return fmt.Errorf("encode window/showMessage %q: %w", text, err)
	}
	return WriteMessage(w, body)
}

// kotlin-lsp sends this notification only to the client whose initialize started the import.
const importStateMethod = "intellij/workspaceImportState"

// ImportFailed reports whether body is the message of kotlin-lsp about the end of an import whose
// Gradle part failed.
func ImportFailed(body []byte) bool {
	// Most messages are responses, some of them large. The search skips their decode.
	if !bytes.Contains(body, []byte(importStateMethod)) {
		return false
	}
	var message struct {
		Method string `json:"method"`
		Params struct {
			Phase   string `json:"phase"`
			Folders []struct {
				Tool   string `json:"tool"`
				Status string `json:"status"`
			} `json:"folders"`
		} `json:"params"`
	}
	if err := json.Unmarshal(body, &message); err != nil {
		return false
	}
	if message.Method != importStateMethod || message.Params.Phase != "FINISHED" {
		return false
	}
	for _, folder := range message.Params.Folders {
		if folder.Tool == "gradle" && folder.Status == "FAILED" {
			return true
		}
	}
	return false
}
