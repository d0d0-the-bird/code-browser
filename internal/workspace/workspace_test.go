package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestTreeIsLazySortedAndIncludesHiddenEntries(t *testing.T) {
	workspace, root := newTestWorkspace(t)
	writeFile(t, root, ".hidden", "hidden\n")
	writeFile(t, root, "ignored.log", "ignored\n")
	writeFile(t, root, "zero.txt", "")
	if err := os.Mkdir(filepath.Join(root, "adir"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "adir"), "inside.c", "int value;\n")
	outside := filepath.Join(t.TempDir(), "outside.txt")
	writeFile(t, filepath.Dir(outside), filepath.Base(outside), "outside\n")
	if err := os.Symlink(outside, filepath.Join(root, "escape-link")); err != nil {
		t.Fatal(err)
	}

	result, err := workspace.Tree("")
	if err != nil {
		t.Fatal(err)
	}
	if result.Path != "" {
		t.Fatalf("path = %q, want empty root path", result.Path)
	}
	if len(result.Entries) == 0 || result.Entries[0].Name != "adir" {
		t.Fatalf("entries = %#v, want directory first", result.Entries)
	}
	entries := entriesByName(result.Entries)
	if !entries[".hidden"].Hidden {
		t.Fatal("hidden file was not marked hidden")
	}
	if entries["escape-link"].Type != "symlink" {
		t.Fatalf("symlink type = %q", entries["escape-link"].Type)
	}
	if entries["zero.txt"].Size == nil || *entries["zero.txt"].Size != 0 {
		t.Fatalf("zero-byte size = %v", entries["zero.txt"].Size)
	}
	if _, exists := entries["inside.c"]; exists {
		t.Fatal("lazy tree included a nested file")
	}
}

func TestPathsCannotEscapeWorkspace(t *testing.T) {
	workspace, root := newTestWorkspace(t)
	outside := filepath.Join(t.TempDir(), "outside.txt")
	writeFile(t, filepath.Dir(outside), filepath.Base(outside), "outside\n")
	if err := os.Symlink(outside, filepath.Join(root, "escape-link")); err != nil {
		t.Fatal(err)
	}

	_, err := workspace.File("../outside.txt")
	assertAPIError(t, err, http.StatusForbidden, "path_escape")
	_, err = workspace.File("escape-link")
	assertAPIError(t, err, http.StatusForbidden, "path_escape")
	_, err = workspace.File("bad\\path")
	assertAPIError(t, err, http.StatusBadRequest, "invalid_path")
	_, err = workspace.File("")
	assertAPIError(t, err, http.StatusBadRequest, "invalid_path")
	writeFile(t, root, "plain.txt", "plain\n")
	_, err = workspace.File("plain.txt/child")
	assertAPIError(t, err, http.StatusNotFound, "not_found")
}

func TestFileReturnsTextAndMediaMetadata(t *testing.T) {
	workspace, root := newTestWorkspace(t)
	writeFile(t, root, "root.py", "print('working')\n")
	writeFile(t, root, "empty.txt", "")
	if err := os.WriteFile(filepath.Join(root, "binary.bin"), []byte{0, 1, 2, 255}, 0o644); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, "diagram.svg", `<svg xmlns="http://www.w3.org/2000/svg"/>`)
	writeFile(t, root, "document.pdf", "%PDF-1.4\n%%EOF\n")
	writeFile(t, root, ".svg", "dotfile text\n")

	text, err := workspace.File("root.py")
	if err != nil {
		t.Fatal(err)
	}
	if text.Kind != "text" || text.Language != "python" || text.Content == nil || *text.Content != "print('working')\n" {
		t.Fatalf("text result = %#v", text)
	}
	metadata, err := os.Stat(filepath.Join(root, "root.py"))
	if err != nil {
		t.Fatal(err)
	}
	if text.ModifiedNS != formatModifiedNS(metadata) {
		t.Fatalf("modifiedNs = %q, want %q", text.ModifiedNS, formatModifiedNS(metadata))
	}

	empty, err := workspace.File("empty.txt")
	if err != nil {
		t.Fatal(err)
	}
	payload, err := json.Marshal(empty)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(payload), `"content":""`) {
		t.Fatalf("empty content omitted from JSON: %s", payload)
	}

	image, err := workspace.File("diagram.svg")
	if err != nil {
		t.Fatal(err)
	}
	if image.Kind != "image" || image.MediaType != "image/svg+xml" || image.Content != nil {
		t.Fatalf("image result = %#v", image)
	}
	pdf, err := workspace.File("document.pdf")
	if err != nil {
		t.Fatal(err)
	}
	if pdf.Kind != "pdf" || pdf.MediaType != "application/pdf" {
		t.Fatalf("PDF result = %#v", pdf)
	}
	dotfile, err := workspace.File(".svg")
	if err != nil {
		t.Fatal(err)
	}
	if dotfile.Kind != "text" || dotfile.Language != "text" {
		t.Fatalf("dotfile result = %#v", dotfile)
	}

	_, err = workspace.File("binary.bin")
	assertAPIError(t, err, http.StatusUnsupportedMediaType, "binary_file")
}

