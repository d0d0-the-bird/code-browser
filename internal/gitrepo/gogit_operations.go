package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/d0d0-the-bird/code-browser/internal/workspace"
	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	fdiff "github.com/go-git/go-git/v5/plumbing/format/diff"
	"github.com/go-git/go-git/v5/plumbing/object"
)

type goGitContext struct {
	repository *git.Repository
	worktree   *git.Worktree
	prefix     string
}

func (b *goGitBackend) status(ctx context.Context) (StatusResult, error) {
	repository, err := b.openContext(ctx, true)
	if err != nil {
		return StatusResult{}, err
	}
	status, err := repository.worktree.StatusWithOptions(git.StatusOptions{Strategy: git.Preload})
	if err != nil {
		return StatusResult{}, &GitError{Message: err.Error()}
	}
	paths := make([]string, 0, len(status))
	for repoPath := range status {
		paths = append(paths, repoPath)
	}
	sort.Strings(paths)
	entries := []StatusEntry{}
	for _, repoPath := range paths {
		relative, ok := scopedRepoPath(repoPath, repository.prefix)
		if !ok {
			continue
		}
		fileStatus := status[repoPath]
		indexStatus := goGitStatusCode(fileStatus.Staging)
		worktreeStatus := goGitStatusCode(fileStatus.Worktree)
		if indexStatus == " " && worktreeStatus == " " {
			continue
		}
		entries = append(entries, StatusEntry{
			Path: relative, IndexStatus: indexStatus, WorktreeStatus: worktreeStatus,
			Kind: statusKind(indexStatus, worktreeStatus),
		})
	}
	entries = b.detectExactRenames(repository, entries)
	entries = applyConflictEntries(repository, entries)
	branch, err := b.goGitBranch(repository.repository)
	if err != nil {
		return StatusResult{}, err
	}
	return StatusResult{Branch: branch, Entries: entries}, nil
}

func (b *goGitBackend) diff(ctx context.Context, relativePath, diffContext string) (DiffResult, error) {
	relative, err := normalizeRelativePath(relativePath)
	if err != nil {
		return DiffResult{}, err
	}
	contextLines, err := diffContextLines(diffContext)
	if err != nil {
		return DiffResult{}, err
	}
	repository, err := b.openContext(ctx, true)
	if err != nil {
		return DiffResult{}, err
	}
	status, err := b.status(ctx)
	if err != nil {
		return DiffResult{}, err
	}
	var entry *StatusEntry
	for index := range status.Entries {
		if status.Entries[index].Path == relative {
			entry = &status.Entries[index]
			break
		}
	}
	if entry == nil {
		return makeDiffResult(relative, "", nil), nil
	}
	oldRelative := relative
	if entry != nil && entry.OldPath != "" {
		oldRelative = entry.OldPath
	}
	repoPath := joinRepoPath(repository.prefix, oldRelative)
	oldData, oldMode, oldHash, oldExists, err := goGitHeadFile(repository.repository, repoPath)
	if err != nil {
		return DiffResult{}, err
	}
	newData, newMode, newHash, newExists, err := readWorkingFile(b.root, relative)
	if err != nil {
		return DiffResult{}, err
	}
	patch := newMemoryPatch(oldRelative, relative, oldData, newData, oldMode, newMode, oldHash, newHash, oldExists, newExists)
	diff, err := encodeUnifiedPatch(patch, contextLines)
	if err != nil {
		var apiErr *workspace.APIError
		if errors.As(err, &apiErr) {
			return DiffResult{}, err
		}
		return DiffResult{}, &GitError{Message: err.Error()}
	}
	return makeDiffResult(relative, diff, entry), nil
}

func (b *goGitBackend) commits(ctx context.Context, rawLimit string) (CommitList, error) {
	repository, err := b.openContext(ctx, true)
	if err != nil {
		return CommitList{}, err
	}
	limit, err := strconv.Atoi(strings.TrimSpace(rawLimit))
	if err != nil {
		return CommitList{}, repoAPIError(http.StatusBadRequest, "invalid_limit", "limit must be an integer")
	}
	if limit < 1 {
		return CommitList{}, repoAPIError(http.StatusBadRequest, "invalid_limit", "limit must be greater than zero")
	}
	if limit > 100 {
		limit = 100
	}
	head, err := repository.repository.Head()
	if errors.Is(err, plumbing.ErrReferenceNotFound) {
		return CommitList{Commits: []CommitSummary{}}, nil
	}
	if err != nil {
		return CommitList{}, &GitError{Message: err.Error()}
	}
	options := &git.LogOptions{From: head.Hash(), Order: git.LogOrderCommitterTime}
	if repository.prefix != "" {
		prefix := repository.prefix
		options.PathFilter = func(candidate string) bool {
			_, ok := scopedRepoPath(candidate, prefix)
			return ok
		}
	}
	iterator, err := repository.repository.Log(options)
	if err != nil {
		return CommitList{}, &GitError{Message: err.Error()}
	}
	defer iterator.Close()
	commits := []CommitSummary{}
	for len(commits) < limit {
		commit, nextErr := iterator.Next()
		if errors.Is(nextErr, io.EOF) {
			break
		}
		if nextErr != nil {
			return CommitList{}, &GitError{Message: nextErr.Error()}
		}
		commits = append(commits, commitSummary(commit))
	}
	return CommitList{Commits: commits}, nil
}

