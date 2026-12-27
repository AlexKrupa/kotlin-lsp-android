package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The init script writes the internal APIs that do not work.
const problemsFileName = "problems.json"

type problem struct {
	Product string `json:"product"`
	Lost    string `json:"lost"`
	API     string `json:"api"`
	Error   string `json:"error"`
}

// NewProblems returns the messages of the last import of the worktree, or none if it returned them
// before. Only one goroutine can call it.
func (client *Client) NewProblems() []string {
	path := filepath.Join(client.cacheDir, importFileName)
	importEnd := modifiedTime(path)
	if !importEnd.After(client.lastImportEnd) {
		return nil
	}
	result, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	client.lastImportEnd = importEnd
	switch string(result) {
	case importFailed:
		return nil
	case importWithoutScript:
		return []string{client.missingScriptMessage()}
	}
	problems, err := readProblems(client.cacheDir)
	if err != nil {
		fmt.Fprintf(os.Stderr, "kotlin-lsp-android: %v\n", err)
	}
	var messages []string
	for _, problem := range problems {
		messages = append(messages, client.message(problem))
	}
	return messages
}

// An older version of the init script wrote no file.
func readProblems(cacheDir string) ([]problem, error) {
	path := filepath.Join(cacheDir, problemsFileName)
	content, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var file struct {
		Problems []problem `json:"problems"`
	}
	if err := json.Unmarshal(content, &file); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return file.Problems, nil
}

const kotlinLSP = "kotlin-lsp"

func (client *Client) message(problem problem) string {
	product := problem.Product
	if product == kotlinLSP {
		product = client.kotlinLSPName()
	}
	return fmt.Sprintf("%s does not work with an internal API that this tool uses.\n"+
		"Lost: %s.\nAPI: %s\nError: %s", product, problem.Lost, problem.API, problem.Error)
}

func (client *Client) missingScriptMessage() string {
	return fmt.Sprintf("the init script lsp-library-sources.gradle did not complete in the import of %s.\n"+
		"Lost: library sources, R names, the compiler options of Android modules, and all code features in "+
		"dynamic feature and test modules.\nLog: %s",
		client.kotlinLSPName(), filepath.Join(client.serverDir, logFileName))
}

func (client *Client) kotlinLSPName() string {
	return strings.TrimSpace(kotlinLSP + " " + client.serverVersion)
}
