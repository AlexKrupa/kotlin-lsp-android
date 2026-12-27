package proxy

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/rclass"
)

const rClassFile = "/R.java"

func locateResources(body []byte) []byte {
	// Skips the decode of most messages.
	if !bytes.Contains(body, []byte(rClassFile+`"`)) {
		return body
	}
	decoder := json.NewDecoder(bytes.NewReader(body))
	// A float64 changes large numbers.
	decoder.UseNumber()
	var message any
	if err := decoder.Decode(&message); err != nil || !replaceLocations(message) {
		return body
	}
	replaced, err := json.Marshal(message)
	if err != nil {
		return body
	}
	return replaced
}

func replaceLocations(value any) (replaced bool) {
	switch value := value.(type) {
	case []any:
		for _, item := range value {
			replaced = replaceLocations(item) || replaced
		}
	case map[string]any:
		for _, item := range value {
			replaced = replaceLocations(item) || replaced
		}
		// The client sends hierarchy items back to the server, which does not know the XML.
		if _, isHierarchyItem := value["selectionRange"]; !isHierarchyItem {
			replaced = replaceLocation(value, "uri", "range") || replaced
		}
		replaced = replaceLocation(value, "targetUri", "targetSelectionRange", "targetRange") || replaced
	}
	return replaced
}

// replaceLocation finds the line of the name in the first range.
func replaceLocation(object map[string]any, uriKey string, rangeKeys ...string) bool {
	uri, _ := object[uriKey].(string)
	if !strings.HasSuffix(uri, rClassFile) {
		return false
	}
	parsed, err := url.Parse(uri)
	if err != nil || parsed.Scheme != "file" {
		return false
	}
	lineIndex, found := startLine(object[rangeKeys[0]])
	if !found {
		return false
	}
	location, found := rclass.Locate(parsed.Path, lineIndex)
	if !found {
		return false
	}
	position := map[string]int{"line": location.LineIndex, "character": location.ColumnIndex}
	object[uriKey] = lsp.FileURI(location.Path)
	for _, key := range rangeKeys {
		object[key] = map[string]any{"start": position, "end": position}
	}
	return true
}

func startLine(textRange any) (int, bool) {
	object, _ := textRange.(map[string]any)
	start, _ := object["start"].(map[string]any)
	line, _ := start["line"].(json.Number)
	lineIndex, err := line.Int64()
	return int(lineIndex), err == nil
}