func (b *goGitBackend) commit(ctx context.Context, oid string) (CommitDetail, error) {
	repository, err := b.openContext(ctx, true)
	if err != nil {
		return CommitDetail{}, err
	}
	commit, err := resolveGoGitCommit(repository.repository, oid)
	if err != nil {
		return CommitDetail{}, err
	}
	files, err := goGitCommitFiles(ctx, commit, repository.prefix)
	if err != nil {
		return CommitDetail{}, err
	}
	summary := commitSummary(commit)
	return CommitDetail{
		OID: summary.OID, ShortOID: summary.ShortOID, Subject: summary.Subject,
		Author: summary.Author, AuthorEmail: commit.Author.Email, Date: summary.Date,
		RelativeDate: summary.RelativeDate, Body: strings.TrimRight(commit.Message, "\n"), Files: files,
	}, nil
}

func (b *goGitBackend) commitDiff(ctx context.Context, oid, relativePath, diffContext string) (DiffResult, error) {
	relative, err := normalizeRelativePath(relativePath)
	if err != nil {
		return DiffResult{}, err
	}
	contextLines, err := diffContextLines(diffContext)
	if err != nil {
		return DiffResult{}, err
	}
	repository, err := b.openContext(ctx, true)
	if err != nil {
		return DiffResult{}, err
	}
	commit, err := resolveGoGitCommit(repository.repository, oid)
	if err != nil {
		return DiffResult{}, err
	}
	if commit.NumParents() == 0 {
		filePatch, patchErr := goGitRootFilePatch(commit, joinRepoPath(repository.prefix, relative))
		if patchErr != nil {
			return DiffResult{}, patchErr
		}
		if filePatch == nil {
			return makeCommitDiffResult(relative, "", nil), nil
		}
		diff, encodeErr := encodeUnifiedPatch(&memoryPatch{files: []fdiff.FilePatch{filePatch}}, contextLines)
		if encodeErr != nil {
			return DiffResult{}, &GitError{Message: encodeErr.Error()}
		}
		changed := &CommitFile{Path: relative, Status: "A"}
		return makeCommitDiffResult(relative, diff, changed), nil
	}
	changes, err := goGitCommitChanges(ctx, commit)
	if err != nil {
		return DiffResult{}, err
	}
	var changed *CommitFile
	var selected *object.Change
	var selectedFrom, selectedTo *object.File
	var selectedFromOK, selectedToOK bool
	for _, change := range changes {
		from, to, fileErr := change.Files()
		if fileErr != nil {
			return DiffResult{}, &GitError{Message: fileErr.Error()}
		}
		fromPath := filepath.ToSlash(change.From.Name)
		toPath := filepath.ToSlash(change.To.Name)
		fromRelative, fromOK := scopedRepoPath(fromPath, repository.prefix)
		toRelative, toOK := scopedRepoPath(toPath, repository.prefix)
		if (fromOK && fromRelative == relative) || (toOK && toRelative == relative) {
			selected = change
			selectedFrom, selectedTo = from, to
			selectedFromOK, selectedToOK = fromOK, toOK
			file := commitFileFromChange(change, repository.prefix)
			changed = &file
			break
		}
	}
	if selected == nil {
		return makeCommitDiffResult(relative, "", nil), nil
	}
	var patch fdiff.Patch
	if selectedFromOK != selectedToOK {
		patch, err = memoryPatchFromObjectFiles(relative, selectedFrom, selectedTo, selectedFromOK, selectedToOK)
	} else {
		if (selectedFrom != nil && selectedFrom.Size > maxFallbackDiffSize) || (selectedTo != nil && selectedTo.Size > maxFallbackDiffSize) {
			return DiffResult{}, repoAPIError(http.StatusRequestEntityTooLarge, "file_too_large", "File is too large: "+relative)
		}
		patch, err = selected.PatchContext(ctx)
	}
	if err != nil {
		var apiErr *workspace.APIError
		if errors.As(err, &apiErr) {
			return DiffResult{}, err
		}
		return DiffResult{}, &GitError{Message: err.Error()}
	}
	diff, err := encodeUnifiedPatch(patch, contextLines)
	if err != nil {
		return DiffResult{}, &GitError{Message: err.Error()}
	}
	return makeCommitDiffResult(relative, diff, changed), nil
}

