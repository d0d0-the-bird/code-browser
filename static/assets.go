package webui

import "embed"

// Files contains the browser frontend and bundled third-party assets.
//
//go:embed index.html style.css favicon.ico favicon.svg code-lens-v4-16.png code-lens-v4-32.png code-lens-v4-180.png js vendor
var Files embed.FS
