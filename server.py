#!/usr/bin/env python3
"""Read-only HTTP server for browsing a local source tree and its Git history."""

import argparse
import json
import shutil
import webbrowser
from http import HTTPStatus
from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlparse

from git_repository import GitError, GitRepository, OID_RE, status_kind
from workspace import APIError, MAX_FILE_SIZE, is_binary, language_for


STATIC_ROOT = Path(__file__).resolve().parent / "static"
STATIC_ROUTES = {
    "/": "index.html",
    "/index.html": "index.html",
    "/favicon.ico": "favicon.ico",
    "/favicon.svg": "favicon.svg",
    "/code-lens-v4-16.png": "code-lens-v4-16.png",
    "/code-lens-v4-32.png": "code-lens-v4-32.png",
    "/code-lens-v4-180.png": "code-lens-v4-180.png",
    "/style.css": "style.css",
    "/static/style.css": "style.css",
    "/static/js/api.js": "js/api.js",
    "/static/js/app.js": "js/app.js",
    "/static/js/highlighter.js": "js/highlighter.js",
    "/static/js/icons.js": "js/icons.js",
    "/static/js/sidebar.js": "js/sidebar.js",
    "/static/js/viewer.js": "js/viewer.js",
    "/static/vendor/highlightjs/highlight.min.js": "vendor/highlightjs/highlight.min.js",
    "/static/vendor/highlightjs/cmake.min.js": "vendor/highlightjs/cmake.min.js",
    "/static/vendor/diff2html/diff2html-ui-base.min.js": "vendor/diff2html/diff2html-ui-base.min.js",
    "/static/vendor/diff2html/diff2html.min.css": "vendor/diff2html/diff2html.min.css",
    "/static/vendor/pdfjs/pdf.min.mjs": "vendor/pdfjs/pdf.min.mjs",
    "/static/vendor/pdfjs/pdf.worker.min.mjs": "vendor/pdfjs/pdf.worker.min.mjs",
    "/static/vendor/seti/seti.woff": "vendor/seti/seti.woff",
    "/static/vendor/seti/vs-seti-icon-theme.json": "vendor/seti/vs-seti-icon-theme.json",
}


class CodeBrowser(GitRepository):
    """Compatibility name for the complete workspace and Git service."""