func (b *goGitBackend) searchCandidates(ctx context.Context) ([]string, error) {
	repository, err := b.openContext(ctx, false)
	if err != nil {
		return nil, err
	}
	if repository == nil {
		if hasGitMetadata(b.root) {
			return nil, &GitError{Message: "Unable to apply Git ignore rules during search"}
		}
		return nil, workspace.ErrCandidateProviderUnavailable
	}
	paths := map[string]bool{}
	index, err := repository.repository.Storer.Index()
	if err == nil {
		for _, entry := range index.Entries {
			if relative, ok := scopedRepoPath(entry.Name, repository.prefix); ok {
				paths[relative] = true
			}
		}
	} else {
		return nil, &GitError{Message: err.Error()}
	}
	status, err := repository.worktree.StatusWithOptions(git.StatusOptions{Strategy: git.Preload})
	if err != nil {
		return nil, &GitError{Message: err.Error()}
	}
	for repoPath, fileStatus := range status {
		if fileStatus.Worktree != git.Untracked {
			continue
		}
		if relative, ok := scopedRepoPath(repoPath, repository.prefix); ok {
			paths[relative] = true
		}
	}
	candidates := make([]string, 0, len(paths))
	for candidate := range paths {
		candidates = append(candidates, candidate)
	}
	sort.Strings(candidates)
	return candidates, nil
}

func (b *goGitBackend) openContext(ctx context.Context, required bool) (*goGitContext, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if direct, directErr := git.PlainOpenWithOptions(b.root, &git.PlainOpenOptions{EnableDotGitCommonDir: true}); directErr == nil {
		if _, worktreeErr := direct.Worktree(); errors.Is(worktreeErr, git.ErrIsBareRepository) {
			if required {
				return nil, repoAPIError(http.StatusConflict, "not_git_repository", "The configured root is not in a Git repository")
			}
			return nil, nil
		}
	}
	root := b.root
	if resolved, resolveErr := filepath.EvalSymlinks(root); resolveErr == nil {
		root = resolved
	}
	worktreeRoot := findWorktreeRoot(root)
	repository, err := git.PlainOpenWithOptions(worktreeRoot, &git.PlainOpenOptions{EnableDotGitCommonDir: true})
	if errors.Is(err, git.ErrRepositoryNotExists) {
		if required {
			return nil, repoAPIError(http.StatusConflict, "not_git_repository", "The configured root is not in a Git repository")
		}
		return nil, nil
	}
	if err != nil {
		return nil, &GitError{Message: err.Error()}
	}
	worktree, err := repository.Worktree()
	if errors.Is(err, git.ErrIsBareRepository) {
		if required {
			return nil, repoAPIError(http.StatusConflict, "not_git_repository", "The configured root is not in a Git repository")
		}
		return nil, nil
	}
	if err != nil {
		return nil, &GitError{Message: err.Error()}
	}
	if resolved, resolveErr := filepath.EvalSymlinks(worktreeRoot); resolveErr == nil {
		worktreeRoot = resolved
	}
	prefix, err := filepath.Rel(worktreeRoot, root)
	if err != nil || prefix == ".." || strings.HasPrefix(prefix, ".."+string(filepath.Separator)) {
		return nil, repoAPIError(http.StatusConflict, "not_git_repository", "The configured root is not in a Git repository")
	}
	if prefix == "." {
		prefix = ""
	} else {
		prefix = filepath.ToSlash(prefix)
	}
	return &goGitContext{repository: repository, worktree: worktree, prefix: prefix}, nil
}

func findWorktreeRoot(root string) string {
	for directory := filepath.Clean(root); ; directory = filepath.Dir(directory) {
		if _, err := os.Lstat(filepath.Join(directory, ".git")); err == nil {
			return directory
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			return root
		}
	}
}

