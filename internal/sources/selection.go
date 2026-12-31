package sources

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/properties"
)

// HasSelection is false if the separate Gradle run must select the variants again.
func HasSelection(cacheDir string, read properties.Properties) bool {
	allVariants, found := savedAllVariants(cacheDir)
	return found && allVariants == read.AllVariants && !HasOldSelection(cacheDir)
}

// AllVariantsChanged means that the all-variants key changed after the last separate Gradle run.
func AllVariantsChanged(cacheDir string, read properties.Properties) bool {
	allVariants, found := savedAllVariants(cacheDir)
	return found && allVariants != read.AllVariants
}

func savedAllVariants(cacheDir string) (allVariants, found bool) {
	content, err := os.ReadFile(filepath.Join(cacheDir, "variant-selection.json"))
	if err != nil {
		return false, false
	}
	var selection struct {
		AllVariants bool `json:"allVariants"`
	}
	if err := json.Unmarshal(content, &selection); err != nil {
		return false, false
	}
	return selection.AllVariants, true
}

// HasOldSelection means that an import found a change of the modules that needs a new selection.
func HasOldSelection(cacheDir string) bool {
	return exists(filepath.Join(cacheDir, "variant-selection-old"))
}