class CodeBrowserHandler(SimpleHTTPRequestHandler):
    browser = None

    def __init__(self, *args, **kwargs):
        super().__init__(*args, directory=str(STATIC_ROOT), **kwargs)

    def do_GET(self):
        parsed = urlparse(self.path)
        if parsed.path.startswith("/api/"):
            self._handle_api(parsed)
            return
        self._serve_static(parsed.path, head_only=False)

    def do_HEAD(self):
        parsed = urlparse(self.path)
        if parsed.path.startswith("/api/"):
            self._send_json_error(APIError(HTTPStatus.METHOD_NOT_ALLOWED, "method_not_allowed", "API endpoints support GET only"))
            return
        self._serve_static(parsed.path, head_only=True)

    def _handle_api(self, parsed):
        try:
            if self.browser is None:
                raise APIError(HTTPStatus.INTERNAL_SERVER_ERROR, "not_configured", "Server root is not configured")
            query = parse_qs(parsed.query, keep_blank_values=True)
            if parsed.path == "/api/media":
                self._send_media(self.browser.media(self._query(query, "path")))
                return
            routes = {
                "/api/info": lambda: self.browser.info(),
                "/api/search": lambda: self.browser.search(
                    self._query(query, "q"),
                    self._query(query, "path", default=""),
                    self._query_bool(query, "case"),
                    self._query_bool(query, "word"),
                ),
                "/api/tree": lambda: self.browser.tree(self._query(query, "path", default="")),
                "/api/file": lambda: self.browser.file(self._query(query, "path")),
                "/api/git/status": lambda: self.browser.git_status(),
                "/api/git/diff": lambda: self.browser.git_diff(
                    self._query(query, "path"), self._query(query, "context", default="full")
                ),
                "/api/git/commits": lambda: self.browser.git_commits(self._query(query, "limit", default="50")),
                "/api/git/commit": lambda: self.browser.git_commit(self._query(query, "oid")),
                "/api/git/commit-diff": lambda: self.browser.git_commit_diff(
                    self._query(query, "oid"),
                    self._query(query, "path"),
                    self._query(query, "context", default="full"),
                ),
            }
            action = routes.get(parsed.path)
            if action is None:
                raise APIError(HTTPStatus.NOT_FOUND, "not_found", f"Unknown API endpoint: {parsed.path}")
            self._send_json(action())
        except APIError as error:
            self._send_json_error(error)
        except GitError as error:
            self._send_json_error(APIError(HTTPStatus.INTERNAL_SERVER_ERROR, "git_error", str(error)))
        except Exception as error:
            self._send_json_error(APIError(HTTPStatus.INTERNAL_SERVER_ERROR, "server_error", str(error)))

    def _serve_static(self, route, head_only):
        asset = STATIC_ROUTES.get(route)
        if asset is None:
            self.send_error(HTTPStatus.NOT_FOUND)
            return
        self.path = "/" + asset
        self._serving_static = True
        try:
            if head_only:
                super().do_HEAD()
            else:
                super().do_GET()
        finally:
            self._serving_static = False

    def end_headers(self):
        if getattr(self, "_serving_static", False):
            self.send_header("Cache-Control", "no-store")
        super().end_headers()

    @staticmethod
    def _query(query, name, default=None):
        values = query.get(name)
        if not values:
            if default is not None:
                return default
            raise APIError(HTTPStatus.BAD_REQUEST, "missing_parameter", f"Missing query parameter: {name}")
        if len(values) != 1:
            raise APIError(HTTPStatus.BAD_REQUEST, "invalid_parameter", f"Query parameter must occur once: {name}")
        return values[0]

    @classmethod
    def _query_bool(cls, query, name):
        value = cls._query(query, name, default="false").lower()
        if value in ("true", "1"):
            return True
        if value in ("false", "0"):
            return False
        raise APIError(HTTPStatus.BAD_REQUEST, "invalid_parameter", f"Query parameter must be boolean: {name}")

    def _send_json_error(self, error):
        self._send_json({"error": error.message, "code": error.code}, error.status)

    def _send_json(self, payload, status=HTTPStatus.OK):
        body = json.dumps(payload, ensure_ascii=False).encode("utf-8")
        self.send_response(status)
        self.send_header("Content-Type", "application/json; charset=utf-8")
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", "no-store")
        self.end_headers()
        self.wfile.write(body)

    def _send_media(self, media):
        path, content_type, size = media
        try:
            source = path.open("rb")
        except OSError as error:
            raise APIError(HTTPStatus.FORBIDDEN, "unreadable", str(error)) from error
        with source:
            self.send_response(HTTPStatus.OK)
            self.send_header("Content-Type", content_type)
            self.send_header("Content-Length", str(size))
            self.send_header("Cache-Control", "no-store")
            self.send_header("X-Content-Type-Options", "nosniff")
            self.send_header("Cross-Origin-Resource-Policy", "same-origin")
            if content_type == "image/svg+xml":
                self.send_header(
                    "Content-Security-Policy",
                    "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:",
                )
            self.end_headers()
            shutil.copyfileobj(source, self.wfile)

    def log_message(self, format, *args):
        print(f"{self.address_string()} - {format % args}")


class ReusableThreadingHTTPServer(ThreadingHTTPServer):
    allow_reuse_address = True


def parse_args(argv=None):
    parser = argparse.ArgumentParser(description="Run the read-only local code browser.")
    parser.add_argument("root", nargs="?", default=".", help="Directory to browse (default: current directory).")
    parser.add_argument("--host", default="127.0.0.1")
    parser.add_argument("--port", type=int, default=8787)
    parser.add_argument("--no-open", action="store_true", help="Do not open the browser automatically.")
    parser.add_argument("--check", action="store_true", help="Validate the backend configuration and exit.")
    return parser, parser.parse_args(argv)


def main(argv=None):
    parser, args = parse_args(argv)
    try:
        browser = CodeBrowser(args.root)
    except (OSError, ValueError) as error:
        parser.error(str(error))

    if args.check:
        missing = [name for name in STATIC_ROUTES.values() if not (STATIC_ROOT / name).is_file()]
        print(f"Code browser backend OK. Root: {browser.root}")
        if missing:
            print(f"Static assets not present: {', '.join(sorted(set(missing)))}")
        return 0

    CodeBrowserHandler.browser = browser
    server = ReusableThreadingHTTPServer((args.host, args.port), CodeBrowserHandler)
    shown_host = "127.0.0.1" if args.host in ("0.0.0.0", "::") else args.host
    url = f"http://{shown_host}:{server.server_port}/"
    print(f"Code browser: {url}")
    print(f"Root: {browser.root}")
    if not args.no_open:
        webbrowser.open(url)
    try:
        server.serve_forever()
    except KeyboardInterrupt:
        print("\nStopping code browser.")
    finally:
        server.server_close()
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
