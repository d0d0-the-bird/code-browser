package gitrepo

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/d0d0-the-bird/code-browser/internal/workspace"
)

type nativeFixture struct {
	backend    *nativeBackend
	gitPath    string
	root       string
	initialOID string
	renameOID  string
}

func TestNativeStatusAndSearchCandidates(t *testing.T) {
	fixture := newNativeFixture(t)
	status, err := fixture.backend.status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	entries := statusEntriesByPath(status.Entries)
	if status.Branch == "" || entries["root.py"].WorktreeStatus != "M" || entries["staged.txt"].IndexStatus != "A" {
		t.Fatalf("status = %#v", status)
	}
	if entries["untracked.txt"].Kind != "untracked" {
		t.Fatalf("untracked entry = %#v", entries["untracked.txt"])
	}
	if _, exists := entries["ignored.log"]; exists {
		t.Fatal("ignored file appeared in status")
	}

	candidates, err := fixture.backend.searchCandidates(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	candidateSet := stringSet(candidates)
	for _, expected := range []string{"root.py", "long.txt", "staged.txt", "untracked.txt", "adir/inside.c"} {
		if !candidateSet[expected] {
			t.Errorf("missing search candidate %q: %#v", expected, candidates)
		}
	}
	if candidateSet["ignored.log"] {
		t.Fatal("ignored file appeared in search candidates")
	}
}

func TestNativeWorkingDiffs(t *testing.T) {
	fixture := newNativeFixture(t)
	tracked, err := fixture.backend.diff(context.Background(), "root.py", "full")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(tracked.Diff, "-print('initial')") || !strings.Contains(tracked.Diff, "+print('working')") {
		t.Fatalf("tracked diff = %q", tracked.Diff)
	}
	if tracked.Status == nil || *tracked.Status != "M" || tracked.Additions != 1 || tracked.Deletions != 1 {
		t.Fatalf("tracked result = %#v", tracked)
	}

	untracked, err := fixture.backend.diff(context.Background(), "untracked.txt", "full")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(untracked.Diff, "--- /dev/null") || !strings.Contains(untracked.Diff, "+untracked content") {
		t.Fatalf("untracked diff = %q", untracked.Diff)
	}
	if untracked.Status == nil || *untracked.Status != "U" || untracked.Kind == nil || *untracked.Kind != "untracked" {
		t.Fatalf("untracked result = %#v", untracked)
	}

	binary, err := fixture.backend.diff(context.Background(), "binary.bin", "full")
	if err != nil {
		t.Fatal(err)
	}
	if binary.Diff != "Binary files /dev/null and b/binary.bin differ\n" {
		t.Fatalf("binary diff = %q", binary.Diff)
	}

	full, err := fixture.backend.diff(context.Background(), "long.txt", "full")
	if err != nil {
		t.Fatal(err)
	}
	compact, err := fixture.backend.diff(context.Background(), "long.txt", "compact")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(full.Diff, " file start sentinel") || strings.Contains(compact.Diff, " file start sentinel") {
		t.Fatalf("full/compact context mismatch\nfull=%s\ncompact=%s", full.Diff, compact.Diff)
	}
}

func TestNativeStatusAndDiffHandleRenameAndDeletion(t *testing.T) {
	fixture := newNativeFixture(t)
	if err := os.Rename(filepath.Join(fixture.root, "renamed.txt"), filepath.Join(fixture.root, "working-renamed.txt")); err != nil {
		t.Fatal(err)
	}
	runFixtureGit(t, fixture.gitPath, fixture.root, "add", "-A", "renamed.txt", "working-renamed.txt")
	if err := os.Remove(filepath.Join(fixture.root, "adir", "inside.c")); err != nil {
		t.Fatal(err)
	}

	status, err := fixture.backend.status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	entries := statusEntriesByPath(status.Entries)
	rename := entries["working-renamed.txt"]
	if rename.OldPath != "renamed.txt" || rename.Kind != "renamed" || entries["adir/inside.c"].Kind != "deleted" {
		t.Fatalf("status entries = %#v", status.Entries)
	}
	diff, err := fixture.backend.diff(context.Background(), "working-renamed.txt", "full")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(diff.Diff, "rename from renamed.txt") || !strings.Contains(diff.Diff, "rename to working-renamed.txt") {
		t.Fatalf("rename diff = %q", diff.Diff)
	}
}

func TestNativeCommitHistoryAndDiffs(t *testing.T) {
	fixture := newNativeFixture(t)
	commits, err := fixture.backend.commits(context.Background(), "100")
	if err != nil {
		t.Fatal(err)
	}
	if len(commits.Commits) < 2 || commits.Commits[0].Subject != "Rename file" || commits.Commits[1].Subject != "Initial files" {
		t.Fatalf("commits = %#v", commits.Commits)
	}

	initial, err := fixture.backend.commit(context.Background(), fixture.initialOID[:8])
	if err != nil {
		t.Fatal(err)
	}
	if initial.OID != fixture.initialOID || commitFilesByPath(initial.Files)["root.py"].Status != "A" {
		t.Fatalf("initial detail = %#v", initial)
	}
	rootDiff, err := fixture.backend.commitDiff(context.Background(), fixture.initialOID, "root.py", "full")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rootDiff.Diff, "new file mode") || !strings.Contains(rootDiff.Diff, "+print('initial')") {
		t.Fatalf("root diff = %q", rootDiff.Diff)
	}

	rename, err := fixture.backend.commit(context.Background(), fixture.renameOID)
	if err != nil {
		t.Fatal(err)
	}
	renamed := commitFilesByPath(rename.Files)["renamed.txt"]
	if renamed.OldPath != "rename-me.txt" || renamed.Status != "R" {
		t.Fatalf("rename detail = %#v", renamed)
	}
	renameDiff, err := fixture.backend.commitDiff(context.Background(), fixture.renameOID, "renamed.txt", "full")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(renameDiff.Diff, "rename from rename-me.txt") || !strings.Contains(renameDiff.Diff, "rename to renamed.txt") {
		t.Fatalf("rename diff = %q", renameDiff.Diff)
	}

	subtree := &nativeBackend{gitPath: fixture.gitPath, root: filepath.Join(fixture.root, "adir")}
	escaped, err := subtree.commitDiff(context.Background(), fixture.initialOID, ":(top)root.py", "full")
	if err != nil {
		t.Fatal(err)
	}
	if escaped.Diff != "" {
		t.Fatalf("literal pathspec escaped subtree: %q", escaped.Diff)
	}
}

