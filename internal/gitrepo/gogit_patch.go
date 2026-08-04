package gitrepo

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"unicode/utf8"

	"github.com/d0d0-the-bird/code-browser/internal/workspace"
	git "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/filemode"
	fdiff "github.com/go-git/go-git/v5/plumbing/format/diff"
	"github.com/go-git/go-git/v5/plumbing/object"
	diffutil "github.com/go-git/go-git/v5/utils/diff"
	"github.com/sergi/go-diff/diffmatchpatch"
)

type memoryPatch struct {
	files []fdiff.FilePatch
}

func (p *memoryPatch) FilePatches() []fdiff.FilePatch { return p.files }
func (p *memoryPatch) Message() string                { return "" }

type memoryFilePatch struct {
	from, to *memoryFile
	chunks   []fdiff.Chunk
	binary   bool
}

func (p *memoryFilePatch) IsBinary() bool { return p.binary }
func (p *memoryFilePatch) Files() (fdiff.File, fdiff.File) {
	var from, to fdiff.File
	if p.from != nil {
		from = p.from
	}
	if p.to != nil {
		to = p.to
	}
	return from, to
}
func (p *memoryFilePatch) Chunks() []fdiff.Chunk { return p.chunks }

type memoryFile struct {
	path string
	hash plumbing.Hash
	mode filemode.FileMode
}

func (f *memoryFile) Path() string            { return f.path }
func (f *memoryFile) Hash() plumbing.Hash     { return f.hash }
func (f *memoryFile) Mode() filemode.FileMode { return f.mode }

type memoryChunk struct {
	content   string
	operation fdiff.Operation
}

func (c memoryChunk) Content() string       { return c.content }
func (c memoryChunk) Type() fdiff.Operation { return c.operation }

func newMemoryPatch(fromPath, toPath string, fromData, toData []byte, fromMode, toMode filemode.FileMode, fromHash, toHash plumbing.Hash, fromExists, toExists bool) *memoryPatch {
	if fromExists && toExists && fromPath == toPath && bytes.Equal(fromData, toData) && fromMode == toMode {
		return &memoryPatch{}
	}
	filePatch := &memoryFilePatch{}
	if fromExists {
		filePatch.from = &memoryFile{path: fromPath, hash: fromHash, mode: fromMode}
	}
	if toExists {
		filePatch.to = &memoryFile{path: toPath, hash: toHash, mode: toMode}
	}
	filePatch.binary = workspace.IsBinary(fromData) || workspace.IsBinary(toData) || !utf8.Valid(fromData) || !utf8.Valid(toData)
	if !filePatch.binary {
		for _, item := range diffutil.Do(string(fromData), string(toData)) {
			operation := fdiff.Equal
			switch item.Type {
			case diffmatchpatch.DiffInsert:
				operation = fdiff.Add
			case diffmatchpatch.DiffDelete:
				operation = fdiff.Delete
			}
			filePatch.chunks = append(filePatch.chunks, memoryChunk{content: item.Text, operation: operation})
		}
	}
	return &memoryPatch{files: []fdiff.FilePatch{filePatch}}
}

func encodeUnifiedPatch(patch fdiff.Patch, contextLines int) (string, error) {
	var output bytes.Buffer
	encoder := fdiff.NewUnifiedEncoder(&output, contextLines)
	if err := encoder.Encode(patch); err != nil {
		return "", err
	}
	return output.String(), nil
}

func goGitHeadFile(repository *git.Repository, repoPath string) ([]byte, filemode.FileMode, plumbing.Hash, bool, error) {
	head, err := repository.Head()
	if errors.Is(err, plumbing.ErrReferenceNotFound) {
		return nil, filemode.Empty, plumbing.ZeroHash, false, nil
	}
	if err != nil {
		return nil, filemode.Empty, plumbing.ZeroHash, false, &GitError{Message: err.Error()}
	}
	commit, err := repository.CommitObject(head.Hash())
	if err != nil {
		return nil, filemode.Empty, plumbing.ZeroHash, false, &GitError{Message: err.Error()}
	}
	tree, err := commit.Tree()
	if err != nil {
		return nil, filemode.Empty, plumbing.ZeroHash, false, &GitError{Message: err.Error()}
	}
	file, err := tree.File(repoPath)
	if errors.Is(err, object.ErrFileNotFound) {
		return nil, filemode.Empty, plumbing.ZeroHash, false, nil
	}
	if err != nil {
		return nil, filemode.Empty, plumbing.ZeroHash, false, &GitError{Message: err.Error()}
	}
	if file.Size > maxFallbackDiffSize {
		return nil, filemode.Empty, plumbing.ZeroHash, false, repoAPIError(http.StatusRequestEntityTooLarge, "file_too_large", "File is too large: "+repoPath)
	}
	content, err := file.Contents()
	if err != nil {
		return nil, filemode.Empty, plumbing.ZeroHash, false, &GitError{Message: err.Error()}
	}
	return []byte(content), file.Mode, file.Hash, true, nil
}

