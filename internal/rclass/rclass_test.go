package rclass

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/lockfile"
)

type fixture struct {
	t         *testing.T
	root      string
	outputDir string
	listPath  string
	writer    *Writer
}

func newFixture(t *testing.T) *fixture {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, root: root, outputDir: filepath.Join(root, "out"), listPath: filepath.Join(root, "modules.json")}
	f.writer = NewWriter(f.listPath, f.outputDir)
	return f
}

func (f *fixture) path(relative string) string {
	return filepath.Join(f.root, relative)
}

func (f *fixture) file(relative, content string) {
	f.t.Helper()
	path := f.path(relative)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) list(modules ...module) {
	f.t.Helper()
	content, err := json.Marshal(moduleList{Modules: modules})
	if err != nil {
		f.t.Fatal(err)
	}
	f.file("modules.json", string(content))
}

func (f *fixture) writeAll() {
	f.t.Helper()
	if err := f.writer.WriteAll(); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) update(relativePaths ...string) {
	f.t.Helper()
	var paths []string
	for _, relative := range relativePaths {
		paths = append(paths, f.path(relative))
	}
	if err := f.writer.Update(paths); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) app() module {
	return module{Path: ":app", Main: &sourceSet{Namespace: "com.example.app", ResourceFolders: []string{f.path("res")}}}
}

func (f *fixture) appJava() string {
	return filepath.Join(sourceFolder(f.outputDir, ":app", "main"), "com/example/app/R.java")
}

var classPattern = regexp.MustCompile(`public static final class (\w+) \{`)
var fieldPattern = regexp.MustCompile(`public static (?:final )?(int(?:\[\])?) (\w+)\b`)

func namesOf(t *testing.T, javaPath string) []string {
	t.Helper()
	content, err := os.ReadFile(javaPath)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	class := ""
	for _, line := range strings.Split(string(content), "\n") {
		if match := classPattern.FindStringSubmatch(line); match != nil {
			class = match[1]
		} else if match := fieldPattern.FindStringSubmatch(line); match != nil {
			names = append(names, match[1]+" "+class+"."+match[2])
		}
	}
	slices.Sort(names)
	return names
}

func assertNames(t *testing.T, javaPath string, expected ...string) {
	t.Helper()
	if expected == nil {
		expected = []string{}
	}
	slices.Sort(expected)
	if names := namesOf(t, javaPath); !slices.Equal(names, expected) {
		t.Errorf("names of %s:\n got %q\nwant %q", javaPath, names, expected)
	}
}

func TestReadsNamesOfValues(t *testing.T) {
	tests := []struct {
		name     string
		xml      string
		expected []string
	}{
		{"string", `<string name="title">T</string>`, []string{"int string.title"}},
		{"dots", `<style name="Theme.App"><item name="attr">1</item></style>`, []string{"int style.Theme_App"}},
		{"arrays", `<array name="a"/><string-array name="b"/><integer-array name="c"/>`,
			[]string{"int array.a", "int array.b", "int array.c"}},
		{"item", `<item type="id" name="view"/><item type="dimen" name="ratio">1</item>`,
			[]string{"int dimen.ratio", "int id.view"}},
		{"styleable", `<declare-styleable name="My.View">
				<attr name="android:text"/>
				<attr name="mode"><enum name="fast" value="1"/></attr>
				<attr name="edges"><flag name="top" value="1"/></attr>
			</declare-styleable>`,
			[]string{"int attr.edges", "int attr.mode", "int id.fast", "int styleable.My_View_android_text",
				"int styleable.My_View_edges", "int styleable.My_View_mode", "int[] styleable.My_View"}},
		{"attr", `<attr name="mode"><enum name="fast" value="1"/><flag name="top" value="1"/></attr>`,
			[]string{"int attr.mode", "int id.fast"}},
		{"no names", `<public type="string" name="a"/><eat-comment/><style name="S"><item type="id" name="b">@+id/c</item></style>`,
			[]string{"int style.S"}},
		{"invalid Java names", `<string name="new">N</string><string name="a b">N</string><string name="">N</string><string name="ok">N</string>`,
			[]string{"int string.ok"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t)
			f.file("res/values/values.xml", "<resources>"+test.xml+"</resources>")
			f.list(f.app())

			f.writeAll()

			assertNames(t, f.appJava(), test.expected...)
		})
	}
}

