package lsp

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// Project is an entry of the initializationOptions.projects list of kotlin-lsp.
// Path is a file:// URI.
type Project struct {
	Type string `json:"type"`
	Path string `json:"path"`
	// Env adds variables to the environment of the import. A changed value starts an import.
	Env      map[string]string `json:"env,omitempty"`
	JavaHome string            `json:"java-home,omitempty"`
}

// Workspace is what the binary adds to the initialize request of a client.
type Workspace struct {
	Root     string
	Projects []Project
	// IndexSource is the root of another workspace, or "". kotlin-lsp starts with a copy of its index
	// if Root has no index.
	IndexSource string
}

// RewriteInitialize adds the projects to an initialize request and sets its root fields to the root.
// kotlin-lsp picks the index folder from the exact text of rootPath, rootUri, and the
// workspaceFolders URIs. With the same text, all clients of a root share one index.
func RewriteInitialize(body []byte, workspace Workspace) ([]byte, error) {
	var message map[string]json.RawMessage
	if err := json.Unmarshal(body, &message); err != nil {
		return nil, fmt.Errorf("decode LSP message: %w", err)
	}
	var method string
	if err := json.Unmarshal(message["method"], &method); err != nil || method != "initialize" {
		return body, nil
	}

	params, err := decodeObject(message["params"], "params")
	if err != nil {
		return nil, err
	}
	uri := FileURI(workspace.Root)
	for name, value := range map[string]any{
		"rootPath":         workspace.Root,
		"rootUri":          uri,
		"workspaceFolders": []map[string]string{{"uri": uri, "name": filepath.Base(workspace.Root)}},
	} {
		if params[name], err = json.Marshal(value); err != nil {
			return nil, fmt.Errorf("encode %s for %s: %w", name, workspace.Root, err)
		}
	}
	options, err := decodeObject(params["initializationOptions"], "initializationOptions")
	if err != nil {
		return nil, err
	}
	var existing []json.RawMessage
	if raw, found := options["projects"]; found && string(raw) != "null" {
		if err := json.Unmarshal(raw, &existing); err != nil {
			return nil, fmt.Errorf("decode initializationOptions.projects: %w", err)
		}
	}
	for _, project := range workspace.Projects {
		encoded, err := json.Marshal(project)
		if err != nil {
			return nil, fmt.Errorf("encode project %+v: %w", project, err)
		}
		existing = append(existing, encoded)
	}

	if options["projects"], err = json.Marshal(existing); err != nil {
		return nil, fmt.Errorf("encode projects: %w", err)
	}
	if workspace.IndexSource != "" {
		if options["fromWorkspace"], err = json.Marshal(FileURI(workspace.IndexSource)); err != nil {
			return nil, fmt.Errorf("encode fromWorkspace %s: %w", workspace.IndexSource, err)
		}
	}
	if params["initializationOptions"], err = json.Marshal(options); err != nil {
		return nil, fmt.Errorf("encode initializationOptions: %w", err)
	}
	if message["params"], err = json.Marshal(params); err != nil {
		return nil, fmt.Errorf("encode params: %w", err)
	}
	return json.Marshal(message)
}

func InitializeRequest(id int, workspace Workspace) ([]byte, error) {
	body, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  "initialize",
		"params": map[string]any{
			"processId":    os.Getpid(),
			"capabilities": map[string]any{"window": map[string]any{"workDoneProgress": true}},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("encode initialize for %s: %w", workspace.Root, err)
	}
	return RewriteInitialize(body, workspace)
}

// kotlin-lsp adds this suffix to the index folder in its initialize response.
const indexDirSuffix = "/index/kotlin-server"

func IndexDir(response []byte) (string, bool) {
	var message struct {
		Result struct {
			Capabilities struct {
				Experimental struct {
					IndexDir string `json:"indexDir"`
				} `json:"experimental"`
			} `json:"capabilities"`
		} `json:"result"`
	}
	if err := json.Unmarshal(response, &message); err != nil {
		return "", false
	}
	return strings.CutSuffix(message.Result.Capabilities.Experimental.IndexDir, indexDirSuffix)
}

// ServerVersion returns the version of kotlin-lsp in its initialize response, for example
// "271.6135.0", or "".
func ServerVersion(response []byte) string {
	var message struct {
		Result struct {
			ServerInfo struct {
				Version string `json:"version"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal(response, &message); err != nil {
		return ""
	}
	return strings.TrimPrefix(message.Result.ServerInfo.Version, "ILS-")
}

func FileURI(path string) string {
	return (&url.URL{Scheme: "file", Path: path}).String()
}

func decodeObject(raw json.RawMessage, name string) (map[string]json.RawMessage, error) {
	object := map[string]json.RawMessage{}
	if len(raw) == 0 || string(raw) == "null" {
		return object, nil
	}
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil, fmt.Errorf("decode %s as object: %w", name, err)
	}
	return object, nil
}
