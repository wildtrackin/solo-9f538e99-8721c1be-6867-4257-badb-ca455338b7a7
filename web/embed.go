// Package web embeds the console's static assets.
package web

import (
	"embed"
	"io/fs"
)

//go:embed index.html app.js style.css
var content embed.FS

// FS serves the console assets from the module root.
var FS, _ = fs.Sub(content, ".")
