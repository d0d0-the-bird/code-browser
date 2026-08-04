package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/d0d0-the-bird/code-browser/internal/workspace"
)

var (
	oidPattern  = regexp.MustCompile(`^[0-9a-fA-F]{4,64}$`)
	hashPattern = regexp.MustCompile(`^[0-9a-fA-F]{40,64}$`)
)

type repositoryContext struct {
	top    string
	prefix string
}

func (b *nativeBackend) status(ctx context.Context) (StatusResult, error) {
	repository, err := b.repositoryContext(ctx, true)
	if err != nil {
		return StatusResult{}, err
	}
	output, err := b.checked(ctx, []int{0},
		"-c", "status.relativePaths=false", "status", "--porcelain=v1", "-z",
		"--untracked-files=all", "--ignored=no", "--", ".",
	)
	if err != nil {
		return StatusResult{}, err
	}
	entries := parseStatus(toValidUTF8(output), repository)
	branch, err := b.branch(ctx)
	if err != nil {
		return StatusResult{}, err
	}
	return StatusResult{Branch: branch, Entries: entries}, nil
}

func (b *nativeBackend) diff(ctx context.Context, relativePath, diffContext string) (DiffResult, error) {
	relative, err := normalizeRelativePath(relativePath)
	if err != nil {
		return DiffResult{}, err
	}
	if _, err := b.repositoryContext(ctx, true); err != nil {
		return DiffResult{}, err
	}
	unified, err := diffContextArgument(diffContext)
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

	var diff string
	if entry != nil && entry.IndexStatus == "?" && entry.WorktreeStatus == "?" {
		diff, err = b.untrackedDiff(relative)
		if err != nil {
			return DiffResult{}, err
		}
	} else {
		hasHead, headErr := b.hasHead(ctx)
		if headErr != nil {
			return DiffResult{}, headErr
		}
		if hasHead {
			paths := []string{relative}
			if entry != nil && entry.OldPath != "" {
				paths = append([]string{entry.OldPath}, paths...)
			}
			arguments := []string{"diff", unified, "--no-ext-diff", "--no-textconv", "--find-renames", "HEAD", "--"}
			arguments = append(arguments, paths...)
			output, commandErr := b.checked(ctx, []int{0, 1}, arguments...)
			if commandErr != nil {
				return DiffResult{}, commandErr
			}
			diff = toValidUTF8(output)
		} else {
			diff, err = b.untrackedDiff(relative)
			if err != nil {
				var apiErr *workspace.APIError
				if errors.As(err, &apiErr) && apiErr.Code == "not_found" {
					diff = ""
				} else {
					return DiffResult{}, err
				}
			}
		}
	}
	return makeDiffResult(relative, diff, entry), nil
}

