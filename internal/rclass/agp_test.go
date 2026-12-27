package rclass

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestHasSameNamesAsAGP(t *testing.T) {
	if os.Getenv("KOTLIN_LSP_TEST_GRADLE") == "" {
		t.Skip("KOTLIN_LSP_TEST_GRADLE is not set")
	}
	gradlew, err := filepath.Abs("../../gradle-test/gradlew")
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t)
	project := f.path("project")
	if err := os.CopyFS(project, os.DirFS("../../gradle-test/fixtures/resources")); err != nil {
		t.Fatal(err)
	}
	command := exec.Command(gradlew, "-q", "-p", project,
		":app:processDebugResources", ":app:processDebugAndroidTestResources", ":lib:generateDebugRFile",
		":feature:processDebugResources", ":feature:processDebugAndroidTestResources", ":e2e:processDebugResources")
	// AGP fails when ANDROID_SDK_ROOT and ANDROID_HOME name different SDKs.
	command.Env = append(os.Environ(), "ANDROID_SDK_ROOT="+os.Getenv("ANDROID_HOME"))
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("gradle: %v\n%s", err, output)
	}

	set := func(namespace string, folders ...string) *sourceSet {
		set := &sourceSet{Namespace: namespace}
		for _, folder := range folders {
			set.ResourceFolders = append(set.ResourceFolders, filepath.Join(project, folder))
		}
		return set
	}
	appMain := set("com.example.app", "app/extra/res", "app/src/debug/res", "app/src/main/res")
	appTest := set("com.example.app.test", "app/extraTest/res", "app/src/androidTest/res")
	appMain.ExtraNames = []extraName{{Type: "string", Name: "from.res.value"}}
	appTest.ExtraNames = appMain.ExtraNames
	f.list(
		module{Path: ":app", Main: appMain, AndroidTest: appTest},
		module{
			Path:        ":feature",
			Main:        set("com.example.feature", "feature/src/main/res"),
			AndroidTest: set("com.example.feature.test", "feature/src/androidTest/res"),
		},
		module{Path: ":e2e", Main: set("com.example.e2e", "e2e/src/main/res")},
		module{Path: ":lib", Main: set("com.example.lib", "lib/src/main/res")},
	)
	f.writeAll()

	tests := []struct{ module, sourceSet, namespace, jar string }{
		{":app", "main", "com.example.app", "app/build/intermediates/*/debug/*/R.jar"},
		{":app", "androidTest", "com.example.app.test", "app/build/intermediates/*/debugAndroidTest/*/R.jar"},
		{":feature", "main", "com.example.feature", "feature/build/intermediates/*/debug/*/R.jar"},
		{":feature", "androidTest", "com.example.feature.test", "feature/build/intermediates/*/debugAndroidTest/*/R.jar"},
		{":e2e", "main", "com.example.e2e", "e2e/build/intermediates/*/debug/*/R.jar"},
		{":lib", "main", "com.example.lib", "lib/build/intermediates/*/debug/*/R.jar"},
	}
	for _, test := range tests {
		expected := namesInJar(t, filepath.Join(project, test.jar), test.namespace)
		if len(expected) == 0 {
			t.Fatalf("AGP has no names for %s", test.namespace)
		}
		t.Logf("%s: %d names", test.namespace, len(expected))
		java := filepath.Join(sourceFolder(f.outputDir, test.module, test.sourceSet), strings.ReplaceAll(test.namespace, ".", "/"), "R.java")
		assertNames(t, java, expected...)
	}
}

func namesInJar(t *testing.T, jarPattern, namespace string) []string {
	t.Helper()
	jars, err := filepath.Glob(jarPattern)
	if err != nil || len(jars) != 1 {
		t.Fatalf("jars of %s: %v %v", jarPattern, jars, err)
	}
	classes, err := exec.Command("unzip", "-Z1", jars[0]).Output()
	if err != nil {
		t.Fatal(err)
	}
	prefix := strings.ReplaceAll(namespace, ".", "/") + "/R$"
	var names []string
	for _, class := range strings.Fields(string(classes)) {
		kind, found := strings.CutPrefix(strings.TrimSuffix(class, ".class"), prefix)
		if !found {
			continue
		}
		output, err := exec.Command("javap", "-cp", jars[0], strings.TrimSuffix(class, ".class")).Output()
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range fieldPattern.FindAllStringSubmatch(string(output), -1) {
			names = append(names, match[1]+" "+kind+"."+match[2])
		}
	}
	slices.Sort(names)
	return names
}
