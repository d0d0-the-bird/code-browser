"""Read-only Git operations for a workspace."""

import difflib
import os
import re
import shutil
import subprocess
from http import HTTPStatus
from pathlib import Path

from workspace import APIError, MAX_FILE_SIZE, Workspace, is_binary


OID_RE = re.compile(r"^[0-9a-fA-F]{4,64}$")


class GitError(RuntimeError):
    pass


class GitRepository(Workspace):
    def file(self, relative_path):
        result = super().file(relative_path)
        if result.get("kind") != "text" or self._git_context(required=False) is None:
            return result
        diff = self.git_diff(result["path"])["diff"]
        result["changes"] = diff_line_changes(diff, len(result["content"].splitlines()))
        return result

    def info(self):
        context = self._git_context(required=False)
        is_git = context is not None
        return {
            "name": self.root.name or str(self.root),
            "root": str(self.root),
            "path": str(self.root),
            "isGit": is_git,
            "gitAvailable": is_git,
            "branch": self._branch(context) if context else None,
        }

    def git_status(self):
        context = self._git_context()
        output = self._git(
            ["-c", "status.relativePaths=false", "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignored=no", "--", "."],
            context=context,
        )
        fields = output.decode("utf-8", "replace").split("\0")
        entries = []
        index = 0
        while index < len(fields) and fields[index]:
            record = fields[index]
            index += 1
            if len(record) < 3:
                continue
            index_status, worktree_status = record[0], record[1]
            path = self._from_repo_path(record[3:], context)
            old_path = None
            if index_status in "RC" or worktree_status in "RC":
                if index >= len(fields):
                    break
                old_path = self._from_repo_path(fields[index], context)
                index += 1
            entry = {
                "path": path,
                "indexStatus": index_status,
                "worktreeStatus": worktree_status,
                "kind": status_kind(index_status, worktree_status),
            }
            if old_path is not None:
                entry["oldPath"] = old_path
            entries.append(entry)
        return {"branch": self._branch(context), "entries": entries}

    def _search_candidates(self):
        context = self._git_context(required=False)
        if context is None:
            if self._has_git_metadata():
                raise GitError("Unable to apply Git ignore rules during search")
            return super()._search_candidates()
        output = self._git(["ls-files", "--full-name", "-z", "--cached", "--others", "--exclude-standard", "--", "."], context=context)
        candidates = []
        for repo_path in output.decode("utf-8", "replace").split("\0"):
            if not repo_path:
                continue
            relative = self._from_repo_path(repo_path, context)
            try:
                normalized, path = self._resolve(relative, allow_empty=False)
            except APIError:
                continue
            if path.is_file() and not path.is_symlink():
                candidates.append((normalized, path))
        return candidates

    def _has_git_metadata(self):
        return any((directory / ".git").exists() for directory in (self.root, *self.root.parents))

    def git_diff(self, relative_path, diff_context="full"):
        relative, path = self._resolve(relative_path, allow_empty=False)
        context = self._git_context()
        unified_arg = self._diff_context_arg(diff_context)
        entry = next((item for item in self.git_status()["entries"] if item["path"] == relative), None)

        if entry and entry["indexStatus"] == "?" and entry["worktreeStatus"] == "?":
            if not path.is_file():
                raise APIError(HTTPStatus.BAD_REQUEST, "not_file", f"Not a regular file: {relative}")
            return diff_result(relative, self._untracked_diff(relative, path), entry)

        if self._has_head(context):
            paths = [relative]
            if entry and entry.get("oldPath"):
                paths.insert(0, entry["oldPath"])
            output = self._git(
                ["diff", unified_arg, "--no-ext-diff", "--no-textconv", "--find-renames", "HEAD", "--", *paths],
                context=context,
                allowed=(0, 1),
            )
            diff = output.decode("utf-8", "replace")
        elif path.is_file():
            diff = self._untracked_diff(relative, path)
        else:
            diff = ""
        return diff_result(relative, diff, entry)

    def git_commits(self, limit=50):
        context = self._git_context()
        try:
            limit = int(limit)
        except (TypeError, ValueError) as error:
            raise APIError(HTTPStatus.BAD_REQUEST, "invalid_limit", "limit must be an integer") from error
        if limit < 1:
            raise APIError(HTTPStatus.BAD_REQUEST, "invalid_limit", "limit must be greater than zero")
        limit = min(limit, 100)
        if not self._has_head(context):
            return {"commits": []}
        output = self._git(
            [
                "log",
                f"--max-count={limit}",
                "--date=iso-strict",
                "--format=%x1e%H%x1f%h%x1f%s%x1f%an%x1f%aI%x1f%ar",
                "--",
                ".",
            ],
            context=context,
        ).decode("utf-8", "replace")
        commits = []
        for record in output.split("\x1e"):
            record = record.strip("\n")
            if not record:
                continue
            values = record.split("\x1f", 5)
            if len(values) == 6:
                commits.append(dict(zip(("oid", "shortOid", "subject", "author", "date", "relativeDate"), values)))
        return {"commits": commits}

    def git_commit(self, oid):
        context = self._git_context()
        oid = self._resolve_oid(oid, context)
        output = self._git(
            ["show", "-s", "--format=%H%x1f%h%x1f%s%x1f%an%x1f%ae%x1f%aI%x1f%ar%x1f%B", oid],
            context=context,
        ).decode("utf-8", "replace").rstrip("\n")
        values = output.split("\x1f", 7)
        if len(values) != 8:
            raise APIError(HTTPStatus.INTERNAL_SERVER_ERROR, "git_error", "Could not parse commit details")
        detail = dict(
            zip(
                ("oid", "shortOid", "subject", "author", "authorEmail", "date", "relativeDate", "body"),
                values,
            )
        )
        detail["files"] = self._commit_files(oid, context)
        return detail

    def git_commit_diff(self, oid, relative_path, diff_context="full"):
        relative, _ = self._resolve(relative_path, allow_empty=False)
        context = self._git_context()
        unified_arg = self._diff_context_arg(diff_context)
        oid = self._resolve_oid(oid, context)
        paths = [relative]
        changed_file = next(
            (
                item
                for item in self._commit_files(oid, context)
                if item["path"] == relative or item.get("oldPath") == relative
            ),
            None,
        )
        if changed_file and changed_file.get("oldPath"):
            paths = [changed_file["oldPath"], changed_file["path"]]
        output = self._git(
            [
                "show",
                "--format=",
                unified_arg,
                "--find-renames",
                "--no-ext-diff",
                "--no-textconv",
                oid,
                "--",
                *paths,
            ],
            context=context,
        )
        return diff_result(relative, output.decode("utf-8", "replace"), changed_file)

    @staticmethod
    def _diff_context_arg(diff_context):
        if diff_context == "full":
            return "--unified=999999"
        if diff_context == "compact":
            return "--unified=3"
        raise APIError(HTTPStatus.BAD_REQUEST, "invalid_context", "context must be 'full' or 'compact'")

    def _commit_files(self, oid, context):
        output = self._git(
            ["diff-tree", "--root", "--no-commit-id", "-r", "-M", "--name-status", "-z", oid, "--", "."],
            context=context,
        ).decode("utf-8", "replace")
        fields = output.split("\0")
        files = []
        index = 0
        while index < len(fields) and fields[index]:
            status_value = fields[index]
            index += 1
            status_code = status_value[0]
            if status_code in "RC":
                if index + 1 >= len(fields):
                    break
                old_path = self._from_repo_path(fields[index], context)
                path = self._from_repo_path(fields[index + 1], context)
                index += 2
                files.append({"path": path, "oldPath": old_path, "status": status_code})
            else:
                if index >= len(fields):
                    break
                path = self._from_repo_path(fields[index], context)
                index += 1
                files.append({"path": path, "status": status_code})
        return files

    def _git_context(self, required=True):
        if shutil.which("git") is None:
            if required:
                raise APIError(HTTPStatus.SERVICE_UNAVAILABLE, "git_unavailable", "Git is not installed")
            return None
        try:
            inside = self._git(["rev-parse", "--is-inside-work-tree"], check=False)
            if inside.returncode != 0 or inside.stdout.strip() != b"true":
                if required:
                    raise APIError(HTTPStatus.CONFLICT, "not_git_repository", "The configured root is not in a Git repository")
                return None
            top = Path(self._git(["rev-parse", "--show-toplevel"]).decode("utf-8", "replace").strip()).resolve()
            prefix = self.root.relative_to(top).as_posix()
            if prefix == ".":
                prefix = ""
            return {"top": top, "prefix": prefix}
        except (GitError, OSError, ValueError):
            if required:
                raise APIError(HTTPStatus.CONFLICT, "not_git_repository", "The configured root is not in a Git repository")
            return None

    def _git(self, arguments, context=None, check=True, allowed=(0,)):
        command = [
            "git",
            "--literal-pathspecs",
            "-c",
            "core.quotepath=false",
            "-c",
            "color.ui=false",
            "-c",
            "core.fsmonitor=false",
            "-C",
            str(self.root),
            *arguments,
        ]
        environment = os.environ.copy()
        environment.update({"GIT_OPTIONAL_LOCKS": "0", "LC_ALL": "C", "LANG": "C"})
        try:
            result = subprocess.run(
                command,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                env=environment,
                timeout=20,
                check=False,
            )
        except (OSError, subprocess.TimeoutExpired) as error:
            raise GitError(str(error)) from error
        if check and result.returncode not in allowed:
            message = result.stderr.decode("utf-8", "replace").strip() or "Git command failed"
            raise GitError(message)
        if check:
            return result.stdout
        return result

    def _branch(self, context):
        result = self._git(["symbolic-ref", "--quiet", "--short", "HEAD"], context=context, check=False)
        if result.returncode == 0:
            return result.stdout.decode("utf-8", "replace").strip()
        result = self._git(["rev-parse", "--short", "HEAD"], context=context, check=False)
        if result.returncode == 0:
            return f"detached@{result.stdout.decode('utf-8', 'replace').strip()}"
        return "HEAD"

    def _has_head(self, context):
        return self._git(["rev-parse", "--verify", "HEAD^{commit}"], context=context, check=False).returncode == 0

    def _resolve_oid(self, oid, context):
        if not isinstance(oid, str) or not OID_RE.fullmatch(oid):
            raise APIError(HTTPStatus.BAD_REQUEST, "invalid_oid", "Commit OID must be 4 to 64 hexadecimal characters")
        result = self._git(["rev-parse", "--verify", f"{oid}^{{commit}}"], context=context, check=False)
        resolved = result.stdout.decode("ascii", "replace").strip()
        if result.returncode != 0 or not re.fullmatch(r"[0-9a-fA-F]{40,64}", resolved):
            raise APIError(HTTPStatus.NOT_FOUND, "commit_not_found", f"Commit not found: {oid}")
        return resolved

    def _from_repo_path(self, path, context):
        path = path.replace("\\", "/")
        prefix = context["prefix"]
        if prefix:
            marker = prefix.rstrip("/") + "/"
            if path.startswith(marker):
                path = path[len(marker) :]
        return path

    def _untracked_diff(self, relative, path):
        try:
            with path.open("rb") as source:
                data = source.read(MAX_FILE_SIZE + 1)
        except OSError as error:
            raise APIError(HTTPStatus.FORBIDDEN, "unreadable", str(error)) from error
        if len(data) > MAX_FILE_SIZE:
            raise APIError(HTTPStatus.REQUEST_ENTITY_TOO_LARGE, "file_too_large", f"File is too large: {relative}")
        if is_binary(data):
            return f"Binary files /dev/null and b/{relative} differ\n"
        try:
            content = data.decode("utf-8")
        except UnicodeDecodeError:
            return f"Binary files /dev/null and b/{relative} differ\n"
        return "".join(
            difflib.unified_diff([], content.splitlines(keepends=True), fromfile="/dev/null", tofile=f"b/{relative}")
        )


