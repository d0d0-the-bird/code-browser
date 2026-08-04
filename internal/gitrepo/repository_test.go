package gitrepo

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
)

func TestOpenPrefersNativeGit(t *testing.T) {
	repository, err := open(t.TempDir(), true, func(string) (string, error) {
		return "/test/git", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if repository.Backend() != BackendNative {
		t.Fatalf("backend = %q, want %q", repository.Backend(), BackendNative)
	}
}

func TestOpenDefaultsToGoGit(t *testing.T) {
	lookupCalled := false
	repository, err := open(t.TempDir(), false, func(string) (string, error) {
		lookupCalled = true
		return "/test/git", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if lookupCalled {
		t.Fatal("default selection looked for the Git executable")
	}
	if repository.Backend() != BackendGoGit {
		t.Fatalf("backend = %q, want %q", repository.Backend(), BackendGoGit)
	}
}

func TestOpenFallsBackToGoGit(t *testing.T) {
	root := t.TempDir()
	_, err := git.PlainInit(root, false)
	if err != nil {
		t.Fatal(err)
	}

	repository, err := open(root, true, func(string) (string, error) {
		return "", exec.ErrNotFound
	})
	if err != nil {
		t.Fatal(err)
	}
	if repository.Backend() != BackendGoGit {
		t.Fatalf("backend = %q, want %q", repository.Backend(), BackendGoGit)
	}

	info, err := repository.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsGit {
		t.Fatal("expected repository to be detected")
	}
	if info.Branch == nil || *info.Branch != "HEAD" {
		t.Fatalf("branch = %v, want HEAD for an unborn repository", info.Branch)
	}
}

func TestOpenFallsBackWhenGitIsNotOnPath(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	repository, err := Open(t.TempDir(), PreferNativeGit())
	if err != nil {
		t.Fatal(err)
	}
	if repository.Backend() != BackendGoGit {
		t.Fatalf("backend = %q, want %q", repository.Backend(), BackendGoGit)
	}
}

func TestGoGitFallbackHandlesNonRepository(t *testing.T) {
	repository, err := open(t.TempDir(), false, func(string) (string, error) {
		return "", exec.ErrNotFound
	})
	if err != nil {
		t.Fatal(err)
	}

	info, err := repository.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.IsGit {
		t.Fatal("non-repository reported as Git repository")
	}
	if info.Backend != BackendGoGit {
		t.Fatalf("backend = %q, want %q", info.Backend, BackendGoGit)
	}
}

func TestGoGitFallbackReportsBranch(t *testing.T) {
	root := t.TempDir()
	initCommittedRepository(t, root)

	selected, err := open(root, false, func(string) (string, error) {
		return "", exec.ErrNotFound
	})
	if err != nil {
		t.Fatal(err)
	}
	info, err := selected.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.Branch == nil || *info.Branch != plumbing.Master.Short() {
		t.Fatalf("branch = %v, want %s", info.Branch, plumbing.Master.Short())
	}
}

func TestGoGitFallbackReportsLinkedWorktreeBranch(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("native Git is required to create a linked worktree fixture")
	}

	base, err := os.MkdirTemp("", "code-browser-worktree-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// go-git 5.19.2 leaves commondir open until its file finalizer runs.
		for attempt := 0; attempt < 10; attempt++ {
			runtime.GC()
			if err := os.RemoveAll(base); err == nil {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		if err := os.RemoveAll(base); err != nil {
			t.Errorf("remove linked-worktree fixture: %v", err)
		}
	})
	root := filepath.Join(base, "main")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	initCommittedRepository(t, root)
	linked := filepath.Join(base, "linked")
	runGit(t, gitPath, "-C", root, "worktree", "add", "-b", "linked", linked)

	selected, err := open(linked, false, func(string) (string, error) {
		return "", exec.ErrNotFound
	})
	if err != nil {
		t.Fatal(err)
	}
	info, err := selected.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.Branch == nil || *info.Branch != "linked" {
		t.Fatalf("branch = %v, want linked", info.Branch)
	}
}

func TestGoGitFallbackDoesNotUseParentForBareRepository(t *testing.T) {
	parent := t.TempDir()
	if _, err := git.PlainInit(parent, false); err != nil {
		t.Fatal(err)
	}
	bare := filepath.Join(parent, "nested.git")
	if _, err := git.PlainInit(bare, true); err != nil {
		t.Fatal(err)
	}

	selected, err := open(bare, false, func(string) (string, error) {
		return "", exec.ErrNotFound
	})
	if err != nil {
		t.Fatal(err)
	}
	info, err := selected.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if info.IsGit {
		t.Fatal("bare repository reported as a worktree")
	}
}

func TestBackendsRespectCancellation(t *testing.T) {
	root := t.TempDir()
	initCommittedRepository(t, root)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	goGitRepository, err := open(root, false, func(string) (string, error) {
		return "", exec.ErrNotFound
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := goGitRepository.Info(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("go-git error = %v, want context cancellation", err)
	}

	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("native Git is not available")
	}
	nativeRepository, err := open(root, true, func(string) (string, error) {
		return gitPath, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := nativeRepository.Info(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("native error = %v, want context cancellation", err)
	}
}

func TestNativeGitIgnoresRepositoryEnvironmentOverrides(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("native Git is not available")
	}
	root := t.TempDir()
	initCommittedRepository(t, root)
	t.Setenv("GIT_DIR", filepath.Join(t.TempDir(), "missing.git"))
	t.Setenv("GIT_WORK_TREE", t.TempDir())

	selected, err := open(root, true, func(string) (string, error) {
		return gitPath, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	info, err := selected.Info(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsGit || info.Branch == nil || *info.Branch != plumbing.Master.Short() {
		t.Fatalf("info = %#v, want native repository on %s", info, plumbing.Master.Short())
	}
}

func TestOpenPropagatesLookupErrors(t *testing.T) {
	want := errors.New("lookup failed")
	_, err := open(t.TempDir(), true, func(string) (string, error) {
		return "", want
	})
	if !errors.Is(err, want) {
		t.Fatalf("error = %v, want %v", err, want)
	}
}

func initCommittedRepository(t *testing.T, root string) {
	t.Helper()
	repository, err := git.PlainInit(root, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	worktree, err := repository.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := worktree.Add("README.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := worktree.Commit("initial", &git.CommitOptions{Author: &object.Signature{
		Name:  "Test",
		Email: "test@example.com",
		When:  time.Unix(1, 0),
	}}); err != nil {
		t.Fatal(err)
	}
}

func runGit(t *testing.T, gitPath string, args ...string) {
	t.Helper()
	cmd := exec.Command(gitPath, args...)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}