func (b *nativeBackend) commits(ctx context.Context, rawLimit string) (CommitList, error) {
	if _, err := b.repositoryContext(ctx, true); err != nil {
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
	hasHead, err := b.hasHead(ctx)
	if err != nil {
		return CommitList{}, err
	}
	if !hasHead {
		return CommitList{Commits: []CommitSummary{}}, nil
	}
	output, err := b.checked(ctx, []int{0},
		"log", fmt.Sprintf("--max-count=%d", limit), "--date=iso-strict",
		"--format=%x1e%H%x1f%h%x1f%s%x1f%an%x1f%aI%x1f%ar", "--", ".",
	)
	if err != nil {
		return CommitList{}, err
	}
	commits := []CommitSummary{}
	for _, record := range strings.Split(toValidUTF8(output), "\x1e") {
		record = strings.Trim(record, "\n")
		if record == "" {
			continue
		}
		values := strings.SplitN(record, "\x1f", 6)
		if len(values) == 6 {
			commits = append(commits, CommitSummary{
				OID: values[0], ShortOID: values[1], Subject: values[2], Author: values[3],
				Date: values[4], RelativeDate: values[5],
			})
		}
	}
	return CommitList{Commits: commits}, nil
}

func (b *nativeBackend) commit(ctx context.Context, oid string) (CommitDetail, error) {
	repository, err := b.repositoryContext(ctx, true)
	if err != nil {
		return CommitDetail{}, err
	}
	resolved, err := b.resolveOID(ctx, oid)
	if err != nil {
		return CommitDetail{}, err
	}
	output, err := b.checked(ctx, []int{0},
		"show", "-s", "--format=%H%x1f%h%x1f%s%x1f%an%x1f%ae%x1f%aI%x1f%ar%x1f%B", resolved,
	)
	if err != nil {
		return CommitDetail{}, err
	}
	values := strings.SplitN(strings.TrimRight(toValidUTF8(output), "\n"), "\x1f", 8)
	if len(values) != 8 {
		return CommitDetail{}, repoAPIError(http.StatusInternalServerError, "git_error", "Could not parse commit details")
	}
	files, err := b.commitFiles(ctx, resolved, repository)
	if err != nil {
		return CommitDetail{}, err
	}
	return CommitDetail{
		OID: values[0], ShortOID: values[1], Subject: values[2], Author: values[3], AuthorEmail: values[4],
		Date: values[5], RelativeDate: values[6], Body: values[7], Files: files,
	}, nil
}

func (b *nativeBackend) commitDiff(ctx context.Context, oid, relativePath, diffContext string) (DiffResult, error) {
	relative, err := normalizeRelativePath(relativePath)
	if err != nil {
		return DiffResult{}, err
	}
	repository, err := b.repositoryContext(ctx, true)
	if err != nil {
		return DiffResult{}, err
	}
	unified, err := diffContextArgument(diffContext)
	if err != nil {
		return DiffResult{}, err
	}
	resolved, err := b.resolveOID(ctx, oid)
	if err != nil {
		return DiffResult{}, err
	}
	files, err := b.commitFiles(ctx, resolved, repository)
	if err != nil {
		return DiffResult{}, err
	}
	paths := []string{relative}
	var changed *CommitFile
	for index := range files {
		if files[index].Path == relative || files[index].OldPath == relative {
			changed = &files[index]
			break
		}
	}
	if changed != nil && changed.OldPath != "" {
		paths = []string{changed.OldPath, changed.Path}
	}
	arguments := []string{"show", "--format=", unified, "--find-renames", "--no-ext-diff", "--no-textconv", resolved, "--"}
	arguments = append(arguments, paths...)
	output, err := b.checked(ctx, []int{0}, arguments...)
	if err != nil {
		return DiffResult{}, err
	}
	return makeCommitDiffResult(relative, toValidUTF8(output), changed), nil
}

func (b *nativeBackend) searchCandidates(ctx context.Context) ([]string, error) {
	repository, err := b.repositoryContext(ctx, false)
	if err != nil {
		return nil, err
	}
	if repository == nil {
		if hasGitMetadata(b.root) {
			return nil, &GitError{Message: "Unable to apply Git ignore rules during search"}
		}
		return nil, workspace.ErrCandidateProviderUnavailable
	}
	output, err := b.checked(ctx, []int{0}, "ls-files", "--full-name", "-z", "--cached", "--others", "--exclude-standard", "--", ".")
	if err != nil {
		return nil, err
	}
	var candidates []string
	for _, repoPath := range strings.Split(toValidUTF8(output), "\x00") {
		if repoPath != "" {
			candidates = append(candidates, fromRepoPath(repoPath, repository))
		}
	}
	return candidates, nil
}

func (b *nativeBackend) repositoryContext(ctx context.Context, required bool) (*repositoryContext, error) {
	inside, err := b.execute(ctx, "rev-parse", "--is-inside-work-tree")
	if err != nil {
		return nil, err
	}
	if inside.exitCode != 0 || strings.TrimSpace(string(inside.stdout)) != "true" {
		if required {
			return nil, repoAPIError(http.StatusConflict, "not_git_repository", "The configured root is not in a Git repository")
		}
		return nil, nil
	}
	topResult, err := b.execute(ctx, "rev-parse", "--show-toplevel")
	if err != nil || topResult.exitCode != 0 {
		if err != nil && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
			return nil, err
		}
		if required {
			return nil, repoAPIError(http.StatusConflict, "not_git_repository", "The configured root is not in a Git repository")
		}
		return nil, nil
	}
	top := filepath.Clean(strings.TrimSpace(toValidUTF8(topResult.stdout)))
	root := b.root
	if resolved, resolveErr := filepath.EvalSymlinks(root); resolveErr == nil {
		root = resolved
	}
	prefix, err := filepath.Rel(top, root)
	if err != nil || prefix == ".." || strings.HasPrefix(prefix, ".."+string(filepath.Separator)) {
		if required {
			return nil, repoAPIError(http.StatusConflict, "not_git_repository", "The configured root is not in a Git repository")
		}
		return nil, nil
	}
	if prefix == "." {
		prefix = ""
	} else {
		prefix = filepath.ToSlash(prefix)
	}
	return &repositoryContext{top: top, prefix: prefix}, nil
}

func (b *nativeBackend) hasHead(ctx context.Context) (bool, error) {
	result, err := b.execute(ctx, "rev-parse", "--verify", "HEAD^{commit}")
	return result.exitCode == 0, err
}

func (b *nativeBackend) resolveOID(ctx context.Context, oid string) (string, error) {
	if !oidPattern.MatchString(oid) {
		return "", repoAPIError(http.StatusBadRequest, "invalid_oid", "Commit OID must be 4 to 64 hexadecimal characters")
	}
	result, err := b.execute(ctx, "rev-parse", "--verify", oid+"^{commit}")
	if err != nil {
		return "", err
	}
	resolved := strings.TrimSpace(string(result.stdout))
	if result.exitCode != 0 || !hashPattern.MatchString(resolved) {
		return "", repoAPIError(http.StatusNotFound, "commit_not_found", "Commit not found: "+oid)
	}
	return resolved, nil
}