func TestFileRejectsOversizedText(t *testing.T) {
	workspace, root := newTestWorkspace(t)
	data := make([]byte, MaxFileSize+1)
	for index := range data {
		data[index] = 'a'
	}
	if err := os.WriteFile(filepath.Join(root, "large.txt"), data, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := workspace.File("large.txt")
	assertAPIError(t, err, http.StatusRequestEntityTooLarge, "file_too_large")
}

func TestOpenMediaOnlyAllowsRecognizedMedia(t *testing.T) {
	workspace, root := newTestWorkspace(t)
	writeFile(t, root, "diagram.svg", "<svg/>")
	writeFile(t, root, "plain.txt", "plain\n")

	media, err := workspace.OpenMedia("diagram.svg")
	if err != nil {
		t.Fatal(err)
	}
	defer media.File.Close()
	data, err := io.ReadAll(media.File)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "<svg/>" || media.ContentType != "image/svg+xml" || media.Size != int64(len(data)) {
		t.Fatalf("media = %#v, data = %q", media, data)
	}

	_, err = workspace.OpenMedia("plain.txt")
	assertAPIError(t, err, http.StatusUnsupportedMediaType, "unsupported_media")
}

func TestSearchSupportsProjectAndFileScope(t *testing.T) {
	workspace, root := newTestWorkspace(t)
	writeFile(t, root, "root.py", "print('working')\n")
	writeFile(t, root, "words.txt", "work working\ncafé alpha\nİx\n")
	writeFile(t, root, "image.svg", "<svg>working</svg>")
	if err := os.Mkdir(filepath.Join(root, "adir"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "adir"), "inside.txt", "working nested\n")
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, ".git"), "secret", "working\n")
	outside := filepath.Join(t.TempDir(), "outside.txt")
	writeFile(t, filepath.Dir(outside), filepath.Base(outside), "working\n")
	if err := os.Symlink(outside, filepath.Join(root, "escape-link")); err != nil {
		t.Fatal(err)
	}

	project, err := workspace.Search(context.Background(), "WORKING", SearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if project.Scope != "project" || project.Path != nil {
		t.Fatalf("project scope = %#v", project)
	}
	matches := matchesByPath(project.Results)
	if matches["root.py"].Line != 1 || matches["words.txt"].Line != 1 {
		t.Fatalf("matches = %#v", project.Results)
	}
	if _, exists := matches["image.svg"]; exists {
		t.Fatal("media file was searched")
	}
	if _, exists := matches[".git/secret"]; exists {
		t.Fatal(".git directory was searched")
	}
	if _, exists := matches["escape-link"]; exists {
		t.Fatal("symlink was searched")
	}
	if project.Results[len(project.Results)-1].Path != "adir/inside.txt" {
		t.Fatalf("project order = %#v, want root files before nested files", project.Results)
	}

	fileResult, err := workspace.Search(context.Background(), "work", SearchOptions{Path: "words.txt", WholeWord: true})
	if err != nil {
		t.Fatal(err)
	}
	if fileResult.Scope != "file" || fileResult.Path == nil || *fileResult.Path != "words.txt" {
		t.Fatalf("file scope = %#v", fileResult)
	}
	if len(fileResult.Results) != 1 || fileResult.Results[0].Column != 1 {
		t.Fatalf("whole-word results = %#v", fileResult.Results)
	}

	unicodeResult, err := workspace.Search(context.Background(), "alpha", SearchOptions{Path: "words.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if len(unicodeResult.Results) != 1 || unicodeResult.Results[0].Column != 6 {
		t.Fatalf("Unicode column results = %#v", unicodeResult.Results)
	}
	expandedLower, err := workspace.Search(context.Background(), "i\u0307", SearchOptions{Path: "words.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if len(expandedLower.Results) != 1 || expandedLower.Results[0].Column != 1 {
		t.Fatalf("expanded lowercase results = %#v", expandedLower.Results)
	}
	followingColumn, err := workspace.Search(context.Background(), "x", SearchOptions{Path: "words.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if len(followingColumn.Results) != 1 || followingColumn.Results[0].Column != 3 {
		t.Fatalf("expanded lowercase column = %#v", followingColumn.Results)
	}

	caseSensitive, err := workspace.Search(context.Background(), "WORKING", SearchOptions{Path: "words.txt", MatchCase: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(caseSensitive.Results) != 0 {
		t.Fatalf("case-sensitive results = %#v", caseSensitive.Results)
	}

	if err := os.Symlink("words.txt", filepath.Join(root, "words-link")); err != nil {
		t.Fatal(err)
	}
	linked, err := workspace.Search(context.Background(), "alpha", SearchOptions{Path: "words-link"})
	if err != nil {
		t.Fatal(err)
	}
	if len(linked.Results) != 1 || linked.Results[0].Path != "words-link" {
		t.Fatalf("in-root symlink results = %#v", linked.Results)
	}
}

func TestSearchUsesCandidateProvider(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "tracked.txt", "needle\n")
	writeFile(t, root, "ignored.txt", "needle\n")
	provider := staticCandidates([]string{"tracked.txt", "../outside.txt"})
	workspace, err := New(root, WithCandidateProvider(provider))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { workspace.Close() })

	result, err := workspace.Search(context.Background(), "needle", SearchOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 1 || result.Results[0].Path != "tracked.txt" {
		t.Fatalf("provider results = %#v", result.Results)
	}
}

func TestSearchValidatesInputAndCancellation(t *testing.T) {
	workspace, _ := newTestWorkspace(t)
	_, err := workspace.Search(context.Background(), "   ", SearchOptions{})
	assertAPIError(t, err, http.StatusBadRequest, "invalid_query")
	_, err = workspace.Search(context.Background(), strings.Repeat("x", 257), SearchOptions{})
	assertAPIError(t, err, http.StatusBadRequest, "invalid_query")
	_, err = workspace.Search(context.Background(), "x", SearchOptions{Path: "missing.txt"})
	assertAPIError(t, err, http.StatusNotFound, "not_found")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = workspace.Search(ctx, "x", SearchOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context cancellation", err)
	}
}

func TestWholeWordSearchUsesNonOverlappingCandidates(t *testing.T) {
	workspace, root := newTestWorkspace(t)
	writeFile(t, root, "punctuation.txt", "a---\n")

	result, err := workspace.Search(context.Background(), "--", SearchOptions{
		Path:      "punctuation.txt",
		WholeWord: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Results) != 0 {
		t.Fatalf("results = %#v, want no non-overlapping whole-word match", result.Results)
	}
}

type staticCandidates []string

func (c staticCandidates) SearchCandidates(context.Context) ([]string, error) {
	return []string(c), nil
}

func newTestWorkspace(t *testing.T) (*Workspace, string) {
	t.Helper()
	root := t.TempDir()
	workspace, err := New(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := workspace.Close(); err != nil {
			t.Errorf("close workspace: %v", err)
		}
	})
	return workspace, root
}

func writeFile(t *testing.T, directory, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(directory, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func entriesByName(entries []TreeEntry) map[string]TreeEntry {
	result := make(map[string]TreeEntry, len(entries))
	for _, entry := range entries {
		result[entry.Name] = entry
	}
	return result
}

func matchesByPath(matches []SearchMatch) map[string]SearchMatch {
	result := make(map[string]SearchMatch, len(matches))
	for _, match := range matches {
		result[match.Path] = match
	}
	return result
}

func assertAPIError(t *testing.T, err error, status int, code string) {
	t.Helper()
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("error = %v, want APIError", err)
	}
	if apiErr.Status != status || apiErr.Code != code {
		t.Fatalf("error = %#v, want status %d code %q", apiErr, status, code)
	}
}

func formatModifiedNS(info os.FileInfo) string {
	return strconv.FormatInt(info.ModTime().UnixNano(), 10)
}
