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

func WriteErrorResponse(w io.Writer, id json.RawMessage, code int, text string) error {
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"error":   map[string]any{"code": code, "message": text},
	})
	if err != nil {
		return fmt.Errorf("encode error response %q: %w", text, err)
	}
	return WriteMessage(w, body)
}

const progressMethod = "$/progress"

// kotlin-lsp sends these notifications only to the client of the workspace that is connected for the
// longest time, also if the initialize request of another client started the import.
const (
	importStateMethod = "intellij/workspaceImportState"
	importLogMethod   = "intellij/importLog"
)

// ImportStarted reports whether body is the message of kotlin-lsp about the start of a Gradle import.
// ImportEnd also finds the end of an import of only the json project, which repeats the last result of
// Gradle.
func ImportStarted(body []byte) bool {
	if !bytes.Contains(body, []byte(importLogMethod)) {
		return false
	}
	var message struct {
		Method string `json:"method"`
		Params struct {
			Tool    string `json:"tool"`
			Started bool   `json:"started"`
		} `json:"params"`
	}
	if err := json.Unmarshal(body, &message); err != nil {
		return false
	}
	return message.Method == importLogMethod && message.Params.Started && message.Params.Tool == "Gradle"
}

// ImportCancelled reports whether body is the message of kotlin-lsp about a cancelled import, which has
// no message about its end.
func ImportCancelled(body []byte) bool {
	state, found := readImportState(body)
	return found && state.Phase == "CANCELLED"
}

// ImportEnd reports whether body is the message of kotlin-lsp about the end of a Gradle import, and
// whether the import failed.
func ImportEnd(body []byte) (failed, found bool) {
	state, found := readImportState(body)
	if !found {
		return false, false
	}
	// The server also sends IN_PROGRESS, and CANCELLED before the start of a newer import.
	switch state.Phase {
	case "FAILED":
		// An error of the whole import. The folders have no result.
		return true, true
	case "FINISHED":
	default:
		return false, false
	}
	found = false
	for _, folder := range state.Folders {
		if folder.Tool == "gradle" {
			found = true
			failed = failed || folder.Status == "FAILED"
		}
	}
	return failed, found
}

// ProgressChange returns 1 for the start of a progress report, for example of the indexing, -1 for its
// end, and 0 for each other message.
func ProgressChange(body []byte) int {
	if !bytes.Contains(body, []byte(progressMethod)) {
		return 0
	}
	var message struct {
		Method string `json:"method"`
		Params struct {
			Value struct {
				Kind string `json:"kind"`
			} `json:"value"`
		} `json:"params"`
	}
	if err := json.Unmarshal(body, &message); err != nil || message.Method != progressMethod {
		return 0
	}
	switch message.Params.Value.Kind {
	case "begin":
		return 1
	case "end":
		return -1
	default:
		return 0
	}
}

type importState struct {
	Phase   string `json:"phase"`
	Folders []struct {
		Tool   string `json:"tool"`
		Status string `json:"status"`
	} `json:"folders"`
}

func readImportState(body []byte) (state importState, found bool) {
	// Most messages are responses, some of them large. The search skips their decode.
	if !bytes.Contains(body, []byte(importStateMethod)) {
		return importState{}, false
	}
	var message struct {
		Method string      `json:"method"`
		Params importState `json:"params"`
	}
	if err := json.Unmarshal(body, &message); err != nil || message.Method != importStateMethod {
		return importState{}, false
	}
	return message.Params, true
}