def status_kind(index_status, worktree_status):
    if index_status == "?" and worktree_status == "?":
        return "untracked"
    if "U" in (index_status, worktree_status) or (index_status, worktree_status) in {
        ("A", "A"),
        ("D", "D"),
    }:
        return "conflict"
    statuses = index_status + worktree_status
    for code, label in (("R", "renamed"), ("C", "copied"), ("D", "deleted"), ("A", "added"), ("T", "type changed"), ("M", "modified")):
        if code in statuses:
            return label
    return "changed"


def diff_result(path, diff, entry):
    additions, deletions = diff_line_counts(diff)
    status = None
    kind = None
    if entry:
        kind = entry.get("kind")
        status = entry.get("status")
        if not status:
            index_status = (entry.get("indexStatus") or " ").strip()
            worktree_status = (entry.get("worktreeStatus") or " ").strip()
            status = worktree_status or index_status
        if status in {"?", "??"} or kind == "untracked":
            status = "U"
        elif status:
            status = status[0].upper()
    return {
        "path": path,
        "diff": diff,
        "status": status,
        "kind": kind,
        "additions": additions,
        "deletions": deletions,
    }


def diff_line_counts(diff):
    additions = 0
    deletions = 0
    in_hunk = False
    for line in diff.splitlines():
        if line.startswith("diff --git "):
            in_hunk = False
        elif line.startswith("@@ "):
            in_hunk = True
        elif in_hunk and line.startswith("+"):
            additions += 1
        elif in_hunk and line.startswith("-"):
            deletions += 1
    return additions, deletions


