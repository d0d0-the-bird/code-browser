"""Safe, read-only access to a configured workspace directory."""

import os
import stat
from http import HTTPStatus
from pathlib import Path, PurePosixPath


MAX_FILE_SIZE = 2 * 1024 * 1024
MAX_SEARCH_RESULTS = 500
MEDIA_TYPES = {
    ".apng": ("image", "image/apng"),
    ".avif": ("image", "image/avif"),
    ".bmp": ("image", "image/bmp"),
    ".gif": ("image", "image/gif"),
    ".ico": ("image", "image/x-icon"),
    ".jpeg": ("image", "image/jpeg"),
    ".jpg": ("image", "image/jpeg"),
    ".pdf": ("pdf", "application/pdf"),
    ".png": ("image", "image/png"),
    ".svg": ("image", "image/svg+xml"),
    ".webp": ("image", "image/webp"),
}


class APIError(Exception):
    def __init__(self, status, code, message):
        super().__init__(message)
        self.status = status
        self.code = code
        self.message = message


class Workspace:
    def __init__(self, root):
        self.root = Path(root).expanduser().resolve()
        if not self.root.exists():
            raise ValueError(f"Root does not exist: {self.root}")
        if not self.root.is_dir():
            raise ValueError(f"Root is not a directory: {self.root}")

    def tree(self, relative_path=""):
        relative, directory = self._resolve(relative_path)
        if not directory.exists():
            raise APIError(HTTPStatus.NOT_FOUND, "not_found", f"Directory not found: {relative}")
        if not directory.is_dir():
            raise APIError(HTTPStatus.BAD_REQUEST, "not_directory", f"Not a directory: {relative}")

        entries = []
        try:
            children = list(directory.iterdir())
        except OSError as error:
            raise APIError(HTTPStatus.FORBIDDEN, "unreadable", str(error)) from error

        for child in children:
            child_relative = self._join_relative(relative, child.name)
            try:
                metadata = child.lstat()
            except OSError:
                continue
            if stat.S_ISLNK(metadata.st_mode):
                entry_type = "symlink"
            elif stat.S_ISDIR(metadata.st_mode):
                entry_type = "directory"
            else:
                entry_type = "file"
            entry = {
                "name": child.name,
                "path": child_relative,
                "type": entry_type,
                "hidden": child.name.startswith("."),
            }
            if entry_type != "directory":
                entry["size"] = metadata.st_size
            entries.append(entry)

        entries.sort(key=lambda item: (item["type"] != "directory", item["name"].casefold(), item["name"]))
        return {"path": relative, "entries": entries}

    def file(self, relative_path):
        relative, path, metadata = self._regular_file(relative_path)
        media = media_type_for(path.name)
        if media:
            kind, content_type = media
            return {
                "path": relative,
                "name": path.name,
                "kind": kind,
                "mediaType": content_type,
                "size": metadata.st_size,
                "modifiedNs": str(metadata.st_mtime_ns),
            }
        if metadata.st_size > MAX_FILE_SIZE:
            raise APIError(
                HTTPStatus.REQUEST_ENTITY_TOO_LARGE,
                "file_too_large",
                f"File exceeds the {MAX_FILE_SIZE // (1024 * 1024)} MiB limit: {relative}",
            )
        try:
            with path.open("rb") as source:
                data = source.read(MAX_FILE_SIZE + 1)
        except OSError as error:
            raise APIError(HTTPStatus.FORBIDDEN, "unreadable", str(error)) from error
        if len(data) > MAX_FILE_SIZE:
            raise APIError(HTTPStatus.REQUEST_ENTITY_TOO_LARGE, "file_too_large", f"File is too large: {relative}")
        return {
            "path": relative,
            "name": path.name,
            "kind": "text",
            "language": language_for(path.name),
            "size": len(data),
            "modifiedNs": str(metadata.st_mtime_ns),
            "content": self._decode_text(data, relative),
        }

    def media(self, relative_path):
        relative, path, metadata = self._regular_file(relative_path)
        media = media_type_for(path.name)
        if not media:
            raise APIError(
                HTTPStatus.UNSUPPORTED_MEDIA_TYPE,
                "unsupported_media",
                f"File is not a supported image or PDF: {relative}",
            )
        _, content_type = media
        return path, content_type, metadata.st_size

    def search(self, query, relative_path="", match_case=False, whole_word=False):
        if not isinstance(query, str) or not query.strip():
            raise APIError(HTTPStatus.BAD_REQUEST, "invalid_query", "A search query is required")
        if len(query) > 256:
            raise APIError(HTTPStatus.BAD_REQUEST, "invalid_query", "Search query is too long")

        needle = query if match_case else query.lower()
        if relative_path:
            relative, path, _ = self._regular_file(relative_path)
            candidates = [(relative, path)]
            scope = "file"
        else:
            candidates = self._search_candidates()
            scope = "project"

        results = []
        truncated = False
        for relative, path in candidates:
            if media_type_for(path.name):
                continue
            data = self._read_search_file(path)
            if data is None:
                continue
            if is_binary(data):
                continue
            try:
                content = data.decode("utf-8")
            except UnicodeDecodeError:
                continue
            for line_number, line in enumerate(content.splitlines(), start=1):
                searchable = line if match_case else line.lower()
                column = self._search_column(line, searchable, needle, len(query), whole_word)
                if column < 0:
                    continue
                results.append({"path": relative, "line": line_number, "column": column + 1, "preview": line[:500]})
                if len(results) >= MAX_SEARCH_RESULTS:
                    truncated = True
                    break
            if truncated:
                break
        return {
            "query": query,
            "scope": scope,
            "path": relative_path or None,
            "matchCase": bool(match_case),
            "wholeWord": bool(whole_word),
            "results": results,
            "truncated": truncated,
        }

    @classmethod
    def _search_column(cls, line, searchable, needle, match_length, whole_word):
        start = 0
        while True:
            column = searchable.find(needle, start)
            if column < 0:
                return -1
            if not whole_word or (
                not cls._search_word_character(line[column - 1] if column else "")
                and not cls._search_word_character(line[column + match_length] if column + match_length < len(line) else "")
            ):
                return column
            start = column + max(1, len(needle))

    @staticmethod
    def _search_word_character(character):
        return bool(character and (character.isalnum() or character == "_"))

    def _read_search_file(self, path):
        descriptors = []
        try:
            parts = path.relative_to(self.root).parts
            descriptor = os.open(self.root, os.O_RDONLY | getattr(os, "O_DIRECTORY", 0))
            descriptors.append(descriptor)
            for index, part in enumerate(parts):
                flags = os.O_RDONLY | getattr(os, "O_NOFOLLOW", 0)
                if index < len(parts) - 1:
                    flags |= getattr(os, "O_DIRECTORY", 0)
                descriptor = os.open(part, flags, dir_fd=descriptors[-1])
                descriptors.append(descriptor)
            file_descriptor = descriptors.pop()
            with os.fdopen(file_descriptor, "rb") as source:
                metadata = os.fstat(source.fileno())
                if not stat.S_ISREG(metadata.st_mode) or metadata.st_size > MAX_FILE_SIZE:
                    return None
                data = source.read(MAX_FILE_SIZE + 1)
        except (OSError, ValueError):
            return None
        finally:
            for descriptor in reversed(descriptors):
                os.close(descriptor)
        return data if len(data) <= MAX_FILE_SIZE else None

    def _search_candidates(self):
        candidates = []
        for directory, names, files in os.walk(self.root, followlinks=False):
            directory_path = Path(directory)
            names[:] = sorted(
                (name for name in names if name != ".git" and not (directory_path / name).is_symlink()),
                key=str.casefold,
            )
            for name in sorted(files, key=str.casefold):
                path = directory_path / name
                if path.is_symlink():
                    continue
                candidates.append((path.relative_to(self.root).as_posix(), path))
        return candidates

    def _regular_file(self, relative_path):
        relative, path = self._resolve(relative_path, allow_empty=False)
        if not path.exists():
            raise APIError(HTTPStatus.NOT_FOUND, "not_found", f"File not found: {relative}")
        try:
            metadata = path.stat()
        except OSError as error:
            raise APIError(HTTPStatus.FORBIDDEN, "unreadable", str(error)) from error
        if not stat.S_ISREG(metadata.st_mode):
            raise APIError(HTTPStatus.BAD_REQUEST, "not_file", f"Not a regular file: {relative}")
        return relative, path, metadata

    def _resolve(self, value, allow_empty=True):
        if value is None:
            value = ""
        if not isinstance(value, str) or "\0" in value or "\\" in value:
            raise APIError(HTTPStatus.BAD_REQUEST, "invalid_path", "Path must be a POSIX relative path")
        pure = PurePosixPath(value)
        if pure.is_absolute() or ".." in pure.parts:
            raise APIError(HTTPStatus.FORBIDDEN, "path_escape", "Path must stay within the configured root")
        parts = [part for part in pure.parts if part not in ("", ".")]
        relative = PurePosixPath(*parts).as_posix() if parts else ""
        if not allow_empty and not relative:
            raise APIError(HTTPStatus.BAD_REQUEST, "invalid_path", "A file path is required")
        try:
            resolved = self.root.joinpath(*parts).resolve(strict=False)
            resolved.relative_to(self.root)
        except (OSError, ValueError) as error:
            raise APIError(HTTPStatus.FORBIDDEN, "path_escape", "Path must stay within the configured root") from error
        return relative, resolved

    def _decode_text(self, data, relative):
        if is_binary(data):
            raise APIError(HTTPStatus.UNSUPPORTED_MEDIA_TYPE, "binary_file", f"Binary file cannot be displayed: {relative}")
        try:
            return data.decode("utf-8")
        except UnicodeDecodeError as error:
            raise APIError(HTTPStatus.UNSUPPORTED_MEDIA_TYPE, "binary_file", f"File is not UTF-8 text: {relative}") from error

    @staticmethod
    def _join_relative(parent, name):
        return f"{parent}/{name}" if parent else name


