package workspace

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/language"
)

type SearchOptions struct {
	Path      string
	MatchCase bool
	WholeWord bool
}

type SearchMatch struct {
	Path    string `json:"path"`
	Line    int    `json:"line"`
	Column  int    `json:"column"`
	Preview string `json:"preview"`
}

type SearchResult struct {
	Query     string        `json:"query"`
	Scope     string        `json:"scope"`
	Path      *string       `json:"path"`
	MatchCase bool          `json:"matchCase"`
	WholeWord bool          `json:"wholeWord"`
	Results   []SearchMatch `json:"results"`
	Truncated bool          `json:"truncated"`
}

var ErrCandidateProviderUnavailable = errors.New("search candidate provider unavailable")

func (w *Workspace) Search(ctx context.Context, query string, options SearchOptions) (SearchResult, error) {
	if pythonStripSpace(query) == "" {
		return SearchResult{}, apiError(http.StatusBadRequest, "invalid_query", "A search query is required")
	}
	if utf8.RuneCountInString(query) > 256 {
		return SearchResult{}, apiError(http.StatusBadRequest, "invalid_query", "Search query is too long")
	}

	result := SearchResult{
		Query:     query,
		Scope:     "project",
		MatchCase: options.MatchCase,
		WholeWord: options.WholeWord,
		Results:   []SearchMatch{},
	}
	var candidates []string
	fileScope := options.Path != ""
	if err := ctx.Err(); err != nil {
		return SearchResult{}, err
	}
	if fileScope {
		relative, file, _, fileErr := w.openRegular(options.Path)
		if fileErr != nil {
			return SearchResult{}, fileErr
		}
		file.Close()
		result.Scope = "file"
		result.Path = &relative
		candidates = []string{relative}
	} else {
		var err error
		if w.candidates != nil {
			candidates, err = w.candidates.SearchCandidates(ctx)
			if errors.Is(err, ErrCandidateProviderUnavailable) {
				candidates, err = w.searchCandidates(ctx)
			}
		} else {
			candidates, err = w.searchCandidates(ctx)
		}
		if err != nil {
			return SearchResult{}, err
		}
	}

	lower := cases.Lower(language.Und)
	needle := []rune(query)
	if !options.MatchCase {
		needle = []rune(lower.String(query))
	}
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return SearchResult{}, err
		}
		relative, pathError := normalizePath(candidate, false)
		if pathError != nil || mediaPath(relative) {
			continue
		}
		data := w.readSearchFile(relative, fileScope)
		if data == nil || IsBinary(data) || !utf8.Valid(data) {
			continue
		}
		for lineIndex, line := range splitLines(string(data)) {
			if err := ctx.Err(); err != nil {
				return SearchResult{}, err
			}
			lineRunes := []rune(line)
			searchable := lineRunes
			if !options.MatchCase {
				searchable = []rune(lower.String(line))
			}
			column := searchColumn(lineRunes, searchable, needle, len([]rune(query)), options.WholeWord)
			if column < 0 {
				continue
			}
			preview := lineRunes
			if len(preview) > 500 {
				preview = preview[:500]
			}
			result.Results = append(result.Results, SearchMatch{
				Path: relative, Line: lineIndex + 1, Column: column + 1, Preview: string(preview),
			})
			if len(result.Results) >= MaxSearchResults {
				result.Truncated = true
				return result, nil
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return SearchResult{}, err
	}
	return result, nil
}

func (w *Workspace) searchCandidates(ctx context.Context) ([]string, error) {
	var candidates []string
	var walk func(string) error
	fold := cases.Fold()
	walk = func(directory string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		opened, err := openReadOnlyNoFollow(w.filesystem, directory)
		if err != nil {
			return nil
		}
		entries, err := opened.ReadDir(-1)
		opened.Close()
		if err != nil {
			return nil
		}
		sort.SliceStable(entries, func(left, right int) bool {
			leftFolded := fold.String(entries[left].Name())
			rightFolded := fold.String(entries[right].Name())
			return leftFolded < rightFolded
		})
		var directories []string
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			metadata, err := entry.Info()
			if err != nil || metadata.Mode()&fs.ModeSymlink != 0 {
				continue
			}
			name := entry.Name()
			relative := name
			if directory != "." {
				relative = directory + "/" + name
			}
			if metadata.IsDir() {
				if name != ".git" {
					directories = append(directories, relative)
				}
				continue
			}
			candidates = append(candidates, relative)
		}
		for _, child := range directories {
			if err := walk(child); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk("."); err != nil {
		return nil, err
	}
	return candidates, nil
}

func (w *Workspace) readSearchFile(relative string, allowSymlink bool) []byte {
	metadata, err := w.filesystem.Lstat(relative)
	if err != nil || (!allowSymlink && metadata.Mode()&fs.ModeSymlink != 0) {
		return nil
	}
	var file *os.File
	if allowSymlink {
		file, err = openReadOnly(w.filesystem, relative)
	} else {
		file, err = openReadOnlyNoFollow(w.filesystem, relative)
	}
	if err != nil {
		return nil
	}
	defer file.Close()
	metadata, err = file.Stat()
	if err != nil || !metadata.Mode().IsRegular() || metadata.Size() > MaxFileSize {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(file, MaxFileSize+1))
	if err != nil || len(data) > MaxFileSize {
		return nil
	}
	return data
}

func searchColumn(line, searchable, needle []rune, matchLength int, wholeWord bool) int {
	if len(needle) == 0 || len(searchable) < len(needle) {
		return -1
	}
	for column := 0; column+len(needle) <= len(searchable); {
		match := true
		for index := range needle {
			if searchable[column+index] != needle[index] {
				match = false
				break
			}
		}
		if !match {
			column++
			continue
		}
		if !wholeWord || (!wordCharacter(runeAt(line, column-1)) && !wordCharacter(runeAt(line, column+matchLength))) {
			return column
		}
		column += len(needle)
	}
	return -1
}

func runeAt(value []rune, index int) rune {
	if index < 0 || index >= len(value) {
		return 0
	}
	return value[index]
}

func wordCharacter(value rune) bool {
	return value != 0 && (unicode.IsLetter(value) || unicode.IsNumber(value) || value == '_')
}

func splitLines(content string) []string {
	var lines []string
	start := 0
	for index := 0; index < len(content); {
		value, size := utf8.DecodeRuneInString(content[index:])
		separator := value == '\n' || value == '\r' || value == '\v' || value == '\f' ||
			(value >= '\u001c' && value <= '\u001e') || value == '\u0085' || value == '\u2028' || value == '\u2029'
		if !separator {
			index += size
			continue
		}
		lines = append(lines, content[start:index])
		index += size
		if value == '\r' && index < len(content) && content[index] == '\n' {
			index++
		}
		start = index
	}
	if start < len(content) {
		lines = append(lines, content[start:])
	}
	return lines
}

func mediaPath(relative string) bool {
	_, ok := mediaTypeFor(path.Base(relative))
	return ok
}

func pythonStripSpace(value string) string {
	return strings.TrimFunc(value, func(character rune) bool {
		return unicode.IsSpace(character) || (character >= '\u001c' && character <= '\u001f')
	})
}

func LineCount(content string) int {
	return len(splitLines(content))
}
