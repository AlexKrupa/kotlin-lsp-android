// Package realserver tests the parts of kotlin-lsp that this repo relies on and that are no stable
// API. A new kotlin-lsp version can change them with no error.
package realserver

import (
	"archive/zip"
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lockfile"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/lsp"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/root"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/server"
)

const (
	// The first run downloads Gradle and the dependencies of the fixture.
	warmupTimeout  = 15 * time.Minute
	messageTimeout = 3 * time.Minute
)

const (
	mainPath     = "app/src/main/kotlin/com/example/app/Main.kt"
	mainTestPath = "app/src/test/kotlin/com/example/app/MainTest.kt"
	libPath      = "lib/src/main/kotlin/com/example/lib/Lib.kt"

	dynamicPath = "dynamic/src/main/kotlin/com/example/dynamic/Dynamic.kt"
	e2ePath     = "e2e/src/main/kotlin/com/example/e2e/E2e.kt"

	dynamicTestPath        = "dynamic/src/test/kotlin/com/example/dynamic/DynamicTest.kt"
	dynamicAndroidTestPath = "dynamic/src/androidTest/kotlin/com/example/dynamic/DynamicAndroidTest.kt"

	androidTestPath = "app/src/androidTest/kotlin/com/example/app/MainAndroidTest.kt"
	demoStringsPath = "app/src/demo/res/values/strings.xml"
)

var projectFiles = map[string]string{
	mainPath: `package com.example.app

import androidx.core.net.toUri
import com.example.lib.guarded

fun title() = R.string.title
fun uri() = "https://example.com".toUri()
fun flavor() = flavorName()
fun withoutOptIn() = guarded()
fun layout() = R.layout.main_layout
fun addedFolder() = listOf(R.string.only_in_added_folder, R.string.in_added_folder_too)
fun libraryId() = androidx.core.R.id.accessibility_custom_action_0
`,
	mainTestPath: `package com.example.app

fun libTitle() = com.example.lib.R.string.lib_title
fun titleInTest() = R.string.title
fun libraryIdInTest() = androidx.core.R.id.accessibility_custom_action_0
`,
	androidTestPath: `package com.example.app

fun libTitleInTest() = com.example.lib.R.string.lib_title
fun titleInTest() = R.string.title
fun ownTitle() = com.example.app.test.R.string.only_in_test
fun addedFolder() = com.example.app.test.R.string.only_in_added_test_folder
`,
	"app/src/main/res/layout/main_layout.xml": `<LinearLayout/>
`,
	"app/src/androidTest/res/values/strings.xml": `<resources>
    <string name="only_in_test">Test</string>
</resources>
`,
	"app/extra/res/values/strings.xml": `<resources>
    <string name="only_in_added_folder">Added</string>
    <string name="in_added_folder_too">Added</string>
</resources>
`,
	"app/extraTest/res/values/strings.xml": `<resources>
    <string name="only_in_added_test_folder">Added</string>
</resources>
`,
	"app/src/main/res/values/more_strings.xml": `<resources>
    <string name="in_added_folder_too">Main</string>
</resources>
`,
	demoStringsPath: `<resources>
    <string name="only_in_demo">Demo</string>
</resources>
`,
	"app/src/demo/kotlin/com/example/app/Flavor.kt": `package com.example.app

fun flavorName() = "demo"
`,
	"app/src/prod/kotlin/com/example/app/Flavor.kt": `package com.example.app

fun flavorName() = "prod"
`,
	libPath: `package com.example.lib

@RequiresOptIn
annotation class Guarded

@Guarded
fun guarded() = 1
fun withOptIn() = guarded()
`,
	"lib/src/main/res/values/strings.xml": `<resources>
    <string name="lib_title">Title</string>
</resources>
`,
	dynamicPath:                fmt.Sprintf(otherModuleCode, "dynamic"),
	"dynamic/build.gradle.kts": fmt.Sprintf(otherModuleBuild, "com.android.dynamic-feature", "dynamic", "") + libOptIn,
	dynamicTestPath: `package com.example.dynamic

fun ownTitleInTest() = R.string.only_in_dynamic
fun libraryIdInTest() = androidx.core.R.id.accessibility_custom_action_0
`,
	dynamicAndroidTestPath: `package com.example.dynamic

fun ownTitleInTest() = R.string.only_in_dynamic
fun testTitle() = com.example.dynamic.test.R.string.only_in_dynamic_test
`,
	"dynamic/src/androidTest/res/values/strings.xml": `<resources>
    <string name="only_in_dynamic_test">Test</string>
</resources>
`,
	"dynamic/src/prod/res/values/strings.xml": `<resources>
    <string name="only_in_dynamic">Dynamic</string>
</resources>
`,
	e2ePath:                fmt.Sprintf(otherModuleCode, "e2e"),
	"e2e/build.gradle.kts": fmt.Sprintf(otherModuleBuild, "com.android.test", "e2e", "targetProjectPath = \":app\"") + libOptIn,
	"e2e/src/prod/res/values/strings.xml": `<resources>
    <string name="only_in_e2e">Test</string>
</resources>
`,
}

const otherModuleCode = `package com.example.%[1]s

import androidx.core.net.toUri

fun ownTitle() = R.string.only_in_%[1]s
fun appTitle() = com.example.app.R.string.title
fun libTitle() = com.example.lib.R.string.lib_title
fun libraryId() = androidx.core.R.id.accessibility_custom_action_0
fun uri() = "https://example.com".toUri()
fun withOptIn() = com.example.lib.guarded()
`

const otherModuleBuild = `plugins {
    id("%[1]s")
}

android {
    namespace = "com.example.%[2]s"
    compileSdk = 36
    defaultConfig {
        minSdk = 24
    }
    %[3]s
    flavorDimensions += "contentType"
    productFlavors {
        create("demo") {
            dimension = "contentType"
        }
        create("prod") {
            dimension = "contentType"
        }
    }
}

dependencies {
    implementation(project(":app"))
    implementation(project(":lib"))
    implementation("androidx.core:core-ktx:1.13.1")
}
`

const appFolders = `
android.dynamicFeatures += ":dynamic"
androidComponents.onVariants { variant ->
    variant.sources.res?.addStaticSourceDirectory("extra/res")
    variant.androidTest?.sources?.res?.addStaticSourceDirectory("extraTest/res")
}
`

// The separate Gradle run does not count.
const importCounter = `
if ("lspLibrarySources" !in gradle.startParameter.taskNames) {
    rootDir.resolve("build").mkdirs()
    rootDir.resolve("build/imports.txt").appendText("import\n")
}
`

