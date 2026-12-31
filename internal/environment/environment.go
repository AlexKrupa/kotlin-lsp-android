// Package environment makes the environment of the server and of Gradle. A server has no value of one
// worktree in its environment: it gets the values of Worktree in the initialize request.
package environment

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/properties"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
)

const (
	outputName      = "KOTLIN_LSP_ANDROID_OUTPUT"
	variantName     = "LSP_ANDROID_VARIANT"
	javaHomeName    = "JAVA_HOME"
	allVariantsName = "KOTLIN_LSP_ANDROID_ALL_VARIANTS"
	// Nothing reads the value. kotlin-lsp starts an import when it changes.
	selectionName = "KOTLIN_LSP_ANDROID_VARIANT_SELECTION"
)

// Worktree gives the variables that the init script and the Gradle build of one worktree read.
func Worktree(cacheDir string, read properties.Properties) map[string]string {
	values := map[string]string{outputName: cacheDir}
	if content, err := os.ReadFile(filepath.Join(cacheDir, "variant")); err == nil {
		values[variantName] = strings.TrimSpace(string(content))
	}
	if content, err := os.ReadFile(filepath.Join(cacheDir, "variant-selection.json")); err == nil {
		hash := sha256.Sum256(content)
		values[selectionName] = hex.EncodeToString(hash[:])
	}
	if read.AllVariants {
		values[allVariantsName] = "true"
	}
	if read.JavaHome != "" {
		values[javaHomeName] = read.JavaHome
	}
	return values
}

func Gradle(cacheDir string, read properties.Properties) []string {
	values := importValues()
	maps.Copy(values, Worktree(cacheDir, read))
	return inherit(values)
}

func Server(scriptPath, heap string) []string {
	options := []string{"-Dcom.jetbrains.ls.imports.gradle.init.scripts=" + scriptPath}
	if heap != "" {
		options = append(options, "-Xmx"+heap)
	}
	values := importValues()
	values["IJ_JAVA_OPTIONS"] = appendOptions(os.Getenv("IJ_JAVA_OPTIONS"), options...)
	// macOS keeps freed large blocks for reuse, which adds more than 1 GB to a server. `man malloc`
	// does not describe the variable.
	values["MallocLargeCache"] = "0"
	return inherit(values, "PWD", "OLDPWD")
}

// importValues gives the variables of each Gradle run, in the server or separate.
func importValues() map[string]string {
	return map[string]string{
		"ORG_GRADLE_PROJECT_android.onlyEnableUnitTestForTheTestedBuildType": "false",
		"KOTLIN_LSP_GRADLE_SOURCES": filepath.Join(root.CacheRoot(), "gradle-sources"),
		"JAVA_TOOL_OPTIONS":         appendOptions(os.Getenv("JAVA_TOOL_OPTIONS"), "-Dorg.gradle.isolated-projects=false"),
	}
}

// inherit adds values to the environment of this process. It never inherits a value of a worktree,
// because this process can have the value of another one.
func inherit(values map[string]string, dropped ...string) []string {
	dropped = append(dropped, outputName, variantName, javaHomeName, allVariantsName, selectionName)
	env := slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		_, replaced := values[name]
		return replaced || slices.Contains(dropped, name)
	})
	for _, name := range slices.Sorted(maps.Keys(values)) {
		env = append(env, name+"="+values[name])
	}
	return env
}

func appendOptions(inherited string, options ...string) string {
	if inherited == "" {
		return strings.Join(options, " ")
	}
	return strings.Join(append([]string{inherited}, options...), " ")
}