func TestDiffLineChanges(t *testing.T) {
	diff := "@@ -1,3 +1,4 @@\n same\n-old one\n+replacement\n+addition\n tail\n"
	changes := DiffLineChanges(diff, 4)
	want := []LineChange{{Line: 2, Kind: "modified"}, {Line: 3, Kind: "added"}}
	if len(changes) != len(want) || changes[0] != want[0] || changes[1] != want[1] {
		t.Fatalf("changes = %#v, want %#v", changes, want)
	}
	deletion := DiffLineChanges("@@ -1,2 +1 @@\n keep\n-gone\n", 1)
	if len(deletion) != 1 || deletion[0] != (LineChange{Line: 1, Kind: "deleted"}) {
		t.Fatalf("deletion = %#v", deletion)
	}
}

func TestSearchDoesNotBypassMalformedGitMetadata(t *testing.T) {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("native Git is not available")
	}
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, candidate := range []backend{
		&nativeBackend{gitPath: gitPath, root: root},
		&goGitBackend{root: root},
	} {
		_, err := candidate.searchCandidates(context.Background())
		if errors.Is(err, workspace.ErrCandidateProviderUnavailable) || err == nil {
			t.Errorf("%T error = %v, want hard Git error", candidate, err)
		}
	}
}

func newNativeFixture(t *testing.T) nativeFixture {
	t.Helper()
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("native Git is not available")
	}
	root := filepath.Join(t.TempDir(), "repo")
	if err := os.Mkdir(root, 0o755); err != nil {
		t.Fatal(err)
	}
	runFixtureGit(t, gitPath, root, "init")
	runFixtureGit(t, gitPath, root, "config", "user.name", "Code Browser Test")
	runFixtureGit(t, gitPath, root, "config", "user.email", "browser@example.test")
	writeFixtureFile(t, root, ".gitignore", "ignored.log\n")
	writeFixtureFile(t, root, "root.py", "print('initial')\n")
	writeFixtureFile(t, root, "rename-me.txt", "rename content\n")
	longLines := []string{"file start sentinel\n"}
	for line := 2; line <= 20; line++ {
		longLines = append(longLines, "unchanged line "+strconv.Itoa(line)+"\n")
	}
	writeFixtureFile(t, root, "long.txt", strings.Join(longLines, ""))
	if err := os.Mkdir(filepath.Join(root, "adir"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFixtureFile(t, filepath.Join(root, "adir"), "inside.c", "int value;\n")
	runFixtureGit(t, gitPath, root, "add", ".gitignore", "root.py", "rename-me.txt", "long.txt", "adir/inside.c")
	runFixtureGit(t, gitPath, root, "commit", "-m", "Initial files")
	initialOID := strings.TrimSpace(runFixtureGit(t, gitPath, root, "rev-parse", "HEAD"))

	if err := os.Rename(filepath.Join(root, "rename-me.txt"), filepath.Join(root, "renamed.txt")); err != nil {
		t.Fatal(err)
	}
	longLines[9] = "committed change\n"
	writeFixtureFile(t, root, "long.txt", strings.Join(longLines, ""))
	runFixtureGit(t, gitPath, root, "add", "-A")
	runFixtureGit(t, gitPath, root, "commit", "-m", "Rename file")
	renameOID := strings.TrimSpace(runFixtureGit(t, gitPath, root, "rev-parse", "HEAD"))

	writeFixtureFile(t, root, "root.py", "print('working')\n")
	longLines[14] = "working change\n"
	writeFixtureFile(t, root, "long.txt", strings.Join(longLines, ""))
	writeFixtureFile(t, root, "staged.txt", "staged content\n")
	runFixtureGit(t, gitPath, root, "add", "staged.txt")
	writeFixtureFile(t, root, "untracked.txt", "untracked content\n")
	writeFixtureFile(t, root, "ignored.log", "ignored content\n")
	if err := os.WriteFile(filepath.Join(root, "binary.bin"), []byte{0, 1, 'b', 'i', 'n', 255}, 0o644); err != nil {
		t.Fatal(err)
	}
	return nativeFixture{
		backend: &nativeBackend{gitPath: gitPath, root: root}, gitPath: gitPath, root: root,
		initialOID: initialOID, renameOID: renameOID,
	}
}

func runFixtureGit(t *testing.T, gitPath, root string, arguments ...string) string {
	t.Helper()
	args := append([]string{"-C", root}, arguments...)
	command := exec.Command(gitPath, args...)
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", arguments, err, output)
	}
	return string(output)
}

func writeFixtureFile(t *testing.T, directory, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func statusEntriesByPath(entries []StatusEntry) map[string]StatusEntry {
	result := make(map[string]StatusEntry, len(entries))
	for _, entry := range entries {
		result[entry.Path] = entry
	}
	return result
}

func commitFilesByPath(files []CommitFile) map[string]CommitFile {
	result := make(map[string]CommitFile, len(files))
	for _, file := range files {
		result[file.Path] = file
	}
	return result
}

func stringSet(values []string) map[string]bool {
	result := make(map[string]bool, len(values))
	for _, value := range values {
		result[value] = true
	}
	return result
}