const libOptIn = `
kotlin {
    compilerOptions {
        optIn.add("com.example.lib.Guarded")
    }
}
`

func TestRealServer(t *testing.T) {
	if os.Getenv("KOTLIN_LSP_TEST_REAL_SERVER") == "" {
		t.Skip("needs an installed kotlin-lsp, run `make test-server`")
	}
	project := newProject(t)
	project.warmUp(t)

	// The warm-up client has disconnected.
	t.Run("finds a use that a file got with no connected client", func(t *testing.T) {
		content := project.read(t, mainTestPath)
		project.write(t, mainTestPath, content+"fun libUse() = com.example.lib.withOptIn()\n")
		client := project.connect(t)
		client.open(t, libPath)

		uses := client.references(t, libPath, "withOptIn")

		if !slices.ContainsFunc(uses, func(use location) bool { return use.URI == client.uri(mainTestPath) }) {
			t.Errorf("references = %v, want a use in %s", uses, mainTestPath)
		}
		client.stdin.Close()
		client.waitForExit()
		project.write(t, mainTestPath, content)
	})

	editor := project.connect(t)
	for _, path := range []string{mainPath, mainTestPath, androidTestPath, libPath, dynamicPath, dynamicTestPath, dynamicAndroidTestPath, e2ePath} {
		editor.open(t, path)
	}
	editor.waitForReady(t)

	t.Run("finds library sources", func(t *testing.T) {
		assertContains(t, editor.definition(t, mainPath, "toUri()"), "-sources.jar!/androidx/core/net/Uri.kt")
	})
	t.Run("describes the names in the Java files of libraries", func(t *testing.T) {
		// The Neovim plugin reads these formats, because the definition is empty there.
		type format struct{ before, name, pattern string }
		const member = `^From class: \[` + "`%s`" + `\]\(command:jetbrains\.navigateToLocation\?%%5B%%22%s%%3A[^)]*%%22%%2C\d+%%2C\d+%%5D\)\n` + "```java\n(?s:.*)%s"
		for _, test := range []struct {
			class string
			wants []format
		}{
			{"android.app.Activity", []format{
				{"mParent.", "setRequestedOrientation", fmt.Sprintf(member, `android\.app\.Activity`, "file", `public void setRequestedOrientation\(`)},
				{"RetentionPolicy.", "SOURCE", fmt.Sprintf(member, `java\.lang\.annotation\.RetentionPolicy`, "file", `RetentionPolicy SOURCE\(\)\n// Enum constant ordinal: 0\n`)},
				{"Application.", "ActivityLifecycleCallbacks", "^From package: `android\\.app`\n```java\n(?s:.*)interface Application\\.ActivityLifecycleCallbacks"},
			}},
			{"androidx.core.app.ActivityCompat", []format{
				{"mCallback.", "onSharedElementStart", fmt.Sprintf(member, `androidx\.core\.app\.SharedElementCallback`, "jar", `public void onSharedElementStart\(`)},
				{"extends ", "ContextCompat", "^From package: `androidx\\.core\\.content`\n```java\n(?s:.*)public class ContextCompat"},
				{"postponeEnterTransition(", "activity", "^```java\n(?s:.*)Activity activity\n```"},
				{"@", "DoNotInline", "\n````java\npublic @interface DoNotInline\n````"},
			}},
		} {
			editor.withCode(t, mainPath, "fun library(value: "+test.class+") = value", func(line addedLine) {
				name := test.class[strings.LastIndex(test.class, ".")+1:] + ") = value"
				locations := editor.definitionsIn(t, line.path, line.content, name)
				if len(locations) != 1 {
					t.Fatalf("definition of %s = %v, want one location", test.class, locations)
				}
				uri := locations[0].URI
				content := readLibraryFile(t, uri)
				editor.send(t, map[string]any{"method": "textDocument/didOpen", "params": map[string]any{
					"textDocument": map[string]any{"uri": uri, "languageId": "java", "version": 1, "text": content},
				}})
				for _, want := range test.wants {
					params := positionIn(t, uri, content, want.name, want.before)
					var hover struct{ Contents struct{ Value string } }
					check(t, json.Unmarshal(editor.request(t, "textDocument/hover", params), &hover))
					if !regexp.MustCompile(want.pattern).MatchString(hover.Contents.Value) {
						t.Errorf("hover of %s in %s = %q, want a match of %q", want.name, uri, hover.Contents.Value, want.pattern)
					}
				}
			})
		}
	})
	t.Run("uses the selected variant", func(t *testing.T) {
		assertContains(t, editor.definition(t, mainPath, "flavorName"), "/app/src/prod/")
	})
	t.Run("resolves the R classes with no build", func(t *testing.T) {
		for _, path := range []string{mainPath, mainTestPath, androidTestPath} {
			if got := editor.diagnostics(t, path); strings.Contains(got, "UNRESOLVED") {
				t.Errorf("%s has unresolved names: %s", path, got)
			}
		}
		assertContains(t, editor.definition(t, mainTestPath, "accessibility_custom_action_0"), project.cacheDir+"/library-sources/r-classes/")
	})
	t.Run("finds the XML of a resource", func(t *testing.T) {
		for _, test := range []struct {
			path, name, resourcePath string
			lineIndex                int
		}{
			{mainPath, "title", "app/src/main/res/values/strings.xml", 1},
			{mainPath, "main_layout", "app/src/main/res/layout/main_layout.xml", 0},
			{mainTestPath, "lib_title", "lib/src/main/res/values/strings.xml", 1},
			{androidTestPath, "only_in_test", "app/src/androidTest/res/values/strings.xml", 1},
			{mainPath, "only_in_added_folder", "app/extra/res/values/strings.xml", 1},
			{mainPath, "in_added_folder_too", "app/extra/res/values/strings.xml", 2},
			{androidTestPath, "only_in_added_test_folder", "app/extraTest/res/values/strings.xml", 1},
		} {
			locations := editor.definitions(t, test.path, test.name)
			if len(locations) != 1 || locations[0].URI != editor.uri(test.resourcePath) || locations[0].Range.Start.Line != test.lineIndex {
				t.Errorf("definition of %s = %v, want the line %d of %s", test.name, locations, test.lineIndex, test.resourcePath)
			}
		}
	})
	t.Run("reads the compiler options of an Android module", func(t *testing.T) {
		assertContains(t, editor.diagnostics(t, mainPath), "OPT_IN_USAGE_ERROR")
		if got := editor.diagnostics(t, libPath); strings.Contains(got, "OPT_IN_USAGE_ERROR") {
			t.Errorf("the module with the opt-in has an opt-in error: %s", got)
		}
	})
	t.Run("analyzes dynamic feature and test modules", func(t *testing.T) {
		for _, path := range []string{dynamicTestPath, dynamicAndroidTestPath} {
			if got := editor.diagnostics(t, path); strings.Contains(got, "UNRESOLVED") {
				t.Errorf("%s has unresolved names: %s", path, got)
			}
		}
		for _, test := range []struct{ path, name, stringsPath, newStringsPath string }{
			{dynamicPath, "only_in_dynamic", "dynamic/src/prod/res/values/strings.xml", "dynamic/src/main/res/values/new.xml"},
			{e2ePath, "only_in_e2e", "e2e/src/prod/res/values/strings.xml", "e2e/src/main/res/values/new.xml"},
		} {
			if got := editor.diagnostics(t, test.path); strings.Contains(got, "UNRESOLVED") || strings.Contains(got, "OPT_IN_USAGE_ERROR") {
				t.Errorf("%s has errors: %s", test.path, got)
			}
			assertContains(t, editor.definition(t, test.path, test.name), project.root+"/"+test.stringsPath)
			assertContains(t, editor.definition(t, test.path, "lib_title"), project.root+"/lib/src/main/res/")
			assertContains(t, editor.definition(t, test.path, "accessibility_custom_action_0"), project.cacheDir+"/library-sources/r-classes/")
			assertContains(t, editor.definition(t, test.path, "toUri()"), "-sources.jar!/androidx/core/net/Uri.kt")
			editor.withCode(t, test.path, "fun new() = R.string.just_saved", func(line addedLine) {
				waitUntil(t, line.isUnresolved)
				project.write(t, test.newStringsPath, `<resources><string name="just_saved">New</string></resources>`)
				t.Logf("%s: new name after %s", test.newStringsPath, waitUntil(t, line.isResolved))
				check(t, os.Remove(filepath.Join(project.root, test.newStringsPath)))
				waitUntil(t, line.isUnresolved)
			})
		}
	})
	t.Run("decompiles a class file", func(t *testing.T) {
		uri := editor.definition(t, mainPath, "accessibility_custom_action_0")
		result := editor.request(t, "workspace/executeCommand", map[string]any{"command": "decompile", "arguments": []string{uri}})
		var decompiled struct{ Code, Language string }
		if err := json.Unmarshal(result, &decompiled); err != nil {
			t.Fatalf("decode %s: %v", result, err)
		}
		assertContains(t, decompiled.Code, "class id")
		if decompiled.Language != "java" {
			t.Errorf("language = %q, want java", decompiled.Language)
		}
	})
	t.Run("gives its index folder", func(t *testing.T) {
		indexDir, found := server.RecordedIndexDir(project.cacheDir)
		if !found {
			t.Fatal("the cache folder has no record of the index folder")
		}
		if _, err := os.Stat(filepath.Join(indexDir, "index", "kotlin-server")); err != nil {
			t.Error(err)
		}
		if filepath.Base(filepath.Dir(indexDir)) != "workspaces" {
			t.Errorf("index folder %s is not in a folder `workspaces`", indexDir)
		}
	})
	t.Run("keeps the Gradle output out of the log", func(t *testing.T) {
		if bytes.Contains(project.serverLog(t), []byte("> Task :")) {
			t.Error("server.log has the Gradle output of the import")
		}
	})
	t.Run("uses the internal APIs with no problem", func(t *testing.T) {
		problems, err := os.ReadFile(filepath.Join(project.cacheDir, "problems.json"))
		check(t, err)
		var file struct{ Problems []any }
		check(t, json.Unmarshal(problems, &file))
		if file.Problems == nil || len(file.Problems) > 0 {
			t.Errorf("problems.json = %s, want an empty list", problems)
		}
		result, err := os.ReadFile(filepath.Join(project.cacheDir, "import"))
		check(t, err)
		if string(result) != "succeeded" {
			t.Errorf("result of the import = %s, want succeeded", result)
		}
	})
	t.Run("has the exception of a file watcher failure", func(t *testing.T) {
		if !serverHasClass(t, "FileWatcherException") {
			t.Error("no jar of the server has the class FileWatcherException")
		}
	})

	linked := project.addWorktree(t, "linked")
	appBuild := linked.read(t, "app/build.gradle.kts")
	linked.write(t, "app/build.gradle.kts", strings.Replace(appBuild, "core-ktx:1.13.1", "core-ktx:1.15.0", 1))
	// The function with no opt-in, at another line than in the main worktree.
	linked.write(t, libPath, "package com.example.lib\n\nfun onlyInLinked() = 2\n\nfun guarded() = 1\n")
	linked.moveFlavorName(t)
	linked.write(t, "app/src/main/res/values-night/strings.xml", `<resources><string name="only_in_linked">Linked</string></resources>`)
	linked.commit(t, "Linked")
	linked.warmUp(t)
	linkedEditor := linked.connect(t)
	for _, path := range []string{mainPath, mainTestPath, libPath} {
		linkedEditor.open(t, path)
	}
	linkedEditor.waitForReady(t)

	t.Run("shares the server with a linked worktree", func(t *testing.T) {
		if own, shared := linked.serverRecord(t), project.serverRecord(t); own != shared {
			t.Errorf("server of the linked worktree = %s, want %s", own, shared)
		}
	})
	t.Run("copies the main index inside the server", func(t *testing.T) {
		if want := "Forking the workspace"; !bytes.Contains(project.serverLog(t), []byte(want)) {
			t.Errorf("server.log has no text %q", want)
		}
	})
	t.Run("imports two worktrees at the same time", func(t *testing.T) {
		// kotlin-lsp deletes the init script of the server at the end of each import.
		for roundIndex := range 6 {
			// A change of a build script can start two imports in a row.
			time.Sleep(time.Second)
			editor.skipMessages(t)
			linkedEditor.skipMessages(t)
			project.touch(t, "app/build.gradle.kts")
			time.Sleep(time.Duration(roundIndex) * 400 * time.Millisecond)
			linked.touch(t, "app/build.gradle.kts")
			for _, client := range []*client{editor, linkedEditor} {
				finished := client.waitForImport(t)
				if importFailed(finished) {
					t.Errorf("round %d: import of %s failed: %s", roundIndex, client.project.root, finished.body)
				}
			}
		}
		log := project.serverLog(t)
		for _, text := range []string{"Invalid init script path", "The specified initialization script"} {
			if bytes.Contains(log, []byte(text)) {
				t.Errorf("server.log has the text %q", text)
			}
		}
	})
	t.Run("gives each worktree its own results", func(t *testing.T) {
		assertContains(t, editor.definition(t, mainPath, "toUri()"), "/core-ktx-1.13.1-sources.jar!/")
		assertContains(t, linkedEditor.definition(t, mainPath, "toUri()"), "/core-ktx-1.15.0-sources.jar!/")
		assertContains(t, editor.definition(t, mainPath, "flavorName"), project.root+"/app/src/prod/kotlin/com/example/app/Flavor.kt")
		assertContains(t, linkedEditor.definition(t, mainPath, "flavorName"), linked.root+"/app/src/prod/kotlin/com/example/app/Moved.kt")
		assertContains(t, editor.definition(t, mainPath, "guarded()"), project.root+"/"+libPath)
		assertContains(t, linkedEditor.definition(t, mainPath, "guarded()"), linked.root+"/"+libPath)
		assertContains(t, editor.definition(t, mainTestPath, "lib_title"), project.root+"/lib/src/main/res/")
		assertContains(t, linkedEditor.definition(t, mainTestPath, "lib_title"), linked.root+"/lib/src/main/res/")
		assertUnresolved(t, editor, mainPath, "fun branch() = R.string.only_in_linked")
		assertResolved(t, linkedEditor, mainPath, "fun branch() = R.string.only_in_linked")
		assertContains(t, editor.diagnostics(t, mainPath), "OPT_IN_USAGE_ERROR")
		if got := linkedEditor.diagnostics(t, mainPath); strings.Contains(got, "OPT_IN_USAGE_ERROR") {
			t.Errorf("the linked worktree has the opt-in error of the main worktree: %s", got)
		}
		for _, search := range []struct {
			client *client
			found  bool
		}{{editor, false}, {linkedEditor, true}} {
			symbols := string(search.client.request(t, "workspace/symbol", map[string]any{"query": "onlyInLinked"}))
			if strings.Contains(symbols, "Lib.kt") != search.found {
				t.Errorf("symbols of onlyInLinked in %s = %s, want a symbol: %v", search.client.project.root, symbols, search.found)
			}
		}
	})
	t.Run("changes the variant of one worktree with connected clients", func(t *testing.T) {
		record := linked.serverRecord(t)
		// The command must not take the end of a running import for its own.
		linked.touch(t, "app/build.gradle.kts")
		time.Sleep(time.Second)

		if output, err := linked.setVariant("demoDebug"); err != nil {
			t.Fatalf("variant set: %v\n%s", err, output)
		}

		if got := linked.serverRecord(t); got != record {
			t.Errorf("server = %s after the change, want %s", got, record)
		}
		assertContains(t, linkedEditor.definition(t, mainPath, "flavorName"), linked.root+"/app/src/demo/")
		assertResolved(t, linkedEditor, mainPath, "fun variant() = R.string.only_in_demo")
		assertUnresolved(t, editor, mainPath, "fun variant() = R.string.only_in_demo")
		assertContains(t, editor.definition(t, mainPath, "flavorName"), project.root+"/app/src/prod/")
		linkedEditor.skipMessages(t)
		linked.touch(t, "app/build.gradle.kts")
		if finished := linkedEditor.waitForImport(t); importFailed(finished) {
			t.Fatalf("the next import failed: %s", finished.body)
		}
		linkedEditor.waitForIndexing(t, mainPath, "flavorName")
		assertContains(t, linkedEditor.definition(t, mainPath, "flavorName"), linked.root+"/app/src/demo/")
		// The same variant starts no import, so the command must not wait for one.
		if output, err := linked.setVariant("demoDebug"); err != nil {
			t.Fatalf("variant set with the same variant: %v\n%s", err, output)
		}
	})
	t.Run("resolves the R class of a new library", func(t *testing.T) {
		build := project.read(t, "app/build.gradle.kts")
		editor.withCode(t, mainTestPath, "fun badge() = com.google.android.material.R.attr.badgeStyle", func(line addedLine) {
			waitUntil(t, line.isUnresolved)

			project.write(t, "app/build.gradle.kts", build+"\ndependencies {\n    implementation(\"com.google.android.material:material:1.12.0\")\n}\n")

			t.Logf("new library after %s", waitUntil(t, line.isResolved))
			project.write(t, "app/build.gradle.kts", build)
			waitUntil(t, line.isUnresolved)
		})
	})
	t.Run("opens the sources of a new library after one Gradle run", func(t *testing.T) {
		build := project.read(t, "app/build.gradle.kts")
		importCount := strings.Count(project.read(t, "build/imports.txt"), "import")
		editor.withCode(t, mainPath, "fun tracing() = androidx.tracing.Trace.isEnabled", func(line addedLine) {
			waitUntil(t, line.isUnresolved)

			project.write(t, "app/build.gradle.kts", build+"\ndependencies {\n    implementation(\"androidx.tracing:tracing:1.2.0\")\n}\n")

			waited := waitUntil(t, func(t *testing.T) bool {
				locations := editor.definitionsIn(t, mainPath, line.content, "isEnabled")
				return len(locations) == 1 && strings.Contains(locations[0].URI, "/tracing-1.2.0-sources.jar!/")
			})
			t.Logf("sources of the new library after %s", waited)
			// A second Gradle run would start 0.5 s after the change of workspace.json.
			time.Sleep(3 * time.Second)
			if got := strings.Count(project.read(t, "build/imports.txt"), "import") - importCount; got != 1 {
				t.Errorf("Gradle ran %d times, want 1", got)
			}
		})
		editor.skipMessages(t)
		project.write(t, "app/build.gradle.kts", build)
		editor.waitForImport(t)
	})
	t.Run("follows saved resources with no build and no restart", func(t *testing.T) {
		record := project.serverRecord(t)
		for _, test := range []struct{ code, path string }{
			{"fun new() = com.example.lib.R.string.just_saved", "lib/src/main/res/values/new.xml"},
			{"fun new() = R.string.just_saved", "app/extra/res/values/new.xml"},
		} {
			editor.withCode(t, mainPath, test.code, func(line addedLine) {
				waitUntil(t, line.isUnresolved)
				for range 5 {
					project.write(t, test.path, `<resources><string name="just_saved">New</string></resources>`)
					added := waitUntil(t, line.isResolved)
					check(t, os.Remove(filepath.Join(project.root, test.path)))
					deleted := waitUntil(t, line.isUnresolved)
					t.Logf("%s: new name after %s, deleted name after %s", test.path, added, deleted)
				}
			})
		}
		if got := project.serverRecord(t); got != record {
			t.Errorf("server = %s, want %s", got, record)
		}
	})
	t.Run("follows a branch change", func(t *testing.T) {
		project.git(t, "checkout", "-q", "-b", "other")
		project.write(t, "lib/src/main/res/values/other.xml", `<resources><string name="in_other_branch">Other</string></resources>`)
		project.commit(t, "Other")
		editor.withCode(t, mainPath, "fun branch() = com.example.lib.R.string.in_other_branch", func(line addedLine) {
			waitUntil(t, line.isResolved)
			project.git(t, "checkout", "-q", "-")
			waitUntil(t, line.isUnresolved)
			project.git(t, "checkout", "-q", "-")
			waitUntil(t, line.isResolved)
			project.git(t, "checkout", "-q", "-")
			waitUntil(t, line.isUnresolved)
		})
	})
	t.Run("reports an import without the init script", func(t *testing.T) {
		script := filepath.Join(project.serverDir(t), "lsp-library-sources.gradle")
		check(t, os.WriteFile(script, nil, 0o644))
		editor.skipMessages(t)

		project.touch(t, "app/build.gradle.kts")

		shown := editor.waitFor(t, "message about the init script", func(message message) bool {
			return message.Method == "window/showMessage" && bytes.Contains(message.body, []byte("init script"))
		})
		if want := regexp.MustCompile(`in the import of kotlin-lsp \d+\.\d+`); !want.Match(shown.body) {
			t.Errorf("message = %s, want the version of kotlin-lsp", shown.body)
		}
		editor.skipMessages(t)
		project.touch(t, "app/build.gradle.kts")
		if finished := editor.waitForImport(t); importFailed(finished) {
			t.Fatalf("the next import failed: %s", finished.body)
		}
	})
	t.Run("resolves the R class of a new module", func(t *testing.T) {
		const featurePath = "feature/src/main/kotlin/com/example/feature/Feature.kt"
		settings := project.read(t, "settings.gradle.kts")
		project.write(t, "feature/build.gradle.kts", strings.Replace(project.read(t, "lib/build.gradle.kts"), "com.example.lib\"", "com.example.feature\"", 1))
		project.write(t, "feature/src/main/res/values/strings.xml", `<resources><string name="feature_title">Feature</string></resources>`)
		project.write(t, featurePath, "package com.example.feature\n")
		editor.skipMessages(t)

		project.write(t, "settings.gradle.kts", settings+"\ninclude(\":feature\")\n")

		if finished := editor.waitForImport(t); importFailed(finished) {
			t.Fatalf("the import failed: %s", finished.body)
		}
		editor.open(t, featurePath)
		editor.withCode(t, featurePath, "fun title() = R.string.feature_title", func(line addedLine) {
			t.Logf("names of the new module %s after its import", waitUntil(t, line.isResolved))
		})
		waited := waitUntil(t, func(t *testing.T) bool {
			selection, err := os.ReadFile(filepath.Join(project.cacheDir, "variant-selection.json"))
			check(t, err)
			_, err = os.Stat(filepath.Join(project.cacheDir, "variant-selection-old"))
			return bytes.Contains(selection, []byte(`":feature"`)) && os.IsNotExist(err)
		})
		t.Logf("selection with the new module after %s", waited)
		editor.waitForImport(t)
		project.write(t, "settings.gradle.kts", settings)
		editor.waitForImport(t)
	})
	// The shared server has the main index open.
	t.Run("clones the main index for a worktree with its own server", func(t *testing.T) {
		own := project.addWorktree(t, "own")
		own.write(t, ".kotlin-lsp.properties", "idle-stop=5m\nshared-server=false\n")
		own.moveFlavorName(t)

		own.warmUp(t)

		if ownRecord, shared := own.serverRecord(t), project.serverRecord(t); ownRecord == shared {
			t.Errorf("both worktrees use the server %s", shared)
		}
		// A server with an empty index does not log this.
		if want := "Workspace model restored from the database cache"; !bytes.Contains(own.serverLog(t), []byte(want)) {
			t.Errorf("server.log of the own server has no text %q", want)
		}
		client := own.connect(t)
		client.open(t, mainPath)
		assertContains(t, client.definition(t, mainPath, "flavorName"), own.root+"/app/src/prod/kotlin/com/example/app/Moved.kt")
		assertContains(t, client.definition(t, mainPath, "guarded()"), own.root+"/"+libPath)
	})
	t.Run("ends the clients of all worktrees at a restart", func(t *testing.T) {
		output := project.restart(t)
		if !slices.ContainsFunc(strings.Split(output, "\n"), func(line string) bool {
			return strings.Contains(line, project.root) && strings.Contains(line, linked.root)
		}) {
			t.Errorf("restart printed %q, want one line with both worktrees", output)
		}
		for _, client := range []*client{editor, linkedEditor} {
			// The Neovim plugin reconnects only after this exit code.
			if got := client.waitForExit(); got != 3 {
				t.Errorf("exit code of a client of %s = %d, want 3", client.project.root, got)
			}
		}
	})
	t.Run("imports again after the fix of a failed import", func(t *testing.T) {
		linkedEditor := linked.connect(t)
		linkedEditor.open(t, mainPath)
		build := project.read(t, "app/build.gradle.kts")
		project.write(t, "app/build.gradle.kts", `error("broken build")`)
		editor := project.connect(t)
		editor.waitFor(t, "failed import", importFailed)
		// The proxy compares the working tree with its state just after the failure.
		time.Sleep(3 * time.Second)
		assertContains(t, linkedEditor.definition(t, mainPath, "toUri()"), "/core-ktx-1.15.0-sources.jar!/")
		if output, err := project.setVariant("demoDebug"); err == nil || !strings.Contains(output, "the Gradle import of the server failed") {
			t.Errorf("variant set with a broken build: %v, want the error of the import\n%s", err, output)
		}
		editor.skipMessages(t)

		project.write(t, "app/build.gradle.kts", build)

		if finished := editor.waitForImport(t); importFailed(finished) {
			t.Fatalf("the import after the fix failed: %s", finished.body)
		}
		editor.open(t, mainPath)
		editor.waitForIndexing(t, mainPath, "flavorName")
		assertContains(t, editor.definition(t, mainPath, "flavorName"), "/app/src/demo/")
	})
}

