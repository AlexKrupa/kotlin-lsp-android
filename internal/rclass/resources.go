package rclass

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unicode/utf8"
)

type resourceFile struct {
	path            string
	folderKind      string
	isQualified     bool
	modified        time.Time
	sizeBytes       int64
	resources       []resource
	hasUnknownNames bool
}

type resource struct {
	kind    string
	name    string
	symbols []symbol
}

type symbol struct {
	kind     string
	name     string
	isArray  bool
	location Location
}

const valuesFolder = "values"

// The value is true if AGP reads @+id/ names from the files.
var fileKinds = map[string]bool{
	"anim": false, "animator": false, "color": false, "drawable": true, "font": false,
	"interpolator": false, "layout": true, "menu": true, "mipmap": false, "navigation": true,
	"raw": false, "transition": true, "xml": true,
}

var valueKinds = map[string]string{
	"anim": "anim", "animator": "animator", "array": "array", "attr": "attr", "bool": "bool",
	"color": "color", "declare-styleable": "styleable", "dimen": "dimen", "drawable": "drawable",
	"font": "font", "fraction": "fraction", "id": "id", "integer": "integer",
	"integer-array": "array", "interpolator": "interpolator", "layout": "layout", "menu": "menu",
	"mipmap": "mipmap", "plurals": "plurals", "raw": "raw", "string": "string",
	"string-array": "array", "style": "style", "styleable": "styleable",
	"transition": "transition", "xml": "xml",
}

func (writer *Writer) scan(folders []string) error {
	var errs []error
	var changed []*resourceFile
	for _, folder := range folders {
		known := map[string]*resourceFile{}
		for _, file := range writer.folders[folder] {
			known[file.path] = file
		}
		files, err := listFolder(folder)
		if err != nil {
			errs = append(errs, fmt.Errorf("list the resource folder %s: %w", folder, err))
			continue
		}
		for index, file := range files {
			old := known[file.path]
			if old != nil && old.modified.Equal(file.modified) && old.sizeBytes == file.sizeBytes {
				files[index] = old
				continue
			}
			if old != nil {
				file.resources = old.resources
			}
			changed = append(changed, file)
		}
		writer.folders[folder] = files
	}

	queue := make(chan *resourceFile)
	var workers sync.WaitGroup
	for range runtime.GOMAXPROCS(0) {
		workers.Go(func() {
			for file := range queue {
				file.read()
			}
		})
	}
	for _, file := range changed {
		queue <- file
	}
	close(queue)
	workers.Wait()
	for _, file := range changed {
		if file.hasUnknownNames {
			writer.restoreNames(file)
		}
	}
	return errors.Join(errs...)
}

func listFolder(folder string) ([]*resourceFile, error) {
	dirs, err := os.ReadDir(folder)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var files []*resourceFile
	for _, dir := range dirs {
		kind, qualifiers, isQualified := strings.Cut(dir.Name(), "-")
		_, isFileKind := fileKinds[kind]
		if (!isFileKind && kind != valuesFolder) || hasLocale(qualifiers) {
			continue
		}
		dirPath := filepath.Join(folder, dir.Name())
		entries, err := os.ReadDir(dirPath)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || strings.HasPrefix(name, ".") || strings.HasSuffix(name, "~") {
				continue
			}
			file := &resourceFile{path: filepath.Join(dirPath, name), folderKind: kind, isQualified: isQualified}
			if file.hasNamesInside() {
				info, err := os.Stat(file.path)
				if errors.Is(err, fs.ErrNotExist) {
					continue
				}
				if err != nil {
					return nil, err
				}
				file.modified, file.sizeBytes = info.ModTime(), info.Size()
			}
			files = append(files, file)
		}
	}
	return files, nil
}

var networkQualifier = regexp.MustCompile(`^(mcc|mnc)\d+$`)
var localeQualifier = regexp.MustCompile(`^(b\+.*|[a-z]{2,3})$`)

// AGP ignores names that only exist for some languages.
func hasLocale(qualifiers string) bool {
	for qualifier := range strings.SplitSeq(strings.ToLower(qualifiers), "-") {
		if networkQualifier.MatchString(qualifier) {
			continue
		}
		return localeQualifier.MatchString(qualifier) && qualifier != "car"
	}
	return false
}

func (file *resourceFile) hasNamesInside() bool {
	isXML := strings.EqualFold(filepath.Ext(file.path), ".xml")
	return isXML && (file.folderKind == valuesFolder || fileKinds[file.folderKind])
}

// read keeps the current names if the file is invalid.
func (file *resourceFile) read() {
	if file.folderKind == valuesFolder && !file.hasNamesInside() {
		return
	}
	resources, err := file.parse()
	if err == nil || file.resources == nil {
		file.resources = resources
		file.hasUnknownNames = err != nil
	}
}

// restoreNames reads the names that an earlier writer found before the file became invalid.
func (writer *Writer) restoreNames(file *resourceFile) {
	folder := filepath.Dir(filepath.Dir(file.path))
	for _, set := range writer.sourceSets {
		if !slices.Contains(set.ResourceFolders, folder) {
			continue
		}
		var resources []resource
		for _, field := range readSymbols(set.javaPath()) {
			if field.location.Path == file.path {
				resources = append(resources, resource{kind: field.kind, name: field.name, symbols: []symbol{field}})
			}
		}
		if resources != nil {
			file.resources = resources
			return
		}
	}
}