func (b *nativeBackend) commitFiles(ctx context.Context, oid string, repository *repositoryContext) ([]CommitFile, error) {
	output, err := b.checked(ctx, []int{0}, "diff-tree", "--root", "--no-commit-id", "-r", "-M", "--name-status", "-z", oid, "--", ".")
	if err != nil {
		return nil, err
	}
	fields := strings.Split(toValidUTF8(output), "\x00")
	files := []CommitFile{}
	for index := 0; index < len(fields) && fields[index] != ""; {
		statusValue := fields[index]
		index++
		if statusValue == "" {
			continue
		}
		status := statusValue[:1]
		if status == "R" || status == "C" {
			if index+1 >= len(fields) {
				break
			}
			files = append(files, CommitFile{
				Path: fromRepoPath(fields[index+1], repository), OldPath: fromRepoPath(fields[index], repository), Status: status,
			})
			index += 2
		} else {
			if index >= len(fields) {
				break
			}
			files = append(files, CommitFile{Path: fromRepoPath(fields[index], repository), Status: status})
			index++
		}
	}
	return files, nil
}

func (b *nativeBackend) untrackedDiff(relative string) (string, error) {
	root, err := os.OpenRoot(b.root)
	if err != nil {
		return "", err
	}
	defer root.Close()
	file, err := openGitReadOnly(root, relative)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", repoAPIError(http.StatusNotFound, "not_found", "File not found: "+relative)
		}
		return "", repoAPIError(http.StatusForbidden, "unreadable", err.Error())
	}
	defer file.Close()
	metadata, err := file.Stat()
	if err != nil {
		return "", repoAPIError(http.StatusForbidden, "unreadable", err.Error())
	}
	if !metadata.Mode().IsRegular() {
		return "", repoAPIError(http.StatusBadRequest, "not_file", "Not a regular file: "+relative)
	}
	data, err := io.ReadAll(io.LimitReader(file, workspace.MaxFileSize+1))
	if err != nil {
		return "", repoAPIError(http.StatusForbidden, "unreadable", err.Error())
	}
	if len(data) > workspace.MaxFileSize {
		return "", repoAPIError(http.StatusRequestEntityTooLarge, "file_too_large", "File is too large: "+relative)
	}
	if workspace.IsBinary(data) || !utf8.Valid(data) {
		return fmt.Sprintf("Binary files /dev/null and b/%s differ\n", relative), nil
	}
	return newFileDiff(relative, string(data)), nil
}

func parseStatus(output string, repository *repositoryContext) []StatusEntry {
	fields := strings.Split(output, "\x00")
	entries := []StatusEntry{}
	for index := 0; index < len(fields) && fields[index] != ""; {
		record := fields[index]
		index++
		if len(record) < 3 {
			continue
		}
		entry := StatusEntry{
			Path: fromRepoPath(record[3:], repository), IndexStatus: record[:1], WorktreeStatus: record[1:2],
		}
		if entry.IndexStatus == "R" || entry.IndexStatus == "C" || entry.WorktreeStatus == "R" || entry.WorktreeStatus == "C" {
			if index >= len(fields) {
				break
			}
			entry.OldPath = fromRepoPath(fields[index], repository)
			index++
		}
		entry.Kind = statusKind(entry.IndexStatus, entry.WorktreeStatus)
		entries = append(entries, entry)
	}
	return entries
}

func fromRepoPath(repoPath string, repository *repositoryContext) string {
	repoPath = strings.ReplaceAll(repoPath, `\`, "/")
	if repository.prefix != "" {
		marker := strings.TrimSuffix(repository.prefix, "/") + "/"
		repoPath = strings.TrimPrefix(repoPath, marker)
	}
	return repoPath
}

func normalizeRelativePath(value string) (string, error) {
	if value == "" || strings.ContainsRune(value, 0) || strings.Contains(value, `\`) {
		return "", repoAPIError(http.StatusBadRequest, "invalid_path", "A file path is required")
	}
	if strings.HasPrefix(value, "/") {
		return "", repoAPIError(http.StatusForbidden, "path_escape", "Path must stay within the configured root")
	}
	for _, part := range strings.Split(value, "/") {
		if part == ".." {
			return "", repoAPIError(http.StatusForbidden, "path_escape", "Path must stay within the configured root")
		}
	}
	cleaned := path.Clean(value)
	if cleaned == "." {
		return "", repoAPIError(http.StatusBadRequest, "invalid_path", "A file path is required")
	}
	return cleaned, nil
}

func diffContextArgument(value string) (string, error) {
	switch value {
	case "full":
		return "--unified=999999", nil
	case "compact":
		return "--unified=3", nil
	default:
		return "", repoAPIError(http.StatusBadRequest, "invalid_context", "context must be 'full' or 'compact'")
	}
}

func repoAPIError(status int, code, message string) *workspace.APIError {
	return &workspace.APIError{Status: status, Code: code, Message: message}
}

func toValidUTF8(value []byte) string {
	return strings.ToValidUTF8(string(value), "\uFFFD")
}

func hasGitMetadata(root string) bool {
	for directory := filepath.Clean(root); ; directory = filepath.Dir(directory) {
		if _, err := os.Lstat(filepath.Join(directory, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(directory)
		if parent == directory {
			return false
		}
	}
}