type project struct {
	root     string
	cacheDir string
	binary   string
}

func newProject(t *testing.T) project {
	t.Helper()
	// kotlin-lsp resolves the link /var of macOS in the paths of its answers.
	tempDir, err := filepath.EvalSymlinks(t.TempDir())
	check(t, err)
	keepIndex(t)
	cacheRoot := filepath.Join(tempDir, "cache")
	t.Setenv("KOTLIN_LSP_CACHE", cacheRoot)
	projectRoot := filepath.Join(tempDir, "android")
	project := project{root: projectRoot, cacheDir: root.CacheDir(projectRoot), binary: filepath.Join(tempDir, "kotlin-lsp")}

	gradleTest := filepath.Join("..", "..", "gradle-test")
	check(t, os.CopyFS(project.root, os.DirFS(filepath.Join(gradleTest, "fixtures", "android"))))
	check(t, os.CopyFS(filepath.Join(project.root, "gradle"), os.DirFS(filepath.Join(gradleTest, "gradle"))))
	gradlew, err := os.ReadFile(filepath.Join(gradleTest, "gradlew"))
	check(t, err)
	check(t, os.WriteFile(filepath.Join(project.root, "gradlew"), gradlew, 0o755))
	for path, content := range projectFiles {
		project.write(t, path, content)
	}
	project.write(t, "app/build.gradle.kts", project.read(t, "app/build.gradle.kts")+appFolders)
	project.write(t, "build.gradle.kts", strings.Replace(project.read(t, "build.gradle.kts"), "plugins {", `plugins {
    id("com.android.dynamic-feature") version "9.3.2" apply false
    id("com.android.test") version "9.3.2" apply false`, 1)+importCounter)
	project.write(t, "settings.gradle.kts", project.read(t, "settings.gradle.kts")+"\ninclude(\":dynamic\", \":e2e\")\n")
	project.write(t, "lib/build.gradle.kts", project.read(t, "lib/build.gradle.kts")+libOptIn)
	// With KSP, the import compiles the modules.
	for _, path := range []string{"app/build.gradle.kts", "lib/build.gradle.kts"} {
		build := strings.Replace(project.read(t, path), "plugins {", "plugins {\n    id(\"com.google.devtools.ksp\") version \"2.3.4\"", 1)
		project.write(t, path, build+"\ndependencies {\n    \"ksp\"(\"com.squareup.moshi:moshi-kotlin-codegen:1.15.2\")\n}\n")
	}
	// The import after a failed import waits for a change of the git working tree.
	project.write(t, ".gitignore", ".gradle/\nbuild/\n.kotlin/\n")
	// The watch process stops the server of an interrupted test.
	project.write(t, ".kotlin-lsp.properties", "idle-stop=5m\n")
	project.git(t, "init", "-q")
	project.commit(t, "Fixture")

	// An existing folder prevents the download of the Gradle sources.
	check(t, os.MkdirAll(filepath.Join(cacheRoot, "gradle-sources", "gradle-"+gradleVersion(t, project.root)), 0o755))
	// `warmup` does nothing for a root with no cache folder.
	check(t, os.MkdirAll(project.cacheDir, 0o755))
	// Not the default variant, which is demoDebug.
	check(t, os.WriteFile(filepath.Join(project.cacheDir, "variant"), []byte("prodDebug\n"), 0o644))

	build := exec.Command("go", "build", "-o", project.binary, "../../cmd/kotlin-lsp-android")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the binary: %v\n%s", err, output)
	}
	t.Cleanup(func() {
		// kotlin-lsp keeps the index outside of the temp folder.
		project.restart(t)
		records, err := filepath.Glob(filepath.Join(cacheRoot, "*", "index"))
		check(t, err)
		for _, record := range records {
			indexDir, found := server.RecordedIndexDir(filepath.Dir(record))
			if found && filepath.Base(filepath.Dir(indexDir)) == "workspaces" {
				check(t, os.RemoveAll(indexDir))
			}
		}
	})
	return project
}

