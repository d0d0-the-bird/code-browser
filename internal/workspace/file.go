package workspace

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strconv"
	"unicode/utf8"
)

type FileResult struct {
	Path       string  `json:"path"`
	Name       string  `json:"name"`
	Kind       string  `json:"kind"`
	MediaType  string  `json:"mediaType,omitempty"`
	Language   string  `json:"language,omitempty"`
	Size       int64   `json:"size"`
	ModifiedNS string  `json:"modifiedNs"`
	Content    *string `json:"content,omitempty"`
}

type Media struct {
	File        *os.File
	ContentType string
	Size        int64
}

func (w *Workspace) File(relativePath string) (FileResult, error) {
	relative, file, metadata, fileErr := w.openRegular(relativePath)
	if fileErr != nil {
		return FileResult{}, fileErr
	}
	defer file.Close()

	name := path.Base(relative)
	modifiedNS := strconv.FormatInt(metadata.ModTime().UnixNano(), 10)
	if media, ok := mediaTypeFor(name); ok {
		return FileResult{
			Path:       relative,
			Name:       name,
			Kind:       media.kind,
			MediaType:  media.contentType,
			Size:       metadata.Size(),
			ModifiedNS: modifiedNS,
		}, nil
	}
	if metadata.Size() > MaxFileSize {
		return FileResult{}, apiError(
			http.StatusRequestEntityTooLarge,
			"file_too_large",
			fmt.Sprintf("File exceeds the %d MiB limit: %s", MaxFileSize/(1024*1024), relative),
		)
	}

	data, err := io.ReadAll(io.LimitReader(file, MaxFileSize+1))
	if err != nil {
		return FileResult{}, apiError(http.StatusForbidden, "unreadable", err.Error())
	}
	if len(data) > MaxFileSize {
		return FileResult{}, apiError(http.StatusRequestEntityTooLarge, "file_too_large", "File is too large: "+relative)
	}
	if isBinary(data) || !utf8.Valid(data) {
		return FileResult{}, apiError(http.StatusUnsupportedMediaType, "binary_file", "Binary or non-UTF-8 file cannot be displayed: "+relative)
	}

	content := string(data)
	return FileResult{
		Path:       relative,
		Name:       name,
		Kind:       "text",
		Language:   languageFor(name),
		Size:       int64(len(data)),
		ModifiedNS: modifiedNS,
		Content:    &content,
	}, nil
}

func (w *Workspace) OpenMedia(relativePath string) (*Media, error) {
	relative, file, metadata, fileErr := w.openRegular(relativePath)
	if fileErr != nil {
		return nil, fileErr
	}
	media, ok := mediaTypeFor(path.Base(relative))
	if !ok {
		file.Close()
		return nil, apiError(
			http.StatusUnsupportedMediaType,
			"unsupported_media",
			"File is not a supported image or PDF: "+relative,
		)
	}
	return &Media{File: file, ContentType: media.contentType, Size: metadata.Size()}, nil
}
