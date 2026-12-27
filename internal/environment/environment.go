// Package environment makes the environment of the server and of Gradle. A server has no value of one
// worktree in its environment: it gets the values of Worktree in the initialize request.
package environment

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
)

const (
	outputName   = "KOTLIN_LSP_ANDROID_OUTPUT"
	variantName  = "LSP_ANDROID_VARIANT"
	javaHomeName = "JAVA_HOME"
)

// Worktree gives the variables that the init script and the Gradle build of one worktree read.
func Worktree(cacheDir, javaHome string) map[string]string {
	values := map[string]string{outputName: cacheDir}
	if content, err := os.ReadFile(filepath.Join(cacheDir, "variant")); err == nil {
		values[variantName] = strings.TrimSpace(string(content))
	}
	if javaHome != "" {
		values[javaHomeName] = javaHome
	}
	return values
}

// Gradle gives the environment of a separate Gradle run of one worktree.
func Gradle(cacheDir, javaHome string) []string {
	values := importValues()
	maps.Copy(values, Worktree(cacheDir, javaHome))
	return inherit(values)
}

// Server gives the environment of the server, whose imports run the init script at scriptPath.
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
	dropped = append(dropped, outputName, variantName, javaHomeName)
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
