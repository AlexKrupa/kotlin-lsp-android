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

// kotlin-lsp sends this notification only to the client of the workspace that is connected for the
// longest time, also if the initialize request of another client started the import.
const importStateMethod = "intellij/workspaceImportState"

// ImportEnd reports whether body is the message of kotlin-lsp about the end of a Gradle import, and
// whether the import failed.
func ImportEnd(body []byte) (failed, found bool) {
	// Most messages are responses, some of them large. The search skips their decode.
	if !bytes.Contains(body, []byte(importStateMethod)) {
		return false, false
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
		return false, false
	}
	if message.Method != importStateMethod {
		return false, false
	}
	// The server also sends IN_PROGRESS, and CANCELLED before the start of a newer import.
	switch message.Params.Phase {
	case "FAILED":
		// An error of the whole import. The folders have no result.
		return true, true
	case "FINISHED":
	default:
		return false, false
	}
	for _, folder := range message.Params.Folders {
		if folder.Tool == "gradle" {
			found = true
			failed = failed || folder.Status == "FAILED"
		}
	}
	return failed, found
}
