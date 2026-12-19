//go:build ui

package ui

import (
	"embed"
	"io/fs"
)

//go:embed all:dist/client
var built embed.FS

func init() { Files, _ = fs.Sub(built, "dist/client") }