// keepIndex prevents the removal of the test index by the watch process of another server. That
// process sees only the default cache root and skips the removal while a server start holds the lock.
func keepIndex(t *testing.T) {
	t.Helper()
	cacheRoot := root.CacheRoot()
	check(t, os.MkdirAll(cacheRoot, 0o755))
	starts, err := lockfile.Lock(filepath.Join(cacheRoot, "starts.lock"), syscall.LOCK_SH)
	check(t, err)
	t.Cleanup(func() { starts.Close() })
}

func gradleVersion(t *testing.T, projectRoot string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(projectRoot, "gradle", "wrapper", "gradle-wrapper.properties"))
	check(t, err)
	_, after, _ := strings.Cut(string(content), "/gradle-")
	version, _, found := strings.Cut(after, "-bin.zip")
	if !found {
		t.Fatalf("no Gradle version in %s", content)
	}
	return version
}

func (project project) write(t *testing.T, path, content string) {
	t.Helper()
	target := filepath.Join(project.root, path)
	check(t, os.MkdirAll(filepath.Dir(target), 0o755))
	check(t, os.WriteFile(target, []byte(content), 0o644))
}

func (project project) read(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(filepath.Join(project.root, path))
	check(t, err)
	return string(content)
}

// touch starts an import, because kotlin-lsp compares only the time and the size of a build script.
func (project project) touch(t *testing.T, path string) {
	t.Helper()
	now := time.Now()
	check(t, os.Chtimes(filepath.Join(project.root, path), now, now))
}