func TestReadsNamesOfFiles(t *testing.T) {
	const view = `<View xmlns:android="a" android:id="@+id/view" android:labelFor="@id/other"/>`
	f := newFixture(t)
	f.file("res/layout/main.xml", view)
	f.file("res/layout/.main.xml.swp", "")
	f.file("res/layout/main.xml~", "")
	f.file("res/drawable-hdpi/button.9.png", "")
	f.file("res/raw/data.json", "")
	f.file("res/raw/raw_view.xml", strings.ReplaceAll(view, "view", "raw"))
	f.file("res/color/tint.xml", strings.ReplaceAll(view, "view", "color"))
	f.file("res/unknown/file.xml", view)
	f.list(f.app())

	f.writeAll()

	assertNames(t, f.appJava(), "int color.tint", "int drawable.button", "int id.view", "int layout.main",
		"int raw.data", "int raw.raw_view")
}

func TestReadsOnlyNamesWithNoLanguage(t *testing.T) {
	f := newFixture(t)
	for _, folder := range []string{"values-pl", "values-en-rGB", "values-b+sr+Latn", "values-mcc310-de",
		"values-night", "values-car", "values-v26", "values-mcc310"} {
		name := strings.NewReplacer("-", "_", "+", "_").Replace(folder)
		f.file("res/"+folder+"/strings.xml", `<resources><string name="`+name+`">N</string></resources>`)
	}
	f.list(f.app())

	f.writeAll()

	assertNames(t, f.appJava(), "int string.values_car", "int string.values_mcc310", "int string.values_night",
		"int string.values_v26")
}

func TestReplacesResourcesWithLowerPriority(t *testing.T) {
	f := newFixture(t)
	f.file("debug/layout/main.xml", `<View id="@+id/debug"/>`)
	f.file("res/layout/main.xml", `<View id="@+id/main"/>`)
	f.file("res/layout-land/main.xml", `<View id="@+id/land"/>`)
	app := f.app()
	app.Main.ResourceFolders = []string{f.path("debug"), f.path("res")}
	f.list(app)

	f.writeAll()

	assertNames(t, f.appJava(), "int id.debug", "int id.land", "int layout.main")
}

func TestAddsExtraNames(t *testing.T) {
	f := newFixture(t)
	app := f.app()
	app.Main.ExtraNames = []extraName{{Type: "string", Name: "api.key"}}
	f.list(app)

	f.writeAll()

	assertNames(t, f.appJava(), "int string.api_key")
}

func TestReadsXMLWithEntitiesAndOtherEncodings(t *testing.T) {
	f := newFixture(t)
	f.file("res/values/entity.xml", `<!DOCTYPE resources [<!ENTITY brand "B">]><resources><string name="entity">&brand;</string></resources>`)
	f.file("res/values/ascii.xml", `<?xml version="1.0" encoding="us-ascii"?><resources><string name="ascii">A</string></resources>`)
	f.file("res/values/bom.xml", "\ufeff"+`<?xml version="1.0" encoding="utf-8"?><resources><string name="bom">A</string></resources>`)
	f.list(f.app())

	f.writeAll()

	assertNames(t, f.appJava(), "int string.ascii", "int string.bom", "int string.entity")
}

func TestKeepsLastNamesOfInvalidFile(t *testing.T) {
	f := newFixture(t)
	f.file("res/values/a.xml", `<resources><string name="a">A</string></resources>`)
	f.file("res/values/b.xml", `<resources><string name="b">B</string></resources>`)
	f.file("res/layout/main.xml", `<View id="@+id/view"/>`)
	f.list(f.app())
	f.writeAll()

	for _, invalid := range []string{"", `<resources><string name="c">`, `<other/>`} {
		f.file("res/values/a.xml", invalid)
		f.file("res/values/b.xml", `<resources><string name="b2">B</string></resources>`)
		f.file("res/layout/main.xml", invalid[:min(len(invalid), 5)])
		f.update("res/values", "res/layout")

		assertNames(t, f.appJava(), "int id.view", "int layout.main", "int string.a", "int string.b2")
	}

	f.file("res/values/a.xml", `<resources><string name="a2">A</string></resources>`)
	f.update("res/values")

	assertNames(t, f.appJava(), "int id.view", "int layout.main", "int string.a2", "int string.b2")
}

