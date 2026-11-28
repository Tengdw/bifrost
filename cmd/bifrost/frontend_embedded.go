//go:build embed_frontend

package main

import (
	"embed"
	"io/fs"
)

//go:embed frontend-dist/index.html frontend-dist/assets
var frontendBuild embed.FS

var frontendFiles, _ = fs.Sub(frontendBuild, "frontend-dist")
