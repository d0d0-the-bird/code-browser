package gitrepo

import (
	"context"
	"errors"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
)

type goGitBackend struct {
	root string
}

func (b *goGitBackend) info(ctx context.Context) (Info, error) {
	if err := ctx.Err(); err != nil {
		return Info{}, err
	}

	direct, directErr := git.PlainOpenWithOptions(b.root, &git.PlainOpenOptions{EnableDotGitCommonDir: true})
	if directErr == nil {
		if _, err := direct.Worktree(); err != nil {
			if errors.Is(err, git.ErrIsBareRepository) {
				return Info{Backend: BackendGoGit}, nil
			}
			return Info{}, err
		}
	} else if !errors.Is(directErr, git.ErrRepositoryNotExists) {
		return Info{}, directErr
	}

	repository, err := git.PlainOpenWithOptions(b.root, &git.PlainOpenOptions{
		DetectDotGit:          true,
		EnableDotGitCommonDir: true,
	})
	if errors.Is(err, git.ErrRepositoryNotExists) {
		return Info{Backend: BackendGoGit}, nil
	}
	if err != nil {
		return Info{}, err
	}

	branch := "HEAD"
	head, err := repository.Head()
	if err == nil {
		if head.Name().IsBranch() {
			branch = head.Name().Short()
		} else {
			hash := head.Hash().String()
			if len(hash) > 7 {
				hash = hash[:7]
			}
			branch = "detached@" + hash
		}
	} else if !errors.Is(err, plumbing.ErrReferenceNotFound) {
		return Info{}, err
	}

	if err := ctx.Err(); err != nil {
		return Info{}, err
	}
	return Info{IsGit: true, Backend: BackendGoGit, Branch: &branch}, nil
}
