package web

import (
	"embed"
	"io/fs"
)

//go:embed static/*
var rawStatic embed.FS

// StaticFS exposes web/static rooted at "/".
func StaticFS() (fs.FS, error) {
	return fs.Sub(rawStatic, "static")
}
