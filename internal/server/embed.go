package server

import (
	"embed"
	"io/fs"
)

//go:embed all:ui_dist
var uiDistFS embed.FS

func embeddedUI() (fs.FS, error) {
	return fs.Sub(uiDistFS, "ui_dist")
}
