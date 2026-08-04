package workspace

import (
	"path"
	"strings"
)

type mediaType struct {
	kind        string
	contentType string
}

var mediaTypes = map[string]mediaType{
	".apng": {kind: "image", contentType: "image/apng"},
	".avif": {kind: "image", contentType: "image/avif"},
	".bmp":  {kind: "image", contentType: "image/bmp"},
	".gif":  {kind: "image", contentType: "image/gif"},
	".ico":  {kind: "image", contentType: "image/x-icon"},
	".jpeg": {kind: "image", contentType: "image/jpeg"},
	".jpg":  {kind: "image", contentType: "image/jpeg"},
	".pdf":  {kind: "pdf", contentType: "application/pdf"},
	".png":  {kind: "image", contentType: "image/png"},
	".svg":  {kind: "image", contentType: "image/svg+xml"},
	".webp": {kind: "image", contentType: "image/webp"},
}

var languageNames = map[string]string{
	"cmakelists.txt": "cmake",
	"dockerfile":     "dockerfile",
	"makefile":       "makefile",
	"readme":         "markdown",
}

var languageExtensions = map[string]string{
	".c":     "c",
	".cc":    "cpp",
	".cpp":   "cpp",
	".cxx":   "cpp",
	".h":     "c",
	".hh":    "cpp",
	".hpp":   "cpp",
	".hxx":   "cpp",
	".py":    "python",
	".js":    "javascript",
	".mjs":   "javascript",
	".cjs":   "javascript",
	".ts":    "typescript",
	".tsx":   "typescript",
	".jsx":   "javascript",
	".json":  "json",
	".html":  "html",
	".css":   "css",
	".scss":  "scss",
	".md":    "markdown",
	".sh":    "shell",
	".bash":  "shell",
	".zsh":   "shell",
	".yaml":  "yaml",
	".yml":   "yaml",
	".xml":   "xml",
	".toml":  "toml",
	".ini":   "ini",
	".cfg":   "ini",
	".cmake": "cmake",
	".rs":    "rust",
	".go":    "go",
	".java":  "java",
	".kt":    "kotlin",
	".swift": "swift",
	".sql":   "sql",
}

func languageFor(name string) string {
	lowered := strings.ToLower(name)
	if language, ok := languageNames[lowered]; ok {
		return language
	}
	if language, ok := languageExtensions[extension(lowered)]; ok {
		return language
	}
	return "text"
}

func mediaTypeFor(name string) (mediaType, bool) {
	media, ok := mediaTypes[extension(strings.ToLower(name))]
	return media, ok
}

func extension(name string) string {
	base := path.Base(name)
	if strings.HasPrefix(base, ".") && !strings.Contains(base[1:], ".") {
		return ""
	}
	return path.Ext(base)
}

func isBinary(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	control := 0
	for _, value := range sample {
		if value == 0 {
			return true
		}
		if value < 32 && value != 8 && value != 9 && value != 10 && value != 12 && value != 13 {
			control++
		}
	}
	return float64(control)/float64(len(sample)) > 0.05
}