func (b *goGitBackend) goGitBranch(repository *git.Repository) (string, error) {
	head, err := repository.Head()
	if errors.Is(err, plumbing.ErrReferenceNotFound) {
		return "HEAD", nil
	}
	if err != nil {
		return "", &GitError{Message: err.Error()}
	}
	if head.Name().IsBranch() {
		return head.Name().Short(), nil
	}
	return "detached@" + shortHash(head.Hash()), nil
}

func resolveGoGitCommit(repository *git.Repository, oid string) (*object.Commit, error) {
	if !oidPattern.MatchString(oid) {
		return nil, repoAPIError(http.StatusBadRequest, "invalid_oid", "Commit OID must be 4 to 64 hexadecimal characters")
	}
	hash, err := repository.ResolveRevision(plumbing.Revision(oid + "^{commit}"))
	if err != nil {
		hash, err = repository.ResolveRevision(plumbing.Revision(oid))
	}
	if err != nil || hash == nil {
		return nil, repoAPIError(http.StatusNotFound, "commit_not_found", "Commit not found: "+oid)
	}
	commit, err := repository.CommitObject(*hash)
	if err != nil {
		return nil, repoAPIError(http.StatusNotFound, "commit_not_found", "Commit not found: "+oid)
	}
	return commit, nil
}

func goGitCommitFiles(ctx context.Context, commit *object.Commit, prefix string) ([]CommitFile, error) {
	if commit.NumParents() == 0 {
		tree, err := commit.Tree()
		if err != nil {
			return nil, &GitError{Message: err.Error()}
		}
		files := []CommitFile{}
		iterator := tree.Files()
		err = iterator.ForEach(func(file *object.File) error {
			if relative, ok := scopedRepoPath(file.Name, prefix); ok {
				files = append(files, CommitFile{Path: relative, Status: "A"})
			}
			return nil
		})
		if err != nil {
			return nil, &GitError{Message: err.Error()}
		}
		sort.Slice(files, func(left, right int) bool { return files[left].Path < files[right].Path })
		return files, nil
	}
	changes, err := goGitCommitChanges(ctx, commit)
	if err != nil {
		return nil, err
	}
	files := []CommitFile{}
	for _, change := range changes {
		file := commitFileFromChange(change, prefix)
		if file.Path != "" {
			files = append(files, file)
		}
	}
	return files, nil
}

func commitSummary(commit *object.Commit) CommitSummary {
	subject := strings.SplitN(strings.TrimRight(commit.Message, "\n"), "\n", 2)[0]
	return CommitSummary{
		OID: commit.Hash.String(), ShortOID: shortHash(commit.Hash), Subject: subject,
		Author: commit.Author.Name, Date: commit.Author.When.Format(time.RFC3339),
		RelativeDate: relativeDate(commit.Author.When, time.Now()),
	}
}

func relativeDate(value, now time.Time) string {
	difference := now.Sub(value)
	if difference < time.Minute {
		return "seconds ago"
	}
	units := []struct {
		duration time.Duration
		name     string
	}{{365 * 24 * time.Hour, "year"}, {30 * 24 * time.Hour, "month"}, {7 * 24 * time.Hour, "week"}, {24 * time.Hour, "day"}, {time.Hour, "hour"}, {time.Minute, "minute"}}
	for _, unit := range units {
		if difference >= unit.duration {
			count := int(difference / unit.duration)
			suffix := ""
			if count != 1 {
				suffix = "s"
			}
			return fmt.Sprintf("%d %s%s ago", count, unit.name, suffix)
		}
	}
	return "seconds ago"
}

func scopedRepoPath(repoPath, prefix string) (string, bool) {
	repoPath = filepath.ToSlash(repoPath)
	if prefix == "" {
		return repoPath, repoPath != ""
	}
	marker := strings.TrimSuffix(prefix, "/") + "/"
	if !strings.HasPrefix(repoPath, marker) {
		return "", false
	}
	return strings.TrimPrefix(repoPath, marker), true
}

func joinRepoPath(prefix, relative string) string {
	if prefix == "" {
		return relative
	}
	return strings.TrimSuffix(prefix, "/") + "/" + relative
}

func goGitStatusCode(code git.StatusCode) string {
	return string(rune(code))
}

func shortHash(hash plumbing.Hash) string {
	value := hash.String()
	if len(value) > 7 {
		return value[:7]
	}
	return value
}