// moveFlavorName moves the function of the prod flavor into a file that the main worktree does not
// have.
func (project project) moveFlavorName(t *testing.T) {
	t.Helper()
	project.write(t, "app/src/prod/kotlin/com/example/app/Flavor.kt", "package com.example.app\n")
	project.write(t, "app/src/prod/kotlin/com/example/app/Moved.kt", "package com.example.app\n\nfun flavorName() = \"moved\"\n")
}

func (project project) commit(t *testing.T, message string) {
	t.Helper()
	project.git(t, "add", "-A")
	project.git(t, "-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", message)
}

// serverRecord returns the key and the process ID of the server of the last client.
func (project project) serverRecord(t *testing.T) string {
	t.Helper()
	record, err := os.ReadFile(filepath.Join(project.cacheDir, "server"))
	check(t, err)
	return string(record)
}

func (project project) serverDir(t *testing.T) string {
	t.Helper()
	key, _, _ := strings.Cut(project.serverRecord(t), " ")
	return filepath.Join(root.CacheRoot(), root.ServersName, key)
}

func (project project) serverLog(t *testing.T) []byte {
	t.Helper()
	log, err := os.ReadFile(filepath.Join(project.serverDir(t), "server.log"))
	check(t, err)
	return log
}

func (project project) git(t *testing.T, args ...string) {
	t.Helper()
	command := exec.Command("git", append([]string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-C", project.root}, args...)...)
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, output)
	}
}

