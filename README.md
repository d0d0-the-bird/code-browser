# Local Code Browser

A dependency-free, read-only browser for a local source tree and its Git history. It uses Python's `ThreadingHTTPServer` and serves a native ES module frontend from `static/js`.

## Usage

From the repository root:

```sh
python3 server.py
python3 server.py /path/to/project --no-open
```

The default address is `http://127.0.0.1:8787/`. Use `--host` and `--port` to change it. To expose the browser over a trusted Tailscale network, for example:

```sh
python3 server.py /path/to/project --host 0.0.0.0 --no-open
```

There is no authentication. Only bind to `0.0.0.0` or another non-loopback address on a trusted network, and rely on the host firewall or Tailscale access controls to restrict access.

Validate the backend configuration without starting the server:

```sh
python3 server.py --check
```

## Features

- Lazy directory exploration, including hidden and Git-ignored entries
- VS Code-inspired file and folder icons for common languages and file formats
- UTF-8 source viewing with Highlight.js syntax highlighting and a 2 MiB size limit
- Pan and zoom previews for PNG, JPEG, GIF, WebP, AVIF, APNG, BMP, ICO, and SVG files
- Multipage PDF rendering with pan, zoom, and memory-bounded viewport tiles
- Git branch and working-tree status, including staged, unstaged, renamed, deleted, conflicted, and untracked files
- Unified working-tree and untracked-file diffs
- Responsive Diff2Html views with context, layout, and text-wrapping controls
- Commit history, changed files, root commits, rename information, and per-file commit diffs
- Root containment checks that block path traversal and symlink escapes

The server is read-only. It handles API operations with `GET`, does not provide file-writing operations, and invokes Git with optional locking disabled. It never stages, commits, resets, checks out, or otherwise mutates the repository.

Media is streamed from a separate allowlisted endpoint with MIME sniffing disabled. SVG files are displayed as isolated image resources and served with a restrictive sandbox policy; their markup is never inserted into the application DOM.

## Structure

- `server.py` contains the HTTP routes, CLI, and server startup.
- `workspace.py` contains safe filesystem browsing; `git_repository.py` contains read-only Git operations.
- `static/js/app.js` wires the API, sidebar, and viewer ES modules together.
- `static/js/api.js`, `icons.js`, `highlighter.js`, `sidebar.js`, and `viewer.js` contain the frontend concerns.

## Syntax Highlighting

Highlight.js `11.11.1` and its common language set are bundled with the tool, along with the CMake grammar, so normal use works without internet access. When a recognized language is not in the local bundle, the browser attempts to load only that grammar from the version-pinned jsDelivr copy of the official Highlight.js CDN release. If the request fails, source remains available as escaped plain text. Source content is never sent to the CDN.

## Icon Attribution

The Explorer's base SVG shapes are adapted from [Microsoft Codicons](https://github.com/microsoft/vscode-codicons), copyright Microsoft Corporation and licensed under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/). File associations and colors are inspired by VS Code's MIT-licensed [Seti icon theme](https://github.com/microsoft/vscode/tree/main/extensions/theme-seti). The SVG shapes were simplified and the extension badges were added for this tool.

Highlight.js is copyright Ivan Sagalaev and contributors and licensed under the BSD 3-Clause license. Its complete license text is retained in `static/vendor/highlightjs/LICENSE`.

Diff2Html is copyright Rodrigo Fernandes and licensed under the MIT license. Its complete license text is retained in `static/vendor/diff2html/LICENSE.md`.

PDF.js `6.1.200` is copyright Mozilla Foundation and contributors and licensed under the Apache License 2.0. Only its minified display runtime and worker are bundled; the complete license text is retained in `static/vendor/pdfjs/LICENSE`.

## Tests

```sh
python3 test_server.py
```