def language_for(name):
    lowered = name.lower()
    names = {
        "cmakelists.txt": "cmake",
        "dockerfile": "dockerfile",
        "makefile": "makefile",
        "readme": "markdown",
    }
    if lowered in names:
        return names[lowered]
    extensions = {
        ".c": "c",
        ".cc": "cpp",
        ".cpp": "cpp",
        ".cxx": "cpp",
        ".h": "c",
        ".hh": "cpp",
        ".hpp": "cpp",
        ".hxx": "cpp",
        ".py": "python",
        ".js": "javascript",
        ".mjs": "javascript",
        ".cjs": "javascript",
        ".ts": "typescript",
        ".tsx": "typescript",
        ".jsx": "javascript",
        ".json": "json",
        ".html": "html",
        ".css": "css",
        ".scss": "scss",
        ".md": "markdown",
        ".sh": "shell",
        ".bash": "shell",
        ".zsh": "shell",
        ".yaml": "yaml",
        ".yml": "yaml",
        ".xml": "xml",
        ".toml": "toml",
        ".ini": "ini",
        ".cfg": "ini",
        ".cmake": "cmake",
        ".rs": "rust",
        ".go": "go",
        ".java": "java",
        ".kt": "kotlin",
        ".swift": "swift",
        ".sql": "sql",
    }
    return extensions.get(Path(lowered).suffix, "text")


def media_type_for(name):
    return MEDIA_TYPES.get(Path(name.lower()).suffix)


def is_binary(data):
    if not data:
        return False
    sample = data[:8192]
    if b"\0" in sample:
        return True
    control = sum(byte < 32 and byte not in (8, 9, 10, 12, 13) for byte in sample)
    return control / len(sample) > 0.05
