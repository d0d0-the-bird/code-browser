package gitrepo

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
)

const (
	BackendNative = "native"
	BackendGoGit  = "go-git"
)

// Info is the Git portion of the code browser's repository metadata.
type Info struct {
	IsGit   bool
	Backend string
	Branch  *string
}

type backend interface {
	info(context.Context) (Info, error)
}

// Repository selects native Git when available and otherwise uses go-git.
type Repository struct {
	backend backend
	name    string
}

func Open(root string) (*Repository, error) {
	return open(root, exec.LookPath)
}

func open(root string, lookPath func(string) (string, error)) (*Repository, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}

	gitPath, err := lookPath("git")
	if err == nil {
		return &Repository{
			backend: &nativeBackend{gitPath: gitPath, root: absRoot},
			name:    BackendNative,
		}, nil
	}
	if !errors.Is(err, exec.ErrNotFound) {
		return nil, err
	}

	return &Repository{
		backend: &goGitBackend{root: absRoot},
		name:    BackendGoGit,
	}, nil
}

func (r *Repository) Backend() string {
	return r.name
}

func (r *Repository) Info(ctx context.Context) (Info, error) {
	return r.backend.info(ctx)
}