func TestNewWriterKeepsLastNamesOfInvalidFile(t *testing.T) {
	f := newFixture(t)
	f.file("res/values/a.xml", `<resources><string name="a">A</string><declare-styleable name="b"/></resources>`)
	f.file("res/values/b.xml", `<resources><string name="valid">B</string></resources>`)
	f.file("res/layout/main.xml", `<View id="@+id/view"/>`)
	f.list(f.app())
	f.writeAll()

	f.file("res/values/a.xml", `<resources><string name="added">A</string><string`)
	f.file("res/values/b.xml", `<resources/>`)
	f.file("res/layout/main.xml", "")
	f.writer = NewWriter(f.listPath, f.outputDir)
	f.writeAll()

	assertNames(t, f.appJava(), "int id.view", "int layout.main", "int string.a", "int[] styleable.b")
}

func TestReadsResourcesAfterWaitForOtherWriter(t *testing.T) {
	f := newFixture(t)
	f.file("res/values/strings.xml", `<resources><string name="before">N</string></resources>`)
	f.list(f.app())
	lock, err := lockfile.Lock(f.outputDir+".lock", syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	written := make(chan error)
	go func() { written <- f.writer.WriteAll() }()
	time.Sleep(100 * time.Millisecond)

	f.file("res/values/strings.xml", `<resources><string name="after">N</string></resources>`)
	lock.Close()

	if err := <-written; err != nil {
		t.Fatal(err)
	}
	assertNames(t, f.appJava(), "int string.after")
}

func TestUpdatesOnlyChangedModules(t *testing.T) {
	f := newFixture(t)
	const before, after = `<resources><string name="before">N</string></resources>`, `<resources><string name="after">N</string></resources>`
	f.file("res/values/strings.xml", before)
	f.file("lib/values/strings.xml", before)
	lib := module{Path: ":lib", Main: &sourceSet{Namespace: "com.example.lib", ResourceFolders: []string{f.path("lib")}}}
	f.list(f.app(), lib)
	f.writeAll()
	libJava := filepath.Join(sourceFolder(f.outputDir, ":lib", "main"), "com/example/lib/R.java")

	f.file("res/values/strings.xml", after)
	f.file("lib/values/strings.xml", after)
	f.update("res/values/strings.xml")

	assertNames(t, f.appJava(), "int string.after")
	assertNames(t, libJava, "int string.before")

	if err := os.RemoveAll(f.path("res/values")); err != nil {
		t.Fatal(err)
	}
	f.update(".")

	assertNames(t, f.appJava())
	assertNames(t, libJava, "int string.after")
}

func TestUpdatesModuleWithLinkedFolder(t *testing.T) {
	f := newFixture(t)
	f.file("real/values/strings.xml", `<resources><string name="before">N</string></resources>`)
	if err := os.Symlink(f.path("real"), f.path("link")); err != nil {
		t.Fatal(err)
	}
	f.list(module{Path: ":app", Main: &sourceSet{Namespace: "com.example.app", ResourceFolders: []string{f.path("link"), f.path("link/missing")}}})
	f.writeAll()

	f.file("real/values/strings.xml", `<resources><string name="after">N</string></resources>`)
	f.file("real/missing/values/strings.xml", `<resources><string name="new_folder">N</string></resources>`)
	f.update("real/values/strings.xml", "real/missing")

	assertNames(t, f.appJava(), "int string.after", "int string.new_folder")
}

// A task that generates resources can also have a file as output.
func TestIgnoresFileInFolderList(t *testing.T) {
	f := newFixture(t)
	f.file("res/values/strings.xml", `<resources><string name="title">N</string></resources>`)
	f.file("mappingFileId.txt", "id")
	f.list(module{Path: ":app", Main: &sourceSet{Namespace: "com.example.app", ResourceFolders: []string{f.path("mappingFileId.txt"), f.path("res")}}})

	f.writeAll()

	assertNames(t, f.appJava(), "int string.title")
}

func TestReadsOnlyChangedFilesAgain(t *testing.T) {
	f := newFixture(t)
	stamp := time.Now().Add(-time.Hour)
	path := f.path("res/values/strings.xml")
	f.file("res/values/strings.xml", `<resources><string name="aa">N</string></resources>`)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	f.list(f.app())
	f.writeAll()

	f.file("res/values/strings.xml", `<resources><string name="bb">N</string></resources>`)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	f.file("res/values/new.xml", `<resources><string name="new_name">N</string></resources>`)
	f.writeAll()

	assertNames(t, f.appJava(), "int string.aa", "int string.new_name")
}

func TestDoesNotWriteSameContentAgain(t *testing.T) {
	f := newFixture(t)
	f.file("res/values/strings.xml", `<resources><string name="a">N</string></resources>`)
	f.list(f.app())
	f.writeAll()
	before, err := os.Stat(f.appJava())
	if err != nil {
		t.Fatal(err)
	}

	f.file("res/values/strings.xml", `<resources><string name="a">Other</string></resources>`)
	f.update("res")

	after, err := os.Stat(f.appJava())
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Error("the file was replaced")
	}
}