func (file *resourceFile) parse() ([]resource, error) {
	if file.folderKind == valuesFolder {
		content, err := os.ReadFile(file.path)
		if err != nil {
			return nil, err
		}
		return parseValues(file.path, content)
	}

	stem, _, _ := strings.Cut(filepath.Base(file.path), ".")
	whole := resource{kind: file.folderKind, name: stem}
	whole.symbols = []symbol{{kind: file.folderKind, name: stem, location: Location{Path: file.path}}}
	if !file.hasNamesInside() {
		return []resource{whole}, nil
	}
	content, err := os.ReadFile(file.path)
	if err == nil {
		var ids []symbol
		ids, err = parseIDs(file.path, content)
		whole.symbols = append(whole.symbols, ids...)
	}
	return []resource{whole}, err
}

func parseValues(path string, content []byte) ([]resource, error) {
	reader := newXMLReader(path, content)
	var resources []resource
	var parents []string
	for {
		element, err := reader.next()
		if err != nil {
			return resources, ignoreEOF(err)
		}
		if element == nil {
			parents = parents[:len(parents)-1]
			continue
		}

		tag := element.Name.Local
		if tag == "item" {
			tag = attribute(element, "type")
		}
		kind := valueKinds[tag]
		name := attribute(element, "name")
		field := symbol{kind: kind, name: fieldName(name), location: reader.locate("name=", name)}
		switch len(parents) {
		case 0:
			if tag != "resources" {
				return nil, fmt.Errorf("%s: the root element is %q, not \"resources\"", path, tag)
			}
		case 1:
			added := resource{kind: kind, name: field.name}
			if kind != "" {
				field.isArray = kind == "styleable"
				added.symbols = []symbol{field}
			}
			resources = append(resources, added)
		default:
			parent := &resources[len(resources)-1]
			directParent := parents[len(parents)-1]
			switch {
			case kind == "attr" && directParent == "styleable" && len(parents) == 2:
				if !strings.HasPrefix(name, "android:") {
					parent.symbols = append(parent.symbols, field)
				}
				field.kind, field.name = "styleable", parent.name+"_"+field.name
				parent.symbols = append(parent.symbols, field)
			case tag == "enum" && directParent == "attr" && (len(parents) == 2 || parents[1] == "styleable"):
				field.kind = "id"
				parent.symbols = append(parent.symbols, field)
			}
		}
		if kind != "" {
			tag = kind
		}
		parents = append(parents, tag)
	}
}

func parseIDs(path string, content []byte) ([]symbol, error) {
	const newID = "@+id/"
	reader := newXMLReader(path, content)
	var ids []symbol
	for {
		element, err := reader.next()
		if err != nil {
			return ids, ignoreEOF(err)
		}
		if element == nil {
			continue
		}
		for _, attr := range element.Attr {
			if name, found := strings.CutPrefix(attr.Value, newID); found {
				location := reader.locate("=", attr.Value)
				location.ColumnIndex += len(newID)
				ids = append(ids, symbol{kind: "id", name: fieldName(name), location: location})
			}
		}
	}
}

func attribute(element *xml.StartElement, name string) string {
	for _, attr := range element.Attr {
		if attr.Name.Space == "" && attr.Name.Local == name {
			return attr.Value
		}
	}
	return ""
}

func ignoreEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

type xmlReader struct {
	path    string
	content []byte
	decoder *xml.Decoder
	hasRoot bool

	tagStart, tagEnd     int
	lineStart, lineIndex int
}

func newXMLReader(path string, content []byte) *xmlReader {
	decoder := xml.NewDecoder(bytes.NewReader(content))
	decoder.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) { return input, nil }
	return &xmlReader{path: path, content: content, decoder: decoder}
}

var entityPattern = regexp.MustCompile(`<!ENTITY\s+([\w.-]+)\s+(?:"([^"]*)"|'([^']*)')\s*>`)

// next returns nil for an end element.
func (reader *xmlReader) next() (*xml.StartElement, error) {
	for {
		start := int(reader.decoder.InputOffset())
		token, err := reader.decoder.Token()
		if errors.Is(err, io.EOF) && !reader.hasRoot {
			return nil, fmt.Errorf("%s has no root element", reader.path)
		}
		if err != nil {
			return nil, err
		}
		switch token := token.(type) {
		case xml.StartElement:
			reader.hasRoot = true
			skipped := reader.content[reader.tagStart:start]
			if last := bytes.LastIndexByte(skipped, '\n'); last >= 0 {
				reader.lineIndex += bytes.Count(skipped, []byte("\n"))
				reader.lineStart = reader.tagStart + last + 1
			}
			reader.tagStart, reader.tagEnd = start, int(reader.decoder.InputOffset())
			return &token, nil
		case xml.EndElement:
			return nil, nil
		case xml.Directive:
			reader.decoder.Entity = map[string]string{}
			for _, entity := range entityPattern.FindAllSubmatch(token, -1) {
				reader.decoder.Entity[string(entity[1])] = string(entity[2]) + string(entity[3])
			}
		}
	}
}

// locate falls back to the start of the tag.
func (reader *xmlReader) locate(prefix, value string) Location {
	tag := reader.content[reader.tagStart:reader.tagEnd]
	offset := 0
	for _, quote := range []string{`"`, `'`} {
		if found := bytes.Index(tag, []byte(prefix+quote+value+quote)); found >= 0 {
			offset = found + len(prefix) + len(quote)
			break
		}
	}

	lineIndex, lineStart := reader.lineIndex, reader.lineStart
	if last := bytes.LastIndexByte(tag[:offset], '\n'); last >= 0 {
		lineIndex += bytes.Count(tag[:offset], []byte("\n"))
		lineStart = reader.tagStart + last + 1
	}
	columnIndex := 0
	for before := reader.content[lineStart : reader.tagStart+offset]; len(before) > 0; {
		char, sizeBytes := utf8.DecodeRune(before)
		columnIndex += utf16.RuneLen(char)
		before = before[sizeBytes:]
	}
	return Location{Path: reader.path, LineIndex: lineIndex, ColumnIndex: columnIndex}
}