def diff_line_changes(diff, line_count):
    changes = []
    new_line = 0
    deleted_count = 0
    added_lines = []
    in_hunk = False

    def flush_block():
        nonlocal deleted_count, added_lines
        paired_count = min(deleted_count, len(added_lines))
        changes.extend({"line": line, "kind": "modified"} for line in added_lines[:paired_count])
        changes.extend({"line": line, "kind": "added"} for line in added_lines[paired_count:])
        if deleted_count > paired_count:
            anchor = min(max(1, new_line), max(1, line_count))
            changes.append({"line": anchor, "kind": "deleted"})
        deleted_count = 0
        added_lines = []

    for line in diff.splitlines():
        hunk = re.match(r"^@@ -\d+(?:,\d+)? \+(\d+)(?:,\d+)? @@", line)
        if hunk:
            flush_block()
            new_line = int(hunk.group(1))
            in_hunk = True
            continue
        if line.startswith("diff --git "):
            flush_block()
            in_hunk = False
        elif not in_hunk or line.startswith("\\"):
            continue
        elif line.startswith("-"):
            deleted_count += 1
        elif line.startswith("+"):
            added_lines.append(new_line)
            new_line += 1
        else:
            flush_block()
            new_line += 1
    flush_block()
    order = {"deleted": 0, "modified": 1, "added": 2}
    return sorted(changes, key=lambda change: (change["line"], order[change["kind"]]))
