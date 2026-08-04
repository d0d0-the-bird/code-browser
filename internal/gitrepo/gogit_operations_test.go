package gitrepo

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoGitStatusDiffAndSearchFallback(t *testing.T) {
	fixture := newNativeFixture(t)
	backend := &goGitBackend{root: fixture.root}

	status, err := backend.status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	entries := statusEntriesByPath(status.Entries)
	if entries["root.py"].WorktreeStatus != "M" || entries["staged.txt"].IndexStatus != "A" || entries["untracked.txt"].Kind != "untracked" {
		t.Fatalf("status = %#v", status)
	}
	if _, exists := entries["ignored.log"]; exists {
		t.Fatal("ignored file appeared in fallback status")
	}

	candidates, err := backend.searchCandidates(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	candidateSet := stringSet(candidates)
	if !candidateSet["root.py"] || !candidateSet["untracked.txt"] || candidateSet["ignored.log"] {
		t.Fatalf("search candidates = %#v", candidates)
	}

	tracked, err := backend.diff(context.Background(), "root.py", "full")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tracked.Diff, "-print('initial')") || !strings.Contains(tracked.Diff, "+print('working')") {
		t.Fatalf("tracked fallback diff = %q", tracked.Diff)
	}
	if tracked.Status == nil || *tracked.Status != "M" || tracked.Additions != 1 || tracked.Deletions != 1 {
		t.Fatalf("tracked fallback result = %#v", tracked)
	}

	untracked, err := backend.diff(context.Background(), "untracked.txt", "full")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(untracked.Diff, "+untracked content") || untracked.Status == nil || *untracked.Status != "U" {
		t.Fatalf("untracked fallback result = %#v", untracked)
	}
	ignored, err := backend.diff(context.Background(), "ignored.log", "full")
	if err != nil {
		t.Fatal(err)
	}
	if ignored.Diff != "" || ignored.Status != nil || ignored.Kind != nil {
		t.Fatalf("ignored fallback diff = %#v", ignored)
	}
}

func TestGoGitCommitFallback(t *testing.T) {
	fixture := newNativeFixture(t)
	backend := &goGitBackend{root: fixture.root}

	commits, err := backend.commits(context.Background(), "100")
	if err != nil {
		t.Fatal(err)
	}
	if len(commits.Commits) < 2 || commits.Commits[0].Subject != "Rename file" || commits.Commits[1].Subject != "Initial files" {
		t.Fatalf("fallback commits = %#v", commits.Commits)
	}

	initial, err := backend.commit(context.Background(), fixture.initialOID[:8])
	if err != nil {
		t.Fatal(err)
	}
	if initial.OID != fixture.initialOID || commitFilesByPath(initial.Files)["root.py"].Status != "A" {
		t.Fatalf("fallback initial detail = %#v", initial)
	}
	rootDiff, err := backend.commitDiff(context.Background(), fixture.initialOID, "root.py", "full")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rootDiff.Diff, "+print('initial')") || rootDiff.Status == nil || *rootDiff.Status != "A" {
		t.Fatalf("fallback root diff = %#v", rootDiff)
	}

	rename, err := backend.commit(context.Background(), fixture.renameOID)
	if err != nil {
		t.Fatal(err)
	}
	renamed := commitFilesByPath(rename.Files)["renamed.txt"]
	if renamed.OldPath != "rename-me.txt" || renamed.Status != "R" {
		t.Fatalf("fallback rename detail = %#v", renamed)
	}
	renameDiff, err := backend.commitDiff(context.Background(), fixture.renameOID, "renamed.txt", "full")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(renameDiff.Diff, "rename from rename-me.txt") || !strings.Contains(renameDiff.Diff, "rename to renamed.txt") {
		t.Fatalf("fallback rename diff = %q", renameDiff.Diff)
	}

	subtree := &goGitBackend{root: filepath.Join(fixture.root, "adir")}
	escaped, err := subtree.commitDiff(context.Background(), fixture.initialOID, ":(top)root.py", "full")
	if err != nil {
		t.Fatal(err)
	}
	if escaped.Diff != "" {
		t.Fatalf("fallback literal path escaped subtree: %q", escaped.Diff)
	}
}

