package catalog

import (
	"cmp"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/eleven-am/golem/go/internal/mcpcontract"
)

// DocumentRegistration identifies a reviewed operation in a checked-in file.
// Path is a slash-separated path relative to the application module.
type DocumentRegistration struct {
	Metadata             *ToolMetadata
	Path                 string
	OperationName        string
	FlatResponse         bool
	ReadComplexity       uint32
	JSONWire             bool
	IntegerRanges        map[string]IntegerRange
	PublicErrors         map[string]string
	ReceiptLookup        *mcpcontract.ReceiptLookup
	KeepNull             []string
	EmbeddedResourceMIME string
}

// LoadReviewedDocuments reads only explicitly registered files and returns
// documents ordered by module-relative path and operation name. The caller
// supplies the trusted module directory. Paths below it must use ordinary
// directories and regular files. Operation names are resolved by CompileDocument.
func LoadReviewedDocuments(moduleDir string, registrations []DocumentRegistration) ([]Document, error) {
	if len(registrations) == 0 {
		return nil, nil
	}
	ordered := slices.Clone(registrations)
	slices.SortFunc(ordered, func(left, right DocumentRegistration) int {
		if order := cmp.Compare(left.Path, right.Path); order != 0 {
			return order
		}
		return cmp.Compare(left.OperationName, right.OperationName)
	})
	root, err := os.OpenRoot(moduleDir)
	if err != nil {
		return nil, fmt.Errorf("open MCP document module directory: %w", err)
	}
	defer root.Close()

	documents := make([]Document, 0, len(ordered))
	var loadedPath, source string
	for index, registration := range ordered {
		if index > 0 && registration.Path == ordered[index-1].Path && registration.OperationName == ordered[index-1].OperationName {
			return nil, fmt.Errorf("MCP document %q registers operation %q more than once", registration.Path, registration.OperationName)
		}
		if strings.TrimSpace(registration.OperationName) == "" {
			return nil, fmt.Errorf("MCP document %q requires a named operation", registration.Path)
		}
		if registration.Path != loadedPath || index == 0 {
			parts, err := documentPathParts(registration.Path)
			if err != nil {
				return nil, fmt.Errorf("MCP document %q (operation %q): %w", registration.Path, registration.OperationName, err)
			}
			source, err = readReviewedDocument(root, parts)
			if err != nil {
				return nil, fmt.Errorf("read MCP document %q (operation %q): %w", registration.Path, registration.OperationName, err)
			}
			loadedPath = registration.Path
		}
		documents = append(documents, Document{SourceName: registration.Path, Source: source, OperationName: registration.OperationName, Metadata: registration.Metadata, FlatResponse: registration.FlatResponse, ReadComplexity: registration.ReadComplexity, JSONWire: registration.JSONWire, IntegerRanges: registration.IntegerRanges, PublicErrors: registration.PublicErrors, ReceiptLookup: registration.ReceiptLookup, KeepNull: registration.KeepNull, EmbeddedResourceMIME: registration.EmbeddedResourceMIME})
	}
	return documents, nil
}

func documentPathParts(path string) ([]string, error) {
	if path == "." || !fs.ValidPath(path) || strings.ContainsAny(path, "\\:") {
		return nil, fmt.Errorf("use a slash-separated module-relative file path, without . or .. segments")
	}
	if _, err := filepath.Localize(path); err != nil {
		return nil, fmt.Errorf("invalid local file path: %w", err)
	}
	return strings.Split(path, "/"), nil
}

func readReviewedDocument(root *os.Root, parts []string) (string, error) {
	name := parts[0]
	before, err := root.Lstat(name)
	if err != nil {
		return "", err
	}
	if before.Mode()&fs.ModeSymlink != 0 {
		return "", fmt.Errorf("path component %q is a symbolic link", name)
	}
	if len(parts) > 1 {
		if !before.IsDir() {
			return "", fmt.Errorf("path component %q is not a directory", name)
		}
		child, err := root.OpenRoot(name)
		if err != nil {
			return "", err
		}
		defer child.Close()
		after, err := child.Stat(".")
		if err != nil {
			return "", err
		}
		if !os.SameFile(before, after) {
			return "", fmt.Errorf("directory %q changed while opening", name)
		}
		return readReviewedDocument(child, parts[1:])
	}
	if !before.Mode().IsRegular() {
		return "", fmt.Errorf("path component %q is not a regular file", name)
	}
	file, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer file.Close()
	after, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !after.Mode().IsRegular() || !os.SameFile(before, after) {
		return "", fmt.Errorf("file %q changed while opening", name)
	}
	content, err := io.ReadAll(io.LimitReader(file, maxDocumentBytes+1))
	if err != nil {
		return "", err
	}
	if len(content) > maxDocumentBytes {
		return "", fmt.Errorf("document exceeds %d bytes", maxDocumentBytes)
	}
	return string(content), nil
}