func readWorkingFile(rootPath, relative string) ([]byte, filemode.FileMode, plumbing.Hash, bool, error) {
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, filemode.Empty, plumbing.ZeroHash, false, err
	}
	defer root.Close()
	metadata, err := root.Lstat(relative)
	if errors.Is(err, os.ErrNotExist) {
		return nil, filemode.Empty, plumbing.ZeroHash, false, nil
	}
	if err != nil {
		return nil, filemode.Empty, plumbing.ZeroHash, false, repoAPIError(http.StatusForbidden, "unreadable", err.Error())
	}
	if metadata.Mode()&os.ModeSymlink != 0 {
		target, readErr := root.Readlink(relative)
		if readErr != nil {
			return nil, filemode.Empty, plumbing.ZeroHash, false, readErr
		}
		content := []byte(target)
		return content, filemode.Symlink, plumbing.ComputeHash(plumbing.BlobObject, content), true, nil
	}
	if !metadata.Mode().IsRegular() {
		return nil, filemode.Empty, plumbing.ZeroHash, false, repoAPIError(http.StatusBadRequest, "not_file", "Not a regular file: "+relative)
	}
	if metadata.Size() > maxFallbackDiffSize {
		return nil, filemode.Empty, plumbing.ZeroHash, false, repoAPIError(http.StatusRequestEntityTooLarge, "file_too_large", "File is too large: "+relative)
	}
	file, err := openGitReadOnly(root, relative)
	if err != nil {
		return nil, filemode.Empty, plumbing.ZeroHash, false, repoAPIError(http.StatusForbidden, "unreadable", err.Error())
	}
	defer file.Close()
	metadata, err = file.Stat()
	if err != nil {
		return nil, filemode.Empty, plumbing.ZeroHash, false, err
	}
	if !metadata.Mode().IsRegular() {
		return nil, filemode.Empty, plumbing.ZeroHash, false, repoAPIError(http.StatusBadRequest, "not_file", "Not a regular file: "+relative)
	}
	content, err := io.ReadAll(file)
	if err != nil {
		return nil, filemode.Empty, plumbing.ZeroHash, false, err
	}
	mode, err := filemode.NewFromOSFileMode(metadata.Mode())
	if err != nil {
		mode = filemode.Regular
	}
	hash := plumbing.ComputeHash(plumbing.BlobObject, content)
	return content, mode, hash, true, nil
}

func goGitRootFilePatch(commit *object.Commit, repoPath string) (fdiff.FilePatch, error) {
	tree, err := commit.Tree()
	if err != nil {
		return nil, &GitError{Message: err.Error()}
	}
	file, err := tree.File(repoPath)
	if errors.Is(err, object.ErrFileNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, &GitError{Message: err.Error()}
	}
	if file.Size > maxFallbackDiffSize {
		return nil, repoAPIError(http.StatusRequestEntityTooLarge, "file_too_large", "File is too large: "+repoPath)
	}
	content, err := file.Contents()
	if err != nil {
		return nil, &GitError{Message: err.Error()}
	}
	patch := newMemoryPatch(file.Name, file.Name, nil, []byte(content), filemode.Empty, file.Mode, plumbing.ZeroHash, file.Hash, false, true)
	return patch.files[0], nil
}

func memoryPatchFromObjectFiles(relative string, from, to *object.File, includeFrom, includeTo bool) (fdiff.Patch, error) {
	var fromData, toData []byte
	var fromMode, toMode filemode.FileMode
	var fromHash, toHash plumbing.Hash
	if includeFrom && from != nil {
		if from.Size > maxFallbackDiffSize {
			return nil, repoAPIError(http.StatusRequestEntityTooLarge, "file_too_large", "File is too large: "+relative)
		}
		content, err := from.Contents()
		if err != nil {
			return nil, err
		}
		fromData, fromMode, fromHash = []byte(content), from.Mode, from.Hash
	}
	if includeTo && to != nil {
		if to.Size > maxFallbackDiffSize {
			return nil, repoAPIError(http.StatusRequestEntityTooLarge, "file_too_large", "File is too large: "+relative)
		}
		content, err := to.Contents()
		if err != nil {
			return nil, err
		}
		toData, toMode, toHash = []byte(content), to.Mode, to.Hash
	}
	return newMemoryPatch(relative, relative, fromData, toData, fromMode, toMode, fromHash, toHash, includeFrom, includeTo), nil
}

const maxFallbackDiffSize = 16 * 1024 * 1024

func diffContextLines(value string) (int, error) {
	switch value {
	case "full":
		return 999999, nil
	case "compact":
		return 3, nil
	default:
		return 0, repoAPIError(http.StatusBadRequest, "invalid_context", "context must be 'full' or 'compact'")
	}
}