// addWorktree returns a new linked worktree with the committed files of the project.
func (project project) addWorktree(t *testing.T, name string) project {
	t.Helper()
	linked := project
	linked.root = filepath.Join(filepath.Dir(project.root), name)
	linked.cacheDir = root.CacheDir(linked.root)
	project.git(t, "worktree", "add", "-q", "-b", name, linked.root)
	return linked
}

func (project project) warmUp(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), warmupTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, project.binary, "warmup")
	command.Dir = project.root
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("warmup: %v\n%s", err, output)
	}
	if !server.Opened(project.cacheDir) {
		t.Fatal("no server runs after the warm-up")
	}
}

func (project project) setVariant(name string) (output string, err error) {
	command := exec.Command(project.binary, "variant", "set", name)
	command.Dir = project.root
	printed, err := command.CombinedOutput()
	return string(printed), err
}

func (project project) restart(t *testing.T) (output string) {
	t.Helper()
	printed, err := exec.Command(project.binary, "restart").CombinedOutput()
	if err != nil {
		t.Fatalf("restart: %v\n%s", err, printed)
	}
	if server.Opened(project.cacheDir) {
		t.Fatalf("the server of %s runs after the restart", project.cacheDir)
	}
	return string(printed)
}

// client is an LSP client that talks to the binary, as an editor does.
type client struct {
	project     project
	stdin       io.WriteCloser
	messages    chan message
	lastID      int
	lastVersion int
	// waitForExit returns the exit code of the binary.
	waitForExit func() int
}

