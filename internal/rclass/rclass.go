// Package rclass writes the names of Android resources as R.java files.
package rclass

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/AlexKrupa/kotlin-lsp-android/internal/atomicfile"
	"github.com/AlexKrupa/kotlin-lsp-android/internal/lockfile"
)

type moduleList struct {
	Modules []module `json:"modules"`
}

type module struct {
	Path        string     `json:"path"`
	Main        *sourceSet `json:"main"`
	AndroidTest *sourceSet `json:"androidTest"`
}

type sourceSet struct {
	Namespace string `json:"namespace"`
	// The highest priority is first.
	ResourceFolders []string    `json:"resourceFolders"`
	ExtraNames      []extraName `json:"extraNames"`

	sourceFolder string
}

type extraName struct {
	Type string `json:"type"`
	Name string `json:"name"`
}

const fileName = "R.java"

// sourceFolder is flat, because a source folder cannot be inside another one.
func sourceFolder(outputDir, modulePath, sourceSetName string) string {
	return filepath.Join(outputDir, strings.ReplaceAll(modulePath, ":", "~"), sourceSetName)
}

type Writer struct {
	listPath   string
	outputDir  string
	sourceSets []*sourceSet
	folders    map[string][]*resourceFile
}

// NewWriter returns a writer that also deletes the R.java of unlisted modules.
func NewWriter(listPath, outputDir string) *Writer {
	return &Writer{listPath: listPath, outputDir: outputDir, folders: map[string][]*resourceFile{}}
}

func (writer *Writer) WriteAll() error {
	lock, err := writer.lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	content, err := os.ReadFile(writer.listPath)
	if err != nil {
		return fmt.Errorf("read the module list: %w", err)
	}
	var list moduleList
	if err := json.Unmarshal(content, &list); err != nil {
		return fmt.Errorf("parse the module list %s: %w", writer.listPath, err)
	}

	writer.sourceSets = nil
	for _, module := range list.Modules {
		writer.addSourceSet(module.Main, module.Path, "main")
		writer.addSourceSet(module.AndroidTest, module.Path, "androidTest")
	}

	var folders []string
	for _, set := range writer.sourceSets {
		folders = append(folders, set.ResourceFolders...)
	}
	return errors.Join(writer.scan(folders), writer.write(writer.sourceSets), writer.removeUnlisted())
}

// Another process can write the files of an older scan at the same time.
func (writer *Writer) lock() (*os.File, error) {
	return lockfile.Lock(writer.outputDir+".lock", syscall.LOCK_EX)
}

func (writer *Writer) addSourceSet(set *sourceSet, modulePath, name string) {
	if set == nil {
		return
	}
	set.sourceFolder = sourceFolder(writer.outputDir, modulePath, name)
	writer.sourceSets = append(writer.sourceSets, set)
}

// Update rewrites the modules with a resource folder that overlaps one of the paths.
func (writer *Writer) Update(changedPaths []string) error {
	var folders []string
	var sets []*sourceSet
	for _, set := range writer.sourceSets {
		isChanged := false
		for _, folder := range set.ResourceFolders {
			if slices.ContainsFunc(changedPaths, func(path string) bool { return overlaps(folder, path) }) {
				folders = append(folders, folder)
				isChanged = true
			}
		}
		if isChanged {
			sets = append(sets, set)
		}
	}
	if len(sets) == 0 {
		return nil
	}
	lock, err := writer.lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	return errors.Join(writer.scan(folders), writer.write(sets))
}

func overlaps(first, second string) bool {
	first, second = filepath.Clean(first)+"/", filepath.Clean(second)+"/"
	return strings.HasPrefix(first, second) || strings.HasPrefix(second, first)
}

func (writer *Writer) write(sets []*sourceSet) error {
	var errs []error
	for _, set := range sets {
		content := formatJava(set.Namespace, writer.symbolsOf(set))
		if err := os.MkdirAll(filepath.Dir(set.javaPath()), 0o755); err != nil {
			errs = append(errs, err)
			continue
		}
		errs = append(errs, atomicfile.WriteChanged(set.javaPath(), content))
	}
	return errors.Join(errs...)
}

func (set *sourceSet) javaPath() string {
	return filepath.Join(set.sourceFolder, strings.ReplaceAll(set.Namespace, ".", "/"), fileName)
}

func (writer *Writer) removeUnlisted() error {
	listed := map[string]bool{}
	for _, set := range writer.sourceSets {
		listed[set.javaPath()] = true
	}
	return filepath.WalkDir(writer.outputDir, func(path string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || entry.Name() != fileName || listed[path] {
			return err
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		for dir := filepath.Dir(path); dir != writer.outputDir && os.Remove(dir) == nil; {
			dir = filepath.Dir(dir)
		}
		return nil
	})
}

func (writer *Writer) symbolsOf(set *sourceSet) []symbol {
	type key struct{ dir, kind, name string }
	owners := map[key]string{}
	var unqualified, qualified []symbol
	for _, folder := range set.ResourceFolders {
		for _, file := range writer.folders[folder] {
			for _, resource := range file.resources {
				// AGP merges only styleables.
				if resource.kind != "styleable" {
					key := key{filepath.Base(filepath.Dir(file.path)), resource.kind, resource.name}
					if owner, found := owners[key]; found && owner != folder {
						continue
					}
					owners[key] = folder
				}
				if file.isQualified {
					qualified = append(qualified, resource.symbols...)
				} else {
					unqualified = append(unqualified, resource.symbols...)
				}
			}
		}
	}

	symbols := append(unqualified, qualified...)
	for _, extra := range set.ExtraNames {
		symbols = append(symbols, symbol{kind: extra.Type, name: fieldName(extra.Name)})
	}
	return symbols
}
