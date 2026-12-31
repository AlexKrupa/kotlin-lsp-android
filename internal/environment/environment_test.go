package environment

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/properties"
)

const gradleOptions = "-Dorg.gradle.isolated-projects=false"

// valuesOf fails for a variable with two entries, because each reader can take another one.
func valuesOf(t *testing.T, env []string) map[string]string {
	t.Helper()
	values := map[string]string{}
	for _, entry := range env {
		name, value, _ := strings.Cut(entry, "=")
		if _, found := values[name]; found {
			t.Fatalf("%s appears more than once in %v", name, env)
		}
		values[name] = value
	}
	return values
}

func writeVariant(t *testing.T, cacheDir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(cacheDir, "variant"), []byte("prodDebug\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWorktreeGivesFolderVariantAndJavaHome(t *testing.T) {
	cacheDir := t.TempDir()
	writeVariant(t, cacheDir)

	got := Worktree(cacheDir, properties.Properties{JavaHome: "/zulu-21"})

	want := map[string]string{"KOTLIN_LSP_ANDROID_OUTPUT": cacheDir, "LSP_ANDROID_VARIANT": "prodDebug", "JAVA_HOME": "/zulu-21"}
	if !maps.Equal(got, want) {
		t.Fatalf("Worktree = %v, want %v", got, want)
	}
}

func TestWorktreeOmitsMissingValues(t *testing.T) {
	cacheDir := t.TempDir()

	got := Worktree(cacheDir, properties.Properties{})

	if want := map[string]string{"KOTLIN_LSP_ANDROID_OUTPUT": cacheDir}; !maps.Equal(got, want) {
		t.Fatalf("Worktree = %v, want %v", got, want)
	}
}

func TestWorktreeChangesWithSelectionAndAllVariants(t *testing.T) {
	cacheDir := t.TempDir()
	writeSelection := func(content string) {
		if err := os.WriteFile(filepath.Join(cacheDir, "variant-selection.json"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeSelection("first")
	first := Worktree(cacheDir, properties.Properties{})
	if again := Worktree(cacheDir, properties.Properties{}); !maps.Equal(first, again) {
		t.Errorf("Worktree = %v, then %v with the same selection", first, again)
	}

	writeSelection("second")

	if second := Worktree(cacheDir, properties.Properties{}); maps.Equal(first, second) {
		t.Errorf("Worktree = %v with both selections", second)
	}
	if got := Worktree(cacheDir, properties.Properties{AllVariants: true})["KOTLIN_LSP_ANDROID_ALL_VARIANTS"]; got != "true" {
		t.Errorf("KOTLIN_LSP_ANDROID_ALL_VARIANTS = %q, want true", got)
	}
}

func TestGradleReplacesInheritedValues(t *testing.T) {
	cacheRoot := t.TempDir()
	t.Setenv("KOTLIN_LSP_CACHE", cacheRoot)
	t.Setenv("KOTLIN_LSP_ANDROID_OUTPUT", "/stale")
	t.Setenv("LSP_ANDROID_VARIANT", "stale")
	t.Setenv("JAVA_HOME", "/stale")
	t.Setenv("JAVA_TOOL_OPTIONS", "-Xmx1g")
	cacheDir := t.TempDir()
	writeVariant(t, cacheDir)

	got := valuesOf(t, Gradle(cacheDir, properties.Properties{JavaHome: "/zulu-21"}))

	want := map[string]string{
		"KOTLIN_LSP_ANDROID_OUTPUT": cacheDir,
		"LSP_ANDROID_VARIANT":       "prodDebug",
		"JAVA_HOME":                 "/zulu-21",
		"JAVA_TOOL_OPTIONS":         "-Xmx1g " + gradleOptions,
		"KOTLIN_LSP_GRADLE_SOURCES": filepath.Join(cacheRoot, "gradle-sources"),
		"ORG_GRADLE_PROJECT_android.onlyEnableUnitTestForTheTestedBuildType": "false",
	}
	for name, value := range want {
		if got[name] != value {
			t.Errorf("%s = %q, want %q", name, got[name], value)
		}
	}
}

func TestGradleDoesNotInheritVariant(t *testing.T) {
	t.Setenv("LSP_ANDROID_VARIANT", "stale")

	got := valuesOf(t, Gradle(t.TempDir(), properties.Properties{}))

	if variant, found := got["LSP_ANDROID_VARIANT"]; found {
		t.Fatalf("LSP_ANDROID_VARIANT = %q, want it not set", variant)
	}
}

func TestServerHasOptionsAndNoValueOfWorktree(t *testing.T) {
	t.Setenv("IJ_JAVA_OPTIONS", "-Da=b")
	t.Setenv("JAVA_TOOL_OPTIONS", "")
	worktreeNames := []string{"KOTLIN_LSP_ANDROID_OUTPUT", "LSP_ANDROID_VARIANT", "JAVA_HOME", "PWD"}
	for _, name := range worktreeNames {
		t.Setenv(name, "/worktree")
	}

	got := valuesOf(t, Server("/cache/script.gradle", "6g"))

	want := map[string]string{
		"IJ_JAVA_OPTIONS":   "-Da=b -Dcom.jetbrains.ls.imports.gradle.init.scripts=/cache/script.gradle -Xmx6g",
		"JAVA_TOOL_OPTIONS": gradleOptions,
		"MallocLargeCache":  "0",
	}
	for name, value := range want {
		if got[name] != value {
			t.Errorf("%s = %q, want %q", name, got[name], value)
		}
	}
	for _, name := range worktreeNames {
		if value, found := got[name]; found {
			t.Errorf("%s = %q, want it not set", name, value)
		}
	}
}