type message struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Error  json.RawMessage `json:"error"`
	body   []byte
}

func (project project) connect(t *testing.T) *client {
	t.Helper()
	command := exec.Command(project.binary)
	command.Dir = project.root
	command.Stderr = os.Stderr
	stdin, err := command.StdinPipe()
	check(t, err)
	stdout, err := command.StdoutPipe()
	check(t, err)
	check(t, command.Start())
	client := &client{project: project, stdin: stdin, messages: make(chan message, 1000), lastVersion: 1}
	client.waitForExit = sync.OnceValue(func() int {
		for range client.messages {
		}
		_ = command.Wait()
		return command.ProcessState.ExitCode()
	})
	t.Cleanup(func() {
		stdin.Close()
		client.waitForExit()
	})
	go func() {
		defer close(client.messages)
		reader := bufio.NewReader(stdout)
		for {
			body, err := lsp.ReadMessage(reader)
			if err != nil {
				return
			}
			received := message{body: body}
			if err := json.Unmarshal(body, &received); err != nil {
				return
			}
			client.messages <- received
		}
	}()

	client.request(t, "initialize", map[string]any{
		"processId": os.Getpid(),
		"capabilities": map[string]any{
			"textDocument": map[string]any{"diagnostic": map[string]any{}},
			"window":       map[string]any{"workDoneProgress": true},
		},
	})
	client.send(t, map[string]any{"method": "initialized", "params": map[string]any{}})
	return client
}

func (client *client) send(t *testing.T, content map[string]any) {
	t.Helper()
	content["jsonrpc"] = "2.0"
	body, err := json.Marshal(content)
	check(t, err)
	check(t, lsp.WriteMessage(client.stdin, body))
}

// waitFor drops the messages before the match and answers the requests of the server.
func (client *client) waitFor(t *testing.T, description string, matches func(message) bool) message {
	t.Helper()
	timeout := time.After(messageTimeout)
	for {
		select {
		case received, open := <-client.messages:
			if !open {
				t.Fatalf("the connection closed before %s", description)
			}
			client.answer(t, received)
			if matches(received) {
				return received
			}
		case <-timeout:
			t.Fatalf("no %s after %s", description, messageTimeout)
		}
	}
}

func (client *client) request(t *testing.T, method string, params map[string]any) json.RawMessage {
	t.Helper()
	client.lastID++
	id := strconv.Itoa(client.lastID)
	client.send(t, map[string]any{"id": client.lastID, "method": method, "params": params})
	response := client.waitFor(t, "response to "+method, func(message message) bool {
		return message.Method == "" && string(message.ID) == id
	})
	if response.Error != nil {
		t.Fatalf("%s returned an error: %s", method, response.Error)
	}
	return response.Result
}

func importFailed(message message) bool {
	failed, _ := lsp.ImportEnd(message.body)
	return failed
}

func (client *client) answer(t *testing.T, received message) {
	t.Helper()
	if received.Method != "" && received.ID != nil {
		client.send(t, map[string]any{"id": received.ID, "result": nil})
	}
}

func (client *client) skipMessages(t *testing.T) {
	t.Helper()
	for {
		select {
		case received, open := <-client.messages:
			if !open {
				t.Fatalf("the connection of %s closed", client.project.root)
			}
			client.answer(t, received)
		default:
			return
		}
	}
}

// waitForReady waits for the first import of the client, which can change the answers.
func (client *client) waitForReady(t *testing.T) {
	t.Helper()
	client.waitFor(t, "intellij/ready-for-test", func(message message) bool {
		return message.Method == "intellij/ready-for-test"
	})
}

func (client *client) waitForImport(t *testing.T) message {
	t.Helper()
	return client.waitFor(t, "end of a Gradle import", func(message message) bool {
		_, found := lsp.ImportEnd(message.body)
		return found
	})
}

func (client *client) uri(path string) string {
	return (&url.URL{Scheme: "file", Path: filepath.Join(client.project.root, path)}).String()
}

func (client *client) open(t *testing.T, path string) {
	t.Helper()
	client.send(t, map[string]any{"method": "textDocument/didOpen", "params": map[string]any{
		"textDocument": map[string]any{"uri": client.uri(path), "languageId": "kotlin", "version": 1, "text": client.project.read(t, path)},
	}})
}

type location struct {
	URI   string `json:"uri"`
	Range struct {
		Start struct {
			Line int `json:"line"`
		} `json:"start"`
	} `json:"range"`
}

// waitForIndexing waits for a definition of the name, because the indexing of new files ends after the
// import.
func (client *client) waitForIndexing(t *testing.T, path, text string) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); len(client.definitions(t, path, text)) == 0; time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no definition of %q in %s", text, path)
		}
	}
}

