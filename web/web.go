// Package web embeds the browser client (an unmodified noVNC release; only
// defaults.json differs, to connect and scale automatically).
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:novnc
var files embed.FS

// FS returns the static files, rooted at the noVNC directory.
func FS() fs.FS {
	sub, err := fs.Sub(files, "novnc")
	if err != nil {
		panic(err)
	}
	return sub
}