func TestSeparatesSourceFoldersAndDeletesUnlistedModules(t *testing.T) {
	f := newFixture(t)
	set := func(namespace string) *sourceSet { return &sourceSet{Namespace: namespace} }
	f.list(
		module{Path: ":", Main: set("root")},
		module{Path: ":main", Main: set("main")},
		module{Path: ":core", Main: set("core"), AndroidTest: set("core.test")},
		module{Path: ":core:ui", Main: set("core.ui"), AndroidTest: set("core.ui.test")},
	)
	f.writeAll()

	folders := []string{
		sourceFolder(f.outputDir, ":", "main"), sourceFolder(f.outputDir, ":main", "main"),
		sourceFolder(f.outputDir, ":core", "main"), sourceFolder(f.outputDir, ":core", "androidTest"),
		sourceFolder(f.outputDir, ":core:ui", "main"), sourceFolder(f.outputDir, ":core:ui", "androidTest"),
	}
	for i, first := range folders {
		for _, second := range folders[i+1:] {
			if strings.HasPrefix(first+"/", second+"/") || strings.HasPrefix(second+"/", first+"/") {
				t.Errorf("%s and %s overlap", first, second)
			}
		}
	}
	assertNames(t, filepath.Join(folders[5], "core/ui/test/R.java"))

	f.list(module{Path: ":core", Main: set("renamed")})
	f.writeAll()

	var paths []string
	err := filepath.WalkDir(f.outputDir, func(path string, _ os.DirEntry, err error) error {
		paths = append(paths, path)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	moduleDir := filepath.Dir(folders[2])
	expected := []string{f.outputDir, moduleDir, folders[2], filepath.Join(folders[2], "renamed"), filepath.Join(folders[2], "renamed/R.java")}
	if !slices.Equal(paths, expected) {
		t.Errorf("paths in the output folder:\n got %q\nwant %q", paths, expected)
	}
}

func TestKeepsFilesIfListIsInvalid(t *testing.T) {
	f := newFixture(t)
	f.list(f.app())
	f.writeAll()

	f.file("modules.json", "{")

	if err := f.writer.WriteAll(); err == nil {
		t.Error("no error for an invalid list")
	}
	assertNames(t, f.appJava())
}

func TestLocatesNamesInXML(t *testing.T) {
	f := newFixture(t)
	f.file("res/values-night/a.xml", "<resources>\n<string name=\"title\">N</string>\n  <string name=\"night\">N</string>\n</resources>")
	f.file("res/values/strings.xml", "<resources>\n  <!-- \U0001F600\n -->\n  \U0001F600 <string\n    tools:ignore=\"\U0001F600\" name='title'>T</string>\n</resources>")
	f.file("res/layout-land/main.xml", `<View id="@+id/view"/>`)
	f.file("res/layout/main.xml", "<View>\n  <View id=\"@+id/view_group\"\n    other=\"@+id/view\" />\n</View>")
	app := f.app()
	app.Main.ExtraNames = []extraName{{Type: "string", Name: "extra"}}
	f.list(app)
	f.writeAll()

	tests := []struct {
		field    string
		expected Location
		found    bool
	}{
		{"title", Location{f.path("res/values/strings.xml"), 4, 28}, true},
		{"night", Location{f.path("res/values-night/a.xml"), 2, 16}, true},
		{"main", Location{f.path("res/layout/main.xml"), 0, 0}, true},
		{"view", Location{f.path("res/layout/main.xml"), 2, 16}, true},
		{"view_group", Location{f.path("res/layout/main.xml"), 1, 17}, true},
		{"extra", Location{}, false},
	}
	content, err := os.ReadFile(f.appJava())
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(content), "\n")
	for _, test := range tests {
		lineIndex := slices.IndexFunc(lines, func(line string) bool { return strings.Contains(line, "int "+test.field+" ") })
		location, found := Locate(f.appJava(), lineIndex)
		if location != test.expected || found != test.found {
			t.Errorf("location of %s: got %v %v, want %v %v", test.field, location, found, test.expected, test.found)
		}
	}
	if _, found := Locate(f.appJava(), len(lines)); found {
		t.Error("found a location after the last line")
	}
}
