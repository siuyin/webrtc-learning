package main

import (
	"embed"
	"io/fs"
)

//go:embed static
var staticFS embed.FS

// StaticSub returns the static subtree (the contents of static/) as an fs.FS,
// suitable for http.FileServer(http.FS(...)).
func StaticSub() (fs.FS, error) {
	return fs.Sub(staticFS, "static")
}
