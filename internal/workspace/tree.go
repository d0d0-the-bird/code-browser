package workspace

import (
	"errors"
	"io/fs"
	"net/http"
	"sort"

	"golang.org/x/text/cases"
)

type TreeEntry struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Type   string `json:"type"`
	Hidden bool   `json:"hidden"`
	Size   *int64 `json:"size,omitempty"`
}

type TreeResult struct {
	Path    string      `json:"path"`
	Entries []TreeEntry `json:"entries"`
}

func (w *Workspace) Tree(relativePath string) (TreeResult, error) {
	relative, pathError := normalizePath(relativePath, true)
	if pathError != nil {
		return TreeResult{}, pathError
	}
	openPath := relative
	if openPath == "" {
		openPath = "."
	}
	directory, err := openReadOnly(w.filesystem, openPath)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return TreeResult{}, apiError(http.StatusNotFound, "not_found", "Directory not found: "+relative)
		}
		return TreeResult{}, fileError(err, relative)
	}
	defer directory.Close()
	metadata, err := directory.Stat()
	if err != nil {
		return TreeResult{}, apiError(http.StatusForbidden, "unreadable", err.Error())
	}
	if !metadata.IsDir() {
		return TreeResult{}, apiError(http.StatusBadRequest, "not_directory", "Not a directory: "+relative)
	}

	children, err := directory.ReadDir(-1)
	if err != nil {
		return TreeResult{}, apiError(http.StatusForbidden, "unreadable", err.Error())
	}
	entries := make([]TreeEntry, 0, len(children))
	for _, child := range children {
		childPath := joinRelative(relative, child.Name())
		childMetadata, err := w.filesystem.Lstat(childPath)
		if err != nil {
			continue
		}
		entryType := "file"
		if childMetadata.Mode()&fs.ModeSymlink != 0 {
			entryType = "symlink"
		} else if childMetadata.IsDir() {
			entryType = "directory"
		}
		entry := TreeEntry{
			Name:   child.Name(),
			Path:   childPath,
			Type:   entryType,
			Hidden: len(child.Name()) > 0 && child.Name()[0] == '.',
		}
		if entryType != "directory" {
			size := childMetadata.Size()
			entry.Size = &size
		}
		entries = append(entries, entry)
	}

	fold := cases.Fold()
	sort.Slice(entries, func(left, right int) bool {
		leftDirectory := entries[left].Type == "directory"
		rightDirectory := entries[right].Type == "directory"
		if leftDirectory != rightDirectory {
			return leftDirectory
		}
		leftFolded := fold.String(entries[left].Name)
		rightFolded := fold.String(entries[right].Name)
		if leftFolded != rightFolded {
			return leftFolded < rightFolded
		}
		return entries[left].Name < entries[right].Name
	})

	return TreeResult{Path: relative, Entries: entries}, nil
}
