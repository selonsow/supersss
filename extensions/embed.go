package extensions

import (
	"embed"
	"io/fs"
)

//go:embed browser/*
var rawBrowser embed.FS

// BrowserFS exposes extensions/browser rooted at "/".
func BrowserFS() (fs.FS, error) {
	return fs.Sub(rawBrowser, "browser")
}
