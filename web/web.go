// Package web embeds the browser client.
package web

import (
	"embed"
	"io/fs"
)

//go:embed all:novnc ui
var files embed.FS

// NoVNC returns an unmodified noVNC release; only defaults.json differs, to
// connect and scale automatically when its own page is used.
func NoVNC() fs.FS { return sub("novnc") }

// UI returns sshgui's page, which uses noVNC's core library.
func UI() fs.FS { return sub("ui") }

func sub(dir string) fs.FS {
	s, err := fs.Sub(files, dir)
	if err != nil {
		panic(err)
	}
	return s
}
