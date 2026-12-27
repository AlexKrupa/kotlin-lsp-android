// Package rclass writes the names of Android resources as R.java files.
package rclass

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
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
	watched    map[string]watchedKind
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

	folders := writer.Folders()
	writer.watched = watchedFolders(folders)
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
	for index, folder := range set.ResourceFolders {
		set.ResourceFolders[index] = ResolveLinks(folder)
	}
	set.sourceFolder = sourceFolder(writer.outputDir, modulePath, name)
	writer.sourceSets = append(writer.sourceSets, set)
}

// Update needs paths with no symbolic links.
func (writer *Writer) Update(changedPaths []string) error {
	changed := writer.changedFolders(changedPaths)
	if len(changed) == 0 {
		return nil
	}
	lock, err := writer.lock()
	if err != nil {
		return err
	}
	defer lock.Close()
	var sets []*sourceSet
	for _, set := range writer.sourceSets {
		if slices.ContainsFunc(set.ResourceFolders, func(folder string) bool { return changed[folder] }) {
			sets = append(sets, set)
		}
	}
	return errors.Join(writer.scan(slices.Collect(maps.Keys(changed))), writer.write(sets))
}

func (writer *Writer) changedFolders(paths []string) map[string]bool {
	changed := map[string]bool{}
	for _, path := range paths {
		for _, dir := range append(parentsOf(path), path) {
			if writer.watched[dir] == resourceFolder {
				changed[dir] = true
			}
		}
		if writer.watched[path] != parentFolder {
			continue
		}
		for _, folder := range writer.Folders() {
			if strings.HasPrefix(folder, path+"/") {
				changed[folder] = true
			}
		}
	}
	return changed
}

// Folders returns paths with no symbolic links. A folder can be missing.
func (writer *Writer) Folders() []string {
	var folders []string
	for _, set := range writer.sourceSets {
		folders = append(folders, set.ResourceFolders...)
	}
	return folders
}

type watchedKind int

const (
	notWatched watchedKind = iota
	resourceFolder
	parentFolder
)

func watchedFolders(folders []string) map[string]watchedKind {
	watched := map[string]watchedKind{}
	for _, folder := range folders {
		for _, parent := range parentsOf(folder) {
			watched[parent] = parentFolder
		}
	}
	for _, folder := range folders {
		watched[folder] = resourceFolder
	}
	return watched
}

func parentsOf(path string) []string {
	var parents []string
	for parent := filepath.Dir(path); parent != path; parent = filepath.Dir(path) {
		parents = append(parents, parent)
		path = parent
	}
	return parents
}

// ResolveLinks also resolves the links in the existing part of a missing path.
func ResolveLinks(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(ResolveLinks(parent), filepath.Base(path))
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
