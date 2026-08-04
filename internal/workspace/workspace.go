package workspace

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const (
	MaxFileSize      = 2 * 1024 * 1024
	MaxSearchResults = 500
)

type APIError struct {
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	return e.Message
}

type CandidateProvider interface {
	SearchCandidates(context.Context) ([]string, error)
}

type Option func(*Workspace)

func WithCandidateProvider(provider CandidateProvider) Option {
	return func(workspace *Workspace) {
		workspace.candidates = provider
	}
}

type Workspace struct {
	root       string
	filesystem *os.Root
	candidates CandidateProvider
}

func New(root string, options ...Option) (*Workspace, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	filesystem, err := os.OpenRoot(absRoot)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("root does not exist: %s", absRoot)
		}
		return nil, fmt.Errorf("root is not a directory: %s: %w", absRoot, err)
	}

	workspace := &Workspace{root: filepath.Clean(absRoot), filesystem: filesystem}
	for _, option := range options {
		option(workspace)
	}
	return workspace, nil
}

func (w *Workspace) Close() error {
	return w.filesystem.Close()
}

func (w *Workspace) Root() string {
	return w.root
}

func normalizePath(value string, allowEmpty bool) (string, *APIError) {
	if strings.ContainsRune(value, 0) || strings.Contains(value, `\`) {
		return "", apiError(http.StatusBadRequest, "invalid_path", "Path must be a POSIX relative path")
	}
	if strings.HasPrefix(value, "/") {
		return "", apiError(http.StatusForbidden, "path_escape", "Path must stay within the configured root")
	}
	for _, part := range strings.Split(value, "/") {
		if part == ".." {
			return "", apiError(http.StatusForbidden, "path_escape", "Path must stay within the configured root")
		}
	}

	relative := path.Clean(value)
	if relative == "." {
		relative = ""
	}
	if !allowEmpty && relative == "" {
		return "", apiError(http.StatusBadRequest, "invalid_path", "A file path is required")
	}
	return relative, nil
}

func (w *Workspace) openRegular(relativePath string) (string, *os.File, fs.FileInfo, *APIError) {
	relative, pathError := normalizePath(relativePath, false)
	if pathError != nil {
		return "", nil, nil, pathError
	}
	file, err := openReadOnly(w.filesystem, relative)
	if err != nil {
		return "", nil, nil, fileError(err, relative)
	}
	metadata, err := file.Stat()
	if err != nil {
		file.Close()
		return "", nil, nil, apiError(http.StatusForbidden, "unreadable", err.Error())
	}
	if !metadata.Mode().IsRegular() {
		file.Close()
		return "", nil, nil, apiError(http.StatusBadRequest, "not_file", fmt.Sprintf("Not a regular file: %s", relative))
	}
	return relative, file, metadata, nil
}

func fileError(err error, relative string) *APIError {
	if errors.Is(err, fs.ErrNotExist) {
		return apiError(http.StatusNotFound, "not_found", fmt.Sprintf("File not found: %s", relative))
	}
	if errors.Is(err, fs.ErrPermission) {
		return apiError(http.StatusForbidden, "unreadable", err.Error())
	}
	message := err.Error()
	var pathError *os.PathError
	if errors.As(err, &pathError) {
		message = pathError.Err.Error()
	}
	if strings.Contains(message, "not a directory") {
		return apiError(http.StatusNotFound, "not_found", fmt.Sprintf("File not found: %s", relative))
	}
	if strings.Contains(message, "escape") || strings.Contains(message, "outside") {
		return apiError(http.StatusForbidden, "path_escape", "Path must stay within the configured root")
	}
	return apiError(http.StatusForbidden, "unreadable", message)
}

func apiError(status int, code, message string) *APIError {
	return &APIError{Status: status, Code: code, Message: message}
}

func joinRelative(parent, name string) string {
	if parent == "" {
		return name
	}
	return parent + "/" + name
}