func TestGoGitFallbackDetectsExactStagedRename(t *testing.T) {
	fixture := newNativeFixture(t)
	if err := os.Rename(filepath.Join(fixture.root, "renamed.txt"), filepath.Join(fixture.root, "working-renamed.txt")); err != nil {
		t.Fatal(err)
	}
	runFixtureGit(t, fixture.gitPath, fixture.root, "add", "-A", "renamed.txt", "working-renamed.txt")
	writeFixtureFile(t, fixture.root, "working-renamed.txt", "rename content with working edit\n")
	backend := &goGitBackend{root: fixture.root}

	status, err := backend.status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	rename := statusEntriesByPath(status.Entries)["working-renamed.txt"]
	if rename.OldPath != "renamed.txt" || rename.IndexStatus != "R" || rename.WorktreeStatus != "M" || rename.Kind != "renamed" {
		t.Fatalf("fallback rename = %#v; entries=%#v", rename, status.Entries)
	}
	diff, err := backend.diff(context.Background(), "working-renamed.txt", "full")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diff.Diff, "rename from renamed.txt") || !strings.Contains(diff.Diff, "rename to working-renamed.txt") {
		t.Fatalf("fallback rename diff = %q", diff.Diff)
	}
}

func TestGoGitFallbackReportsConflicts(t *testing.T) {
	fixture := newNativeFixture(t)
	writeFixtureFile(t, fixture.root, "conflict.txt", "base\n")
	runFixtureGit(t, fixture.gitPath, fixture.root, "add", "conflict.txt")
	runFixtureGit(t, fixture.gitPath, fixture.root, "commit", "-m", "Conflict base")
	runFixtureGit(t, fixture.gitPath, fixture.root, "switch", "-c", "other")
	writeFixtureFile(t, fixture.root, "conflict.txt", "other\n")
	runFixtureGit(t, fixture.gitPath, fixture.root, "commit", "-am", "Other change")
	runFixtureGit(t, fixture.gitPath, fixture.root, "switch", "-")
	writeFixtureFile(t, fixture.root, "conflict.txt", "current\n")
	runFixtureGit(t, fixture.gitPath, fixture.root, "commit", "-am", "Current change")
	command := exec.Command(fixture.gitPath, "-C", fixture.root, "merge", "other")
	if err := command.Run(); err == nil {
		t.Fatal("merge unexpectedly succeeded")
	}
	t.Cleanup(func() {
		_ = exec.Command(fixture.gitPath, "-C", fixture.root, "merge", "--abort").Run()
	})

	status, err := (&goGitBackend{root: fixture.root}).status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	conflict := statusEntriesByPath(status.Entries)["conflict.txt"]
	if conflict.Kind != "conflict" || conflict.IndexStatus != "U" || conflict.WorktreeStatus != "U" {
		t.Fatalf("conflict = %#v; entries=%#v", conflict, status.Entries)
	}
}

func TestGoGitFallbackKeepsSubtreeRenameContentInsideRoot(t *testing.T) {
	fixture := newNativeFixture(t)
	runFixtureGit(t, fixture.gitPath, fixture.root, "reset", "--hard", "HEAD")
	runFixtureGit(t, fixture.gitPath, fixture.root, "clean", "-fdx")
	runFixtureGit(t, fixture.gitPath, fixture.root, "mv", "root.py", "adir/moved.py")
	runFixtureGit(t, fixture.gitPath, fixture.root, "commit", "-m", "Move into subtree")
	oid := strings.TrimSpace(runFixtureGit(t, fixture.gitPath, fixture.root, "rev-parse", "HEAD"))
	backend := &goGitBackend{root: filepath.Join(fixture.root, "adir")}

	detail, err := backend.commit(context.Background(), oid)
	if err != nil {
		t.Fatal(err)
	}
	moved := commitFilesByPath(detail.Files)["moved.py"]
	if moved.Status != "A" || moved.OldPath != "" {
		t.Fatalf("subtree move = %#v; files=%#v", moved, detail.Files)
	}
	diff, err := backend.commitDiff(context.Background(), oid, "moved.py", "full")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(diff.Diff, "root.py") || !strings.Contains(diff.Diff, "+print('initial')") {
		t.Fatalf("subtree move diff = %q", diff.Diff)
	}
}
