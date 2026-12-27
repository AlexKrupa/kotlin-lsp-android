package rclass

import (
	"bytes"
	"cmp"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type Location struct {
	Path      string
	LineIndex int
	// In UTF-16 units, as in LSP.
	ColumnIndex int
}

const locationSeparator = " // "

// formatJava keeps the first of the symbols with the same name.
func formatJava(namespace string, symbols []symbol) []byte {
	symbols = slices.Clone(symbols)
	slices.SortStableFunc(symbols, compareNames)
	symbols = slices.CompactFunc(symbols, func(a, b symbol) bool { return compareNames(a, b) == 0 })
	symbols = slices.DeleteFunc(symbols, func(s symbol) bool { return !isJavaName(s.name) })

	var java bytes.Buffer
	fmt.Fprintf(&java, "package %s;\n\npublic final class R {\n", namespace)
	kind := ""
	for _, symbol := range symbols {
		if symbol.kind != kind {
			if kind != "" {
				java.WriteString("    }\n")
			}
			kind = symbol.kind
			fmt.Fprintf(&java, "    public static final class %s {\n", kind)
		}
		declaration := "int " + symbol.name + " = 0;"
		if symbol.isArray {
			declaration = "int[] " + symbol.name + " = {};"
		}
		java.WriteString("        public static " + declaration)
		if at := symbol.location; at.Path != "" {
			fmt.Fprintf(&java, "%s%s:%d:%d", locationSeparator, at.Path, at.LineIndex+1, at.ColumnIndex+1)
		}
		java.WriteString("\n")
	}
	if kind != "" {
		java.WriteString("    }\n")
	}
	java.WriteString("}\n")
	return java.Bytes()
}

func compareNames(a, b symbol) int {
	return cmp.Or(cmp.Compare(a.kind, b.kind), cmp.Compare(a.name, b.name))
}

func Locate(javaPath string, lineIndex int) (Location, bool) {
	content, err := os.ReadFile(javaPath)
	if err != nil {
		return Location{}, false
	}
	lines := strings.Split(string(content), "\n")
	if lineIndex < 0 || lineIndex >= len(lines) {
		return Location{}, false
	}
	return parseLocation(lines[lineIndex])
}

func parseLocation(line string) (Location, bool) {
	_, location, _ := strings.Cut(line, locationSeparator)
	match := locationPattern.FindStringSubmatch(location)
	if match == nil {
		return Location{}, false
	}
	lineNumber, lineErr := strconv.Atoi(match[2])
	columnNumber, columnErr := strconv.Atoi(match[3])
	if lineErr != nil || columnErr != nil {
		return Location{}, false
	}
	return Location{Path: match[1], LineIndex: lineNumber - 1, ColumnIndex: columnNumber - 1}, true
}

var locationPattern = regexp.MustCompile(`^(.+):(\d+):(\d+)$`)

var (
	kindPattern = regexp.MustCompile(`^    public static final class (\w+) \{`)
	namePattern = regexp.MustCompile(`^        public static int(\[\])? (\S+) =`)
)

func readSymbols(javaPath string) []symbol {
	content, err := os.ReadFile(javaPath)
	if err != nil {
		return nil
	}
	var symbols []symbol
	kind := ""
	for line := range strings.Lines(string(content)) {
		line = strings.TrimSuffix(line, "\n")
		if match := kindPattern.FindStringSubmatch(line); match != nil {
			kind = match[1]
		} else if match := namePattern.FindStringSubmatch(line); match != nil {
			location, _ := parseLocation(line)
			symbols = append(symbols, symbol{kind: kind, name: match[2], isArray: match[1] != "", location: location})
		}
	}
	return symbols
}

func fieldName(resourceName string) string {
	return strings.NewReplacer(".", "_", ":", "_").Replace(resourceName)
}

var identifierPattern = regexp.MustCompile(`^[\p{L}_][\p{L}\p{N}_]*$`)

func isJavaName(name string) bool {
	return identifierPattern.MatchString(name) && !javaKeywords[name]
}

var javaKeywords = map[string]bool{
	"_": true, "abstract": true, "assert": true, "boolean": true, "break": true, "byte": true,
	"case": true, "catch": true, "char": true, "class": true, "const": true, "continue": true,
	"default": true, "do": true, "double": true, "else": true, "enum": true, "extends": true,
	"false": true, "final": true, "finally": true, "float": true, "for": true, "goto": true,
	"if": true, "implements": true, "import": true, "instanceof": true, "int": true,
	"interface": true, "long": true, "native": true, "new": true, "null": true, "package": true,
	"private": true, "protected": true, "public": true, "return": true, "short": true,
	"static": true, "strictfp": true, "super": true, "switch": true, "synchronized": true,
	"this": true, "throw": true, "throws": true, "transient": true, "true": true, "try": true,
	"void": true, "volatile": true, "while": true,
}