func (b *goGitBackend) detectExactRenames(repository *goGitContext, entries []StatusEntry) []StatusEntry {
	indexHashes := map[string]plumbing.Hash{}
	if index, err := repository.repository.Storer.Index(); err == nil {
		for _, entry := range index.Entries {
			if entry.Stage == 0 {
				indexHashes[entry.Name] = entry.Hash
			}
		}
	}
	deleted := map[plumbing.Hash]int{}
	for index, entry := range entries {
		if entry.IndexStatus != "D" && entry.WorktreeStatus != "D" {
			continue
		}
		_, _, hash, exists, err := goGitHeadFile(repository.repository, joinRepoPath(repository.prefix, entry.Path))
		if err == nil && exists {
			deleted[hash] = index
		}
	}
	removed := map[int]bool{}
	for index := range entries {
		entry := &entries[index]
		if entry.IndexStatus != "A" && entry.WorktreeStatus != "A" && entry.IndexStatus != "?" {
			continue
		}
		hash, exists := indexHashes[joinRepoPath(repository.prefix, entry.Path)]
		var err error
		if !exists || entry.IndexStatus != "A" {
			_, _, hash, exists, err = readWorkingFile(b.root, entry.Path)
		}
		oldIndex, matched := deleted[hash]
		if err != nil || !exists || !matched || removed[oldIndex] {
			continue
		}
		old := entries[oldIndex]
		entry.OldPath = old.Path
		entry.Kind = "renamed"
		if old.IndexStatus == "D" && entry.IndexStatus == "A" {
			entry.IndexStatus = "R"
		} else {
			entry.WorktreeStatus = "R"
		}
		removed[oldIndex] = true
	}
	result := make([]StatusEntry, 0, len(entries)-len(removed))
	for index, entry := range entries {
		if !removed[index] {
			result = append(result, entry)
		}
	}
	return result
}

func applyConflictEntries(repository *goGitContext, entries []StatusEntry) []StatusEntry {
	index, err := repository.repository.Storer.Index()
	if err != nil {
		return entries
	}
	conflicts := map[string]bool{}
	for _, entry := range index.Entries {
		if entry.Stage != 0 {
			if relative, ok := scopedRepoPath(entry.Name, repository.prefix); ok {
				conflicts[relative] = true
			}
		}
	}
	for relative := range conflicts {
		found := false
		for index := range entries {
			if entries[index].Path == relative {
				entries[index].IndexStatus = "U"
				entries[index].WorktreeStatus = "U"
				entries[index].Kind = "conflict"
				found = true
				break
			}
		}
		if !found {
			entries = append(entries, StatusEntry{Path: relative, IndexStatus: "U", WorktreeStatus: "U", Kind: "conflict"})
		}
	}
	sort.Slice(entries, func(left, right int) bool { return entries[left].Path < entries[right].Path })
	return entries
}

func goGitCommitChanges(ctx context.Context, commit *object.Commit) (object.Changes, error) {
	if commit.NumParents() == 0 {
		return nil, nil
	}
	parent, err := commit.Parent(0)
	if err != nil {
		return nil, &GitError{Message: err.Error()}
	}
	parentTree, err := parent.Tree()
	if err != nil {
		return nil, &GitError{Message: err.Error()}
	}
	tree, err := commit.Tree()
	if err != nil {
		return nil, &GitError{Message: err.Error()}
	}
	options := *object.DefaultDiffTreeOptions
	options.RenameLimit = 1000
	changes, err := object.DiffTreeWithOptions(ctx, parentTree, tree, &options)
	if err != nil {
		return nil, &GitError{Message: err.Error()}
	}
	return changes, nil
}

func commitFileFromChange(change *object.Change, prefix string) CommitFile {
	from, to, err := change.Files()
	if err != nil {
		return CommitFile{}
	}
	fromPath := filepath.ToSlash(change.From.Name)
	toPath := filepath.ToSlash(change.To.Name)
	fromRelative, fromOK := scopedRepoPath(fromPath, prefix)
	toRelative, toOK := scopedRepoPath(toPath, prefix)
	switch {
	case from == nil && toOK:
		return CommitFile{Path: toRelative, Status: "A"}
	case to == nil && fromOK:
		return CommitFile{Path: fromRelative, Status: "D"}
	case fromOK && toOK && fromPath != toPath:
		return CommitFile{Path: toRelative, OldPath: fromRelative, Status: "R"}
	case fromOK && !toOK:
		return CommitFile{Path: fromRelative, Status: "D"}
	case !fromOK && toOK:
		return CommitFile{Path: toRelative, Status: "A"}
	case toOK:
		return CommitFile{Path: toRelative, Status: "M"}
	case fromOK:
		return CommitFile{Path: fromRelative, Status: "M"}
	default:
		return CommitFile{}
	}
}