// definition returns the URI of the only definition of the name at the start of the last match of
// text.
func (client *client) definition(t *testing.T, path, text string) string {
	t.Helper()
	locations := client.definitions(t, path, text)
	if len(locations) != 1 {
		t.Fatalf("definition of %q in %s = %v, want one location", text, path, locations)
	}
	return locations[0].URI
}

func (client *client) definitions(t *testing.T, path, text string) []location {
	t.Helper()
	return client.definitionsIn(t, path, client.project.read(t, path), text)
}

func (client *client) definitionsIn(t *testing.T, path, content, text string) []location {
	t.Helper()
	return client.locations(t, "textDocument/definition", client.position(t, path, content, text))
}

func (client *client) references(t *testing.T, path, text string) []location {
	t.Helper()
	params := client.position(t, path, client.project.read(t, path), text)
	params["context"] = map[string]any{"includeDeclaration": false}
	return client.locations(t, "textDocument/references", params)
}

// position returns the request parameters for the start of the last match of text.
func (client *client) position(t *testing.T, path, content, text string) map[string]any {
	t.Helper()
	return positionIn(t, client.uri(path), content, text, "")
}

// positionIn returns the request parameters for the last match of name directly after textBefore.
func positionIn(t *testing.T, uri, content, name, textBefore string) map[string]any {
	t.Helper()
	offset := strings.LastIndex(content, textBefore+name)
	if offset < 0 {
		t.Fatalf("%s has no text %q", uri, textBefore+name)
	}
	before := content[:offset+len(textBefore)]
	offset = len(before)
	return map[string]any{
		"textDocument": map[string]any{"uri": uri},
		"position": map[string]any{
			"line":      strings.Count(before, "\n"),
			"character": offset - strings.LastIndex(before, "\n") - 1,
		},
	}
}

func (client *client) locations(t *testing.T, method string, params map[string]any) []location {
	t.Helper()
	result := client.request(t, method, params)
	var locations []location
	if err := json.Unmarshal(result, &locations); err != nil {
		t.Fatalf("%s of %v = %s: %v", method, params, result, err)
	}
	return locations
}

func (client *client) diagnostics(t *testing.T, path string) string {
	t.Helper()
	return string(client.request(t, "textDocument/diagnostic", map[string]any{
		"textDocument": map[string]any{"uri": client.uri(path)},
	}))
}

// readLibraryFile reads a source file of a folder or of a sources jar.
func readLibraryFile(t *testing.T, uri string) string {
	t.Helper()
	jar, entry, found := strings.Cut(strings.TrimPrefix(uri, "jar://"), "!/")
	if !found {
		content, err := os.ReadFile(strings.TrimPrefix(uri, "file://"))
		check(t, err)
		return string(content)
	}
	reader, err := zip.OpenReader(jar)
	check(t, err)
	defer reader.Close()
	file, err := reader.Open(entry)
	check(t, err)
	defer file.Close()
	content, err := io.ReadAll(file)
	check(t, err)
	return string(content)
}

type addedLine struct {
	client  *client
	path    string
	content string
	code    string
}

func (client *client) withCode(t *testing.T, path, code string, action func(line addedLine)) {
	t.Helper()
	content := client.project.read(t, path)
	client.change(t, path, content+code+"\n")
	defer client.change(t, path, content)
	action(addedLine{client: client, path: path, content: content + code + "\n", code: code})
}

func (line addedLine) isUnresolved(t *testing.T) bool {
	t.Helper()
	var report struct {
		Items []struct {
			Code  any `json:"code"`
			Range struct {
				Start struct{ Line int } `json:"start"`
			} `json:"range"`
		} `json:"items"`
	}
	check(t, json.Unmarshal([]byte(line.client.diagnostics(t, line.path)), &report))
	lineIndex := strings.Count(line.content, "\n") - 1
	for _, item := range report.Items {
		if item.Range.Start.Line == lineIndex && strings.HasPrefix(fmt.Sprint(item.Code), "UNRESOLVED") {
			return true
		}
	}
	return false
}

// During an import, the server can give no diagnostics.
func (line addedLine) isResolved(t *testing.T) bool {
	t.Helper()
	name := line.code[strings.LastIndex(line.code, ".")+1:]
	return len(line.client.definitionsIn(t, line.path, line.content, name)) > 0 && !line.isUnresolved(t)
}

func assertUnresolved(t *testing.T, client *client, path, code string) {
	t.Helper()
	client.withCode(t, path, code, func(line addedLine) {
		if !line.isUnresolved(t) {
			t.Errorf("%q in %s has no error", code, client.project.root)
		}
	})
}

func assertResolved(t *testing.T, client *client, path, code string) {
	t.Helper()
	client.withCode(t, path, code, func(line addedLine) {
		if !line.isResolved(t) {
			t.Errorf("%q in %s does not resolve", code, client.project.root)
		}
	})
}

func waitUntil(t *testing.T, condition func(t *testing.T) bool) time.Duration {
	t.Helper()
	for start := time.Now(); ; time.Sleep(20 * time.Millisecond) {
		if condition(t) {
			return time.Since(start)
		}
		if time.Since(start) > 30*time.Second {
			t.Fatalf("no change of the name after %s", time.Since(start))
		}
	}
}

func (client *client) change(t *testing.T, path, content string) {
	t.Helper()
	client.lastVersion++
	client.send(t, map[string]any{"method": "textDocument/didChange", "params": map[string]any{
		"textDocument":   map[string]any{"uri": client.uri(path), "version": client.lastVersion},
		"contentChanges": []any{map[string]any{"text": content}},
	}})
}

func serverHasClass(t *testing.T, name string) bool {
	t.Helper()
	executable, err := filepath.EvalSymlinks(cmp.Or(os.Getenv("KOTLIN_LSP_SERVER"), "/opt/homebrew/bin/kotlin-lsp"))
	check(t, err)
	jars, err := filepath.Glob(filepath.Join(filepath.Dir(executable), "..", "lib", "*.jar"))
	check(t, err)
	for _, jar := range jars {
		if jarHasClass(t, jar, name) {
			return true
		}
	}
	return false
}

func jarHasClass(t *testing.T, jar, name string) bool {
	t.Helper()
	reader, err := zip.OpenReader(jar)
	check(t, err)
	defer reader.Close()
	for _, entry := range reader.File {
		if strings.HasSuffix(entry.Name, "/"+name+".class") {
			return true
		}
	}
	return false
}

func assertContains(t *testing.T, got, want string) {
	t.Helper()
	if !strings.Contains(got, want) {
		t.Errorf("got %s, want a text with %s", got, want)
	}
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
